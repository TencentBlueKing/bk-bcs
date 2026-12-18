<template>
  <div class="flex items-start justify-center py-[24px] overflow-auto">
    <div class="shadow bg-[#fff] px-[24px] py-[16px] pb-[32px] min-w-[800px]">
      <div class="text-[14px] font-bold mb-[24px]">{{ title }}</div>
      <section class="create-import-cluster">
        <BkForm
          :label-width="150"
          :model="importClusterInfo"
          :rules="formRules"
          class="import-form max-w-[640px]"
          ref="importFormRef">
          <BkFormItem :label="$t('cluster.labels.name')" property="clusterName" error-display-type="normal" required>
            <bk-input class="w640" :maxlength="64" v-model="importClusterInfo.clusterName"></bk-input>
          </BkFormItem>
          <!-- <BkFormItem :label="$t('cluster.create.label.importType')">
            <bk-radio-group class="btn-group" v-model="importClusterInfo.importType">
              <bk-radio class="btn-group-first" value="kubeconfig">kubeconfig</bk-radio>
              <bk-radio value="provider">{{$t('cluster.create.label.provider')}}</bk-radio>
            </bk-radio-group>
          </BkFormItem> -->
          <BkFormItem :label="$t('cluster.labels.env')" required v-if="$INTERNAL">
            <bk-radio-group class="btn-group" v-model="importClusterInfo.environment">
              <bk-radio class="btn-group-first" value="debug">
                {{ $t('cluster.env.debug') }}
              </bk-radio>
              <bk-radio value="prod">
                {{ $t('cluster.env.prod') }}
              </bk-radio>
            </bk-radio-group>
          </BkFormItem>
          <BkFormItem :label="$t('cluster.create.label.desc1')">
            <bcs-input
              :maxlength="100"
              class="w640 max-w-[640px]"
              v-model="importClusterInfo.description"
              type="textarea">
            </bcs-input>
          </BkFormItem>
          <template v-if="isProviderImport">
            <!-- <BkFormItem
              :label="$t('cluster.create.label.provider')"
              property="provider"
              error-display-type="normal"
              required>
              <bcs-select
                :loading="templateLoading"
                class="w640"
                v-model="importClusterInfo.provider"
                :clearable="false">
                <bcs-option
                  v-for="item in availableTemplateList"
                  :key="item.cloudID"
                  :id="item.cloudID"
                  :name="item.name">
                </bcs-option>
              </bcs-select>
            </BkFormItem> -->
            <BkFormItem
              :label="$t('cluster.create.label.cloudToken')"
              property="accountID"
              error-display-type="normal"
              required>
              <div style="display: flex;">
                <bcs-select
                  :loading="accountsLoading"
                  class="w640"
                  :clearable="false"
                  searchable
                  v-model="importClusterInfo.accountID">
                  <bcs-option
                    v-for="item in accountsList"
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
                        project_id: item.account.projectID,
                        account_id: item.account.accountID,
                        operator: user.username
                      }
                    }">
                  </bcs-option>
                  <template slot="extension">
                    <div class="extension-item" style="cursor: pointer" @click="handleGotoCloudToken">
                      <i class="bk-icon icon-plus-circle"></i>
                      <span>{{ $t('cluster.create.button.createCloudToken') }}</span>
                    </div>
                  </template>
                </bcs-select>
                <span
                  class="refresh ml10"
                  v-bk-tooltips="$t('generic.button.refresh')"
                  @click="handleGetCloudAccounts">
                  <i class="bcs-icon bcs-icon-reset"></i>
                </span>
              </div>
            </BkFormItem>
            <BkFormItem
              :label="$t('cluster.create.label.region')" property="region" error-display-type="normal" required>
              <bcs-select
                :loading="regionLoading"
                class="w640"
                searchable
                :clearable="false"
                v-model="importClusterInfo.region">
                <bcs-option
                  v-for="item in regionList"
                  :key="item.region"
                  :id="item.region"
                  :name="item.regionName">
                </bcs-option>
              </bcs-select>
            </BkFormItem>
            <BkFormItem
              :label="$t('cluster.labels.cloudClusterID')"
              property="cloudID"
              error-display-type="normal"
              required>
              <bcs-select
                class="w640" searchable
                :clearable="false"
                :loading="clusterLoading"
                v-model="importClusterInfo.cloudID">
                <bcs-option
                  v-for="item in clusterList"
                  :key="item.clusterID"
                  :id="item.clusterID"
                  :name="item.clusterName">
                </bcs-option>
              </bcs-select>
            </BkFormItem>
            <BkFormItem
              :label="$t('cluster.create.label.network.text')"
              property="isExtranet"
              error-display-type="normal"
              required>
              <bcs-select :clearable="false" class="w640" v-model="importClusterInfo.isExtranet">
                <bcs-option id="false" :name="$t('cluster.create.label.network.intranet')"></bcs-option>
                <bcs-option id="true" :name="$t('cluster.create.label.network.extranet')"></bcs-option>
              </bcs-select>
            </BkFormItem>
            <bk-form-item
              :label="$t('importGoogleCloud.label.nodemanArea')"
              property="area.bkCloudID"
              error-display-type="normal"
              required>
              <NodeManArea class="w640" v-model="importClusterInfo.area.bkCloudID" />
            </bk-form-item>
          </template>
          <BkFormItem
            :label="$t('cluster.create.label.kubeConfig')"
            property="yaml"
            error-display-type="normal"
            required
            v-else>
            <bk-button class="mb10">
              <input
                class="file-input"
                accept="*"
                type="file"
                @change="handleFileChange">
              {{$t('cluster.create.button.fileImport')}}
            </bk-button>
            <CodeEditor
              class="cube-config"
              lang="yaml"
              width="100%"
              :height="480"
              :options="{ lineNumbers: 'off' }"
              ref="codeEditorRef"
              v-model="importClusterInfo.yaml"
            ></CodeEditor>
          </BkFormItem>
          <BkFormItem class="mt32">
            <bk-button
              theme="primary"
              class="mr-[5px]"
              :loading="testLoading"
              :disabled="isProviderImport
                ? !importClusterInfo.cloudID
                : !importClusterInfo.yaml"
              @click="handleTest">{{$t('cluster.create.button.textKubeConfig')}}</bk-button>
            <span
              v-bk-tooltips="{
                content: $t('cluster.create.validate.emptyKubeConfig'),
                disabled: isTestSuccess
              }">
              <bk-button
                class="btn"
                theme="primary"
                :loading="loading"
                :disabled="!isTestSuccess"
                @click="handleImport"
              >{{$t('generic.button.import')}}</bk-button>
            </span>
            <bk-button
              class="btn ml5"
              @click="handleCancel"
            >{{$t('generic.button.cancel')}}</bk-button>
          </BkFormItem>
        </BkForm>
      </section>
    </div>
  </div>
</template>
<script lang="ts">
import BkForm from 'bk-magic-vue/lib/form';
import BkFormItem from 'bk-magic-vue/lib/form-item';
import { computed, defineComponent, onMounted, ref, watch } from 'vue';

import { cloudConnect } from '@/api/modules/cluster-manager';
import $bkMessage from '@/common/bkmagic';
import CodeEditor from '@/components/monaco-editor/new-editor.vue';
import useFormLabel from '@/composables/use-form-label';
import $i18n from '@/i18n/i18n-setup';
import $router from '@/router';
import $store from '@/store';
import NodeManArea from '@/views/cluster-manage/add/components/nodeman-area.vue';

export default defineComponent({
  name: 'ImportCluster',
  components: {
    CodeEditor,
    BkForm,
    BkFormItem,
    NodeManArea,
  },
  props: {
    importType: {
      type: String,
      default: 'kubeconfig',
    },
  },
  setup(props) {
    const isAlicloud = props.importType === 'alicloud';
    const isProviderImport = props.importType !== 'kubeconfig';
    const providerMap: Record<string, CloudID> = {
      kubeconfig: 'bluekingCloud',
      provider: 'tencentPublicCloud',
      alicloud: 'alicloud',
    };
    const provider = providerMap[props.importType] || 'bluekingCloud';

    const importClusterInfo = ref({
      importType: props.importType,
      clusterName: '',
      environment: 'prod',
      description: '',
      yaml: '',
      // provider: '',
      region: '',
      accountID: '',
      cloudID: '',
      isExtranet: 'false',
      area: {
        bkCloudID: 0,
      },
    });
    const isTestSuccess = ref(false);
    const testLoading = ref(false);
    const loading = ref(false);
    const importFormRef = ref<any>(null);
    const formRules = ref({
      // provider: [
      //   {
      //     required: true,
      //     message: $i18n.t('generic.validate.required'),
      //     trigger: 'blur',
      //   },
      // ],
      yaml: [
        {
          required: true,
          message: $i18n.t('generic.validate.required'),
          trigger: 'blur',
        },
      ],
      clusterName: [
        {
          required: true,
          message: $i18n.t('generic.validate.required'),
          trigger: 'blur',
        },
      ],
      region: [
        {
          required: true,
          message: $i18n.t('generic.validate.required'),
          trigger: 'blur',
        },
      ],
      accountID: [
        {
          required: true,
          message: $i18n.t('generic.validate.required'),
          trigger: 'blur',
        },
      ],
      cloudID: [
        {
          required: true,
          message: $i18n.t('generic.validate.required'),
          trigger: 'blur',
        },
      ],
    });

    const title = computed(() => {
      if (props.importType === 'kubeconfig') {
        return $i18n.t('cluster.create.label.title');
      }
      if (isAlicloud) {
        return $i18n.t('importAlicloud.title');
      }
      return $i18n.t('importTencentCloud.title');
    });

    // 导入文件
    const codeEditorRef = ref<any>(null);
    const handleFileChange = (event) => {
      const [file] = event.target.files;
      if (!file) return;
      const reader = new FileReader();
      reader.readAsText(file, 'UTF-8');
      reader.onload = (e) => {
        importClusterInfo.value.yaml = e?.target?.result as string || '';
        codeEditorRef.value?.update();
      };
    };

    const handleCancel = () => {
      $router.back();
    };

    const curProject = computed(() => $store.state.curProject);
    const user = computed(() => $store.state.user);

    // 云服务商
    // const templateList = ref<any[]>([]);
    // const availableTemplateList = computed(() => templateList.value
    //   .filter(item => item.enable === 'true' && !item?.confInfo?.disableImportCluster));
    // const templateLoading = ref(false);
    // const handleGetCloudList = async () => {
    //   templateLoading.value = true;
    //   templateList.value = await $store.dispatch('clustermanager/fetchCloudList');
    //   templateLoading.value = false;
    // };

    // 区域列表
    const regionList = ref<any[]>([]);
    const regionLoading = ref(false);
    const getRegionList = async () => {
      if (!importClusterInfo.value.accountID) return;
      regionLoading.value = true;
      regionList.value = await $store.dispatch('clustermanager/cloudRegionByAccount', {
        $cloudId: provider,
        accountID: importClusterInfo.value.accountID,
      });
      regionLoading.value = false;
    };

    // 云账户信息
    const webAnnotations = ref({ perms: {} });
    const accountsLoading = ref(false);
    const accountsList = ref<any[]>([]);
    const handleGetCloudAccounts = async () => {
      accountsLoading.value = true;
      const res = await $store.dispatch('clustermanager/cloudAccounts', {
        $cloudId: provider,
        projectID: curProject.value.project_id,
        operator: user.value.username,
      });
      accountsList.value = res.data;
      webAnnotations.value = res.web_annotations || { perms: {} };
      accountsLoading.value = false;
    };

    // 集群列表
    const clusterLoading = ref(false);
    const clusterList = ref<any[]>([]);
    const handleGetClusterList = async () => {
      if (!importClusterInfo.value.region) return;

      clusterLoading.value = true;
      clusterList.value = await $store.dispatch('clustermanager/cloudClusterList', {
        region: importClusterInfo.value.region,
        $cloudId: provider,
        accountID: importClusterInfo.value.accountID,
      });
      clusterLoading.value = false;
    };

    // watch(() => importClusterInfo.value.importType, (type) => {
    //   type === 'provider' && !templateList.value.length && handleGetCloudList();
    // });

    watch(() => importClusterInfo.value.accountID, () => {
      importClusterInfo.value.region = '';
      getRegionList();
      importClusterInfo.value.cloudID = '';
      handleGetClusterList();
    });
    watch(() => importClusterInfo.value.region, () => {
      importClusterInfo.value.cloudID = '';
      handleGetClusterList();
    });
    watch(
      [
        () => importClusterInfo.value.yaml,
        () => importClusterInfo.value.isExtranet,
        () => importClusterInfo.value.cloudID,
      ],
      () => {
        isTestSuccess.value = false;
      },
    );

    // 可用性测试
    const testKubeConfig = async () => {
      testLoading.value = true;
      const result = await $store.dispatch('clustermanager/kubeConfig', {
        kubeConfig: importClusterInfo.value.yaml,
      });
      if (result) {
        isTestSuccess.value = true;
        $bkMessage({
          theme: 'success',
          message: $i18n.t('generic.msg.success.test'),
        });
      }
      testLoading.value = false;
    };
    const testCloudKubeConfig = async () => {
      if (!importClusterInfo.value.cloudID) return;
      testLoading.value = true;
      const { result } = await cloudConnect({
        $cloudId: provider,
        $clusterID: importClusterInfo.value.cloudID,
        isExtranet: importClusterInfo.value.isExtranet,
        accountID: importClusterInfo.value.accountID,
        region: importClusterInfo.value.region,
      }, { needRes: true }).catch(() => false);
      if (result) {
        isTestSuccess.value = true;
        $bkMessage({
          theme: 'success',
          message: $i18n.t('generic.msg.success.test'),
        });
      }
      testLoading.value = false;
    };
    const handleTest = async () => {
      if (importClusterInfo.value.importType === 'kubeconfig') {
        testKubeConfig();
      } else {
        testCloudKubeConfig();
      }
    };
    // 集群导入
    const handleImport = async () => {
      const validate = await importFormRef.value.validate();
      if (!validate) return;

      loading.value = true;
      const params = {
        clusterName: importClusterInfo.value.clusterName,
        description: importClusterInfo.value.description,
        projectID: curProject.value.project_id,
        businessID: String(curProject.value.businessID),
        provider,
        region: importClusterInfo.value.importType === 'kubeconfig'
          ? 'default' : importClusterInfo.value.region,
        environment: importClusterInfo.value.environment,
        engineType: 'k8s',
        isExclusive: true,
        clusterType: 'single',
        manageType: 'INDEPENDENT_CLUSTER',
        creator: user.value.username,
        cloudMode: {
          cloudID: importClusterInfo.value.importType === 'kubeconfig'
            ? '' : importClusterInfo.value.cloudID,
          kubeConfig: importClusterInfo.value.yaml,
          inter: importClusterInfo.value.isExtranet === 'false',
        },
        networkType: 'overlay',
        accountID: importClusterInfo.value.importType === 'kubeconfig'
          ? '' : importClusterInfo.value.accountID,
        area: importClusterInfo.value.area,
      };
      const result = await $store.dispatch('clustermanager/importCluster', params);
      loading.value = false;
      if (result) {
        $bkMessage({
          theme: 'success',
          message: $i18n.t('generic.msg.success.import'),
        });
        $router.push({ name: 'clusterMain' });
      }
    };
    const handleGotoCloudToken = () => {
      const data = $router.resolve({ name: isAlicloud ? 'alicloud' : 'tencentCloud' });
      window.open(data.href, '_blank');
    };

    const { labelWidth, initFormLabelWidth } = useFormLabel();
    onMounted(() => {
      initFormLabelWidth(importFormRef.value);
      if (isProviderImport) {
        handleGetCloudAccounts();
      }
    });
    return {
      isProviderImport,
      regionLoading,
      // templateLoading,
      user,
      codeEditorRef,
      clusterLoading,
      accountsLoading,
      accountsList,
      isTestSuccess,
      testLoading,
      labelWidth,
      // availableTemplateList,
      importClusterInfo,
      importFormRef,
      loading,
      formRules,
      handleFileChange,
      handleImport,
      handleCancel,
      regionList,
      getRegionList,
      clusterList,
      handleTest,
      handleGotoCloudToken,
      handleGetCloudAccounts,
      webAnnotations,
      title,
    };
  },
});
</script>
<style lang="postcss" scoped>
/deep/ .mt16 {
  margin-top: 16px;
}
/deep/ .mt32 {
  margin-top: 32px;
}
.create-import-cluster {
  /deep/ .w640 {
      width: 490px;
  }
  /deep/ .bk-textarea-wrapper {
      height: 80px;
      background-color: #fff;
  }
  /deep/ .cube-config {
      max-width: 1000px;
  }
  /deep/ .btn {
      width: 88px;
  }
  /deep/ .file-input {
      position: absolute;
      opacity: 0;
      left: 0;
      top: 0;
      width: 100%;
      height: 100%;
  }
}
.import-cluster-dialog {
  padding: 0 4px 24px 4px;
  .title {
      font-size: 14px;
      font-weight: 700;
      margin-bottom: 14px
  }
}
/deep/ .btn-group-first {
  min-width: 100px;
}
.refresh {
  font-size: 12px;
  color: #3a84ff;
  cursor: pointer;
  position: absolute;
  right: -20px;
}
</style>
