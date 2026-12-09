<template>
  <div>
    <!-- 进行中 -->
    <template v-if="['INITIALIZATION', 'DELETING'].includes(row.status)">
      <bk-button
        text
        @click.stop="handleShowClusterLog(row)">
        {{$t('generic.button.log')}}
      </bk-button>
    </template>
    <!-- 失败状态 -->
    <template v-else-if="['CREATE-FAILURE', 'DELETE-FAILURE'].includes(row.status)">
      <bk-button
        class="mr-[10px]"
        text
        @click.stop="handleRetry(row)">{{ $t('cluster.ca.nodePool.records.action.retry') }}</bk-button>
      <bk-button
        class="mr-[10px]"
        text
        @click.stop="handleShowClusterLog(row)">{{$t('generic.button.log')}}</bk-button>
      <PopoverSelector offset="0, 10">
        <span class="bcs-icon-more-btn"><i class="bcs-icon bcs-icon-more"></i></span>
        <template #content>
          <ul class="bg-[#fff]">
            <li
              class="bcs-dropdown-item"
              @click.stop="handleGotoClusterDetail(row, 'info')">{{ $t('generic.title.basicInfo1') }}</li>
            <li
              class="bcs-dropdown-item"
              v-if="!(row.clusterCategory === 'importer' && row.importCategory === 'kubeConfig')
                && row.clusterType !== 'federation'"
              @click.stop="handleGotoClusterDetail(row, 'network')">
              {{ $t('cluster.detail.title.network') }}
            </li>
            <li
              class="bcs-dropdown-item"
              v-if="!(row.clusterCategory === 'importer' && row.importCategory === 'kubeConfig')
                && row.clusterType !== 'federation'"
              @click.stop="handleGotoClusterDetail(row, 'master')">
              {{ $t('cluster.detail.title.master') }}
            </li>
            <li
              class="bcs-dropdown-item"
              v-if="row.clusterType !== 'federation'"
              v-authority="{
                clickable: perms[row.clusterID]
                  && perms[row.clusterID].cluster_delete,
                actionId: 'cluster_delete',
                resourceName: row.clusterName,
                disablePerms: true,
                permCtx: {
                  project_id: curProject.projectID,
                  cluster_id: row.clusterID
                }
              }"
              key="deleteCluster"
              @click.stop="handleDeleteCluster(row)">
              {{ $t('generic.button.delete') }}
            </li>
          </ul>
        </template>
      </PopoverSelector>
    </template>
    <!-- 正常状态 -->
    <template v-else-if="normalStatusList.includes(row.status) || inspectableUpgrade">
      <bk-button text class="mr10" @click.stop="handleGotoClusterDetail(row, 'namespace')">
        {{ $t('k8s.namespace') }}
      </bk-button>
      <!-- 共享集群 -->
      <!-- 托管集群 -->
      <template v-if="row.is_shared || row.clusterType === 'virtual'">
        <bk-button
          text
          class="mr10"
          @click.stop="handleGotoDashborad(row)">
          {{ $t('cluster.button.dashboard') }}
        </bk-button>
      </template>
      <!-- 联邦代理集群 -->
      <template v-else-if="row.clusterType === 'federation'">
        <bk-button
          text
          class="mr10"
          @click.stop="handleGotoClusterDetail(row, 'subCluster')">
          {{ $t('cluster.detail.title.subCluster') }}
        </bk-button>
      </template>
      <!-- 独立集群 -->
      <template v-else>
        <bk-button
          text
          class="mr10"
          v-authority="{
            clickable: perms[row.clusterID]
              && perms[row.clusterID].cluster_manage,
            actionId: 'cluster_manage',
            resourceName: row.clusterName,
            disablePerms: true,
            permCtx: {
              project_id: curProject.projectID,
              cluster_id: row.clusterID
            }
          }"
          key="nodeList"
          @click.stop="handleGotoClusterNode(row)">
          {{ $t('cluster.detail.title.nodeList') }}
        </bk-button>
      </template>
      <PopoverSelector
        ref="actionPopover"
        offset="0, 10"
        :on-show="openUpgradeMenu"
        :on-hide="closeUpgradeMenu">
        <span class="bcs-icon-more-btn"><i class="bcs-icon bcs-icon-more"></i></span>
        <template #content>
          <ul class="bg-[#fff]">
            <li
              class="bcs-dropdown-item"
              v-if="row.clusterType !== 'federation' && !row.is_shared"
              @click.stop="handleGotoClusterOverview(row)">{{ $t('cluster.button.overview') }}</li>
            <li
              class="bcs-dropdown-item"
              @click.stop="handleGotoClusterDetail(row, 'info')">{{ $t('generic.title.basicInfo1') }}</li>
            <li
              class="bcs-dropdown-item"
              v-if="row.clusterType === 'virtual'"
              @click.stop="handleGotoClusterDetail(row, 'quota')">
              {{ $t('cluster.detail.title.quota') }}
            </li>
            <template v-else>
              <li
                class="bcs-dropdown-item"
                v-if="!(row.clusterCategory === 'importer' && row.importCategory === 'kubeConfig')
                  && row.clusterType !== 'federation'"
                @click.stop="handleGotoClusterDetail(row, 'network')">
                {{ $t('cluster.detail.title.network') }}
              </li>
              <li
                class="bcs-dropdown-item"
                v-if="!(row.clusterCategory === 'importer' && row.importCategory === 'kubeConfig')
                  && !row.is_shared && row.clusterType !== 'federation'"
                @click.stop="handleGotoClusterDetail(row, 'master')">
                {{ $t('cluster.detail.title.master') }}
              </li>
              <li
                class="bcs-dropdown-item"
                v-if="clusterExtraInfo
                  && clusterExtraInfo[row.clusterID]
                  && clusterExtraInfo[row.clusterID].autoScale
                  && !row.is_shared
                  && row.clusterType !== 'federation'"
                v-authority="{
                  clickable: perms[row.clusterID]
                    && perms[row.clusterID].cluster_manage,
                  actionId: 'cluster_manage',
                  resourceName: row.clusterName,
                  disablePerms: true,
                  permCtx: {
                    project_id: curProject.projectID,
                    cluster_id: row.clusterID
                  }
                }"
                key="ca"
                @click.stop="handleGotoClusterCA(row)">
                {{ $t('cluster.detail.title.autoScaler') }}
              </li>
            </template>
            <li class="bcs-dropdown-item" @click.stop="handleGotoToken">KubeConfig</li>
            <template v-if="!row.is_shared">
              <li class="bcs-dropdown-item" @click.stop="handleGotoWebConsole(row)">WebConsole</li>
              <!-- 升级控制面版本 / 升级节点版本，置灰原因与控制面配置、节点列表 tab 一致 -->
              <template v-if="supported">
                <li
                  v-for="item in upgradeState.items"
                  :key="item.kind"
                  :class="['bcs-dropdown-item', { disabled: item.disabled }]"
                  :tabindex="0"
                  :aria-disabled="item.disabled ? 'true' : undefined"
                  v-authority="upgradeState.authority"
                  v-bk-tooltips="{
                    content: item.disabled && item.reason ? $t(`cluster.upgrade.reason.${item.reason}`) : '',
                    disabled: !item.disabled || !item.reason,
                    placement: 'right'
                  }"
                  @click.stop="handleUpgrade(item)"
                  @keydown.enter.prevent.stop="handleUpgrade(item)"
                  @keydown.space.prevent.stop="handleUpgrade(item)">
                  {{ $t(item.label) }}
                </li>
              </template>
              <li
                class="bcs-dropdown-item"
                v-authority="{
                  clickable: perms[row.clusterID]
                    && perms[row.clusterID].cluster_delete,
                  actionId: 'cluster_delete',
                  resourceName: row.clusterName,
                  disablePerms: true,
                  permCtx: {
                    project_id: curProject.projectID,
                    cluster_id: row.clusterID
                  }
                }"
                key="deletevCluster"
                v-if="row.clusterType === 'virtual' || row.clusterCategory === 'importer'"
                @click.stop="handleDeleteCluster(row)">
                {{ $t('generic.button.delete') }}
              </li>
              <li
                :class="[
                  'bcs-dropdown-item',
                  { disabled: clusterNodesMap[row.clusterID] && clusterNodesMap[row.clusterID] > 0 }
                ]"
                v-authority="{
                  clickable: perms[row.clusterID]
                    && perms[row.clusterID].cluster_delete,
                  actionId: 'cluster_delete',
                  resourceName: row.clusterName,
                  disablePerms: true,
                  permCtx: {
                    project_id: curProject.projectID,
                    cluster_id: row.clusterID
                  }
                }"
                key="deleteCluster"
                v-bk-tooltips="{
                  content: $t('cluster.validate.exitNodes'),
                  disabled: !clusterNodesMap[row.clusterID] || clusterNodesMap[row.clusterID] === 0,
                  placement: 'right'
                }"
                v-else-if="row.clusterType !== 'federation'"
                @click.stop="handleDeleteCluster(row)">
                {{ $t('generic.button.delete') }}
              </li>
            </template>
          </ul>
        </template>
      </PopoverSelector>
    </template>
    <bk-button
      text
      v-else-if="deletable(row) && row.status !== 'DELETING' && row.clusterType !== 'federation'"
      @click.stop="handleDeleteCluster(row)">
      {{ $t('generic.button.delete') }}
    </bk-button>
    <span v-else>--</span>
  </div>
</template>
<script lang="ts">
import { computed, defineComponent, PropType, ref, toRefs } from 'vue';

import { canInspectUpgradeCluster, isSupportedUpgradeCluster } from '../cluster-upgrade-contract';
import { UpgradeMenuItem } from '../cluster-upgrade-menu';

import PopoverSelector from '@/components/popover-selector.vue';
import { ICluster, useProject } from '@/composables/use-app';

export default defineComponent({
  components: { PopoverSelector },
  props: {
    row: {
      type: Object as PropType<ICluster>,
      default: () => ({}),
    },
    perms: {
      type: Object,
      default: () => ({}),
    },
    clusterExtraInfo: {
      type: Object,
      default: () => ({}),
    },
    clusterNodesMap: {
      type: Object,
      default: () => ({}),
    },
    // 升级状态由列表层单例维护，行组件只负责渲染，避免每行各建一套 watch 与请求
    upgradeState: {
      type: Object as PropType<{
        canManage: boolean
        authority: Record<string, unknown>
        items: UpgradeMenuItem[]
      }>,
      default: () => ({ canManage: false, authority: {}, items: [] }),
    },
  },
  setup(props, { emit }) {
    const { curProject, projectID } = useProject();
    const { clusterExtraInfo } = toRefs(props);
    const inspectableUpgrade = computed(() => canInspectUpgradeCluster(props.row, projectID.value));
    const supported = computed(() => isSupportedUpgradeCluster(props.row, projectID.value));
    const actionPopover = ref<InstanceType<typeof PopoverSelector>>();
    // 词条通过 item.label / item.reason 动态拼接，这里显式保留引用，
    // 避免 scripts/vue-i18n-extract.js 把下列词条当成未使用而清理：
    // $t('cluster.upgrade.upgradeMaster')
    // $t('cluster.upgrade.upgradeNodes')
    // $t('cluster.upgrade.viewFailure')
    // $t('cluster.upgrade.viewProgress')
    // $t('cluster.upgrade.reason.unsupported')
    // $t('cluster.upgrade.reason.permission')
    // $t('cluster.upgrade.reason.loading')
    // $t('cluster.upgrade.reason.unavailable')
    // $t('cluster.upgrade.reason.running')
    // $t('cluster.upgrade.reason.failed')
    // $t('cluster.upgrade.reason.clusterNotReady')
    // $t('cluster.upgrade.reason.conflict')
    // $t('cluster.upgrade.reason.noTarget')
    const openUpgradeMenu = () => {
      // 同一时刻只有一个操作列弹层展开，由列表层把升级状态切换到当前行
      emit('upgrade-menu-open', props.row);
    };
    const closeUpgradeMenu = () => {
      emit('upgrade-menu-close', props.row);
    };
    const handleUpgrade = (item: UpgradeMenuItem) => {
      if (!props.upgradeState.canManage || item.disabled) return;
      // 先关闭菜单：即便弹层随后被卸载导致 on-hide 不触发，列表层也不会残留 active 行继续轮询
      emit('upgrade-menu-close', props.row);
      actionPopover.value?.hide();
      emit('upgrade', { cluster: props.row, kind: item.kind, taskID: item.taskID, showTask: item.showTask });
    };
    // 正常状态
    const normalStatusList = ['CONNECT-FAILURE', 'RUNNING'];

    function handleShowClusterLog(row: ICluster) {
      emit('show-cluster-log', row);
    }
    function handleRetry(row: ICluster) {
      emit('retry', row);
    }
    function handleGotoClusterDetail(row: ICluster, active = 'info') {
      emit('goto-cluster-detail', row, active);
    }
    function handleDeleteCluster(row: ICluster) {
      emit('delete-cluster', row);
    }
    function handleGotoDashborad(row: ICluster) {
      emit('goto-dashboard', row);
    }
    function handleGotoClusterNode(row: ICluster) {
      emit('goto-cluster-node', row);
    }
    function handleGotoClusterOverview(row: ICluster) {
      emit('goto-cluster-overview', row);
    }
    function handleGotoClusterCA(row: ICluster) {
      emit('goto-cluster-ca', row);
    }
    function handleGotoToken() {
      emit('goto-token');
    }
    function handleGotoWebConsole(row: ICluster) {
      emit('goto-web-console', row);
    }
    function deletable(row: ICluster) {
      return !!clusterExtraInfo.value[row.clusterID]?.canDeleted;
    }

    return {
      curProject,
      normalStatusList,
      inspectableUpgrade,
      actionPopover,
      supported,
      openUpgradeMenu,
      closeUpgradeMenu,
      handleUpgrade,
      handleShowClusterLog,
      handleRetry,
      handleGotoClusterDetail,
      handleDeleteCluster,
      handleGotoDashborad,
      handleGotoClusterNode,
      handleGotoClusterOverview,
      handleGotoClusterCA,
      handleGotoToken,
      handleGotoWebConsole,
      deletable,
    };
  },
});
</script>
