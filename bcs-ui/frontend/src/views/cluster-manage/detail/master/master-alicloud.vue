<template>
  <bk-form class="bcs-small-form" v-bkloading="{ isLoading }">
    <bk-form-item :label="$t('cluster.labels.clusterType')">
      <span class="text-[#313238]">
        {{ clusterData.manageType === 'MANAGED_CLUSTER' ? $t('bcs.cluster.managed1') : '--' }}
      </span>
      <span v-if="clusterData.manageType === 'MANAGED_CLUSTER'" class="text-[#979BA5]">
        ({{ $t('alicloud.managedDesc') }})
      </span>
    </bk-form-item>
    <bk-form-item :label="$t('cluster.create.label.manageType.managed.clusterLevel.text')">
      <span class="text-[#313238]">{{ clusterData.clusterBasicSettings?.clusterLevel || '--' }}</span>
    </bk-form-item>
    <bk-form-item label="API Server">
      <span class="text-[#313238]">{{ clusterData.extraInfo?.apiServer || '--' }}</span>
    </bk-form-item>
  </bk-form>
</template>
<script lang="ts">
import { defineComponent, onMounted } from 'vue';

import { useClusterInfo } from '@/views/cluster-manage/cluster/use-cluster';

export default defineComponent({
  name: 'AlicloudMaster',
  props: {
    clusterId: {
      type: String,
      required: true,
    },
  },
  setup(props) {
    const { clusterData, isLoading, getClusterDetail } = useClusterInfo();

    onMounted(() => {
      getClusterDetail(props.clusterId, true);
    });

    return {
      clusterData,
      isLoading,
    };
  },
});
</script>
