import { computed, onActivated, onBeforeUnmount, onDeactivated, reactive, ref, watch } from 'vue';

import { upgradeIsSubmitting } from './cluster-upgrade-actions';
import {
  canManageUpgrade,
  canViewUpgrade,
  clearUpgradeScope,
  fetchUpgradeOperationTask,
  fetchUpgradeTask,
  fetchUpgradeTasks,
  fetchUpgradeVersions,
  latestTerminalUpgrade,
  reportUpgradeRunning,
  reportUpgradeTerminal,
  upgradeRevision,
  upgradeScopeKey,
} from './cluster-upgrade-api';
import {
  getUpgradeBlock,
  isSupportedUpgradeCluster,
  isUpgradeTaskRunning,
  uniqueNodeTarget,
  UpgradeBlock,
  UpgradeCluster,
  UpgradeKind,
  UpgradeTasks,
  UpgradeVersions,
} from './cluster-upgrade-contract';

import { useProject } from '@/composables/use-app';
import t from '@/i18n/translate';

export default function useClusterUpgrade(
  getCluster: () => UpgradeCluster | undefined,
  isVisible: () => boolean = () => true,
  poll = false,
) {
  const { projectID } = useProject();
  const supported = computed(() => isSupportedUpgradeCluster(getCluster(), projectID.value));
  const scope = computed(() => {
    const cluster = getCluster();
    return supported.value && cluster?.clusterID ? { projectID: projectID.value, clusterID: cluster.clusterID } : null;
  });
  const canManage = computed(() => !!scope.value && canManageUpgrade(scope.value));
  const canView = computed(() => !!scope.value && canViewUpgrade(scope.value));
  const upgradeAuthority = computed(() => ({
    clickable: canManage.value,
    actionId: 'cluster_manage',
    resourceName: getCluster()?.clusterName,
    content: canManage.value ? '' : t('cluster.upgrade.permissionTip'),
    disablePerms: true,
    permCtx: { project_id: projectID.value, cluster_id: scope.value?.clusterID },
  }));
  const submitting = computed(() => !!scope.value && upgradeIsSubmitting(scope.value));
  const terminal = computed(() => (scope.value ? latestTerminalUpgrade(scope.value) : null));
  const activated = ref(true);
  // 版本、任务等只读数据按查看权限拉取，管理权限仅用于拦截写操作
  const key = computed(() => (scope.value && canView.value && activated.value && isVisible()
    ? upgradeScopeKey(scope.value) : ''));
  const loading = ref(false);
  const versions = ref<UpgradeVersions | null>(null);
  const tasks = ref<UpgradeTasks | null>(null);
  const target = computed(() => uniqueNodeTarget(versions.value?.nodes || []));
  // 版本数据是否就绪：节点升级同样依赖控制面版本信息，两者都返回才算完整
  const versionReady = {
    master: computed(() => !!versions.value?.master),
    node: computed(() => !!versions.value?.master && !!versions.value?.nodes),
  };
  // 是否存在可升级目标：控制面看是否有可用选项，节点看是否解析出唯一目标版本
  const targetReady = {
    master: computed(() => !!versions.value?.master?.options.some(option => option.enabled)),
    node: computed(() => !!target.value.version),
  };
  const clusterReady = computed(() => getCluster()?.status === 'RUNNING');
  let generation = 0;
  // 任务接口没有返回时，退回操作记录接口按任务类型定位最新任务
  const operationTaskIDs = reactive<Record<UpgradeKind, string>>({ master: '', node: '' });
  const resolvingTaskKeys = new Set<string>();

  // 任务接口没有返回任务时，退回操作记录接口按任务类型定位最新任务；
  // 由 refresh 主动触发，不放在 computed 中，避免渲染期产生副作用
  function probeMissingTaskIDs() {
    const currentScope = scope.value;
    if (!currentScope || !canViewUpgrade(currentScope)) return;
    (['master', 'node'] as UpgradeKind[]).forEach((kind) => {
      if (tasks.value?.active?.taskID || tasks.value?.[kind]?.taskID || operationTaskIDs[kind]) return;
      const probeKey = `${upgradeScopeKey(currentScope)}/${kind}`;
      if (resolvingTaskKeys.has(probeKey)) return;
      resolvingTaskKeys.add(probeKey);
      fetchUpgradeOperationTask(currentScope, kind)
        .then((taskID) => {
          if (scope.value && upgradeScopeKey(scope.value) === upgradeScopeKey(currentScope)) {
            operationTaskIDs[kind] = taskID;
          }
        })
        .finally(() => resolvingTaskKeys.delete(probeKey));
    });
  }

  const refresh = async () => {
    if (!key.value || !scope.value) return;
    const currentScope = scope.value;
    const currentKey = key.value;
    generation += 1;
    const sequence = generation;
    loading.value = true;
    try {
      const [nextVersions, nextTasks] = await Promise.all([
        fetchUpgradeVersions(currentScope),
        fetchUpgradeTasks(currentScope),
      ]);
      if (sequence !== generation || currentKey !== key.value) return;
      const previousTask = tasks.value?.active;
      const finished = previousTask && [nextTasks?.master, nextTasks?.node]
        .find(task => task?.taskID === previousTask.taskID);
      if (nextTasks?.active) reportUpgradeRunning(nextTasks.active);
      versions.value = nextVersions;
      tasks.value = nextTasks;
      if (finished && !isUpgradeTaskRunning(finished)) {
        reportUpgradeTerminal(finished);
        // 升级已结束，清掉上一轮任务的探测与版本回填缓存，避免下一次进入面板读到旧数据
        clearUpgradeScope(currentScope);
      }
      probeMissingTaskIDs();
    } finally {
      // 仅最新一次请求负责关闭 loading，旧请求失败不能覆盖新请求的状态
      if (sequence === generation) loading.value = false;
    }
  };

  watch(key, () => {
    generation += 1;
    versions.value = null;
    tasks.value = null;
    loading.value = false;
    // 切换集群时上一轮解析出的任务 ID 不再有效
    operationTaskIDs.master = '';
    operationTaskIDs.node = '';
    refresh();
  }, { immediate: true });
  watch(terminal, (task) => {
    if (!task || !key.value) return;
    // refresh 内部上报终态后本地任务列表已是同一终态，无需再补一轮完整请求
    const settled = [tasks.value?.master, tasks.value?.node]
      .some(item => item?.taskID === task.taskID && !isUpgradeTaskRunning(item));
    if (settled) return;
    refresh();
  });
  // 其他入口（如升级弹窗提交成功）触发刷新时，同步更新当前实例的版本与任务状态
  watch(() => (scope.value ? upgradeRevision(scope.value) : 0), () => {
    if (key.value) refresh();
  });
  onActivated(() => {
    activated.value = true;
  });
  onDeactivated(() => {
    activated.value = false;
  });
  onBeforeUnmount(() => {
    generation += 1;
    activated.value = false;
  });

  function resolveTaskID(kind: UpgradeKind) {
    // 纯取值：探测请求由 refresh 触发，避免在 computed / 渲染期发起网络请求
    return tasks.value?.active?.taskID || tasks.value?.[kind]?.taskID || operationTaskIDs[kind] || '';
  }

  const activeID = computed(() => tasks.value?.active?.taskID || '');
  if (poll) {
    watch([key, activeID], ([currentKey, taskID], _, onCleanup) => {
      if (!currentKey || !taskID || !scope.value) return;
      const currentScope = scope.value;
      let timer: number;
      let stopped = false;
      const step = async () => {
        const task = await fetchUpgradeTask(currentScope, taskID);
        if (stopped || key.value !== currentKey || activeID.value !== taskID) return;
        if (task && !isUpgradeTaskRunning(task)) {
          reportUpgradeTerminal(task);
          // 轮询到终态即视为本轮升级结束，清理探测缓存后再刷新一次完整状态
          clearUpgradeScope(currentScope);
          await refresh();
        }
        if (!stopped && key.value === currentKey && activeID.value === taskID) timer = window.setTimeout(step, 5000);
      };
      timer = window.setTimeout(step, 5000);
      onCleanup(() => {
        stopped = true;
        window.clearTimeout(timer);
      });
    });
  }

  // 拦截规则：按数组顺序短路，越靠前优先级越高，命中即返回原因；新增规则只需在对应位置插入一行
  const blockRules: Array<(kind: UpgradeKind) => UpgradeBlock> = [
    () => (!supported.value ? 'unsupported' : ''),
    () => (!canManage.value ? 'permission' : ''),
    () => (loading.value ? 'loading' : ''),
    kind => getUpgradeBlock(kind, tasks.value),
    () => (!clusterReady.value ? 'clusterNotReady' : ''),
    kind => (!versionReady[kind].value ? 'unavailable' : ''),
    kind => (kind === 'node' && target.value.conflict ? 'conflict' : ''),
    kind => (!targetReady[kind].value ? 'noTarget' : ''),
  ];

  function blocked(kind: UpgradeKind): UpgradeBlock {
    for (const rule of blockRules) {
      const reason = rule(kind);
      if (reason) return reason;
    }
    return '';
  }

  return {
    supported,
    scope,
    canManage,
    canView,
    upgradeAuthority,
    versions,
    loading,
    tasks,
    target,
    terminal,
    submitting,
    refresh,
    resolveTaskID,
    blocked,
  };
}
