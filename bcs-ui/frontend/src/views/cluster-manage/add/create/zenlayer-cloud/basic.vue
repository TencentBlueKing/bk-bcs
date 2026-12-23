<template>
  <bk-form
    :model="basicInfo"
    :rules="basicInfoRules"
    ref="formRef"
    class="k8s-form grid grid-cols-2 grid-rows-1 gap-[16px]">
    <div>
      <bk-form-item
        :label="$t('cluster.labels.name')"
        property="clusterName"
        error-display-type="normal"
        required>
        <bcs-input
          :maxlength="63"
          v-model.trim="basicInfo.clusterName"
          :placeholder="$t('createZenlayerCloud.placeholder.clusterName')" />
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.create.label.cloudToken')"
        property="cloudAccountID"
        error-display-type="normal"
        required>
        <bcs-select
          :loading="accountLoading"
          :clearable="false"
          searchable
          v-model="basicInfo.cloudAccountID">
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
            }" />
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
          v-model="basicInfo.region">
          <bcs-option
            v-for="item in regionList"
            :key="item.region"
            :id="item.region"
            :name="item.regionName" />
        </bcs-select>
      </bk-form-item>
      <bk-form-item
        :label="$t('createZenlayerCloud.label.clusterSpec')"
        property="clusterBasicSettings.clusterLevel"
        error-display-type="normal"
        required>
        <bcs-input
          :maxlength="128"
          v-model.trim="basicInfo.clusterBasicSettings.clusterLevel"
          :placeholder="$t('createZenlayerCloud.placeholder.clusterSpec')" />
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.create.label.clusterVersion')"
        property="clusterBasicSettings.version"
        error-display-type="normal"
        required>
        <bcs-select
          :loading="templateLoading"
          :clearable="false"
          searchable
          allow-create
          v-model="basicInfo.clusterBasicSettings.version"
          :placeholder="$t('createZenlayerCloud.placeholder.version')">
          <bcs-option
            v-for="ver in versionList"
            :key="ver"
            :id="ver"
            :name="ver" />
        </bcs-select>
      </bk-form-item>
      <bk-form-item
        :label="$t('importZenlayerCloud.label.nodemanArea')"
        property="clusterBasicSettings.area.bkCloudID"
        error-display-type="normal"
        required>
        <NodeManArea v-model="basicInfo.clusterBasicSettings.area.bkCloudID" />
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.labels.env')"
        property="environment"
        error-display-type="normal"
        required>
        <bk-radio-group v-model="basicInfo.environment">
          <bk-radio value="debug">{{ $t('cluster.env.debug') }}</bk-radio>
          <bk-radio value="prod">{{ $t('cluster.env.prod') }}</bk-radio>
        </bk-radio-group>
      </bk-form-item>
      <bk-form-item :label="$t('cluster.create.label.desc1')" property="description" error-display-type="normal">
        <bcs-input :maxlength="100" type="textarea" v-model="basicInfo.description" />
      </bk-form-item>
      <bk-form-item class="mt-[32px]">
        <bk-button theme="primary" @click="handleNextStep">{{ $t('generic.button.next') }}</bk-button>
        <bk-button class="ml-[10px]" @click="handleCancel">{{ $t('generic.button.cancel') }}</bk-button>
      </bk-form-item>
    </div>
  </bk-form>
</template>
<script lang="ts" setup>
import { computed, onBeforeMount, ref, watch } from 'vue';

import { cloudDetail, cloudRegionByAccount } from '@/api/modules/cluster-manager';
import SelectExtension from '@/components/select-extension.vue';
import $i18n from '@/i18n/i18n-setup';
import $router from '@/router';
import $store from '@/store';
import NodeManArea from '@/views/cluster-manage/add/components/nodeman-area.vue';
import useCloud, { ICloudAccount } from '@/views/cluster-manage/use-cloud';

const props = defineProps({
  cloudID: {
    type: String,
    default: 'zenlayer',
  },
});

const emits = defineEmits(['next', 'cancel']);

const { cloudAccounts } = useCloud();
const curProject = computed(() => $store.state.curProject);
const user = computed(() => $store.state.user);

const formRef = ref<any>();
const basicInfo = ref({
  clusterName: '',
  cloudAccountID: '',
  region: '',
  environment: 'prod',
  description: '',
  clusterBasicSettings: {
    clusterLevel: '',
    version: '',
    area: {
      bkCloudID: 0,
    },
  },
});

const requiredRule = {
  required: true,
  message: $i18n.t('generic.validate.required'),
  trigger: 'blur',
};

const basicInfoRules = ref({
  clusterName: [
    requiredRule,
    {
      validator: (val: string) => val.length >= 1 && val.length <= 63 && !val.startsWith('-'),
      message: $i18n.t('createZenlayerCloud.validate.clusterName'),
      trigger: 'blur',
    },
  ],
  cloudAccountID: [requiredRule],
  region: [requiredRule],
  'clusterBasicSettings.clusterLevel': [requiredRule],
  'clusterBasicSettings.version': [requiredRule],
  'clusterBasicSettings.area.bkCloudID': [requiredRule],
});

// 云凭证
const accountLoading = ref(false);
const accountList = ref<ICloudAccount[]>([]);
const webAnnotations = ref<{ perms: Record<string, any> }>({ perms: {} });
const handleGetAccountsList = async () => {
  accountLoading.value = true;
  const res = await cloudAccounts(props.cloudID as CloudID);
  accountList.value = res?.data || [];
  webAnnotations.value = res?.web_annotations || { perms: {} };
  accountLoading.value = false;
};
const cloudTokenLink = computed(() => {
  const { href } = $router.resolve({ name: 'zenlayerCloud' });
  return href;
});

// 云模板详情（可用 K8s 版本）
const templateLoading = ref(false);
const versionList = ref<string[]>([]);
const handleGetCloudDetail = async () => {
  templateLoading.value = true;
  const detail = await cloudDetail({ $cloudId: props.cloudID }).catch(() => null);
  versionList.value = detail?.clusterManagement?.availableVersion || [];
  if (!basicInfo.value.clusterBasicSettings.version && versionList.value.length > 0) {
    [basicInfo.value.clusterBasicSettings.version] = versionList.value;
  }
  templateLoading.value = false;
};

// 区域列表
const regionLoading = ref(false);
const regionList = ref<Array<{ region: string; regionName: string }>>([]);
const handleGetRegionList = async () => {
  const { cloudAccountID } = basicInfo.value;
  if (!cloudAccountID) return;
  regionLoading.value = true;
  const data = await cloudRegionByAccount({
    $cloudId: props.cloudID,
    accountID: cloudAccountID,
  }).catch(() => []);
  if (cloudAccountID === basicInfo.value.cloudAccountID) {
    regionList.value = data || [];
  }
  regionLoading.value = false;
};

watch(() => basicInfo.value.cloudAccountID, () => {
  regionList.value = [];
  basicInfo.value.region = '';
  handleGetRegionList();
});

const validate = async () => {
  const result = await formRef.value?.validate().catch(() => false);
  return !!result;
};

const handleNextStep = async () => {
  const result = await validate();
  if (!result) return;
  emits('next', {
    ...basicInfo.value,
    provider: props.cloudID,
  });
};

const handleCancel = () => {
  emits('cancel');
};

onBeforeMount(() => {
  handleGetAccountsList();
  handleGetCloudDetail();
});

defineExpose({
  validate,
});
</script>
