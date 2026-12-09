import { ref, set } from 'vue';

import {
  canManageUpgrade,
  fetchUpgradeNodes,
  fetchUpgradeTask,
  fetchUpgradeTasks,
  fetchUpgradeVersions,
  reportUpgradeRunning,
  upgradeReadConfig,
  upgradeScopeKey,
} from './cluster-upgrade-api';
import {
  getUpgradeBlock,
  isDefinitiveUpgradeRejection,
  matchUpgradeNodes,
  normalizeUpgradeTask,
  parsePodPercent,
  readCreatedTaskID,
  uniqueNodeTarget,
  UpgradeArgs,
  UpgradeScope,
  upgradeTaskTypes,
  UpgradeVersionType,
} from './cluster-upgrade-contract';

import { clusterTaskRecords, taskRetry, upgradeCluster, upgradeClusterNodes } from '@/api/modules/cluster-manager';
import $store from '@/store';

interface UpgradeSubmission {
  currentVersion: string
  targetVersion: string
}

interface MasterSubmission extends UpgradeSubmission {
  kind: 'master'
  type: UpgradeVersionType
  extraArgs?: UpgradeArgs
}

export interface NodeSubmission extends UpgradeSubmission {
  kind: 'node'
  maxNotReadyPercent: number
  nodes: { nodeID: string, nodeIP: string, nodeVersion: string }[]
}

type Submission = MasterSubmission | NodeSubmission;
type ErrorCode = 'blocked' | 'changed' | 'unavailable' | 'unknown' | 'rejected';
type UpgradeResult = { taskID: string } | { error: ErrorCode, message?: string };

const pending = ref<Record<string, boolean>>({});
export const upgradeIsSubmitting = (scope: UpgradeScope) => !!pending.value[upgradeScopeKey(scope)];

async function withLock(scope: UpgradeScope, action: () => Promise<UpgradeResult>): Promise<UpgradeResult> {
  const key = upgradeScopeKey(scope);
  if (pending.value[key] || !canManageUpgrade(scope)) return { error: 'blocked' };
  set(pending.value, key, true);
  return action().finally(() => set(pending.value, key, false));
}

// 提交升级/重试属于写操作，控制面下发耗时远高于只读查询，需要单独放宽超时；
// 超时不做重试，由界面提示用户到操作记录确认，避免重复下发
const operationConfig = { ...upgradeReadConfig, originalResponse: true, timeout: 60000 };

const isNodeSubmissionValid = (
  command: NodeSubmission,
  versions: NonNullable<Awaited<ReturnType<typeof fetchUpgradeVersions>>>,
  nodes: NonNullable<Awaited<ReturnType<typeof fetchUpgradeNodes>>>,
) => {
  if (!versions.nodes || !command.nodes.length || parsePodPercent(command.maxNotReadyPercent) === null) return false;
  const target = uniqueNodeTarget(versions.nodes);
  if (target.conflict || !target.version || target.version !== command.targetVersion) return false;
  const eligible = new Map(matchUpgradeNodes(nodes, versions.nodes)
    .filter(({ node, upgrade }) => node.status === 'RUNNING' && upgrade?.enabled)
    .map(({ node, upgrade }) => [node.innerIP, { nodeID: node.nodeID || upgrade?.nodeID || '', upgrade }]));
  return new Set(command.nodes.map(node => node.nodeIP)).size === command.nodes.length
    && command.nodes.every(({ nodeIP, nodeID, nodeVersion }) => {
      const current = eligible.get(nodeIP);
      return current && current.nodeID === nodeID && current.upgrade?.currentVersion === nodeVersion;
    });
};

const errorMessage = (value: unknown) => (typeof value === 'string' ? value : undefined);

export function submitUpgrade(scope: UpgradeScope, command: Submission, stillAllowed: () => boolean) {
  return withLock(scope, async () => {
    const [versions, tasks, nodes] = await Promise.all([
      fetchUpgradeVersions(scope),
      fetchUpgradeTasks(scope),
      command.kind === 'node' ? fetchUpgradeNodes(scope) : Promise.resolve(null),
    ]);
    if (!stillAllowed() || !canManageUpgrade(scope)) return { error: 'blocked' };
    if (!versions?.master || !tasks || (command.kind === 'node' && (!nodes || !versions.nodes))) {
      return { error: 'unavailable' };
    }
    if (getUpgradeBlock(command.kind, tasks)) return { error: 'blocked' };
    const current = versions.master;
    const sameVersion = current.currentVersion === command.currentVersion;
    const sameSelection = command.kind === 'master'
      ? current.options.some(option => option.enabled && option.type === command.type
        && option.targetVersion === command.targetVersion)
      : !!nodes && isNodeSubmissionValid(command, versions, nodes);
    if (!sameVersion || !sameSelection) return { error: 'changed' };

    const params = {
      $clusterId: encodeURIComponent(scope.clusterID),
      targetVersion: command.targetVersion,
      operator: $store.state.user?.username,
    };
    const res = await (command.kind === 'master'
      ? upgradeCluster({
        ...params,
        currentVersion: command.currentVersion,
        ...(command.type === 'major' && command.extraArgs && Object.keys(command.extraArgs).length
          ? { extraArgs: command.extraArgs } : {}),
      }, operationConfig)
      : upgradeClusterNodes({
        ...params,
        nodes: command.nodes.map(({ nodeIP, nodeVersion }) => ({ nodeIP, nodeVersion })),
        maxNotReadyPercent: command.maxNotReadyPercent,
        upgradeRunTime: false,
      }, operationConfig)).catch(error => error?.response || null);
    const body = res?.data;
    if (res?.status >= 200 && res.status < 300 && body?.code === 0) {
      // code === 0 表示后端已受理：即使返回结构里没有可信的任务 ID 也按成功处理，
      // 由任务列表兜底刷新，否则用户会误判失败并重复提交
      return { taskID: readCreatedTaskID(body.data, scope, command.kind) };
    } if (isDefinitiveUpgradeRejection(body?.code, res?.status)) {
      return { error: 'rejected', message: errorMessage(body?.message) };
    }
    return { error: 'unknown' };
  });
}

export function retryUpgrade(scope: UpgradeScope, taskID: string, stillAllowed: () => boolean) {
  return withLock(scope, async () => {
    const [tasks, task] = await Promise.all([fetchUpgradeTasks(scope), fetchUpgradeTask(scope, taskID)]);
    if (!tasks || !task) return { error: 'unavailable' };
    const kind = task.taskType === upgradeTaskTypes.master ? 'master' : 'node';
    if (!stillAllowed() || tasks.active || task.status !== 'FAILED' || tasks[kind]?.taskID !== taskID) {
      return { error: 'blocked' };
    }
    const records = await clusterTaskRecords({ taskID }, upgradeReadConfig).catch(() => null);
    if (records?.code !== 0 || !Array.isArray(records.data?.step)) return { error: 'unavailable' };
    if (!records.data.step.some(item => item?.status === 'FAILED' && item.allowRetry === true)
      || !stillAllowed() || !canManageUpgrade(scope)) return { error: 'blocked' };
    const res = await taskRetry({
      $taskId: encodeURIComponent(taskID),
      updater: $store.state.user?.username,
    }, operationConfig).catch(error => error?.response || null);
    const body = res?.data;
    if (res?.status >= 200 && res.status < 300 && body?.code === 0) {
      // 已受理即视为重试成功；返回结构异常时任务状态由后续轮询刷新
      const updated = normalizeUpgradeTask(body.data, scope);
      if (updated?.taskID === taskID) reportUpgradeRunning(updated);
      return { taskID };
    } if (isDefinitiveUpgradeRejection(body?.code, res?.status)) {
      return { error: 'rejected', message: errorMessage(body?.message) };
    }
    return { error: 'unknown' };
  });
}
