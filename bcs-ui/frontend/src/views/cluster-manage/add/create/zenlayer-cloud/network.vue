<template>
  <bk-form
    :model="networkConfig"
    :rules="networkRules"
    ref="formRef"
    class="k8s-form grid grid-cols-2 grid-rows-1 gap-[16px]">
    <div>
      <bk-form-item
        :label="$t('createZenlayerCloud.label.networkMode')"
        property="vpcMode"
        error-display-type="normal"
        required>
        <bk-radio-group v-model="networkConfig.vpcMode">
          <bk-radio value="auto">{{ $t('createZenlayerCloud.networkMode.auto') }}</bk-radio>
          <bk-radio value="existing">{{ $t('createZenlayerCloud.networkMode.existing') }}</bk-radio>
        </bk-radio-group>
      </bk-form-item>

      <template v-if="networkConfig.vpcMode === 'existing'">
        <bk-form-item
          :label="$t('cluster.create.label.vpc.text')"
          property="vpcID"
          error-display-type="normal"
          required>
          <bcs-select
            :loading="vpcLoading"
            :clearable="false"
            searchable
            v-model="networkConfig.vpcID">
            <bcs-option
              v-for="item in vpcList"
              :key="item.vpcId"
              :id="item.vpcId"
              :name="item.name || item.vpcId" />
          </bcs-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('createZenlayerCloud.label.clusterSubnet')"
          property="clusterBasicSettings.subnetID"
          error-display-type="normal"
          required>
          <bcs-select
            :loading="subnetLoading"
            :clearable="false"
            searchable
            v-model="networkConfig.clusterBasicSettings.subnetID">
            <bcs-option
              v-for="item in subnetList"
              :key="item.subnetID"
              :id="item.subnetID"
              :name="`${item.subnetName || item.subnetID} (${item.cidrRange || '-'})`" />
          </bcs-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('createZenlayerCloud.label.podSubnets')"
          property="networkSettings.eniSubnetIDs"
          error-display-type="normal"
          required>
          <bcs-select
            :loading="subnetLoading"
            multiple
            searchable
            v-model="networkConfig.networkSettings.eniSubnetIDs"
            :placeholder="$t('createZenlayerCloud.placeholder.podSubnets')">
            <bcs-option
              v-for="item in subnetList"
              :key="item.subnetID"
              :id="item.subnetID"
              :name="`${item.subnetName || item.subnetID} (${item.cidrRange || '-'})`" />
          </bcs-select>
        </bk-form-item>
      </template>

      <bk-form-item
        :label="$t('createZenlayerCloud.label.securityGroup')"
        property="clusterAdvanceSettings.clusterConnectSetting.securityGroup"
        error-display-type="normal">
        <bcs-select
          :loading="securityGroupLoading"
          clearable
          searchable
          v-model="networkConfig.clusterAdvanceSettings.clusterConnectSetting.securityGroup"
          :placeholder="$t('createZenlayerCloud.placeholder.securityGroup')">
          <bcs-option
            v-for="item in securityGroupList"
            :key="item.securityGroupID"
            :id="item.securityGroupID"
            :name="item.securityGroupName || item.securityGroupID" />
        </bcs-select>
      </bk-form-item>

      <bk-form-item
        :label="$t('createZenlayerCloud.label.serviceCidr')"
        property="networkSettings.serviceIPv4CIDR"
        error-display-type="normal">
        <bcs-input
          v-model.trim="networkConfig.networkSettings.serviceIPv4CIDR"
          :placeholder="$t('createZenlayerCloud.placeholder.serviceCidr')" />
      </bk-form-item>

      <bk-form-item :label="$t('createZenlayerCloud.label.proxyMode')">
        <bcs-switcher v-model="networkConfig.clusterAdvanceSettings.IPVS" />
        <span class="ml-[8px] text-[12px] text-[#63656E]">
          {{ networkConfig.clusterAdvanceSettings.IPVS ? 'IPVS' : $t('createZenlayerCloud.label.platformDefault') }}
        </span>
      </bk-form-item>

      <bk-form-item :label="$t('createZenlayerCloud.label.endpointPublicAccess')">
        <bcs-switcher v-model="networkConfig.clusterAdvanceSettings.clusterConnectSetting.isExtranet" />
      </bk-form-item>

      <bk-form-item :label="$t('createZenlayerCloud.label.natGatewayEnabled')">
        <bcs-switcher v-model="networkConfig.natGatewayEnabled" />
      </bk-form-item>

      <bk-form-item class="mt-[32px]">
        <bk-button @click="handlePreStep">{{ $t('generic.button.pre') }}</bk-button>
        <bk-button
          theme="primary"
          class="ml-[10px]"
          :loading="submitting"
          @click="handleConfirm">
          {{ $t('generic.button.confirm') }}
        </bk-button>
        <bk-button class="ml-[10px]" @click="handleCancel">{{ $t('generic.button.cancel') }}</bk-button>
      </bk-form-item>
    </div>
  </bk-form>
</template>
<script lang="ts" setup>
import { ref, watch } from 'vue';

import { cloudSecurityGroups, cloudSubnets, cloudVPC } from '@/api/modules/cluster-manager';
import $i18n from '@/i18n/i18n-setup';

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

const formRef = ref<any>();
const networkConfig = ref({
  vpcMode: 'auto' as 'auto' | 'existing',
  vpcID: '',
  natGatewayEnabled: false,
  clusterBasicSettings: {
    subnetID: '',
  },
  networkSettings: {
    eniSubnetIDs: [] as string[],
    serviceIPv4CIDR: '',
  },
  clusterAdvanceSettings: {
    IPVS: false,
    networkType: 'VPC_NATIVE',
    clusterConnectSetting: {
      isExtranet: false,
      securityGroup: '',
    },
  },
});

const requiredRule = {
  required: true,
  message: $i18n.t('generic.validate.required'),
  trigger: 'blur',
};

const networkRules = ref({
  vpcID: [
    {
      validator: (val: string) => networkConfig.value.vpcMode !== 'existing' || !!val,
      message: $i18n.t('generic.validate.required'),
      trigger: 'blur',
    },
  ],
  'clusterBasicSettings.subnetID': [
    {
      validator: (val: string) => networkConfig.value.vpcMode !== 'existing' || !!val,
      message: $i18n.t('generic.validate.required'),
      trigger: 'blur',
    },
  ],
  'networkSettings.eniSubnetIDs': [
    {
      validator: (val: string[]) => networkConfig.value.vpcMode !== 'existing' || (val.length >= 1 && val.length <= 5),
      message: $i18n.t('createZenlayerCloud.validate.podSubnets'),
      trigger: 'change',
    },
  ],
  vpcMode: [requiredRule],
});

// VPC 列表
const vpcLoading = ref(false);
const vpcList = ref<Array<{ vpcId: string; name: string }>>([]);
const handleGetVpcList = async () => {
  if (!props.cloudAccountID || !props.region) return;
  vpcLoading.value = true;
  vpcList.value = await cloudVPC({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
  }).catch(() => []);
  vpcLoading.value = false;
};

// 子网列表
const subnetLoading = ref(false);
const subnetList = ref<Array<{ subnetID: string; subnetName: string; cidrRange: string }>>([]);
const handleGetSubnetList = async () => {
  const { vpcID } = networkConfig.value;
  if (!props.cloudAccountID || !props.region || !vpcID) {
    subnetList.value = [];
    return;
  }
  subnetLoading.value = true;
  subnetList.value = await cloudSubnets({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
    vpcID,
  }).catch(() => []);
  subnetLoading.value = false;
};

// 安全组列表
const securityGroupLoading = ref(false);
const securityGroupList = ref<Array<{ securityGroupID: string; securityGroupName: string }>>([]);
const handleGetSecurityGroupList = async () => {
  if (!props.cloudAccountID) return;
  securityGroupLoading.value = true;
  securityGroupList.value = await cloudSecurityGroups({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
  }).catch(() => []);
  securityGroupLoading.value = false;
};

watch(
  [() => props.cloudAccountID, () => props.region],
  () => {
    networkConfig.value.vpcID = '';
    networkConfig.value.clusterBasicSettings.subnetID = '';
    networkConfig.value.networkSettings.eniSubnetIDs = [];
    networkConfig.value.clusterAdvanceSettings.clusterConnectSetting.securityGroup = '';
    handleGetVpcList();
    handleGetSecurityGroupList();
  },
  { immediate: true },
);

watch(() => networkConfig.value.vpcID, () => {
  networkConfig.value.clusterBasicSettings.subnetID = '';
  networkConfig.value.networkSettings.eniSubnetIDs = [];
  handleGetSubnetList();
});

watch(() => networkConfig.value.vpcMode, (mode) => {
  if (mode === 'auto') {
    networkConfig.value.vpcID = '';
    networkConfig.value.clusterBasicSettings.subnetID = '';
    networkConfig.value.networkSettings.eniSubnetIDs = [];
  }
});

const validate = async () => {
  const result = await formRef.value?.validate().catch(() => false);
  return !!result;
};

const handlePreStep = () => {
  emits('pre');
};

const handleConfirm = async () => {
  const result = await validate();
  if (!result) return;
  const isExisting = networkConfig.value.vpcMode === 'existing';
  emits('confirm', {
    vpcID: isExisting ? networkConfig.value.vpcID : '',
    networkType: 'underlay',
    clusterBasicSettings: {
      subnetID: isExisting ? networkConfig.value.clusterBasicSettings.subnetID : '',
    },
    networkSettings: {
      eniSubnetIDs: isExisting ? networkConfig.value.networkSettings.eniSubnetIDs : [],
      serviceIPv4CIDR: networkConfig.value.networkSettings.serviceIPv4CIDR,
    },
    clusterAdvanceSettings: {
      ...networkConfig.value.clusterAdvanceSettings,
    },
    extraInfo: {
      natGatewayEnabled: String(networkConfig.value.natGatewayEnabled),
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
