import { ref, set } from 'vue';

import {
  isUpgradeTaskRunning,
  normalizeUpgradeTask,
  normalizeUpgradeVersion,
  operationTaskIDFrom,
  operationTaskQuery,
  summarizeUpgradeTasks,
  UpgradeKind,
  UpgradeNodeIdentity,
  UpgradeScope,
  UpgradeTask,
  UpgradeTasks,
  UpgradeTaskType,
  upgradeTaskTypes,
  UpgradeVersions,
} from './cluster-upgrade-contract';

import { clusterOperationLogs, clusterUpgradeVersions, getK8sNodes, taskDetail, taskList } from '@/api/modules/cluster-manager';
import $store from '@/store';

export const upgradeReadConfig = {
  needRes: true,
  globalError: false,
  cancelWhenRouteChange: false,
  timeout: 15000,
};

export const upgradeScopeKey = ({ projectID, clusterID }: UpgradeScope) => `${projectID}/${clusterID}`;
export const isCurrentUpgradeProject = (scope: UpgradeScope) => !!scope.projectID
  && scope.projectID === $store.state.curProject?.projectID;
const getPermissions = (scope: UpgradeScope) => $store.state.cluster.clusterWebAnnotations?.perms?.[scope.clusterID];
export const canManageUpgrade = (scope: UpgradeScope) => isCurrentUpgradeProject(scope)
  && getPermissions(scope)?.cluster_manage === true;
export const canViewUpgrade = (scope: UpgradeScope) => isCurrentUpgradeProject(scope)
  && (getPermissions(scope)?.cluster_manage === true || getPermissions(scope)?.cluster_view === true);

type MergedRequest<T> = ((scope: UpgradeScope) => Promise<T>) & {
  /** 丢弃该集群的在途请求，避免升级提交后仍复用提交前发起的结果 */
  clear: (scope: UpgradeScope) => void
};

function mergePending<T>(request: (scope: UpgradeScope) => Promise<T>): MergedRequest<T> {
  const pending = new Map<string, Promise<T>>();
  const merged = ((scope: UpgradeScope) => {
    const key = upgradeScopeKey(scope);
    const existing = pending.get(key);
    if (existing) return existing;
    // 用引用比较清理：旧请求结束晚于新一轮请求时，不能误删后来写入的缓存
    const created: Promise<T> = request(scope).finally(() => {
      if (pending.get(key) === created) pending.delete(key);
    });
    pending.set(key, created);
    return created;
  }) as MergedRequest<T>;
  merged.clear = (scope: UpgradeScope) => {
    pending.delete(upgradeScopeKey(scope));
  };
  return merged;
}

// 版本与任务信息属于只读数据，有集群查看权限即可读取，便于无管理权限时展示置灰的升级入口
export const fetchUpgradeVersions = mergePending(async (scope): Promise<UpgradeVersions | null> => {
  if (!canViewUpgrade(scope)) return null;
  const res = await clusterUpgradeVersions({ $clusterId: encodeURIComponent(scope.clusterID) }, upgradeReadConfig)
    .catch(() => null);
  return res?.code === 0 ? normalizeUpgradeVersion(res.data, scope.clusterID) : null;
});

const operationTaskCache = new Map<string, { taskID: string, at: number }>();
const operationTaskTTL = 15000;

export async function fetchUpgradeOperationTask(scope: UpgradeScope, kind: UpgradeKind) {
  if (!canViewUpgrade(scope)) return '';
  const key = `${upgradeScopeKey(scope)}/${kind}`;
  const cached = operationTaskCache.get(key);
  if (cached && Date.now() - cached.at < operationTaskTTL) return cached.taskID;
  const res = await clusterOperationLogs(operationTaskQuery(scope, kind), upgradeReadConfig).catch(() => null);
  const taskID = res?.code === 0 ? operationTaskIDFrom(res.data) : '';
  operationTaskCache.set(key, { taskID, at: Date.now() });
  if (operationTaskCache.size > 50) operationTaskCache.clear();
  return taskID;
}

async function tasksByType(scope: UpgradeScope, taskType: UpgradeTaskType) {
  const res = await taskList({ ...scope, taskType }, upgradeReadConfig).catch(() => null);
  if (res?.code !== 0 || (res.data !== undefined && res.data !== null && !Array.isArray(res.data))) return null;
  if (!res.data && res.latestTask) return null;
  const rows: unknown[] = res.data || [];
  const tasks = rows.map(row => normalizeUpgradeTask(row, scope));
  return tasks.every((task): task is UpgradeTask => !!task && task.taskType === taskType) ? tasks : null;
}

export const fetchUpgradeTasks = mergePending(async (scope): Promise<UpgradeTasks | null> => {
  if (!canViewUpgrade(scope)) return null;
  const [master, node] = await Promise.all([
    tasksByType(scope, upgradeTaskTypes.master),
    tasksByType(scope, upgradeTaskTypes.node),
  ]);
  if (!master || !node) return null;
  const terminal = latestTerminalUpgrade(scope);
  const summary = summarizeUpgradeTasks(master, node, terminal);
  const active = await backfillTargetVersion(scope, summary.active);
  if (!active) return summary;
  const replace = (tasks: UpgradeTask[]) => tasks.map(task => (task.taskID === active.taskID ? active : task));
  return summarizeUpgradeTasks(replace(master), replace(node), terminal);
});

const taskRequests = new Map<string, Promise<UpgradeTask | null>>();
export function fetchUpgradeTask(scope: UpgradeScope, taskID: string) {
  if (!canViewUpgrade(scope) || !taskID) return Promise.resolve(null);
  const key = `${upgradeScopeKey(scope)}/${taskID}`;
  const existing = taskRequests.get(key);
  if (existing) return existing;
  const request = taskDetail({ $taskId: encodeURIComponent(taskID) }, upgradeReadConfig).then((res) => {
    const task = res?.code === 0 ? normalizeUpgradeTask(res.data, scope) : null;
    return task?.taskID === taskID ? task : null;
  })
    .catch(() => null)
    .finally(() => taskRequests.delete(key));
  taskRequests.set(key, request);
  return request;
}

const versionBackfilled = new Map<string, UpgradeTask | null>();
// 仅在能从任务详情补齐目标版本时返回替换后的任务对象；
// 无需补齐或补齐失败一律返回 null，调用方据此判断是否需要二次汇总，避免依赖对象引用是否相同
async function backfillTargetVersion(scope: UpgradeScope, task: UpgradeTask | null) {
  if (!task || task.targetVersion) return null;
  const key = `${upgradeScopeKey(scope)}/${task.taskID}/${task.lastUpdate}`;
  if (!versionBackfilled.has(key)) {
    const detail = await fetchUpgradeTask(scope, task.taskID).catch(() => null);
    versionBackfilled.set(key, detail?.targetVersion ? detail : null);
    if (versionBackfilled.size > 50) versionBackfilled.clear();
  }
  return versionBackfilled.get(key) || null;
}

export const fetchUpgradeNodes = mergePending(async (scope): Promise<UpgradeNodeIdentity[] | null> => {
  if (!canManageUpgrade(scope)) return null;
  const params = { $clusterId: encodeURIComponent(scope.clusterID) };
  const res = await getK8sNodes(params, upgradeReadConfig).catch(() => null);
  if (res?.code !== 0 || !Array.isArray(res.data)) return null;
  return res.data;
});

// 升级任务结束或重新提交后，清掉该集群的探测/回填缓存与在途请求，
// 避免再次进入面板时命中上一轮任务的结果
export function clearUpgradeScope(scope: UpgradeScope) {
  // 在途请求必须一起丢弃：升级提交后若复用了提交前发起的请求，
  // 会拿回旧任务列表导致面板显示「未开始升级」
  fetchUpgradeVersions.clear(scope);
  fetchUpgradeTasks.clear(scope);
  fetchUpgradeNodes.clear(scope);
  const prefix = `${upgradeScopeKey(scope)}/`;
  Array.from(operationTaskCache.keys())
    .filter(key => key.startsWith(prefix))
    .forEach(key => operationTaskCache.delete(key));
  Array.from(versionBackfilled.keys())
    .filter(key => key.startsWith(prefix))
    .forEach(key => versionBackfilled.delete(key));
  Array.from(taskRequests.keys())
    .filter(key => key.startsWith(prefix))
    .forEach(key => taskRequests.delete(key));
}

let nodeUpgradeSelection: { key: string, nodes: UpgradeNodeIdentity[] } | null = null;

export function setNodeUpgradeSelection(scope: UpgradeScope, nodes: UpgradeNodeIdentity[]) {
  const entry = { key: upgradeScopeKey(scope), nodes };
  nodeUpgradeSelection = entry;
  return () => {
    if (nodeUpgradeSelection === entry) nodeUpgradeSelection = null;
  };
}

export function takeNodeUpgradeSelection(scope: UpgradeScope) {
  const entry = nodeUpgradeSelection;
  nodeUpgradeSelection = null;
  return entry?.key === upgradeScopeKey(scope) ? entry.nodes : [];
}

const terminalTasks = ref<Record<string, UpgradeTask | undefined>>({});
export const latestTerminalUpgrade = (scope: UpgradeScope) => terminalTasks.value[upgradeScopeKey(scope)];
export function reportUpgradeTerminal(task: UpgradeTask) {
  if (!isCurrentUpgradeProject(task) || isUpgradeTaskRunning(task)) return;
  const key = upgradeScopeKey(task);
  const previous = terminalTasks.value[key];
  if (previous?.taskID !== task.taskID || previous.status !== task.status || previous.lastUpdate !== task.lastUpdate) {
    set(terminalTasks.value, key, task);
  }
}

export function reportUpgradeRunning(task: UpgradeTask) {
  if (!isCurrentUpgradeProject(task) || !isUpgradeTaskRunning(task)) return;
  const key = upgradeScopeKey(task);
  if (terminalTasks.value[key]?.taskID === task.taskID) set(terminalTasks.value, key, undefined);
}

// 升级状态变更后通知同一集群的所有 useClusterUpgrade 实例重新拉取，避免面板停留在旧状态
const upgradeRevisions = ref<Record<string, number>>({});
export const upgradeRevision = (scope: UpgradeScope) => upgradeRevisions.value[upgradeScopeKey(scope)] || 0;
export function triggerUpgradeRefresh(scope: UpgradeScope) {
  const key = upgradeScopeKey(scope);
  // 新一轮升级开始，上一轮缓存的任务与版本不再可信
  clearUpgradeScope(scope);
  // 必须替换 ref 的值：set(ref, key) 只会挂到 ref 实例上，不会触发读取 .value 的 watcher
  upgradeRevisions.value = { ...upgradeRevisions.value, [key]: (upgradeRevisions.value[key] || 0) + 1 };
}
