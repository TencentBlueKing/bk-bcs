<template>
  <bcs-dialog
    :value="value"
    :title="$t('cluster.upgrade.master')"
    :width="960"
    :mask-close="false"
    :esc-close="!submitting"
    :close-icon="!submitting"
    header-position="left"
    render-directive="if"
    @value-change="handleVisibility">
    <div v-bkloading="{ isLoading: loading }" class="min-h-[200px] text-[14px] text-[#313238]">
      <bk-alert type="info">
        <template #title>
          <p class="text-[12px] leading-[16px] text-[#313238] font-bold mb-[2px]">{{ introTitle }}</p>
          <p class="text-[12px] leading-[16px] text-[#63656E]">
            {{ $t('cluster.upgrade.introDesc') }}
            <a class="bk-text-button" :href="upgradeGuideUrl" target="_blank" rel="noopener noreferrer">
              {{ $t('cluster.upgrade.upgradeGuide') }}
              <i class="bcs-icon bcs-icon-reset"></i>
            </a>
          </p>
        </template>
      </bk-alert>
      <div v-if="!loading && block" class="mt-[16px]" role="status">
        <bk-alert type="warning">
          <template #title>
            <span class="mr-[8px]">{{ $t(`cluster.upgrade.reason.${block}`) }}</span>
            <bcs-button v-if="relatedTask" text @click="$emit('task', relatedTask.taskID)">
              {{ $t(block === 'failed' ? 'cluster.upgrade.viewFailure' : 'cluster.upgrade.viewProgress') }}
            </bcs-button>
            <bcs-button v-else-if="block === 'unavailable'" text @click="refresh">
              {{ $t('cluster.upgrade.refresh') }}
            </bcs-button>
          </template>
        </bk-alert>
      </div>
      <template v-if="master">
        <div class="mt-[20px] flex items-start">
          <div class="w-[280px] shrink-0 pr-[16px] text-right leading-[32px] text-[#63656E]">
            {{ $t('cluster.upgrade.currentVersion') }}
          </div>
          <div class="min-w-0 flex-1 break-all leading-[32px]">
            <span class="mr-[8px]">Master</span><span class="font-mono">{{ master.currentVersion }}</span>
          </div>
        </div>
        <div class="mt-[12px] flex items-start">
          <div class="w-[280px] shrink-0 pr-[16px] text-right leading-[32px] text-[#63656E]">
            {{ $t('cluster.upgrade.targetVersionLabel') }}
          </div>
          <div class="min-w-0 flex-1">
            <bk-radio-group v-model="selectedType" class="flex flex-wrap gap-y-[8px]">
              <bk-radio-button
                v-for="option in master.options"
                :key="option.type"
                :value="option.type"
                :disabled="!option.enabled || !!block">
                {{ optionText(option) }}
                <i
                  v-if="!option.enabled"
                  class="bk-icon icon-info-circle ml-[4px] align-middle text-[14px] text-[#979BA5]"
                  v-bk-tooltips="{ content: optionReason(option) }" />
              </bk-radio-button>
            </bk-radio-group>
            <p v-if="selectedType === 'patch'" class="mt-[8px] text-[12px] leading-[20px] text-[#63656E]">
              {{ $t('cluster.upgrade.patchNoArgs') }}
            </p>
            <p v-if="hint" class="mt-[4px] text-[14px] leading-[20px] text-[#979BA5]">
              {{ hint.text }}
              <a class="bk-text-button" :href="hint.url" target="_blank" rel="noopener noreferrer">
                {{ $t(hint.docKey) }}
                <i class="bcs-icon bcs-icon-reset"></i>
              </a>
            </p>
          </div>
        </div>
        <template v-if="selectedType === 'major'">
          <div class="mt-[16px] flex items-start">
            <div class="w-[280px] shrink-0" />
            <div class="min-w-0 flex-1">
              <bk-alert type="info" :title="$t('cluster.upgrade.argsReset')" />
            </div>
          </div>
          <div
            v-for="component in UPGRADE_ARG_COMPONENTS"
            :key="`${cluster.clusterID}-${component}`"
            class="mt-[12px] flex items-start">
            <div class="w-[280px] shrink-0 pr-[16px] text-right leading-[32px] text-[#63656E]">
              {{ componentLabels[component] }}{{ $t('cluster.upgrade.argsSuffix') }}
            </div>
            <div class="min-w-0 flex-1">
              <KeyValue
                :ref="component"
                :min-item="0"
                :disable-delete-item="false"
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
                ]"
                :add-text="$t('cluster.upgrade.addArg')"
                :add-icon="false" />
            </div>
          </div>
        </template>
        <div class="mt-[20px] flex items-start">
          <div class="w-[280px] shrink-0" />
          <bcs-checkbox v-model="acknowledged" :disabled="!!block">
            {{ $t('cluster.upgrade.masterRisk') }}
          </bcs-checkbox>
        </div>
      </template>
    </div>
    <p v-if="error" class="mt-[12px] break-words text-[#EA3636]" role="alert">{{ error }}</p>
    <template #footer>
      <bcs-button theme="primary" :loading="submitting" :disabled="!canConfirm" @click="handleConfirm">
        {{ $t('cluster.upgrade.submit') }}
      </bcs-button>
      <bcs-button :disabled="submitting" @click="handleVisibility(false)">
        {{ $t('generic.button.cancel') }}
      </bcs-button>
    </template>
  </bcs-dialog>
</template>

<script lang="ts">
import { computed, defineComponent, getCurrentInstance, PropType, ref, watch } from 'vue';

import { submitUpgrade } from '../cluster-upgrade-actions';
import { upgradeScopeKey } from '../cluster-upgrade-api';
import {
  serializeUpgradeArgs,
  UPGRADE_ARG_COMPONENTS,
  UpgradeArgFields,
  UpgradeArgs,
  UpgradeCluster,
  UpgradeOption,
  upgradeReasonText,
  UpgradeVersionType,
} from '../cluster-upgrade-contract';
import useClusterUpgrade from '../use-cluster-upgrade';

import KeyValue from './key-value.vue';

import { messageError, messageWarn } from '@/common/bkmagic';
import { LABEL_KEY_REGEXP } from '@/common/constant';
import $bkInfo from '@/components/bk-magic-2.0/bk-info';
import t from '@/i18n/translate';

const UPGRADE_GUIDE_URL = 'https://cloud.tencent.com/document/product/457/32192';
const PATCH_DOC_URL = 'https://cloud.tencent.com/document/product/457/9315';
const MAJOR_DOC_URL = 'https://cloud.tencent.com/document/product/457/47791';

type MasterCommand = Parameters<typeof submitUpgrade>[1] & { kind: 'master' };

export default defineComponent({
  name: 'MasterUpgradeDialog',
  components: { KeyValue },
  props: {
    value: Boolean,
    cluster: {
      type: Object as PropType<UpgradeCluster>,
      default: (): UpgradeCluster => ({}),
    },
  },
  setup(props, { emit }) {
    const instance = getCurrentInstance()?.proxy;
    const {
      scope,
      canManage,
      versions,
      loading,
      refresh,
      resolveTaskID,
      blocked,
      submitting,
    } = useClusterUpgrade(
      () => props.cluster,
      () => props.value,
      true,
    );
    const master = computed(() => versions.value?.master);
    const block = computed(() => blocked('master'));
    const relatedTask = computed(() => {
      const taskID = resolveTaskID('master');
      return taskID ? { taskID } : null;
    });
    const selectedType = ref<UpgradeVersionType>();
    const selected = computed(() => master.value?.options.find(option => option.type === selectedType.value));
    const acknowledged = ref(false);
    const error = ref('');
    const canConfirm = computed(() => !submitting.value && !block.value
      && selected.value?.enabled && acknowledged.value);
    const componentLabels: Record<string, string> = {
      KubeAPIServer: 'Kube-APIServer',
      KubeControllerManager: 'Kube-ControllerManager',
      KubeScheduler: 'Kube-Scheduler',
    };
    const introTitle = computed(() => t('cluster.upgrade.introTitle', {
      clusterID: props.cluster.clusterID || '--',
      clusterName: props.cluster.clusterName || '--',
    }));
    const hint = computed(() => {
      const version = selected.value?.targetVersion;
      if (!version) return null;
      if (selectedType.value === 'patch') {
        return {
          text: t('cluster.upgrade.patchHint', { version }),
          url: PATCH_DOC_URL,
          docKey: 'cluster.upgrade.patchDoc',
        };
      }
      if (selectedType.value === 'major') {
        return {
          text: t('cluster.upgrade.majorHint', { version }),
          url: MAJOR_DOC_URL,
          docKey: 'cluster.upgrade.majorDoc',
        };
      }
      return null;
    });

    function optionText(option: UpgradeOption) {
      if (!option.enabled) {
        return t(option.type === 'patch'
          ? 'cluster.upgrade.option.patchUnavailable'
          : 'cluster.upgrade.option.majorUnavailable');
      }
      return `${t(`cluster.upgrade.option.${option.type}`)} ${option.targetVersion || ''}`.trim();
    }

    function optionReason(option: UpgradeOption) {
      if (!option.reason) return t('cluster.upgrade.reason.noTarget');
      return upgradeReasonText(option.reason, t);
    }

    watch([() => props.value, scope], () => {
      selectedType.value = undefined;
      acknowledged.value = false;
      error.value = '';
    });
    watch(master, (next) => {
      if (!next?.options.some(option => option.enabled && option.type === selectedType.value)) {
        selectedType.value = next?.options.find(option => option.enabled)?.type;
        acknowledged.value = false;
      }
    });
    watch(selectedType, () => {
      acknowledged.value = false;
    });

    function handleVisibility(value: boolean) {
      if (!submitting.value) emit('input', value);
    }

    function handleConfirm() {
      if (!canConfirm.value || !master.value || !selected.value) return;
      error.value = '';
      // patch 不带组件参数，空对象即合法；major 才需要收集参数，null 表示存在非法或重复的键
      let extraArgs: UpgradeArgs | null = {};
      if (selected.value.type === 'major') {
        const fields: UpgradeArgFields = {};
        for (const component of UPGRADE_ARG_COMPONENTS) {
          const group = instance?.$refs[component];
          const input = (Array.isArray(group) ? group[0] : group) as InstanceType<typeof KeyValue> | undefined;
          if (!input?.validate()) {
            error.value = t('cluster.upgrade.argsInvalid');
            return;
          }
          fields[component] = input?.labels || [];
        }
        extraArgs = serializeUpgradeArgs(fields);
      }
      if (extraArgs === null) {
        error.value = t('cluster.upgrade.argsInvalid');
        return;
      }
      const command: MasterCommand = {
        kind: 'master',
        type: selected.value.type,
        currentVersion: master.value.currentVersion,
        targetVersion: selected.value.targetVersion,
        extraArgs,
      };

      $bkInfo({
        type: 'warning',
        title: t('cluster.upgrade.confirmMasterTitle'),
        subTitle: t('cluster.upgrade.confirmMasterContent', {
          clusterID: props.cluster.clusterID || '--',
          currentVersion: command.currentVersion,
          targetVersion: command.targetVersion,
        }),
        defaultInfo: true,
        clsName: 'custom-info-confirm',
        confirmFn: () => handleSubmit(command),
      });
    }

    async function handleSubmit(command: MasterCommand) {
      if (!scope.value || block.value || submitting.value) return;
      const currentScope = scope.value;
      const key = upgradeScopeKey(currentScope);
      const sameContext = () => props.value && scope.value && upgradeScopeKey(scope.value) === key && canManage.value;
      error.value = '';
      const result = await submitUpgrade(currentScope, command, () => !!sameContext()
        && props.cluster.status === 'RUNNING');
      if (!sameContext()) return;
      if ('taskID' in result) {
        emit('created', { ...currentScope, taskID: result.taskID });
      } else {
        const message = result.message || t(`cluster.upgrade.error.${result.error}`);
        if (['rejected', 'changed', 'blocked'].includes(String(result.error))) messageError(message);
        else {
          messageWarn(message);
          refresh();
        }
      }
      acknowledged.value = false;
      emit('input', false);
    }

    return {
      UPGRADE_ARG_COMPONENTS,
      LABEL_KEY_REGEXP,
      componentLabels,
      hint,
      introTitle,
      optionReason,
      optionText,
      upgradeGuideUrl: UPGRADE_GUIDE_URL,
      master,
      loading,
      block,
      relatedTask,
      refresh,
      selectedType,
      acknowledged,
      error,
      canConfirm,
      submitting,
      handleVisibility,
      handleConfirm,
      handleSubmit,
    };
  },
});
</script>

<style lang="postcss" scoped>
:deep(.bk-form-radio-button .bk-radio-button-input:disabled+.bk-radio-button-text) {
  border-left: 1px solid #dcdee5;
}
</style>
