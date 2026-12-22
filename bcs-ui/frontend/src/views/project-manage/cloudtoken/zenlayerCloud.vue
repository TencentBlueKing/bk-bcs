<template>
  <div class="p-5">
    <div class="flex items-center justify-between">
      <bk-button
        theme="primary"
        v-authority="{
          actionId: 'cloud_account_create',
          resourceName: curProject.project_name,
          permCtx: {
            resource_type: 'project',
            project_id: curProject.project_id,
            operator: user.username
          }
        }"
        icon="plus"
        @click="showDialog = true">
        {{$t('projects.cloudToken.add')}}
      </bk-button>
      <bk-input
        class="w-[400px]"
        :placeholder="$t('projects.cloudToken.search')"
        right-icon="bk-icon icon-search"
        clearable
        v-model="searchValue">
      </bk-input>
    </div>
    <bcs-table
      class="mt20"
      :data="curPageData"
      :pagination="pagination"
      v-bkloading="{ isLoading: loading }"
      @page-change="pageChange"
      @page-limit-change="pageSizeChange">
      <bcs-table-column label="ID" width="220" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.account.accountID }}
        </template>
      </bcs-table-column>
      <bcs-table-column :label="$t('generic.label.name')" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.account.accountName }}
        </template>
      </bcs-table-column>
      <bcs-table-column :label="$t('cluster.create.label.desc')" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.account.desc || '--' }}
        </template>
      </bcs-table-column>
      <bcs-table-column label="AccessKey ID" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.account.account.secretID }}
        </template>
      </bcs-table-column>
      <bcs-table-column :label="$t('projects.cloudToken.cluster')" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.clusters?.join(',') || '--' }}
        </template>
      </bcs-table-column>
      <bcs-table-column :label="$t('cluster.labels.createdAt')" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.account.updateTime ? formatTimeWithTimezone(row.account.updateTime) : '--' }}
        </template>
      </bcs-table-column>
      <bcs-table-column :label="$t('generic.label.action')" width="100">
        <template #default="{ row }">
          <bk-button
            text
            v-authority="{
              clickable: perms[row.account.accountID]?.cloud_account_manage,
              actionId: 'cloud_account_manage',
              resourceName: row.account.accountName,
              disablePerms: true,
              permCtx: {
                project_id: row.account.projectID,
                account_id: row.account.accountID,
                operator: user.username
              }
            }"
            @click="handleDeleteAccount(row)">{{$t('generic.button.delete')}}</bk-button>
        </template>
      </bcs-table-column>
      <template #empty>
        <BcsEmptyTableStatus :type="searchValue ? 'search-empty' : 'empty'" @clear="searchValue = ''" />
      </template>
    </bcs-table>
    <bcs-dialog
      v-model="showDialog"
      theme="primary"
      :mask-close="false"
      header-position="left"
      width="600"
      :title="$t('projects.cloudToken.add')">
      <bk-form :label-width="140" :model="account" :rules="formRules" ref="formRef">
        <bk-form-item :label="$t('generic.label.name')" property="accountName" error-display-type="normal" required>
          <bk-input :maxlength="64" v-model="account.accountName"></bk-input>
        </bk-form-item>
        <bk-form-item :label="$t('cluster.create.label.desc')">
          <bk-input :maxlength="256" type="textarea" v-model="account.desc"></bk-input>
        </bk-form-item>
        <bk-form-item label="AccessKey ID" property="account.secretID" error-display-type="normal" required>
          <bk-input :maxlength="256" v-model="account.account.secretID"></bk-input>
        </bk-form-item>
        <bk-form-item
          label="AccessKey Secret"
          property="account.secretKey"
          error-display-type="normal"
          required>
          <bk-input type="password" :maxlength="256" v-model="account.account.secretKey"></bk-input>
        </bk-form-item>
      </bk-form>
      <template #footer>
        <div>
          <bk-button
            theme="primary"
            :loading="validating"
            :outline="isValidate"
            :icon="isValidate ? 'check-1' : ''"
            @click="handleValidate">
            {{ $t('generic.button.validate') }}
          </bk-button>
          <bk-button
            theme="primary"
            :loading="createLoading"
            :disabled="!isValidate"
            @click="handleCreateAccount"
            ext-cls="ml-[10px]">
            {{ $t('generic.button.confirm') }}
          </bk-button>
          <bk-button @click="showDialog = false">{{ $t('generic.button.cancel') }}</bk-button>
        </div>
      </template>
    </bcs-dialog>
  </div>
</template>
<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';

import $bkMessage from '@/common/bkmagic';
import { formatTimeWithTimezone } from '@/common/util';
import $bkInfo from '@/components/bk-magic-2.0/bk-info';
import usePage from '@/composables/use-page';
import useTableSearch from '@/composables/use-search';
import $i18n from '@/i18n/i18n-setup';
import $store from '@/store';
import useCloud from '@/views/cluster-manage/use-cloud';

const cloudID = 'zenlayer';
const curProject = computed(() => $store.state.curProject);
const user = computed(() => $store.state.user);
const loading = ref(false);
const data = ref([]);
const perms = ref({});
const keys = ref(['account.accountName', 'account.account.secretID', 'clusters']);
const { tableDataMatchSearch, searchValue } = useTableSearch(data, keys);
const { pageChange, pageSizeChange, curPageData, pagination } = usePage(tableDataMatchSearch);

const handleGetCloud = async () => {
  loading.value = true;
  const res = await $store.dispatch('clustermanager/cloudAccounts', {
    $cloudId: cloudID,
    projectID: curProject.value.project_id,
    operator: user.value.username,
  });
  data.value = res.data || [];
  perms.value = res.web_annotations?.perms || {};
  loading.value = false;
};

const handleDeleteAccount = ({ account }) => {
  $bkInfo({
    type: 'warning',
    clsName: 'custom-info-confirm',
    subTitle: account.accountID,
    title: $i18n.t('projects.cloudToken.delete'),
    defaultInfo: true,
    confirmFn: async () => {
      const result = await $store.dispatch('clustermanager/deleteCloudAccounts', {
        $cloudId: cloudID,
        $accountID: account.accountID,
      });
      if (!result) return;

      $bkMessage({ theme: 'success', message: $i18n.t('generic.msg.success.delete') });
      await handleGetCloud();
    },
  });
};

const showDialog = ref(false);
const formRef = ref<any>();
const createLoading = ref(false);
const newAccount = () => ({
  accountName: '',
  desc: '',
  account: { secretID: '', secretKey: '' },
});
const account = ref(newAccount());
const required = { required: true, message: $i18n.t('generic.validate.required'), trigger: 'blur' };
const formRules = {
  accountName: [
    required,
    {
      message: $i18n.t('projects.cloudToken.nameRegex'),
      trigger: 'blur',
      validator: (val: string) => /^[0-9a-zA-Z-]+$/.test(val),
    },
  ],
  'account.secretID': [required],
  'account.secretKey': [required],
};

const { validateCloudAccounts } = useCloud();
const validating = ref(false);
const isValidate = ref(false);
watch(showDialog, (visible) => {
  if (!visible) account.value = newAccount();
});
watch(() => account.value.account, () => {
  isValidate.value = false;
}, { deep: true });

const handleValidate = async () => {
  const valid = await formRef.value?.validate().catch(() => false);
  if (!valid) return;

  validating.value = true;
  isValidate.value = false;
  const credentials = account.value.account;
  const { secretID, secretKey } = credentials;
  const errMsg = await validateCloudAccounts({ $cloudId: cloudID, account: { secretID, secretKey } });
  validating.value = false;
  if (errMsg || !showDialog.value || credentials !== account.value.account
    || secretID !== credentials.secretID || secretKey !== credentials.secretKey) return;

  isValidate.value = true;
  $bkMessage({ theme: 'success', message: $i18n.t('projects.cloudToken.validateSuccess') });
};

const handleCreateAccount = async () => {
  const valid = await formRef.value?.validate().catch(() => false);
  if (!valid || !isValidate.value) return;

  createLoading.value = true;
  const result = await $store.dispatch('clustermanager/createCloudAccounts', {
    $cloudId: cloudID,
    ...account.value,
    enable: true,
    creator: user.value.username,
    projectID: curProject.value.project_id,
  });
  createLoading.value = false;
  if (!result) return;

  showDialog.value = false;
  $bkMessage({ theme: 'success', message: $i18n.t('generic.msg.success.create') });
  handleGetCloud();
};

onMounted(handleGetCloud);
</script>
<style lang="postcss" scoped>
/deep/ .bk-form-content .form-error-tip {
    text-align: left;
}
</style>
