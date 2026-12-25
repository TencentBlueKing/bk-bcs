<template>
  <BcsContent :padding="0">
    <template #header>
      <HeaderNav :list="navList" />
    </template>
    <div v-bkloading="{ isLoading }" class="h-full overflow-auto bg-[#fff]">
      <NodePoolForm
        v-if="!isLoading && detailData"
        ref="nodePoolFormRef"
        :cluster="curCluster"
        :default-values="detailData"
        is-edit />
    </div>
    <div class="bcs-fixed-footer">
      <bcs-button
        theme="primary"
        class="min-w-[88px]"
        :loading="saveLoading"
        @click="handleSave">
        {{ $t('generic.button.save') }}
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
import $router from '@/router/index';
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
    required: true,
  },
});

const { clusterList } = useClusterList();
const { clusterData, getClusterDetail } = useClusterInfo();

const curCluster = computed(() => {
  if (clusterData.value?.clusterID) return clusterData.value;
  return ($store.state as any).cluster.clusterList
    ?.find(item => item.clusterID === props.clusterId) || {};
});

const detailData = ref<Record<string, any> | null>(null);
const isLoading = ref(true);
const saveLoading = ref(false);
const nodePoolFormRef = ref<InstanceType<typeof NodePoolForm> | null>(null);
const user = computed(() => $store.state.user);
const { focusOnErrorField } = useFocusOnErrorField();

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
    title: detailData.value?.nodeGroupID
      ? `${detailData.value.nodeGroupID} (${detailData.value.name})`
      : props.nodeGroupID,
    link: {
      name: 'zenlayerNodePoolDetail',
      params: {
        clusterId: props.clusterId,
        nodeGroupID: props.nodeGroupID,
      },
    },
  },
  {
    title: $i18n.t('cluster.ca.nodePool.action.edit'),
    link: null,
  },
]);

const handleSave = async () => {
  if (saveLoading.value || !detailData.value) return;
  const valid = await nodePoolFormRef.value?.validate();
  if (!valid) {
    focusOnErrorField();
    return;
  }

  saveLoading.value = true;
  try {
    const formData = nodePoolFormRef.value?.getData();
    if (!formData) return;
    const payload = {
      ...formData,
      $nodeGroupID: detailData.value.nodeGroupID,
      clusterID: curCluster.value.clusterID || props.clusterId,
      region: curCluster.value.region || detailData.value.region,
      updater: user.value.username,
    };
    const result = await $store.dispatch('clustermanager/updateNodeGroup', payload);
    if (result) {
      $bkMessage({
        theme: 'success',
        message: $i18n.t('generic.msg.success.update'),
      });
      $router.push({
        name: 'clusterMain',
        query: {
          active: 'autoscaler',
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
    detailData.value = await $store.dispatch('clustermanager/nodeGroupDetail', {
      $nodeGroupID: props.nodeGroupID,
    });
  } finally {
    isLoading.value = false;
  }
});
</script>
