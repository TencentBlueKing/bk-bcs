<template>
  <bk-form
    class="k8s-form pb-[24px]"
    :label-width="160"
    :model="masterConfig"
    :rules="masterConfigRules"
    ref="formRef">
    <bk-form-item :label="$t('cluster.create.label.manageType.text')">
      <div class="bk-button-group">
        <bk-button
          :class="['min-w-[136px]', { 'is-selected': masterConfig.manageType === 'MANAGED_CLUSTER' }]"
          @click="handleChangeManageType('MANAGED_CLUSTER')">
          <div class="flex items-center">
            <span class="flex text-[16px] text-[#f85356]">
              <i class="bcs-icon bcs-icon-hot"></i>
            </span>
            <span class="ml-[8px]">{{ $t('bcs.cluster.managed1') }}</span>
          </div>
        </bk-button>
      </div>
      <div class="text-[12px] leading-[20px] mt-[4px] text-[#63656E]">
        <span>{{ $t('createZenlayerCloud.label.zksDesc') }}</span>
      </div>
    </bk-form-item>

    <bk-form-item
      :label="$t('createZenlayerCloud.label.clusterSpec')"
      property="clusterBasicSettings.clusterLevel"
      error-display-type="normal"
      class="spec-form-item"
      required>
      <div v-bkloading="{ isLoading: specLoading }" class="min-h-[88px]">
        <div
          v-if="specList.length"
          class="grid grid-cols-1 xl:grid-cols-2 gap-[12px]">
          <div
            v-for="item in specList"
            :key="item.clusterSpec"
            :class="[
              'spec-card',
              { 'is-selected': masterConfig.clusterBasicSettings.clusterLevel === item.clusterSpec }
            ]"
            @click="handleSelectSpec(item.clusterSpec)">
            <div class="flex items-start justify-between gap-[8px]">
              <div class="min-w-0">
                <div class="text-[13px] font-medium text-[#313238] leading-[20px]">
                  {{ item.specName || item.clusterSpec }}
                </div>
                <div class="text-[12px] text-[#979BA5] leading-[18px]">
                  {{ item.clusterSpec }}
                </div>
              </div>
              <span
                :class="[
                  'text-[12px] whitespace-nowrap leading-[20px]',
                  item.hasPrice ? 'text-[#FF9C01] font-medium' : 'text-[#979BA5]'
                ]">
                {{
                  item.hasPrice
                    ? `${item.discountUnitPrice} / ${item.chargeUnit}`
                    : $t('createZenlayerCloud.label.noPrice')
                }}
              </span>
            </div>
            <div v-if="item.description" class="text-[12px] text-[#63656E] leading-[18px] mt-[6px]">
              {{ item.description }}
            </div>
            <div class="flex flex-wrap items-center gap-x-[12px] gap-y-[4px] text-[12px] text-[#63656E] mt-[8px]">
              <span>etcd {{ item.etcdStorageGiB }}GiB</span>
              <span>API {{ item.apiServerMaxInflightRequests }}</span>
              <span>Pod {{ item.podRate }}/s</span>
            </div>
          </div>
        </div>
        <div
          v-else-if="!specLoading"
          :class="[
            'flex items-center justify-center h-[88px] rounded-[2px]',
            'border border-dashed border-[#DCDEE5] text-[12px] text-[#979BA5]'
          ]">
          {{ $t('createZenlayerCloud.label.specEmpty') }}
        </div>
      </div>
    </bk-form-item>

    <bk-form-item
      :label="$t('createZenlayerCloud.label.endpointPublicAccess')"
      :desc="$t('createZenlayerCloud.label.endpointAccessDesc')"
      property="clusterAdvanceSettings.clusterConnectSetting.isExtranet"
      error-display-type="normal"
      required>
      <!-- 公共 NetworkSelector 强制渲染 publicAccessCidrs 输入框且无开关关闭，ZKS 仅支持布尔值 isExtranet，故局部实现 -->
      <bk-radio-group v-model="masterConfig.clusterAdvanceSettings.clusterConnectSetting.isExtranet">
        <div class="flex items-center mb-[8px] h-[32px]">
          <bk-radio :value="true">{{ $t('tke.label.apiServerCLB.internet') }}</bk-radio>
        </div>
        <div class="flex items-center h-[32px]">
          <bk-radio :value="false">{{ $t('tke.label.apiServerCLB.intranet') }}</bk-radio>
        </div>
      </bk-radio-group>
      <bk-alert
        v-if="showPublicSecurityGroupTip"
        class="mt-[8px]"
        type="info"
        :title="$t('createZenlayerCloud.tips.publicAccessSecurityGroup')" />
    </bk-form-item>

    <div class="flex items-center h-[48px] bg-[#FAFBFD] px-[24px] fixed bottom-0 left-0 w-full bcs-border-top">
      <bk-button @click="handlePreStep">{{ $t('generic.button.pre') }}</bk-button>
      <bk-button
        theme="primary"
        class="ml10"
        :loading="submitting"
        @click="handleConfirm">
        {{ $t('generic.button.confirm') }}
      </bk-button>
      <bk-button class="ml10" @click="handleCancel">{{ $t('generic.button.cancel') }}</bk-button>
    </div>
  </bk-form>
</template>
<script lang="ts" setup>
import { computed, inject, ref, watch } from 'vue';

import { ClusterDataInjectKey } from '../../../types/types';

import { cloudClusterSpecs } from '@/api/modules/cluster-manager';
import { useFocusOnErrorField } from '@/composables/use-focus-on-error-field';
import $i18n from '@/i18n/i18n-setup';

interface IClusterSpecItem {
  clusterSpec: string;
  specName: string;
  description: string;
  podRate: number;
  apiServerMaxInflightRequests: number;
  etcdStorageGiB: number;
  discountUnitPrice: number;
  chargeUnit: string;
  hasPrice: boolean;
}

const props = defineProps({
  cloudID: {
    type: String,
    default: 'zenlayer',
  },
  region: {
    type: String,
    default: '',
  },
  cloudAccountID: {
    type: String,
    default: '',
  },
  submitting: {
    type: Boolean,
    default: false,
  },
});

const emits = defineEmits(['pre', 'confirm', 'cancel']);

const clusterData = inject(ClusterDataInjectKey);
const formRef = ref<any>();
const masterConfig = ref({
  manageType: 'MANAGED_CLUSTER',
  clusterBasicSettings: {
    clusterLevel: '',
  },
  clusterAdvanceSettings: {
    clusterConnectSetting: {
      isExtranet: false,
    },
  },
});

const showPublicSecurityGroupTip = computed(() => (
  masterConfig.value.clusterAdvanceSettings.clusterConnectSetting.isExtranet
  && !!clusterData?.value?.clusterAdvanceSettings?.clusterConnectSetting?.securityGroup
));

const masterConfigRules = computed(() => ({
  'clusterBasicSettings.clusterLevel': [
    {
      required: true,
      message: $i18n.t('generic.validate.required'),
      trigger: 'change',
    },
  ],
}));

const handleChangeManageType = (type: 'MANAGED_CLUSTER') => {
  masterConfig.value.manageType = type;
};

const handleSelectSpec = (spec: string) => {
  masterConfig.value.clusterBasicSettings.clusterLevel = spec;
  formRef.value?.clearError?.();
};

// 控制面规格（按地域动态查询，带防串序保护）
const specLoading = ref(false);
const specList = ref<IClusterSpecItem[]>([]);
let specReqSeq = 0;

const handleGetClusterSpecs = async () => {
  specReqSeq += 1;
  const reqVersion = specReqSeq;
  specList.value = [];
  masterConfig.value.clusterBasicSettings.clusterLevel = '';
  if (!props.cloudAccountID || !props.region) {
    specLoading.value = false;
    return;
  }

  specLoading.value = true;
  const specs = await cloudClusterSpecs({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
  }).catch(() => []);
  if (reqVersion !== specReqSeq) return;

  specList.value = specs || [];
  if (specList.value.length > 0) {
    masterConfig.value.clusterBasicSettings.clusterLevel = specList.value[0].clusterSpec;
  }
  specLoading.value = false;
};

watch(
  [() => props.cloudAccountID, () => props.region],
  () => {
    handleGetClusterSpecs();
  },
  { immediate: true },
);

const validate = async () => {
  const result = await formRef.value?.validate().catch(() => false);
  return !!result;
};

const handlePreStep = () => {
  emits('pre');
};

const { focusOnErrorField } = useFocusOnErrorField();
const handleConfirm = async () => {
  const result = await validate();
  if (!result) {
    focusOnErrorField();
    return;
  }
  emits('confirm', {
    manageType: masterConfig.value.manageType,
    clusterBasicSettings: {
      clusterLevel: masterConfig.value.clusterBasicSettings.clusterLevel,
    },
    clusterAdvanceSettings: {
      clusterConnectSetting: {
        // 仅提交 isExtranet，避免覆盖 network.vue 中的 securityGroup 或写入 ZKS 不支持的字段
        isExtranet: masterConfig.value.clusterAdvanceSettings.clusterConnectSetting.isExtranet,
      },
    },
  });
};

const handleCancel = () => {
  emits('cancel');
};

defineExpose({
  validate,
});
</script>
<style scoped lang="postcss">
>>> .spec-form-item .bk-form-content {
  max-width: 900px !important;
}
.spec-card {
  padding: 12px 16px;
  border: 1px solid #DCDEE5;
  border-radius: 2px;
  background: #FFFFFF;
  cursor: pointer;
  transition: border-color 0.2s, background-color 0.2s;
  &:hover {
    border-color: #3A84FF;
  }
  &.is-selected {
    border-color: #3A84FF;
    background: #F0F5FF;
  }
}
</style>
