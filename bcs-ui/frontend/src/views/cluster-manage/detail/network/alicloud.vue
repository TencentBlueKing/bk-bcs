<template>
  <bk-form class="bcs-small-form" :label-width="160" v-bkloading="{ isLoading }">
    <DescList :title="$t('generic.label.basicConfig')">
      <bk-form-item :label="$t('cluster.labels.region')">
        {{ clusterData.region || '--' }}
      </bk-form-item>
      <bk-form-item :label="$t('cluster.create.label.privateNet.text')">
        {{ clusterData.vpcID || '--' }}
      </bk-form-item>
    </DescList>
    <DescList class="mt-[16px]" :title="$t('k8s.containerNetwork')">
      <bk-form-item :label="$t('tke.label.containerNet')">
        {{ clusterIPv4CIDR }}
      </bk-form-item>
      <bk-form-item :label="$t('tke.label.serviceCidr')">
        {{ serviceIPv4CIDR }}
      </bk-form-item>
    </DescList>
  </bk-form>
</template>

<script lang="ts" setup>
import { computed, onMounted } from 'vue';

import DescList from '@/components/desc-list.vue';
import { useClusterInfo } from '@/views/cluster-manage/cluster/use-cluster';

const props = defineProps({
  clusterId: {
    type: String,
    required: true,
  },
});

const { clusterData, isLoading, getClusterDetail } = useClusterInfo();

const clusterIPv4CIDR = computed(() => {
  const { multiClusterCIDR = [], clusterIPv4CIDR: cidr = '' } = clusterData.value.networkSettings || {};
  return [...multiClusterCIDR, cidr].filter(item => !!item).join(', ') || '--';
});
const serviceIPv4CIDR = computed(() => clusterData.value.networkSettings?.serviceIPv4CIDR || '--');

onMounted(() => {
  getClusterDetail(props.clusterId, true);
});
</script>
