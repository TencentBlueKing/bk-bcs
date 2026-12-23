<template>
  <bk-form
    class="k8s-form pb-[24px]"
    :label-width="160"
    :model="networkConfig"
    :rules="networkRules"
    ref="formRef">
    <DescList size="middle" :title="$t('cluster.create.label.basicConfig')">
      <bk-form-item :label="$t('cluster.create.label.region')" required>
        <!-- 公共 Region 组件会过滤 regionState === 'AVAILABLE'，故与 basic.vue 保持一致使用局部禁用态 bk-select；加 key 确保选项注册后再计算展示名 -->
        <bk-select :key="`${region}-${regionName}`" :value="region" disabled :clearable="false">
          <bk-option v-if="region" :id="region" :name="regionName || region" />
        </bk-select>
      </bk-form-item>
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
          required
          class="private-net-form-item">
          <div class="flex items-center">
            <!-- 公共 Vpc 组件会读取全局缓存且硬编码腾讯云控制台链接，故按同样式局部实现 -->
            <bk-select
              class="max-w-[576px] flex-1"
              :loading="vpcLoading"
              :clearable="false"
              searchable
              v-model="networkConfig.vpcID"
              :placeholder="$t('createZenlayerCloud.placeholder.vpc')">
              <bk-option
                v-for="item in vpcList"
                :key="item.vpcId"
                :id="item.vpcId"
                :name="`${item.name || item.vpcId}(${item.vpcId})`">
                <div class="flex items-center place-content-between">
                  <span>
                    {{ item.name || item.vpcId }}
                    <span class="text-[#979BA5]">{{ `(${item.vpcId})` }}</span>
                  </span>
                </div>
              </bk-option>
              <template slot="extension">
                <div
                  class="flex items-center justify-center text-[12px] h-[40px] bg-[#FAFBFD] cursor-pointer mx-[-16px]"
                  @click="handleGetVpcList">
                  <i class="bcs-icon bcs-icon-reset !text-[12px] text-[#979BA5] mr-[4px]"></i>
                  <span>{{ $t('generic.button.refresh') }}</span>
                </div>
              </template>
            </bk-select>
            <span
              :class="[
                'inline-flex items-center',
                'px-[16px] h-[24px] rounded-full bg-[#F0F1F5] text-[12px] ml-[8px]'
              ]">
              {{ $t('tke.tips.totalIpNum', [vpcDetail.allocateIpNum || '--']) }}
            </span>
          </div>
        </bk-form-item>
        <bk-form-item
          :label="$t('createZenlayerCloud.label.clusterSubnet')"
          property="clusterBasicSettings.subnetID"
          error-display-type="normal"
          required>
          <bk-select
            :loading="subnetLoading"
            :clearable="false"
            searchable
            v-model="networkConfig.clusterBasicSettings.subnetID">
            <bk-option
              v-for="item in subnetList"
              :key="item.subnetID"
              :id="item.subnetID"
              :name="`${item.subnetName || item.subnetID} (${item.cidrRange || '-'})`" />
          </bk-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('createZenlayerCloud.label.podSubnets')"
          property="networkSettings.eniSubnetIDs"
          error-display-type="normal"
          required>
          <bk-select
            :loading="subnetLoading"
            multiple
            searchable
            v-model="networkConfig.networkSettings.eniSubnetIDs"
            :placeholder="$t('createZenlayerCloud.placeholder.podSubnets')">
            <bk-option
              v-for="item in subnetList"
              :key="item.subnetID"
              :id="item.subnetID"
              :name="`${item.subnetName || item.subnetID} (${item.cidrRange || '-'})`" />
          </bk-select>
        </bk-form-item>
      </template>
    </DescList>

    <DescList class="mt-[24px]" size="middle" :title="$t('cluster.create.label.netSetting')">
      <bk-form-item
        :label="$t('createZenlayerCloud.label.serviceCidr')"
        property="networkSettings.serviceIPv4CIDR"
        error-display-type="normal"
        class="service-cidr-form-item">
        <div class="flex items-center">
          <div class="flex-1 flex max-w-[50%]">
            <span class="prefix">CIDR</span>
            <bk-input
              class="ml-[-1px] flex-1"
              :placeholder="$t('createZenlayerCloud.placeholder.serviceCidr')"
              v-model.trim="networkConfig.networkSettings.serviceIPv4CIDR" />
          </div>
          <span
            class="inline-flex items-center px-[16px] h-[24px] rounded-full bg-[#F0F1F5] text-[12px] ml-[16px]">
            {{ $t('tke.tips.totalIpNum', [countIPsInCIDR(networkConfig.networkSettings.serviceIPv4CIDR) || 0]) }}
          </span>
        </div>
      </bk-form-item>
      <bk-form-item
        :label="$t('createZenlayerCloud.label.securityGroup')"
        property="clusterAdvanceSettings.clusterConnectSetting.securityGroup"
        error-display-type="normal">
        <bk-select
          :loading="securityGroupLoading"
          clearable
          searchable
          v-model="networkConfig.clusterAdvanceSettings.clusterConnectSetting.securityGroup"
          :placeholder="$t('createZenlayerCloud.placeholder.securityGroup')">
          <bk-option
            v-for="item in securityGroupList"
            :key="item.securityGroupID"
            :id="item.securityGroupID"
            :name="item.securityGroupName || item.securityGroupID" />
        </bk-select>
      </bk-form-item>
      <bk-form-item :label="$t('createZenlayerCloud.label.proxyMode')">
        <bcs-switcher v-model="networkConfig.clusterAdvanceSettings.IPVS" />
        <span class="ml-[8px] text-[12px] text-[#63656E]">
          {{ networkConfig.clusterAdvanceSettings.IPVS ? 'IPVS' : $t('createZenlayerCloud.label.platformDefault') }}
        </span>
      </bk-form-item>
      <bk-form-item :label="$t('createZenlayerCloud.label.natGatewayEnabled')">
        <bcs-switcher v-model="networkConfig.natGatewayEnabled" />
      </bk-form-item>
    </DescList>

    <div class="flex items-center h-[48px] bg-[#FAFBFD] px-[24px] fixed bottom-0 left-0 w-full bcs-border-top">
      <bk-button @click="handlePreStep">{{ $t('generic.button.pre') }}</bk-button>
      <bk-button theme="primary" class="ml10" @click="handleNextStep">{{ $t('generic.button.next') }}</bk-button>
      <bk-button class="ml10" @click="handleCancel">{{ $t('generic.button.cancel') }}</bk-button>
    </div>
  </bk-form>
</template>
<script lang="ts" setup>
import { computed, ref, watch } from 'vue';

import { IVpcItem } from '../../../types/types';

import { cloudSecurityGroups, cloudSubnets, cloudVPC } from '@/api/modules/cluster-manager';
import { countIPsInCIDR, validateCIDR } from '@/common/util';
import DescList from '@/components/desc-list.vue';
import { useFocusOnErrorField } from '@/composables/use-focus-on-error-field';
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
  regionName: {
    type: String,
    default: '',
  },
  cloudAccountID: {
    type: String,
    default: '',
  },
});

const emits = defineEmits(['pre', 'next', 'cancel']);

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
  vpcMode: [requiredRule],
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
  'networkSettings.serviceIPv4CIDR': [
    {
      validator: (val: string) => !val || validateCIDR(val),
      message: $i18n.t('generic.validate.cidr'),
      trigger: 'blur',
    },
  ],
});

// VPC 列表（带防串序保护）
const vpcLoading = ref(false);
const vpcList = ref<Array<Partial<IVpcItem>>>([]);
let vpcReqSeq = 0;

const vpcDetail = computed<Partial<IVpcItem>>(() => (
  vpcList.value.find(item => item.vpcId === networkConfig.value.vpcID) || {}
));

const handleGetVpcList = async () => {
  vpcReqSeq += 1;
  const reqVersion = vpcReqSeq;
  if (!props.cloudAccountID || !props.region) {
    vpcList.value = [];
    vpcLoading.value = false;
    return;
  }
  vpcLoading.value = true;
  const data = await cloudVPC({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
  }).catch(() => []);
  if (reqVersion !== vpcReqSeq) return;

  vpcList.value = data || [];
  vpcLoading.value = false;
};

// 子网列表（带防串序保护）
const subnetLoading = ref(false);
const subnetList = ref<Array<{ subnetID: string; subnetName: string; cidrRange: string }>>([]);
let subnetReqSeq = 0;

const handleGetSubnetList = async () => {
  const { vpcID } = networkConfig.value;
  subnetReqSeq += 1;
  const reqVersion = subnetReqSeq;
  if (!props.cloudAccountID || !props.region || !vpcID) {
    subnetList.value = [];
    subnetLoading.value = false;
    return;
  }
  subnetLoading.value = true;
  const data = await cloudSubnets({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
    vpcID,
  }).catch(() => []);
  if (reqVersion !== subnetReqSeq) return;

  subnetList.value = data || [];
  subnetLoading.value = false;
};

// 安全组列表（带防串序保护）
const securityGroupLoading = ref(false);
const securityGroupList = ref<Array<{ securityGroupID: string; securityGroupName: string }>>([]);
let sgReqSeq = 0;

const handleGetSecurityGroupList = async () => {
  sgReqSeq += 1;
  const reqVersion = sgReqSeq;
  if (!props.cloudAccountID) {
    securityGroupList.value = [];
    securityGroupLoading.value = false;
    return;
  }
  securityGroupLoading.value = true;
  const data = await cloudSecurityGroups({
    $cloudId: props.cloudID,
    accountID: props.cloudAccountID,
    region: props.region,
  }).catch(() => []);
  if (reqVersion !== sgReqSeq) return;

  securityGroupList.value = data || [];
  securityGroupLoading.value = false;
};

watch(
  [() => props.cloudAccountID, () => props.region],
  () => {
    networkConfig.value.vpcID = '';
    networkConfig.value.clusterBasicSettings.subnetID = '';
    networkConfig.value.networkSettings.eniSubnetIDs = [];
    networkConfig.value.clusterAdvanceSettings.clusterConnectSetting.securityGroup = '';
    vpcList.value = [];
    subnetList.value = [];
    securityGroupList.value = [];
    handleGetVpcList();
    handleGetSecurityGroupList();
  },
  { immediate: true },
);

watch(() => networkConfig.value.vpcID, () => {
  networkConfig.value.clusterBasicSettings.subnetID = '';
  networkConfig.value.networkSettings.eniSubnetIDs = [];
  subnetList.value = [];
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

const { focusOnErrorField } = useFocusOnErrorField();
const handleNextStep = async () => {
  const result = await validate();
  if (!result) {
    focusOnErrorField();
    return;
  }
  const isExisting = networkConfig.value.vpcMode === 'existing';
  emits('next', {
    vpcID: isExisting ? networkConfig.value.vpcID : '',
    networkType: 'underlay',
    clusterBasicSettings: {
      subnetID: isExisting ? networkConfig.value.clusterBasicSettings.subnetID : '',
    },
    networkSettings: {
      eniSubnetIDs: isExisting ? [...networkConfig.value.networkSettings.eniSubnetIDs] : [],
      serviceIPv4CIDR: networkConfig.value.networkSettings.serviceIPv4CIDR,
    },
    clusterAdvanceSettings: {
      IPVS: networkConfig.value.clusterAdvanceSettings.IPVS,
      networkType: 'VPC_NATIVE',
      clusterConnectSetting: {
        // 仅提交 securityGroup，避免覆盖 master.vue 中的 isExtranet
        securityGroup: networkConfig.value.clusterAdvanceSettings.clusterConnectSetting.securityGroup,
      },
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
<style scoped lang="postcss">
>>> .private-net-form-item .bk-form-content,
>>> .service-cidr-form-item .bk-form-content {
  max-width: 800px !important;
}
</style>
