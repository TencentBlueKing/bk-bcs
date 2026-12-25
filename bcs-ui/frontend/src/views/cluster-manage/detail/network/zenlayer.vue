<template>
  <bk-form class="bcs-small-form" :label-width="160" v-bkloading="{ isLoading }">
    <DescList :title="$t('generic.label.basicConfig')">
      <bk-form-item :label="$t('cluster.labels.region')">
        <LoadingIcon v-if="regionLoading">{{ $t('generic.status.loading') }}...</LoadingIcon>
        <span v-else>{{ region }}</span>
      </bk-form-item>
      <bk-form-item :label="$t('tke.label.vpcID')">
        {{ clusterData.vpcID || '--' }}
      </bk-form-item>
      <bk-form-item :label="$t('zenlayerDetail.clusterSubnet')">
        {{ subnetID || '--' }}
      </bk-form-item>
      <bk-form-item :label="$t('cluster.labels.networkType')">
        {{ networkType }}
      </bk-form-item>
      <bk-form-item :label="$t('tke.label.securityGroup.text')">
        {{ securityGroup || '--' }}
      </bk-form-item>
      <bk-form-item :label="$t('zenlayerDetail.natGateway')">
        <span v-if="natGatewayEnabled === 'true'">{{ $t('generic.label.enabled') }}</span>
        <span v-else-if="natGatewayEnabled === 'false'">{{ $t('generic.label.disabled') }}</span>
        <span v-else>--</span>
      </bk-form-item>
    </DescList>
    <DescList class="mt-[16px]" :title="$t('k8s.containerNetwork')">
      <bk-form-item :label="$t('zenlayerDetail.podSubnets')">
        <span class="break-all">{{ podSubnets || '--' }}</span>
      </bk-form-item>
      <bk-form-item :label="$t('tke.label.serviceCidr')">
        {{ serviceIPv4CIDR || '--' }}
      </bk-form-item>
      <bk-form-item :label="$t('cluster.create.label.networkSetting.maxServiceNum.text')">
        {{ maxServiceNum }}
      </bk-form-item>
      <bk-form-item :label="$t('zenlayerDetail.proxyMode')">
        <span v-if="typeof clusterAdvanceSettings.IPVS === 'boolean'">
          {{ clusterAdvanceSettings.IPVS ? 'IPVS' : $t('zenlayerDetail.defaultMode') }}
        </span>
        <span v-else>--</span>
      </bk-form-item>
    </DescList>
  </bk-form>
</template>
<script lang="ts" setup>
import { computed, onMounted } from 'vue';

import DescList from '@/components/desc-list.vue';
import LoadingIcon from '@/components/loading-icon.vue';
import { useClusterInfo } from '@/views/cluster-manage/cluster/use-cluster';
import useCloud from '@/views/cluster-manage/use-cloud';

const props = defineProps({
  clusterId: {
    type: String,
    required: true,
  },
});

const { clusterData, clusterAdvanceSettings, extraInfo, isLoading, getClusterDetail } = useClusterInfo();
const { regionLoading, regionList, handleGetRegionList } = useCloud();

const region = computed(() => {
  const data = regionList.value.find(item => item.region === clusterData.value.region);
  return data ? `${data.regionName}(${data.region})` : clusterData.value.region || '--';
});
const subnetID = computed(() => clusterData.value.clusterBasicSettings?.subnetID);
const networkType = computed(() => {
  const cni = clusterAdvanceSettings.value.networkType;
  const mode = clusterData.value.networkType;
  if (cni && mode) return `${cni} (${mode})`;
  return cni || mode || '--';
});
const securityGroup = computed(() => clusterAdvanceSettings.value.clusterConnectSetting?.securityGroup);
const natGatewayEnabled = computed(() => extraInfo.value.natGatewayEnabled);
const podSubnets = computed(() => clusterData.value.networkSettings?.eniSubnetIDs?.join(', '));
const serviceIPv4CIDR = computed(() => clusterData.value.networkSettings?.serviceIPv4CIDR);
const maxServiceNum = computed(() => clusterData.value.networkSettings?.maxServiceNum ?? '--');

onMounted(async () => {
  await getClusterDetail(props.clusterId, true);
  await handleGetRegionList({
    cloudAccountID: clusterData.value.cloudAccountID,
    cloudID: clusterData.value.provider,
  });
});
</script>
