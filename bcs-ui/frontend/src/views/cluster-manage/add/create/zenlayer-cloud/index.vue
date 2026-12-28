<!-- eslint-disable max-len -->
<template>
  <BcsContent
    :padding="0"
    class="add-zenlayer-cluster"
    :title="$t('cluster.button.addCluster')"
    :desc="$t('generic.title.createPublicCluster')">
    <div class="h-full pt-[8px] bg-[#f0f1f5]">
      <bcs-tab
        :label-height="42"
        :validate-active="false"
        :active.sync="activeTabName"
        type="card-tab"
        class="h-full">
        <!-- 基本信息 -->
        <bcs-tab-panel :name="steps[0].name">
          <template #label>
            <StepTabLabel
              :title="$t('generic.title.basicInfo1')"
              :step-num="1"
              :active="activeTabName === steps[0].name"
              :is-error="steps[0].isErr" />
          </template>
          <BasicInfo
            :cloud-i-d="cloudID"
            ref="basicRef"
            @next="nextStep"
            @cancel="handleCancel" />
        </bcs-tab-panel>
        <!-- 网络配置 -->
        <bcs-tab-panel :name="steps[1].name" :disabled="steps[1].disabled">
          <template #label>
            <StepTabLabel
              :title="$t('cluster.detail.title.network')"
              :step-num="2"
              :active="activeTabName === steps[1].name"
              :disabled="steps[1].disabled"
              :is-error="steps[1].isErr" />
          </template>
          <Network
            :region="clusterData.region"
            :cloud-account-i-d="clusterData.cloudAccountID"
            :cloud-i-d="cloudID"
            ref="netRef"
            @pre="preStep"
            @next="nextStep"
            @cancel="handleCancel" />
        </bcs-tab-panel>
        <!-- Master配置 -->
        <bcs-tab-panel :name="steps[2].name" :disabled="steps[2].disabled">
          <template #label>
            <StepTabLabel
              :title="$t('cluster.detail.title.controlConfig')"
              :step-num="3"
              :active="activeTabName === steps[2].name"
              :disabled="steps[2].disabled"
              :is-error="steps[2].isErr" />
          </template>
          <Master
            :region="clusterData.region"
            :cloud-account-i-d="clusterData.cloudAccountID"
            :cloud-i-d="cloudID"
            ref="masterRef"
            @pre="preStep"
            @next="nextStep"
            @cancel="handleCancel" />
        </bcs-tab-panel>
        <!-- 添加节点池 -->
        <bcs-tab-panel :name="steps[3].name" :disabled="steps[3].disabled">
          <template #label>
            <StepTabLabel
              :title="$t('createZenlayerCloud.nodePool.tabTitle')"
              :step-num="4"
              :active="activeTabName === steps[3].name"
              :disabled="steps[3].disabled"
              :is-error="steps[3].isErr" />
          </template>
          <Nodes
            :region="clusterData.region"
            :cloud-account-i-d="clusterData.cloudAccountID"
            :cloud-i-d="cloudID"
            :vpc-i-d="clusterData.vpcID"
            :nat-gateway-enabled="clusterData.extraInfo?.natGatewayEnabled === 'true'"
            :bk-cloud-i-d="clusterData.clusterBasicSettings?.area?.bkCloudID || 0"
            :active="activeTabName === steps[3].name"
            :submitting="submitting"
            ref="nodesRef"
            @pre="preStep"
            @confirm="handleShowConfirmDialog"
            @cancel="handleCancel" />
        </bcs-tab-panel>
      </bcs-tab>
    </div>
  </BcsContent>
</template>
<script lang="ts" setup>
import { mergeWith } from 'lodash';
import { computed, provide, ref, watch } from 'vue';

import { ClusterDataInjectKey, DeepPartial, IClusterData } from '../../../types/types';

import BasicInfo from './basic.vue';
import Master from './master.vue';
import Network from './network.vue';
import Nodes from './nodes.vue';

import { createCluster } from '@/api/modules/cluster-manager';
import $bkMessage from '@/common/bkmagic';
import $bkInfo from '@/components/bk-magic-2.0/bk-info';
import BcsContent from '@/components/layout/Content.vue';
import { useProject } from '@/composables/use-app';
import $i18n from '@/i18n/i18n-setup';
import $router from '@/router';
import $store from '@/store';
import StepTabLabel from '@/views/cluster-manage/add/components/step-tab-label.vue';

const cloudID: CloudID = 'zenlayer';

const steps = ref([
  { name: 'basicInfo', disabled: false, isErr: false },
  { name: 'network', disabled: true, isErr: false },
  { name: 'master', disabled: true, isErr: false },
  { name: 'nodes', disabled: true, isErr: false },
]);

const activeTabName = ref<typeof steps.value[number]['name']>('basicInfo');
const clusterData = ref<DeepPartial<IClusterData>>({});

provide(ClusterDataInjectKey, clusterData);

const mergeClusterPayload = (...sources: Array<Record<string, any>>) => mergeWith(
  {},
  ...sources,
  (_objValue: unknown, srcValue: unknown) => (Array.isArray(srcValue) ? [...srcValue] : undefined),
);

const applyStepData = (data: Record<string, any>) => {
  const merged = mergeClusterPayload(clusterData.value, data);
  // labels 需要整体替换，避免删除已有标签键时被 lodash merge 保留
  if ('labels' in data) {
    merged.labels = { ...(data.labels || {}) };
  }
  clusterData.value = merged;
};

watch(activeTabName, () => {
  const tabItem = steps.value.find(item => item.name === activeTabName.value);
  if (tabItem) {
    tabItem.isErr = false;
  }
});

const preStep = () => {
  const index = steps.value.findIndex(step => activeTabName.value === step.name);
  if (index > 0) {
    activeTabName.value = steps.value[index - 1].name;
  }
};

const nextStep = (data: Record<string, any> = {}) => {
  applyStepData(data);
  const index = steps.value.findIndex(step => activeTabName.value === step.name);
  if (index > -1 && index + 1 < steps.value.length) {
    steps.value[index + 1].disabled = false;
    activeTabName.value = steps.value[index + 1].name;
  }
};

const handleCancel = () => {
  $router.back();
};

const basicRef = ref<any>();
const netRef = ref<any>();
const masterRef = ref<any>();
const nodesRef = ref<any>();
const validate = async () => {
  const list = [
    basicRef.value.validate().then((result: boolean) => {
      steps.value[0].isErr = !result;
      return result;
    }),
    netRef.value.validate().then((result: boolean) => {
      steps.value[1].isErr = !result;
      return result;
    }),
    masterRef.value.validate().then((result: boolean) => {
      steps.value[2].isErr = !result;
      return result;
    }),
    nodesRef.value.validate().then((result: boolean) => {
      steps.value[3].isErr = !result;
      return result;
    }),
  ];
  const data = await Promise.all(list);
  return data.every(result => !!result);
};

const submitting = ref(false);
const { curProject } = useProject();
const user = computed(() => $store.state.user);

const handleShowConfirmDialog = async (nodesPayload: Record<string, any> = {}) => {
  applyStepData(nodesPayload);
  const valid = await validate();
  if (!valid) return;

  $bkInfo({
    type: 'warning',
    clsName: 'custom-info-confirm',
    title: $i18n.t('cluster.create.button.confirmCreateCluster.text'),
    defaultInfo: true,
    confirmFn: async () => {
      await handleCreateCluster(nodesPayload);
    },
  });
};

const handleCreateCluster = async (nodesPayload: Record<string, any>) => {
  submitting.value = true;
  const params = mergeClusterPayload(
    {
      projectID: curProject.value.projectID,
      businessID: String(curProject.value.businessID),
      provider: cloudID,
      engineType: 'k8s',
      isExclusive: true,
      clusterType: 'single',
      manageType: 'MANAGED_CLUSTER',
      clusterCategory: 'builder',
      creator: user.value.username,
    },
    clusterData.value,
    nodesPayload,
  );
  // 若用户从「已有 VPC」切回「自动创建 VPC」，确保清空 VPC 与子网相关字段
  if (!params.vpcID) {
    params.vpcID = '';
    if (params.clusterBasicSettings) {
      params.clusterBasicSettings.subnetID = '';
    }
    if (params.networkSettings) {
      params.networkSettings.eniSubnetIDs = [];
    }
    if (Array.isArray(params.nodeGroups)) {
      params.nodeGroups = params.nodeGroups.map((ng: any) => (ng?.autoScaling
        ? {
          ...ng,
          autoScaling: {
            ...ng.autoScaling,
            vpcID: '',
            subnetIDs: [],
          },
        }
        : ng));
    }
  }
  const result = await createCluster(params).catch(() => false);
  submitting.value = false;
  if (result) {
    $bkMessage({
      theme: 'success',
      message: $i18n.t('generic.msg.success.deliveryTask'),
    });
    $router.push({
      name: 'clusterMain',
      params: {
        highlightClusterId: result?.clusterID,
      },
    });
  }
};
</script>
<style lang="postcss" scoped>
>>> .bk-tab-header {
  padding: 0 8px;
}
>>> .bk-tab-section {
  overflow: auto;
  height: calc(100% - 80px);
}
>>> .k8s-form .bk-form-content {
  max-width: 600px;
  padding-right: 24px;
}
>>> .prefix {
  display: inline-block;
  height: 32px;
  line-height: 32px;
  background: #F0F1F5;
  border: 1px solid #C4C6CC;
  border-radius: 2px 0 0 2px;
  padding: 0 8px;
  font-size: 12px;
  &.disabled {
    border-color: #dcdee5;
  }
}
.add-zenlayer-cluster {
  >>> .bk-form-item + .bk-form-item {
    margin-top: 24px;
  }
}
</style>
