<template>
  <BcsContent :padding="0">
    <template #header>
      <HeaderNav :list="navList" />
    </template>
    <div v-bkloading="{ isLoading }" class="h-full overflow-auto bg-[#fff]">
      <NodePoolForm
        v-if="!isLoading"
        ref="nodePoolFormRef"
        :cluster="curCluster"
        :default-values="defaultValues"
        :is-edit="false" />
    </div>
    <div class="bcs-fixed-footer">
      <bcs-button
        theme="primary"
        class="min-w-[88px]"
        :loading="saveLoading"
        @click="handleConfirm">
        {{ $t('cluster.ca.nodePool.records.taskType.create') }}
      </bcs-button>
      <bcs-button class="ml10" :disabled="saveLoading" @click="handleCancel">
        {{ $t('generic.button.cancel') }}
      </bcs-button>
    </div>
  </BcsContent>
</template>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';

import NodePoolForm from './node-pool-form.vue';

import $bkMessage from '@/common/bkmagic';
import BcsContent from '@/components/layout/Content.vue';
import { useFocusOnErrorField } from '@/composables/use-focus-on-error-field';
import $i18n from '@/i18n/i18n-setup';
import $router from '@/router';
import $store from '@/store/index';
import { useClusterInfo, useClusterList } from '@/views/cluster-manage/cluster/use-cluster';
import HeaderNav from '@/views/cluster-manage/components/header-nav.vue';

const props = defineProps({
  clusterId: {
    type: String,
    default: '',
    required: true,
  },
  nodeGroupID: {
    type: String,
    default: '',
  },
});

const { clusterList } = useClusterList();
const { clusterData, getClusterDetail } = useClusterInfo();

const curCluster = computed(() => {
  if (clusterData.value?.clusterID) return clusterData.value;
  return ($store.state as any).cluster.clusterList
    ?.find(item => item.clusterID === props.clusterId) || {};
});

const navList = computed(() => [
  {
    title: curCluster.value?.clusterName
      || clusterList.value.find(item => item.clusterID === props.clusterId)?.clusterName,
    link: {
      name: 'clusterMain',
    },
  },
  {
    title: 'Cluster Autoscaler',
    link: {
      name: 'clusterMain',
      query: {
        active: 'autoscaler',
        clusterId: props.clusterId,
      },
    },
  },
  {
    title: $i18n.t('cluster.ca.button.createNodePool'),
    link: null,
  },
]);

const isLoading = ref(true);
const saveLoading = ref(false);
const defaultValues = ref<Record<string, any> | null>(null);
const nodePoolFormRef = ref<InstanceType<typeof NodePoolForm> | null>(null);
const { focusOnErrorField } = useFocusOnErrorField();

const handleConfirm = async () => {
  if (saveLoading.value) return;
  const valid = await nodePoolFormRef.value?.validate();
  if (!valid) {
    focusOnErrorField();
    return;
  }

  saveLoading.value = true;
  try {
    const payload = nodePoolFormRef.value?.getData();
    if (!payload) return;
    const result = await $store.dispatch('clustermanager/createNodeGroup', payload);
    if (result) {
      $bkMessage({
        theme: 'success',
        message: $i18n.t('generic.msg.success.deliveryTask'),
      });
      $router.push({
        name: 'clusterMain',
        query: {
          active: 'autoscaler',
          scrollToBottom: 'true',
          clusterId: props.clusterId,
        },
      });
    }
  } finally {
    saveLoading.value = false;
  }
};

const handleCancel = () => {
  $router.back();
};

onMounted(async () => {
  isLoading.value = true;
  try {
    await getClusterDetail(props.clusterId, true);
    if (props.nodeGroupID) {
      const detail = await $store.dispatch('clustermanager/nodeGroupDetail', {
        $nodeGroupID: props.nodeGroupID,
      });
      if (detail && Object.keys(detail).length) {
        defaultValues.value = {
          ...detail,
          name: '',
        };
      }
    }
  } finally {
    isLoading.value = false;
  }
});
</script>
