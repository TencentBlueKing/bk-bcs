import { UpgradeBlock, UpgradeKind, UpgradeTasks } from './cluster-upgrade-contract';

export interface UpgradeMenuItem {
  kind: UpgradeKind
  label: string
  reason: UpgradeBlock
  taskID: string
  showTask: boolean
  disabled: boolean
}

const upgradeKinds: UpgradeKind[] = ['master', 'node'];

// 升级菜单项：任务运行中/失败时降级为「查看进度/查看失败」，
// 同一任务只保留一项，避免控制面与节点入口重复展示
export function buildUpgradeMenuItems(
  blocked: (kind: UpgradeKind) => UpgradeBlock,
  tasks: UpgradeTasks | null,
): UpgradeMenuItem[] {
  return upgradeKinds.map((kind) => {
    const reason = blocked(kind);
    const task = reason === 'running' ? tasks?.active : tasks?.[kind];
    const showTask = reason === 'running' || reason === 'failed';
    let label = kind === 'master' ? 'cluster.upgrade.upgradeMaster' : 'cluster.upgrade.upgradeNodes';
    if (reason === 'failed') label = 'cluster.upgrade.viewFailure';
    if (reason === 'running') label = 'cluster.upgrade.viewProgress';
    return {
      kind,
      label,
      reason,
      taskID: task?.taskID || '',
      showTask,
      disabled: !!reason && !showTask,
    };
  }).filter((item, index, items) => !item.showTask
    || index === items.findIndex(other => other.showTask && other.taskID === item.taskID));
}
