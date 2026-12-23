<template>
  <bk-form
    :model="basicInfo"
    :rules="basicInfoRules"
    ref="formRef"
    class="k8s-form grid grid-cols-2 grid-rows-1 gap-[16px] pb-[24px]">
    <DescList size="middle" :title="$t('cluster.create.label.clusterInfo')">
      <bk-form-item :label="$t('cluster.create.label.kubernetesProvider')">
        {{ $t('provider.zenlayer') }}
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.create.label.cloudToken')"
        property="cloudAccountID"
        error-display-type="normal"
        required>
        <bk-select
          :loading="accountLoading"
          :clearable="false"
          searchable
          v-model="basicInfo.cloudAccountID">
          <bk-option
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
        </bk-select>
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.labels.name')"
        property="clusterName"
        error-display-type="normal"
        required>
        <bk-input
          :maxlength="63"
          v-model.trim="basicInfo.clusterName"
          :placeholder="$t('createZenlayerCloud.placeholder.clusterName')" />
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.create.label.clusterVersion')"
        property="clusterBasicSettings.version"
        error-display-type="normal"
        required>
        <bk-select
          :loading="versionLoading"
          :clearable="false"
          :disabled="!basicInfo.region"
          searchable
          class="max-w-[calc(50%-46px)]"
          v-model="basicInfo.clusterBasicSettings.version"
          :placeholder="$t('createZenlayerCloud.placeholder.version')">
          <bk-option
            v-for="item in versionList"
            :key="item.version"
            :id="item.version"
            :name="item.version" />
        </bk-select>
      </bk-form-item>
      <bk-form-item
        :label="$t('k8s.label')"
        property="clusterBasicSettings.clusterTags"
        error-display-type="normal">
        <KeyValue
          v-model="basicInfo.clusterBasicSettings.clusterTags"
          :key-rules="[
            {
              message: $t('generic.validate.label'),
              validator: LABEL_KEY_REGEXP,
            }
          ]"
          :value-rules="[
            {
              message: $t('generic.validate.label'),
              validator: LABEL_KEY_REGEXP,
            }
          ]" />
      </bk-form-item>
      <bk-form-item
        :label="$t('cluster.create.label.desc1')"
        property="description"
        error-display-type="normal">
        <bk-input :maxlength="100" type="textarea" v-model="basicInfo.description" />
      </bk-form-item>
    </DescList>
    <div>
      <DescList size="middle" :title="$t('cluster.labels.env')">
        <bk-form-item
          :label="$t('cluster.create.label.region')"
          property="region"
          error-display-type="normal"
          required>
          <!-- 公共 Region 组件会过滤 regionState === 'AVAILABLE'，Zenlayer 后端未返回该字段，故局部实现 -->
          <bk-select
            :loading="regionLoading"
            :clearable="false"
            searchable
            v-model="basicInfo.region">
            <bk-option
              v-for="item in regionList"
              :key="item.region"
              :id="item.region"
              :name="item.regionName" />
          </bk-select>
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
      </DescList>
    </div>
    <div class="flex items-center h-[48px] bg-[#FAFBFD] px-[24px] fixed bottom-0 left-0 w-full bcs-border-top">
      <bk-button theme="primary" class="ml10" @click="handleNextStep">{{ $t('generic.button.next') }}</bk-button>
      <bk-button class="ml10" @click="handleCancel">{{ $t('generic.button.cancel') }}</bk-button>
    </div>
  </bk-form>
</template>
<script lang="ts" setup>
import { computed, onBeforeMount, PropType, ref, watch } from 'vue';

import {
  cloudKubernetesVersions,
  cloudRegionByAccount,
} from '@/api/modules/cluster-manager';
import { LABEL_KEY_REGEXP } from '@/common/constant';
import DescList from '@/components/desc-list.vue';
import SelectExtension from '@/components/select-extension.vue';
import { useFocusOnErrorField } from '@/composables/use-focus-on-error-field';
import $i18n from '@/i18n/i18n-setup';
import $router from '@/router';
import $store from '@/store';
import NodeManArea from '@/views/cluster-manage/add/components/nodeman-area.vue';
import KeyValue from '@/views/cluster-manage/components/key-value.vue';
import useCloud, { ICloudAccount } from '@/views/cluster-manage/use-cloud';

const props = defineProps({
  cloudID: {
    type: String as PropType<CloudID>,
    default: 'zenlayer',
  },
});

const emits = defineEmits(['next', 'cancel', 'region-change']);

const { cloudAccounts } = useCloud();
const curProject = computed(() => $store.state.curProject);
const user = computed(() => $store.state.user);

interface IBasicInfo {
  clusterName: string;
  cloudAccountID: string;
  region: string;
  environment: string;
  description: string;
  clusterBasicSettings: {
    version: string;
    clusterTags: Record<string, string>;
    area: {
      bkCloudID: number;
    };
  };
}

const formRef = ref<any>();
const basicInfo = ref<IBasicInfo>({
  clusterName: '',
  cloudAccountID: '',
  region: '',
  environment: 'prod',
  description: '',
  clusterBasicSettings: {
    version: '',
    clusterTags: {},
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
  environment: [requiredRule],
  'clusterBasicSettings.version': [requiredRule],
  'clusterBasicSettings.area.bkCloudID': [requiredRule],
  'clusterBasicSettings.clusterTags': [
    {
      message: $i18n.t('generic.validate.label'),
      trigger: 'custom',
      validator: () => {
        const tags = basicInfo.value.clusterBasicSettings.clusterTags || {};
        const rule = new RegExp(LABEL_KEY_REGEXP);
        return Object.keys(tags).every(key => rule.test(key) && rule.test(tags[key]));
      },
    },
  ],
});

// 云凭证
const accountLoading = ref(false);
const accountList = ref<ICloudAccount[]>([]);
const webAnnotations = ref<{ perms: Record<string, any> }>({ perms: {} });
const handleGetAccountsList = async () => {
  accountLoading.value = true;
  const res = await cloudAccounts(props.cloudID);
  accountList.value = res?.data || [];
  webAnnotations.value = res?.web_annotations || { perms: {} };
  accountLoading.value = false;
};
const cloudTokenLink = computed(() => {
  const { href } = $router.resolve({ name: 'zenlayerCloud' });
  return href;
});

// 可创建 Kubernetes 版本（按地域动态查询，带防串序保护）
interface IK8sVersionItem {
  version: string;
  creatable: boolean;
}

const versionLoading = ref(false);
const versionList = ref<IK8sVersionItem[]>([]);
let versionReqSeq = 0;

const handleGetVersions = async () => {
  const { cloudAccountID, region } = basicInfo.value;
  versionReqSeq += 1;
  const reqVersion = versionReqSeq;
  versionList.value = [];
  basicInfo.value.clusterBasicSettings.version = '';
  if (!cloudAccountID || !region) {
    versionLoading.value = false;
    return;
  }

  versionLoading.value = true;
  const versions = await cloudKubernetesVersions({
    $cloudId: props.cloudID,
    accountID: cloudAccountID,
    region,
  }).catch(() => []);
  if (reqVersion !== versionReqSeq) return;

  versionList.value = versions || [];
  if (versionList.value.length > 0) {
    basicInfo.value.clusterBasicSettings.version = versionList.value[0].version;
  }
  versionLoading.value = false;
};

// 地域列表（带防串序保护）
const regionLoading = ref(false);
const regionList = ref<Array<{ region: string; regionName: string }>>([]);
let regionReqSeq = 0;

const handleGetRegionList = async () => {
  const { cloudAccountID } = basicInfo.value;
  regionReqSeq += 1;
  const reqVersion = regionReqSeq;
  if (!cloudAccountID) {
    regionLoading.value = false;
    return;
  }
  regionLoading.value = true;
  const data = await cloudRegionByAccount({
    $cloudId: props.cloudID,
    accountID: cloudAccountID,
  }).catch(() => []);
  if (reqVersion !== regionReqSeq) return;

  regionList.value = data || [];
  regionLoading.value = false;
};

watch(() => basicInfo.value.cloudAccountID, () => {
  regionList.value = [];
  basicInfo.value.region = '';
  versionList.value = [];
  basicInfo.value.clusterBasicSettings.version = '';
  emits('region-change', { region: '', regionName: '' });
  handleGetRegionList();
});

watch(() => basicInfo.value.region, (region) => {
  const item = regionList.value.find(r => r.region === region);
  emits('region-change', { region, regionName: item?.regionName || region || '' });
  handleGetVersions();
});

const validate = async () => {
  const result = await formRef.value?.validate().catch(() => false);
  return !!result;
};

const { focusOnErrorField } = useFocusOnErrorField();
const handleNextStep = async () => {
  const result = await validate();
  if (!result) {
    focusOnErrorField();
    return;
  }
  emits('next', {
    ...basicInfo.value,
    clusterBasicSettings: {
      ...basicInfo.value.clusterBasicSettings,
      clusterTags: { ...(basicInfo.value.clusterBasicSettings.clusterTags || {}) },
    },
    provider: props.cloudID,
  });
};

const handleCancel = () => {
  emits('cancel');
};

onBeforeMount(() => {
  handleGetAccountsList();
});

defineExpose({
  validate,
});
</script>
