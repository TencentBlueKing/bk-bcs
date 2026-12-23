<template>
  <div class="flex items-start justify-center py-[24px] overflow-auto">
    <div class="shadow bg-[#fff] px-[24px] py-[16px] pb-[32px] min-w-[800px]">
      <div class="text-[14px] font-bold mb-[24px]">{{ $t('importZenlayerCloud.title') }}</div>
      <bk-form class="max-w-[640px]" :model="formData" :rules="formRules" ref="formRef">
        <bk-form-item
          :label="$t('cluster.labels.name')"
          property="clusterName"
          error-display-type="normal"
          required>
          <bcs-input :maxlength="64" v-model="formData.clusterName"></bcs-input>
        </bk-form-item>
        <bk-form-item
          :label="$t('cluster.create.label.cloudToken')"
          property="accountID"
          error-display-type="normal"
          required>
          <bcs-select
            :loading="accountLoading"
            :clearable="false"
            searchable
            v-model="formData.accountID">
            <bcs-option
              v-for="item in accountList"
              :key="item.account.accountID"
              :id="item.account.accountID"
              :name="item.account.accountName"
              v-authority="{
                clickable: webAnnotations.perms[item.account.accountID]
                  && webAnnotations.perms[item.account.accountID].cloud_account_use,
                actionId: 'cloud_account_use',
                resourceName: item.account.accountName,
                disablePerms: true,
                permCtx: {
                  project_id: curProject.projectID,
                  account_id: item.account.accountID,
                  operator: user.username
                }
              }">
            </bcs-option>
            <template slot="extension">
              <SelectExtension
                :link-text="$t('cluster.create.button.createCloudToken')"
                :link="cloudTokenLink"
                @refresh="handleGetAccountsList" />
            </template>
          </bcs-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('cluster.create.label.region')"
          property="region"
          error-display-type="normal"
          required>
          <bcs-select
            :loading="regionLoading"
            :clearable="false"
            searchable
            v-model="formData.region">
            <bcs-option
              v-for="item in regionList"
              :key="item.region"
              :id="item.region"
              :name="item.regionName">
            </bcs-option>
          </bcs-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('cluster.labels.cloudClusterID')"
          property="cloudID"
          error-display-type="normal"
          required>
          <bcs-select
            :loading="clusterLoading"
            :clearable="false"
            searchable
            v-model="formData.cloudID">
            <bcs-option
              v-for="item in clusterList"
              :key="item.clusterID"
              :id="item.clusterID"
              :name="item.clusterName || item.clusterID">
            </bcs-option>
          </bcs-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('cluster.create.label.network.text')"
          property="isExtranet"
          error-display-type="normal"
          required>
          <bcs-select :clearable="false" v-model="formData.isExtranet">
            <bcs-option id="false" :name="$t('cluster.create.label.network.intranet')"></bcs-option>
            <bcs-option id="true" :name="$t('cluster.create.label.network.extranet')"></bcs-option>
          </bcs-select>
        </bk-form-item>
        <bk-form-item
          :label="$t('importZenlayerCloud.label.nodemanArea')"
          property="area.bkCloudID"
          error-display-type="normal"
          required>
          <NodeManArea v-model="formData.area.bkCloudID" />
        </bk-form-item>
        <bk-form-item :label="$t('cluster.create.label.desc1')" property="description" error-display-type="normal">
          <bcs-input :maxlength="100" type="textarea" v-model="formData.description"></bcs-input>
        </bk-form-item>
        <bk-form-item>
          <bcs-badge
            :theme="isValidate ? 'success' : 'danger'"
            class="badge-icon"
            :icon="isValidate ? 'bk-icon icon-check-1' : 'bk-icon icon-close'"
            :visible="isValidate || !!validateErrMsg"
            v-bk-tooltips="{
              content: validateErrMsg,
              disabled: !validateErrMsg,
              theme: 'light'
            }">
            <bk-button
              theme="primary"
              :loading="testing"
              :outline="isValidate"
              :disabled="!formData.accountID || !formData.region || !formData.cloudID"
              @click="testClusterImport">
              {{ $t('importZenlayerCloud.button.test') }}
            </bk-button>
          </bcs-badge>
          <bk-button
            :loading="importLoading"
            :disabled="!isValidate"
            theme="primary"
            class="min-w-[88px] ml-[10px]"
            @click="handleImport">
            {{ $t('generic.button.import') }}
          </bk-button>
          <bk-button class="ml-[10px]" @click="handleCancel">{{ $t('generic.button.cancel') }}</bk-button>
        </bk-form-item>
      </bk-form>
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed, onBeforeMount, ref, watch } from 'vue';

import {
  cloudClusterList,
  cloudRegionByAccount,
  importCluster,
} from '@/api/modules/cluster-manager';
import $bkMessage from '@/common/bkmagic';
import SelectExtension from '@/components/select-extension.vue';
import $i18n from '@/i18n/i18n-setup';
import $router from '@/router';
import $store from '@/store';
import NodeManArea from '@/views/cluster-manage/add/components/nodeman-area.vue';
import useCloud, { ICloudAccount } from '@/views/cluster-manage/use-cloud';

const cloudId: CloudID = 'zenlayer';
const { cloudAccounts, clusterConnect } = useCloud();

const curProject = computed(() => $store.state.curProject);
const user = computed(() => $store.state.user);

const formRef = ref<any>();
const formData = ref({
  clusterName: '',
  description: '',
  accountID: '',
  region: '',
  cloudID: '',
  isExtranet: 'false',
  area: {
    bkCloudID: 0,
  },
});

const requiredRule = {
  required: true,
  message: $i18n.t('generic.validate.required'),
  trigger: 'blur',
};
const formRules = ref({
  clusterName: [requiredRule],
  accountID: [requiredRule],
  region: [requiredRule],
  cloudID: [requiredRule],
  isExtranet: [requiredRule],
  'area.bkCloudID': [requiredRule],
});

// 云凭证
const accountLoading = ref(false);
const accountList = ref<ICloudAccount[]>([]);
const webAnnotations = ref<{ perms: Record<string, any> }>({ perms: {} });
const handleGetAccountsList = async () => {
  accountLoading.value = true;
  const res = await cloudAccounts(cloudId);
  accountList.value = res?.data || [];
  webAnnotations.value = res?.web_annotations || { perms: {} };
  accountLoading.value = false;
};
const cloudTokenLink = computed(() => {
  const { href } = $router.resolve({ name: 'zenlayerCloud' });
  return href;
});

// 区域列表
const regionList = ref<Array<{ region: string; regionName: string }>>([]);
const regionLoading = ref(false);
const getRegionList = async () => {
  const { accountID } = formData.value;
  if (!accountID) return;

  regionLoading.value = true;
  const data = await cloudRegionByAccount({
    $cloudId: cloudId,
    accountID,
  }).catch(() => []);
  if (accountID === formData.value.accountID) {
    regionList.value = data || [];
  }
  regionLoading.value = false;
};

// 集群列表
const clusterList = ref<Array<{ clusterID: string; clusterName: string }>>([]);
const clusterLoading = ref(false);
const handleGetClusterList = async () => {
  const { accountID, region } = formData.value;
  if (!accountID || !region) return;

  clusterLoading.value = true;
  const data = await cloudClusterList({
    $cloudId: cloudId,
    accountID,
    region,
  }).catch(() => []);
  if (accountID === formData.value.accountID && region === formData.value.region) {
    clusterList.value = data || [];
  }
  clusterLoading.value = false;
};

watch(() => formData.value.accountID, () => {
  regionList.value = [];
  clusterList.value = [];
  formData.value.region = '';
  formData.value.cloudID = '';
  getRegionList();
});

watch(() => formData.value.region, () => {
  clusterList.value = [];
  formData.value.cloudID = '';
  handleGetClusterList();
});

// 导入连通性测试
const isValidate = ref(false);
const validateErrMsg = ref('');
const testing = ref(false);
let selectionVersion = 0;

watch(
  [
    () => formData.value.accountID,
    () => formData.value.region,
    () => formData.value.cloudID,
    () => formData.value.isExtranet,
  ],
  () => {
    selectionVersion += 1;
    isValidate.value = false;
    validateErrMsg.value = '';
  },
);

const testClusterImport = async () => {
  if (!formData.value.accountID || !formData.value.region || !formData.value.cloudID) return;
  testing.value = true;
  const testedVersion = selectionVersion;
  const errMsg = await clusterConnect({
    $cloudId: cloudId,
    $clusterID: formData.value.cloudID,
    isExtranet: formData.value.isExtranet === 'true',
    accountID: formData.value.accountID,
    region: formData.value.region,
  });
  if (testedVersion === selectionVersion) {
    validateErrMsg.value = errMsg;
    isValidate.value = !errMsg;
    if (isValidate.value) {
      $bkMessage({
        theme: 'success',
        message: $i18n.t('generic.msg.success.test'),
      });
    }
  }
  testing.value = false;
};

// 集群导入
const importLoading = ref(false);
const handleImport = async () => {
  const validate = await formRef.value.validate().catch(() => false);
  if (!validate) return;

  importLoading.value = true;
  const params = {
    clusterName: formData.value.clusterName,
    description: formData.value.description,
    projectID: curProject.value.projectID,
    businessID: String(curProject.value.businessID),
    provider: cloudId,
    region: formData.value.region,
    environment: 'prod',
    engineType: 'k8s',
    isExclusive: true,
    clusterType: 'single',
    manageType: 'MANAGED_CLUSTER',
    clusterCategory: 'importer',
    creator: user.value.username,
    cloudMode: {
      cloudID: formData.value.cloudID,
      kubeConfig: '',
      inter: formData.value.isExtranet === 'false',
    },
    networkType: 'underlay',
    accountID: formData.value.accountID,
    area: formData.value.area,
  };
  const result = await importCluster(params).then(() => true)
    .catch(() => false);
  importLoading.value = false;
  if (result) {
    $bkMessage({
      theme: 'success',
      message: $i18n.t('generic.msg.success.import'),
    });
    $router.push({ name: 'clusterMain' });
  }
};

// 取消
const handleCancel = () => {
  $router.back();
};

onBeforeMount(() => {
  handleGetAccountsList();
});
</script>
<style lang="postcss" scoped>
>>> .badge-icon {
  .bk-badge.bk-danger {
    background-color: #ff5656 !important;
  }
  .bk-badge.bk-success {
    background-color: #2dcb56 !important;
  }
  .bk-icon {
    color: #fff;
  }
  .bk-badge {
    min-width: 14px !important;
    height: 14px !important;
  }
}
</style>
