import $store from '@/store';

export interface UpgradeScope {
  projectID: string
  clusterID: string
}

export interface UpgradeCluster extends Partial<UpgradeScope> {
  clusterName?: string
  provider?: string
  manageType?: string
  clusterType?: string
  clusterCategory?: string
  importCategory?: string
  is_shared?: boolean
  status?: string
}

export type UpgradeKind = 'master' | 'node';
export type UpgradeVersionType = 'patch' | 'major';

// 升级入口被拦截的原因，空字符串表示入口可用
export type UpgradeBlockReason =
  | 'unsupported' | 'permission' | 'loading' | 'unavailable' | 'running'
  | 'failed' | 'clusterNotReady' | 'conflict' | 'noTarget';
export type UpgradeBlock = UpgradeBlockReason | '';

export interface UpgradeOption {
  type: UpgradeVersionType
  targetVersion: string
  enabled: boolean
  reason: string
}

export interface UpgradeMasterVersion {
  currentVersion: string
  options: UpgradeOption[]
}

export interface UpgradeNodeVersion {
  nodeID: string
  nodeIP: string
  currentVersion: string
  targetVersion: string
  enabled: boolean
  reason: string
}

export interface UpgradeVersions {
  master: UpgradeMasterVersion | null
  nodes: UpgradeNodeVersion[] | null
}

export interface UpgradeNodeIdentity {
  nodeID?: string
  nodeName?: string
  innerIP?: string
  nodeGroupID?: string
  nodeGroupName?: string
  containerRuntime?: string
  status?: string
}

// 升级相关文档链接（由后端 window.BCS_CONFIG 注入，避免内网链接硬编码进仓库）
export const UPGRADE_GUIDE_URL = window.BCS_CONFIG?.upgradeGuideUrl || '';
export const PATCH_DOC_URL = window.BCS_CONFIG?.patchDocUrl || '';
export const MAJOR_DOC_URL = window.BCS_CONFIG?.majorDocUrl || '';
export const NODE_UPGRADE_GUIDE_URL = window.BCS_CONFIG?.nodeUpgradeGuideUrl || '';

export const upgradeTaskTypes = {
  master: 'qcloud-UpgradeCluster',
  node: 'qcloud-UpgradeNode',
} as const;

export type UpgradeTaskType = typeof upgradeTaskTypes[UpgradeKind];
const upgradeStatuses = [
  'NOTSTARTED', 'INITIALIZING', 'RUNNING', 'SUCCESS', 'FAILED', 'PART_FAILURE', 'TIMEOUT', 'FORCETERMINATE',
] as const;
export type UpgradeTaskStatus = typeof upgradeStatuses[number];
const upgradeStatusSet: ReadonlySet<string> = new Set<string>(upgradeStatuses);

export interface UpgradeTask extends UpgradeScope {
  taskID: string
  taskType: UpgradeTaskType
  status: UpgradeTaskStatus
  title: string
  message: string
  lastUpdate: string
  currentVersion: string
  targetVersion: string
  nodeCount: number | null
}

export interface UpgradeTasks {
  master: UpgradeTask | null
  node: UpgradeTask | null
  active: UpgradeTask | null
}

export function isClusterUpgradeEnabled() {
  return !!$store.state.featureFlags?.CLUSTER_UPGRADE;
}

export function isSupportedUpgradeCluster(cluster: UpgradeCluster | undefined, projectID: string) {
  return isClusterUpgradeEnabled()
    && !!(projectID && cluster?.clusterID && cluster.projectID === projectID
      && cluster.provider === 'tencentCloud' && !cluster.is_shared
      && ['INDEPENDENT_CLUSTER', 'MANAGED_CLUSTER'].includes(cluster.manageType || '')
      && !['virtual', 'federation'].includes(cluster.clusterType || '')
      && !(cluster.clusterCategory === 'importer' && ['kubeConfig', 'machine'].includes(cluster.importCategory || '')));
}

const unreachableStatuses = ['INITIALIZATION', 'DELETING', 'CREATE-FAILURE', 'DELETE-FAILURE', 'IMPORT-FAILURE'];

export function canInspectUpgradeCluster(cluster: UpgradeCluster | undefined, projectID: string) {
  return isSupportedUpgradeCluster(cluster, projectID) && !!cluster?.status
    && !unreachableStatuses.includes(cluster.status);
}

function record(value: unknown): Record<string, unknown> {
  if (typeof value === 'string') {
    try {
      return record(JSON.parse(value));
    } catch (error) {
      return {};
    }
  }
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
}

function text(value: unknown) {
  return typeof value === 'string' && value.trim() ? value : '';
}

function upgradeOption(value: Record<string, unknown>, type: UpgradeVersionType): UpgradeOption {
  const field = type === 'major' ? 'Major' : 'Patch';
  const targetVersion = text(value[`availableUpgrade${field}Version`]);
  const reason = text(value[`upgrade${field}BlockReason`]);
  return {
    type,
    targetVersion,
    reason,
    enabled: value.canUpgrade === true && !!targetVersion && !reason && targetVersion !== value.version,
  };
}

export function upgradeReasonI18nKey(reason: string) {
  const normalized = reason.toLowerCase();
  if (normalized.includes('latest patch-version')) return 'cluster.upgrade.reason.patchLatest';
  if (normalized.includes('latest minor-version')) return 'cluster.upgrade.reason.minorLatest';
  if (normalized.includes('hot upgrade only supports upgrades in')) return 'cluster.upgrade.reason.minorOnly';
  return 'cluster.upgrade.reason.backend';
}

export function hasKnownUpgradeReason(reason: string) {
  return upgradeReasonI18nKey(reason) !== 'cluster.upgrade.reason.backend';
}

export function upgradeReasonText(reason: string, translate: (key: string) => string) {
  return hasKnownUpgradeReason(reason) ? translate(upgradeReasonI18nKey(reason)) : reason;
}

function normalizeNode(value: unknown): UpgradeNodeVersion | null {
  const raw = record(value);
  const nodeID = text(raw.nodeID ?? raw.nodeId);
  const nodeIP = text(raw.nodeIP ?? raw.nodeIp);
  const currentVersion = text(raw.version);
  // 节点使用通用的可升级版本字段（Patch 专用字段已弃用）
  const targetVersion = text(raw.availableUpgradeVersion);
  const reason = text(raw.upgradeBlockReason);
  // 节点升级中/初始化时 version 可能为空，不能因此丢弃整份节点版本信息
  const enabled = !!currentVersion && raw.canUpgrade === true
    && !!targetVersion && !reason && targetVersion !== currentVersion;
  if ((!nodeID && !nodeIP) || typeof raw.canUpgrade !== 'boolean'
    || (raw.canUpgrade && !targetVersion && !reason)) return null;
  return { nodeID, nodeIP, currentVersion, targetVersion, enabled, reason };
}

export function normalizeUpgradeVersion(value: unknown, clusterID: string): UpgradeVersions | null {
  const raw = record(value);
  if (!clusterID || (raw.clusterID ?? raw.clusterId) !== clusterID) return null;

  const master = record(raw.ClusterVersionInfo ?? raw.clusterVersionInfo);
  const currentVersion = text(master.version);
  const options = [upgradeOption(master, 'patch'), upgradeOption(master, 'major')];
  const rawNodes = raw.NodeVersionInfo ?? raw.nodeVersionInfo;
  const nodes = Array.isArray(rawNodes) ? rawNodes.map(normalizeNode) : null;
  return {
    master: currentVersion && typeof master.canUpgrade === 'boolean'
      && (!master.canUpgrade || options.some(option => option.targetVersion || option.reason))
      ? { currentVersion, options } : null,
    nodes: nodes?.every((node): node is UpgradeNodeVersion => node !== null) ? nodes : null,
  };
}

export function uniqueNodeTarget(nodes: UpgradeNodeVersion[]) {
  const targets = new Set(nodes.filter(node => node.enabled).map(node => node.targetVersion));
  return { version: targets.size === 1 ? [...targets][0] : '', conflict: targets.size > 1 };
}

function uniqueIndex<T>(rows: T[], keyOf: (row: T) => string | undefined) {
  const index = new Map<string, T | null>();
  rows.forEach((row) => {
    const key = keyOf(row);
    if (key) index.set(key, index.has(key) ? null : row);
  });
  return index;
}

export function matchUpgradeNodes<T extends UpgradeNodeIdentity>(nodes: T[], versions: UpgradeNodeVersion[]) {
  const byID = uniqueIndex(versions, node => node.nodeID);
  const byIP = uniqueIndex(versions, node => node.nodeIP);
  const nodeIPs = uniqueIndex(nodes, node => node.innerIP);
  const nodeIDs = uniqueIndex(nodes, node => node.nodeID);
  return nodes.map((node) => {
    const id = node.nodeID || '';
    const ip = node.innerIP || '';
    const matchedID = byID.get(id);
    const matchedIP = byIP.get(ip);
    const upgrade = !ip || nodeIPs.get(ip) === null || nodeIDs.get(id) === null || matchedID === null
      ? null
      : matchedID || ((!id || !matchedIP?.nodeID) && matchedIP) || null;
    const consistent = upgrade && (!upgrade.nodeIP || upgrade.nodeIP === ip);
    return { node, upgrade: consistent ? upgrade : null };
  });
}

export function parsePodPercent(input: string | number, allowZero = false) {
  const value = String(input).trim();
  if (!/^(?:\d+(?:\.\d+)?|\.\d+)$/.test(value)) return null;
  const percent = Number(value);
  return Number.isFinite(percent) && percent >= 0 && percent <= 100 && (allowZero || percent > 0) ? percent : null;
}

export const UPGRADE_ARG_COMPONENTS = ['KubeAPIServer', 'KubeControllerManager', 'KubeScheduler'] as const;
export type UpgradeArgComponent = typeof UPGRADE_ARG_COMPONENTS[number];
export type UpgradeArgs = Partial<Record<UpgradeArgComponent, string>>;
export type UpgradeArgFields = Partial<Record<UpgradeArgComponent, { key: string, value: string }[]>>;

const operationTaskTypes: Record<UpgradeKind, string> = {
  master: 'UpgradeCluster',
  node: 'UpgradeNode',
};

// 操作记录接口按任务类型取最新一条，用于 task 接口查不到任务时定位
export function operationTaskQuery(scope: UpgradeScope, kind: UpgradeKind) {
  return {
    v2: true,
    taskType: operationTaskTypes[kind],
    page: 1,
    limit: 1,
    clusterID: scope.clusterID,
  };
}

export function operationTaskIDFrom(data: unknown) {
  const { results } = record(data);
  if (!Array.isArray(results)) return '';
  const row = record(results.find(item => !!item && typeof item === 'object'));
  return String(row.taskID || '');
}

export function serializeUpgradeArgs(fields: UpgradeArgFields): UpgradeArgs | null {
  const result: UpgradeArgs = {};
  for (const component of UPGRADE_ARG_COMPONENTS) {
    const rows = (fields[component] || []).filter(({ key, value }) => key !== '' || value !== '');
    if (!rows.length) continue;
    const keys = new Set<string>();
    const args: string[] = [];
    for (const { key, value } of rows) {
      if (!/^[A-Za-z][A-Za-z0-9-]*$/.test(key) || !/^[^\s;=\r\n]+$/.test(value) || keys.has(key)) return null;
      keys.add(key);
      args.push(`${key}=${value}`);
    }
    result[component] = args.join(' ');
  }
  return result;
}

export function isUpgradeTaskType(value: unknown): value is UpgradeTaskType {
  return value === upgradeTaskTypes.master || value === upgradeTaskTypes.node;
}

export function isUpgradeTaskStatus(value: unknown): value is UpgradeTaskStatus {
  return typeof value === 'string' && upgradeStatusSet.has(value);
}

export function readCreatedTaskID(value: unknown, scope: UpgradeScope, kind: UpgradeKind) {
  const task = record(record(value).task);
  const projectID = task.projectID ?? task.projectId;
  const clusterID = task.clusterID ?? task.clusterId;
  if ((projectID !== undefined && projectID !== scope.projectID)
    || (clusterID !== undefined && clusterID !== scope.clusterID)
    || (task.taskType !== undefined && task.taskType !== upgradeTaskTypes[kind])) return '';
  return text(task.taskID ?? task.taskId);
}

export function isDefinitiveUpgradeRejection(code?: number, status?: number) {
  if (!status || status >= 500) return false;
  return [400, 401, 403, 404, 405, 422].includes(status)
    || [4005, 40300, 40403, 1405401, 1405438].includes(code ?? 0);
}

const targetVersionKey = /^(?:upgrade)?target_?version$/i;
function pickTargetVersion(container: Record<string, unknown>) {
  for (const [key, value] of Object.entries(container)) {
    if (targetVersionKey.test(key)) {
      const found = text(value);
      if (found) return found;
    }
    const matched = text(value).match(/"(?:\$\{)?(?:upgrade)?target_?version\}?"\s*:\s*"([^"]+)"/i);
    if (matched) return matched[1];
  }
  return '';
}

function taskTargetVersion(raw: Record<string, unknown>) {
  const rawSteps = raw.steps;
  const steps = Array.isArray(rawSteps) ? rawSteps : Object.values(record(rawSteps));
  const containers = [record(raw.commonParams), ...steps.map(step => record(record(step).params))];
  for (const container of containers) {
    const found = pickTargetVersion(container);
    if (found) return found;
  }
  return '';
}

export function normalizeUpgradeTask(value: unknown, scope: UpgradeScope): UpgradeTask | null {
  const raw = record(value);
  const taskID = text(raw.taskID ?? raw.taskId);
  const { taskType } = raw;
  // FAILURE 是后端的历史状态名，先归一化再用类型守卫收窄，非法状态值由守卫拦截
  const rawStatus = text(raw.status);
  const status = rawStatus === 'FAILURE' ? 'FAILED' : rawStatus;
  if (!taskID || !isUpgradeTaskType(taskType) || !isUpgradeTaskStatus(status)
    || (raw.projectID ?? raw.projectId) !== scope.projectID || (raw.clusterID ?? raw.clusterId) !== scope.clusterID) {
    return null;
  }
  const params = record(raw.commonParams);
  // IP 先归一化（转文本并去空白）再过滤空值，避免 ' 10.0.0.1' 与 '10.0.0.1' 被当成两个节点
  const nodeIPs = (Array.isArray(raw.nodeIPList) ? raw.nodeIPList : [])
    .map(ip => text(ip).trim())
    .filter(ip => !!ip);
  return {
    ...scope,
    taskID,
    taskType,
    status,
    title: text(raw.taskName),
    message: text(raw.message),
    lastUpdate: text(raw.lastUpdate),
    currentVersion: text(params.currentVersion),
    targetVersion: taskTargetVersion(raw),
    nodeCount: nodeIPs.length ? new Set(nodeIPs).size : null,
  };
}

export function isUpgradeTaskRunning(task: UpgradeTask | null) {
  return !!task && ['NOTSTARTED', 'INITIALIZING', 'RUNNING'].includes(task.status);
}

export function summarizeUpgradeTasks(
  master: UpgradeTask[],
  node: UpgradeTask[],
  terminal?: UpgradeTask,
): UpgradeTasks {
  const reconcile = (task: UpgradeTask) => (terminal?.taskID === task.taskID
    && Date.parse(terminal.lastUpdate) > Date.parse(task.lastUpdate) ? terminal : task);
  const masterTasks = master.map(reconcile);
  const nodeTasks = node.map(reconcile);
  return {
    master: masterTasks[0] || null,
    node: nodeTasks[0] || null,
    active: [...masterTasks, ...nodeTasks].find(isUpgradeTaskRunning) || null,
  };
}

export function getUpgradeBlock(kind: UpgradeKind, tasks: UpgradeTasks | null): UpgradeBlock {
  if (!tasks) return 'unavailable';
  if (tasks.active) return 'running';
  if (kind === 'master' && tasks.master && tasks.master.status !== 'SUCCESS') return 'failed';
  return '';
}
