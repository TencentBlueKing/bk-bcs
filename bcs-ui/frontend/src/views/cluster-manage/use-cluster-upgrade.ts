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
  UpgradeCluster,
  UpgradeKind,
  UpgradeTasks,
  UpgradeVersions,
} from './cluster-upgrade-contract';

import { useProject } from '@/composables/use-app';
import $i18n from '@/i18n/i18n-setup';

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
    content: canManage.value ? '' : String($i18n.t('cluster.upgrade.permissionTip')),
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
  let generation = 0;
  // 任务接口没有返回时，退回操作记录接口按任务类型定位最新任务
  const operationTaskIDs = reactive<Record<UpgradeKind, string>>({ master: '', node: '' });
  const resolvingTaskKeys = new Set<string>();

  const refresh = async () => {
    if (!key.value || !scope.value) return;
    const currentScope = scope.value;
    const currentKey = key.value;
    generation += 1;
    const sequence = generation;
    loading.value = true;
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
    loading.value = false;
    if (finished && !isUpgradeTaskRunning(finished)) {
      reportUpgradeTerminal(finished);
      // 升级已结束，清掉上一轮任务的探测与版本回填缓存，避免下一次进入面板读到旧数据
      clearUpgradeScope(currentScope);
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
    if (task && key.value) refresh();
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
    const known = tasks.value?.active?.taskID || tasks.value?.[kind]?.taskID || operationTaskIDs[kind];
    if (known || !scope.value || !canViewUpgrade(scope.value)) return known || '';
    const currentScope = scope.value;
    const key = `${upgradeScopeKey(currentScope)}/${kind}`;
    if (!resolvingTaskKeys.has(key)) {
      resolvingTaskKeys.add(key);
      fetchUpgradeOperationTask(currentScope, kind)
        .then((taskID) => {
          if (scope.value && upgradeScopeKey(scope.value) === upgradeScopeKey(currentScope)) {
            operationTaskIDs[kind] = taskID;
          }
        })
        .finally(() => resolvingTaskKeys.delete(key));
    }
    return operationTaskIDs[kind];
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

  function blocked(kind: UpgradeKind) {
    if (!supported.value) return 'unsupported';
    if (!canManage.value) return 'permission';
    if (loading.value) return 'loading';
    const taskBlock = getUpgradeBlock(kind, tasks.value);
    if (taskBlock) return taskBlock;
    if (getCluster()?.status !== 'RUNNING') return 'clusterNotReady';
    if (!versions.value?.master || (kind === 'node' && !versions.value.nodes)) return 'unavailable';
    if (kind === 'node' && target.value.conflict) return 'conflict';
    if (kind === 'node' ? !target.value.version : !versions.value.master.options.some(option => option.enabled)) {
      return 'noTarget';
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
