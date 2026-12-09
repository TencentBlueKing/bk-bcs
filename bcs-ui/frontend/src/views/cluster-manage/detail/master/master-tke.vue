<template>
  <bk-form class="bcs-small-form">
    <bk-form-item :label="$t('cluster.labels.clusterType')">
      <span class="text-[#313238]">
        {{ $t(curCluster.manageType === 'INDEPENDENT_CLUSTER' ? 'bcs.cluster.selfDeployed' : 'bcs.cluster.managed') }}
      </span>
      <span v-if="curCluster.manageType !== 'INDEPENDENT_CLUSTER'" class="text-[#979BA5]">
        ({{ $t('cluster.create.label.manageType.managed.desc') }})
      </span>
    </bk-form-item>
    <bk-form-item v-if="supported" :label="$t('cluster.upgrade.masterVersion')">
      <div class="flex flex-wrap items-center gap-x-[8px] gap-y-[4px]">
        <span class="font-mono text-[#313238]">Master {{ currentVersion }}</span>
        <bcs-tag
          v-if="upgradeStatus"
          class="!m-[0px] shrink-0 whitespace-nowrap h-[20px] leading-[20px]"
          :theme="upgradeStatusTheme"
          :icon="upgradeStatusIcon">
          <span v-if="upgradeSpinning" class="master-upgrade-spinner" aria-hidden="true" />
          {{ upgradeStatusText }}
        </bcs-tag>
        <!-- 无可用升级：hover 逐条展示各升级类型被拦截的原因 -->
        <i
          v-if="upgradeStatus === 'none' && upgradeReasonTip"
          class="bk-icon icon-info-circle shrink-0 cursor-pointer align-middle text-[14px] leading-none text-[#979BA5]"
          v-bk-tooltips="{ content: upgradeReasonTip, placement: 'top' }" />
        <bcs-button v-if="upgradeStatus === 'running'" text @click="$emit('upgrade-task', taskID)">
          <span class="text-[12px]">{{ $t('cluster.upgrade.viewProgress') }}</span>
        </bcs-button>
        <bcs-button v-else-if="upgradeStatus === 'failed'" text @click="$emit('upgrade-task', taskID)">
          <span class="text-[12px]">{{ $t('cluster.upgrade.viewFailure') }}</span>
        </bcs-button>
        <bcs-button
          v-if="upgradeStatus === 'failed'"
          text
          v-authority="upgradeAuthority"
          :disabled="!canRetry"
          :loading="retrying"
          @click="confirmRetry">
          <span class="text-[12px]">{{ $t('cluster.upgrade.retryAction') }}</span>
        </bcs-button>
        <bcs-button
          v-if="upgradeStatus === 'available'"
          text
          v-authority="upgradeAuthority"
          :disabled="upgradePending"
          @click="openUpgrade">
          <span class="text-[12px]">{{ $t('cluster.upgrade.upgradeAction') }}</span>
        </bcs-button>
      </div>
    </bk-form-item>
    <!-- 腾讯云 - 独立集群 -->
    <template v-if="curCluster.manageType === 'INDEPENDENT_CLUSTER'">
      <bk-form-item :label="$t('cluster.labels.masterInfo')">
        <MasterInfo :cluster-id="clusterId" />
      </bk-form-item>
      <template v-if="['tencentPublicCloud', 'tencentCloud'].includes(curCluster.provider || '')">
        <bk-form-item
          :label="$t('tke.label.masterModule.text')"
          :desc="$t('tke.tips.transferMasterCMDBModule')"
          class="master-module-item">
          <template v-if="isEditModule">
            <div class="flex items-center">
              <TopoSelector
                :placeholder="$t('generic.placeholder.select')"
                :cluster-id="clusterId"
                v-model="curModuleID"
                class="w-[360px]"
                @change="handleWorkerModuleChange"
                @node-data-change="handleNodeChange" />
              <span
                class="text-[12px] text-[#3a84ff] ml-[8px] cursor-pointer"
                text
                @click="handleSaveWorkerModule">{{ $t('generic.button.save') }}</span>
              <span
                class="text-[12px] text-[#3a84ff] ml-[8px] cursor-pointer"
                text
                @click="isEditModule = false">{{ $t('generic.button.cancel') }}</span>
            </div>
          </template>
          <template v-else>
            <span>
              {{
                clusterData.clusterBasicSettings && clusterData.clusterBasicSettings.module
                  ? clusterData.clusterBasicSettings.module.masterModuleName || '--'
                  : '--'
              }}
            </span>
            <span
              class="hover:text-[#3a84ff] cursor-pointer ml-[8px]"
              v-authority="manageAuthority"
              @click="handleEditWorkerModule">
              <i class="bk-icon icon-edit-line"></i>
            </span>
          </template>
        </bk-form-item>
        <bk-form-item :label="$t('tke.label.apiServerCLB.text')" v-if="curCluster.provider === 'tencentPublicCloud'">
          <ClusterConnect
            :cluster-connect-setting="curCluster.clusterAdvanceSettings.clusterConnectSetting"
            :security-group-name="securityGroupName"
            :api-server="apiServer" />
        </bk-form-item>
      </template>
    </template>
    <!-- 腾讯云 - 托管集群 -->
    <template v-else>
      <bk-form-item :label="$t('cluster.create.label.manageType.managed.clusterLevel.text')">
        <span class="text-[#313238]">{{ clusterLevel }}</span>
        <span class="text-[#979BA5]">
          ({{
            $t('cluster.create.label.manageType.managed.clusterLevel.desc', {
              nodes: curClusterScale.level.split('L')[1],
              pods: curClusterScale.scale.maxNodePodNum,
              service: curClusterScale.scale.maxServiceNum,
              crd: curClusterScale.scale.cidrStep
            })
          }})
        </span>
        <bk-checkbox disabled :value="isAutoUpgradeClusterLevel" class="ml-[10px]">
          <span class="flex items-center">
            <span
              class="text-[12px] bcs-border-tips"
              v-bk-tooltips="{ content: $t('cluster.create.label.manageType.managed.automatic.tips') }">
              {{ $t('cluster.create.label.manageType.managed.automatic.text') }}
            </span>
          </span>
        </bk-checkbox>
      </bk-form-item>
      <bk-form-item :label="$t('tke.label.apiServerCLB.text')">
        <ClusterConnect
          :cluster-connect-setting="curCluster.clusterAdvanceSettings.clusterConnectSetting"
          :security-group-name="securityGroupName"
          :api-server="apiServer" />
      </bk-form-item>
    </template>
  </bk-form>
</template>
<script lang="ts">
import { computed, defineComponent, onActivated, onBeforeMount, ref, watch } from 'vue';

import { retryUpgrade } from '../../cluster-upgrade-actions';
import { upgradeRevision } from '../../cluster-upgrade-api';
import { isUpgradeTaskRunning, UpgradeOption, upgradeReasonText } from '../../cluster-upgrade-contract';
import useClusterUpgrade from '../../use-cluster-upgrade';
import ClusterConnect from '../components/cluster-connect.vue';

import MasterInfo from './master-info.vue';

import { setClusterModule } from '@/api/modules/cluster-manager';
import $bkMessage from '@/common/bkmagic';
import $bkInfo from '@/components/bk-magic-2.0/bk-info';
import { ICluster, useProject } from '@/composables/use-app';
import $i18n from '@/i18n/i18n-setup';
import $store from '@/store';
import clusterScaleData from '@/views/cluster-manage/add/components/cluster-scale.json';
import TopoSelector from '@/views/cluster-manage/autoscaler/components/topo-select-tree.vue';
import { useClusterInfo, useClusterList } from '@/views/cluster-manage/cluster/use-cluster';
import useCloud from '@/views/cluster-manage/use-cloud';

const upgradeStatusThemes: Record<string, string> = {
  available: 'warning',
  awaiting: 'info',
  running: 'info',
  failed: 'danger',
};

const upgradeStatusIcons: Record<string, string> = {
  failed: 'icon-close-circle-shape',
};

export default defineComponent({
  name: 'TKEMaster',
  components: { ClusterConnect, TopoSelector, MasterInfo },
  props: {
    clusterId: {
      type: String,
      default: '',
      required: true,
    },
  },
  setup(props, { emit }) {
    const { clusterList } = useClusterList();
    const { clusterData, getClusterDetail } = useClusterInfo();// clusterData和curCluster一样，就是多了云上的数据信息
    const apiServer = computed(() => clusterData.value?.extraInfo?.apiServer || '');
    const curCluster = computed<Partial<ICluster>>(() => clusterList.value
      .find(item => item.clusterID === props.clusterId) || {});
    const { projectID } = useProject();
    const clusterPerms = computed(() => $store.state.cluster.clusterWebAnnotations?.perms?.[props.clusterId] || {});
    const canManageCluster = computed(() => clusterPerms.value.cluster_manage === true);
    // 集群管理权限：无权限时按钮置灰，hover 提示并支持点击申请
    const manageAuthority = computed(() => ({
      clickable: canManageCluster.value,
      actionId: 'cluster_manage',
      resourceName: curCluster.value?.clusterName,
      content: canManageCluster.value ? '' : String($i18n.t('cluster.upgrade.permissionTip')),
      disablePerms: true,
      permCtx: { project_id: projectID.value, cluster_id: props.clusterId },
    }));
    const upgrade = useClusterUpgrade(() => curCluster.value, undefined, true);
    const {
      scope,
      supported,
      canManage,
      upgradeAuthority,
      versions,
      tasks,
      terminal,
      refresh,
      resolveTaskID,
      blocked,
    } = upgrade;
    const currentVersion = computed(() => versions.value?.master?.currentVersion
      || clusterData.value?.clusterBasicSettings?.version || curCluster.value?.clusterBasicSettings?.version || '--');
    const block = computed(() => blocked('master'));
    // 权限不足时由 v-authority 负责置灰并引导申请，仅在状态未知时禁止提交
    const upgradePending = computed(() => ['loading', 'unavailable'].includes(block.value));
    const clusterStatus = computed(() => String(clusterData.value?.status || curCluster.value?.status || '')
      .toUpperCase());
    const masterOptions = computed<UpgradeOption[]>(() => versions.value?.master?.options || []);
    const upgradeStatus = computed(() => {
      // 任务已结束（成功或失败）时以任务状态为准：集群列表里的状态可能滞后于任务终态
      const masterTask = tasks.value?.master;
      const settled = !!masterTask && !isUpgradeTaskRunning(masterTask);
      if (tasks.value?.active) return 'running';
      // 集群详情与任务数据都未就绪时先不判定，避免用列表里的旧状态闪现上一次的结果
      if (!clusterData.value?.status && !tasks.value) return '';
      if (clusterStatus.value === 'UPGRADING' && !settled) return 'running';
      if (clusterStatus.value === 'UPGRADE-FAILED' || (masterTask && masterTask.status !== 'SUCCESS')) return 'failed';
      if (clusterStatus.value && clusterStatus.value !== 'RUNNING'
        && clusterStatus.value !== 'UPGRADING') return '';
      // 版本信息未取到时无法判断是否可升级，不展示状态
      if (!versions.value?.master) return '';
      return masterOptions.value.some(option => option.enabled) ? 'available' : 'none';
    });
    const masterTargetVersion = computed(() => tasks.value?.master?.targetVersion
      || tasks.value?.active?.targetVersion || '');
    const upgradeStatusText = computed(() => {
      if (upgradeStatus.value === 'available') return String($i18n.t('cluster.upgrade.status.available'));
      if (upgradeStatus.value === 'none') return String($i18n.t('cluster.upgrade.status.none'));
      if (upgradeStatus.value === 'failed') return String($i18n.t('cluster.upgrade.status.failed'));
      if (!upgradeStatus.value) return '';
      return masterTargetVersion.value
        ? String($i18n.t('cluster.upgrade.status.running', { version: masterTargetVersion.value }))
        : String($i18n.t('cluster.upgrade.status.awaiting'));
    });
    // 无可用升级时，逐条汇总各升级类型被拦截的原因，用于 info 图标的 hover 提示
    const unavailableReasons = computed(() => [...new Set(masterOptions.value
      .filter(option => !option.enabled)
      .map(option => (option.reason
        ? upgradeReasonText(option.reason, key => String($i18n.t(key)))
        : String($i18n.t('cluster.upgrade.reason.noTarget')))))]);
    const upgradeReasonTip = computed(() => unavailableReasons.value.join('<br/>'));
    const upgradeStatusTheme = computed(() => upgradeStatusThemes[upgradeStatus.value] || '');
    const upgradeStatusIcon = computed(() => upgradeStatusIcons[upgradeStatus.value] || '');
    const upgradeSpinning = computed(() => upgradeStatus.value === 'running');
    const taskID = computed(() => resolveTaskID('master'));
    const openUpgrade = () => {
      if (!block.value) emit('master-upgrade', curCluster.value);
    };
    const retrying = ref(false);
    const canRetry = computed(() => upgradeStatus.value === 'failed' && !!taskID.value);
    function confirmRetry() {
      if (!canRetry.value || retrying.value) return;
      $bkInfo({
        type: 'warning',
        title: String($i18n.t('cluster.upgrade.confirmRetryTitle')),
        subTitle: String($i18n.t('cluster.upgrade.confirmRetryContent')),
        defaultInfo: true,
        confirmFn: handleRetry,
      });
    }
    async function handleRetry() {
      const currentScope = scope.value;
      const currentTaskID = taskID.value;
      if (!currentScope || !currentTaskID || retrying.value) return;
      retrying.value = true;
      const stillVisible = () => props.clusterId === currentScope.clusterID;
      const result = await retryUpgrade(currentScope, currentTaskID, stillVisible);
      retrying.value = false;
      if ('taskID' in result) {
        $bkMessage({ theme: 'success', message: String($i18n.t('cluster.upgrade.retryCreated')) });
        await refresh();
        return;
      }
      $bkMessage({
        theme: 'error',
        message: result.message || String($i18n.t(`cluster.upgrade.error.${result.error}`)),
      });
    }
    // 升级结束（成功或失败）后集群状态与版本都会变化，需要重新拉取详情，避免残留“升级中”
    watch(terminal, (task) => {
      if (task) getClusterDetail(props.clusterId, true, false);
    });
    // 升级提交后集群详情不会自动更新，这里跟随刷新信号重新拉取，保证状态与版本即时生效
    watch(() => (scope.value ? upgradeRevision(scope.value) : 0), () => {
      getClusterDetail(props.clusterId, true, false);
    });
    onActivated(() => {
      if (supported.value) refresh();
    });

    const isAutoUpgradeClusterLevel = computed(() => curCluster.value.clusterBasicSettings.isAutoUpgradeClusterLevel);

    // 修改master转移模块设置
    const isEditModule = ref(false);
    const curModuleID = ref();
    const curNodeModule = ref<Record<string, any>>({});
    const handleEditWorkerModule = () => {
      if (!canManageCluster.value) return;
      curModuleID.value = Number(clusterData.value.clusterBasicSettings?.module?.masterModuleID);
      isEditModule.value = true;
    };
    const handleWorkerModuleChange = (moduleID) => {
      curModuleID.value = moduleID;
    };
    const handleNodeChange = (node) => {
      curNodeModule.value = node;
    };
    const handleSaveWorkerModule = async () => {
      if (!canManageCluster.value) return;
      if (curModuleID.value === clusterData.value.clusterBasicSettings?.module?.masterModuleID) {
        isEditModule.value = false;
        return;
      };

      $bkInfo({
        type: 'warning',
        clsName: 'custom-info-confirm',
        title: $i18n.t('tke.title.confirmUpdateMasterCMDBModule'),
        subTitle: $i18n.t('tke.title.confirmUpdateMasterCMDBModuleSubTitle', [curNodeModule.value.path]),
        defaultInfo: true,
        confirmFn: async () => {
          const result = await setClusterModule({
            $clusterId: props.clusterId,
            module: {
              masterModuleID: curModuleID.value,
            },
            operator: $store.state.user?.username,
          }).then(() => true)
            .catch(() => false);
          if (result) {
            await getClusterDetail(props.clusterId, true);
            $bkMessage({
              theme: 'success',
              message: $i18n.t('generic.msg.success.modify'),
            });
            isEditModule.value = false;
          }
        },
      });
    };

    // 托管集群集群规格信息
    const clusterLevel = computed(() => curCluster.value?.clusterBasicSettings?.clusterLevel || '--');
    const clusterScale = ref(clusterScaleData.data);
    const curClusterScale = computed(() => clusterScale.value
      .find(item => item.level === clusterLevel.value)
      || { level: '', scale: { maxNodePodNum: 0, maxServiceNum: 0, cidrStep: 0 } });

    const {
      securityGroups,
      handleGetSecurityGroups,
    } = useCloud();
    const securityGroupName = computed(() => {
      const id = curCluster.value.clusterAdvanceSettings?.clusterConnectSetting?.securityGroup;
      return securityGroups.value.find(item => item.securityGroupID === id)?.securityGroupName;
    });

    onBeforeMount(() => {
      handleGetSecurityGroups({
        region: curCluster.value.region,
        cloudAccountID: curCluster.value.cloudAccountID,
        cloudID: curCluster.value.provider,
      });
      getClusterDetail(props.clusterId, true);// 获取云上信息
    });

    return {
      curCluster,
      supported,
      canManage,
      canManageCluster,
      manageAuthority,
      upgradeAuthority,
      currentVersion,
      block,
      upgradePending,
      upgradeStatus,
      upgradeStatusText,
      upgradeStatusTheme,
      upgradeStatusIcon,
      upgradeSpinning,
      upgradeReasonTip,
      taskID,
      openUpgrade,
      canRetry,
      retrying,
      confirmRetry,
      refresh,
      clusterData, // 全量数据
      apiServer,
      clusterLevel,
      curClusterScale,
      isAutoUpgradeClusterLevel,
      securityGroupName,
      isEditModule,
      curModuleID,
      handleEditWorkerModule,
      handleWorkerModuleChange,
      handleSaveWorkerModule,
      handleNodeChange,
    };
  },
});
</script>
<style lang="postcss" scoped>
@keyframes master-upgrade-spin {
  to {
    transform: rotate(360deg);
  }
}

>>> .master-upgrade-spinner {
  display: inline-block;
  width: 10px;
  height: 10px;
  vertical-align: -1px;
  border: 2px solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: master-upgrade-spin 0.8s linear infinite;
}

>>> .master-module-item {
  .bk-label {
    line-height: 32px !important;
  }
  .bk-form-content {
    line-height: 32px !important;
  }
}
</style>
