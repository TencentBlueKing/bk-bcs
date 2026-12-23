<template>
  <bk-form class="bcs-small-form" :label-width="160" v-bkloading="{ isLoading }">
    <bk-form-item :label="$t('cluster.labels.clusterType')">
      <span class="text-[#313238]">{{ $t('bcs.cluster.managed1') }}</span>
      <span class="text-[#979BA5]">({{ $t('zenlayerDetail.managedDesc') }})</span>
    </bk-form-item>
    <bk-form-item :label="$t('zenlayerDetail.controlPlaneSpec')">
      {{ clusterLevel || '--' }}
    </bk-form-item>
    <bk-form-item label="API Server">
      <template v-if="apiServerList.length">
        <div
          v-for="(server, index) in apiServerList"
          :key="index"
          class="break-all leading-[20px] py-[6px]">
          {{ server }}
        </div>
      </template>
      <span v-else>--</span>
    </bk-form-item>
    <bk-form-item :label="$t('zenlayerDetail.apiServerAccess')">
      <span v-if="typeof connectSetting?.isExtranet === 'boolean'">
        {{ connectSetting.isExtranet ? $t('cluster.create.label.network.extranet')
          : $t('cluster.create.label.network.intranet') }}
      </span>
      <span v-else>--</span>
    </bk-form-item>
  </bk-form>
</template>
<script lang="ts" setup>
import { computed, onMounted } from 'vue';

import { useClusterInfo } from '@/views/cluster-manage/cluster/use-cluster';

const props = defineProps({
  clusterId: {
    type: String,
    required: true,
  },
});

const { clusterData, clusterAdvanceSettings, extraInfo, isLoading, getClusterDetail } = useClusterInfo();
const clusterLevel = computed(() => clusterData.value.clusterBasicSettings?.clusterLevel);
const connectSetting = computed(() => clusterAdvanceSettings.value.clusterConnectSetting);
const apiServerList = computed(() => String(extraInfo.value.apiServer || '')
  .split(/[,;\r\n]+/)
  .map(item => item.trim())
  .filter(Boolean));

onMounted(() => getClusterDetail(props.clusterId, true));
</script>
