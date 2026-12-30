<!-- eslint-disable max-len -->
<template>
  <BcsContent>
    <template #header>
      <HeaderNav :list="navList" />
    </template>
    <div class="node-pool-detail" v-bkloading="{ isLoading: loading }">
      <div class="mb15 panel-header">
        <span class="title">{{ $t('generic.title.basicInfo') }}</span>
        <bk-button
          theme="primary"
          :disabled="['CREATING', 'DELETING', 'UPDATING'].includes(nodePoolData.status)"
          @click="handleEditPool">
          {{ $t('generic.button.edit') }}
        </bk-button>
      </div>
      <template v-if="nodePoolData && nodePoolData.nodeGroupID">
        <bk-form class="content-wrapper" :label-width="150">
          <bk-form-item :label="$t('cluster.ca.nodePool.label.name')">
            {{ `${nodePoolData.nodeGroupID} (${nodePoolData.name})` }}
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.cloudNodePoolID')">
            {{ nodePoolData.cloudNodeGroupID || '--' }}
          </bk-form-item>
          <bk-form-item :label="$t('cluster.ca.nodePool.label.status')">
            <LoadingIcon v-if="['CREATING', 'DELETING', 'UPDATING'].includes(nodePoolData.status)">
              {{ statusTextMap[nodePoolData.status] || nodePoolData.status }}
            </LoadingIcon>
            <StatusIcon status="unknown" v-else-if="!nodePoolData.enableAutoscale && nodePoolData.status === 'RUNNING'">
              {{ $t('cluster.ca.status.off') }}
            </StatusIcon>
            <StatusIcon
              :status="nodePoolData.status"
              :status-color-map="statusColorMap"
              v-else>
              {{ statusTextMap[nodePoolData.status] || nodePoolData.status }}
            </StatusIcon>
          </bk-form-item>
          <bk-form-item :label="$t('cluster.ca.nodePool.create.enableAutoscale.title')">
            {{ nodePoolData.enableAutoscale ? $t('units.boolean.true') : $t('units.boolean.false') }}
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.scalingRange')">
            {{ `${nodePoolData.autoScaling?.minSize ?? 0} ~ ${nodePoolData.autoScaling?.maxSize ?? 0}` }}
          </bk-form-item>
          <bk-form-item :label="$t('cluster.ca.nodePool.label.nodeCounts')">
            {{ nodePoolData.autoScaling?.desiredSize ?? 0 }}
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.zone')">
            {{ zoneDisplayText }}
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.subnet')">
            <span class="break-all">{{ subnetDisplayText }}</span>
          </bk-form-item>
          <bk-form-item :label="$t('cluster.create.aws.securityGroup.text')">
            <span class="break-all">{{ securityGroupDisplayText }}</span>
          </bk-form-item>
          <bk-form-item :label="$t('cluster.ca.nodePool.label.system')">
            {{ imageDisplayText }}
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.runtime')">
            {{ runtimeDisplayText }}
          </bk-form-item>
          <bk-form-item :label="$t('generic.ipSelector.label.serverModel')">
            {{ nodePoolData.launchTemplate?.instanceType || '--' }}
          </bk-form-item>
          <bk-form-item label="CPU / Mem">
            {{ instanceSpecText }}
          </bk-form-item>
          <bk-form-item :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.disk.system')">
            {{ systemDiskText }}
          </bk-form-item>
          <bk-form-item :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.disk.data')">
            <bk-button
              v-if="dataDisks.length"
              text
              size="small"
              style="padding: 0;"
              @click="showDataDisks = true">
              {{ $t('generic.button.view') }} ({{ dataDisks.length }})
            </bk-button>
            <span v-else>--</span>
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.publicNetwork')">
            {{ publicIPText }}
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.loginType')">
            {{ loginDisplayText }}
          </bk-form-item>
          <bk-form-item :label="$t('k8s.label')">
            <bk-button
              v-if="labels.length"
              text
              size="small"
              style="padding: 0;"
              @click="showLabels = true">
              {{ $t('generic.button.view') }} ({{ labels.length }})
            </bk-button>
            <span v-else>--</span>
          </bk-form-item>
          <bk-form-item :label="$t('k8s.taint')">
            <bk-button
              v-if="taints.length"
              text
              size="small"
              style="padding: 0;"
              @click="showTaints = true">
              {{ $t('generic.button.view') }} ({{ taints.length }})
            </bk-button>
            <span v-else>--</span>
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.instanceTags')">
            <bk-button
              v-if="instanceTags.length"
              text
              size="small"
              style="padding: 0;"
              @click="showTags = true">
              {{ $t('generic.button.view') }} ({{ instanceTags.length }})
            </bk-button>
            <span v-else>--</span>
          </bk-form-item>
          <bk-form-item :label="$t('zenlayerCa.label.initScript')">
            <bk-button
              v-if="initScriptText"
              text
              size="small"
              style="padding: 0;"
              @click="showInitScript = true">
              {{ $t('generic.button.view') }}
            </bk-button>
            <span v-else>--</span>
          </bk-form-item>
        </bk-form>
      </template>
    </div>

    <bcs-dialog
      v-model="showLabels"
      :title="$t('k8s.label')"
      :show-footer="false"
      width="560">
      <bcs-table :data="labels">
        <bcs-table-column :label="$t('generic.label.key')" prop="key" show-overflow-tooltip />
        <bcs-table-column :label="$t('generic.label.value')" prop="value" show-overflow-tooltip />
      </bcs-table>
    </bcs-dialog>

    <bcs-dialog
      v-model="showTaints"
      :title="$t('k8s.taint')"
      :show-footer="false"
      width="620">
      <bcs-table :data="taints">
        <bcs-table-column :label="$t('generic.label.key')" prop="key" show-overflow-tooltip />
        <bcs-table-column :label="$t('generic.label.value')" prop="value" show-overflow-tooltip />
        <bcs-table-column label="Effect" prop="effect" width="160" />
      </bcs-table>
    </bcs-dialog>

    <bcs-dialog
      v-model="showTags"
      :title="$t('zenlayerCa.label.instanceTags')"
      :show-footer="false"
      width="560">
      <bcs-table :data="instanceTags">
        <bcs-table-column :label="$t('generic.label.key')" prop="key" show-overflow-tooltip />
        <bcs-table-column :label="$t('generic.label.value')" prop="value" show-overflow-tooltip />
      </bcs-table>
    </bcs-dialog>

    <bcs-dialog
      v-model="showDataDisks"
      :title="$t('cluster.ca.nodePool.create.instanceTypeConfig.disk.data')"
      :show-footer="false"
      width="640">
      <bcs-table :data="dataDisks">
        <bcs-table-column :label="$t('zenlayerCa.label.diskCategory')" prop="diskType" min-width="180" />
        <bcs-table-column :label="$t('zenlayerCa.label.diskSize')" width="110">
          <template #default="{ row }">{{ `${row.diskSize} GiB` }}</template>
        </bcs-table-column>
        <bcs-table-column :label="$t('zenlayerCa.label.formatAndMount')" width="130">
          <template #default="{ row }">
            {{ row.autoFormatAndMount ? $t('units.boolean.true') : $t('units.boolean.false') }}
          </template>
        </bcs-table-column>
        <bcs-table-column :label="$t('zenlayerCa.label.mountPoint')" prop="mountTarget" min-width="140">
          <template #default="{ row }">{{ row.mountTarget || '--' }}</template>
        </bcs-table-column>
      </bcs-table>
    </bcs-dialog>

    <bcs-dialog
      v-model="showInitScript"
      :title="$t('zenlayerCa.label.initScript')"
      :show-footer="false"
      width="640">
      <pre class="bg-[#F5F7FA] p-[12px] rounded text-[12px] overflow-auto max-h-[360px] whitespace-pre-wrap break-all">{{ initScriptText }}</pre>
    </bcs-dialog>
  </BcsContent>
</template>
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';

import BcsContent from '@/components/layout/Content.vue';
import LoadingIcon from '@/components/loading-icon.vue';
import StatusIcon from '@/components/status-icon';
import useInterval from '@/composables/use-interval';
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
    required: true,
  },
});

const { clusterList } = useClusterList();
const { clusterData, getClusterDetail } = useClusterInfo();

const loading = ref(false);
const nodePoolData = ref<Record<string, any>>({});
const showLabels = ref(false);
const showTaints = ref(false);
const showTags = ref(false);
const showDataDisks = ref(false);
const showInitScript = ref(false);

const statusTextMap: Record<string, string> = {
  RUNNING: $i18n.t('generic.status.ready'),
  CREATING: $i18n.t('generic.status.creating'),
  DELETING: $i18n.t('generic.status.deleting'),
  UPDATING: $i18n.t('generic.status.updating'),
  DELETED: $i18n.t('generic.status.deleted'),
  'CREATE-FAILURE': $i18n.t('generic.status.createFailed'),
  'UPDATE-FAILURE': $i18n.t('generic.status.updateFailed'),
  'DELETE-FAILURE': $i18n.t('generic.status.deleteFailed'),
};

const statusColorMap: Record<string, string> = {
  RUNNING: 'green',
  'CREATE-FAILURE': 'red',
  'UPDATE-FAILURE': 'red',
  'DELETE-FAILURE': 'red',
  DELETED: 'gray',
};

const navList = computed(() => [
  {
    title: clusterData.value?.clusterName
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
    title: $i18n.t('cluster.ca.nodePool.label.detail'),
    link: null,
  },
]);

const labels = computed(() => {
  const map = nodePoolData.value?.nodeTemplate?.labels || nodePoolData.value?.labels || {};
  return Object.keys(map).map(key => ({ key, value: map[key] }));
});

const taints = computed(() => nodePoolData.value?.nodeTemplate?.taints || []);

const instanceTags = computed(() => {
  const map = nodePoolData.value?.tags || {};
  return Object.keys(map).map(key => ({ key, value: map[key] }));
});

const dataDisks = computed(() => (
  nodePoolData.value?.nodeTemplate?.dataDisks?.length
    ? nodePoolData.value.nodeTemplate.dataDisks
    : (nodePoolData.value?.launchTemplate?.dataDisks || [])
));

const initScriptText = computed(() => (
  nodePoolData.value?.nodeTemplate?.preStartUserScript
  || nodePoolData.value?.nodeTemplate?.userScript
  || ''
));

const zoneDisplayText = computed(() => {
  const zones = nodePoolData.value?.autoScaling?.zones;
  return Array.isArray(zones) && zones.length ? zones.join(', ') : '--';
});

const subnetDisplayText = computed(() => {
  const ids = nodePoolData.value?.autoScaling?.subnetIDs;
  return Array.isArray(ids) && ids.length ? ids.join(', ') : $i18n.t('zenlayerCa.tips.reuseClusterDefault');
});

const securityGroupDisplayText = computed(() => {
  const ids = nodePoolData.value?.launchTemplate?.securityGroupIDs;
  return Array.isArray(ids) && ids.length ? ids.join(', ') : $i18n.t('zenlayerCa.tips.reuseClusterDefault');
});

const imageDisplayText = computed(() => (
  nodePoolData.value?.nodeTemplate?.image?.imageName
  || nodePoolData.value?.launchTemplate?.imageInfo?.imageName
  || nodePoolData.value?.nodeOS
  || nodePoolData.value?.launchTemplate?.imageInfo?.imageID
  || '--'
));

const runtimeDisplayText = computed(() => {
  const rt = nodePoolData.value?.nodeTemplate?.runtime;
  const name = rt?.containerRuntime || 'containerd';
  return rt?.runtimeVersion ? `${name} (${rt.runtimeVersion})` : `${name} (${$i18n.t('zenlayerCa.tips.clusterDefault')})`;
});

const instanceSpecText = computed(() => {
  const lt = nodePoolData.value?.launchTemplate;
  if (!lt || (!lt.CPU && !lt.Mem)) return '--';
  return `${lt.CPU}${$i18n.t('units.suffix.cores')} / ${lt.Mem} GiB`;
});

const systemDiskText = computed(() => {
  const disk = nodePoolData.value?.launchTemplate?.systemDisk;
  if (!disk || (!disk.diskType && !disk.diskSize)) return '--';
  const type = disk.diskType || 'Standard NVMe SSD';
  return disk.diskSize ? `${type} ${disk.diskSize} GiB` : type;
});

const publicIPText = computed(() => {
  const net = nodePoolData.value?.launchTemplate?.internetAccess;
  if (!net?.publicIPAssigned) return $i18n.t('units.boolean.false');
  const parts = [net.internetChargeType || $i18n.t('zenlayerCa.tips.platformDefault')];
  if (net.internetMaxBandwidth && Number(net.internetMaxBandwidth) > 0) {
    parts.push(`${net.internetMaxBandwidth} Mbps`);
  }
  if (net.bandwidthPackageId) {
    parts.push(net.bandwidthPackageId);
  }
  return parts.join(' · ');
});

const loginDisplayText = computed(() => {
  const keyID = nodePoolData.value?.launchTemplate?.keyPair?.keyID;
  if (keyID) return `${$i18n.t('zenlayerCa.label.sshKeyPair')}: ${keyID}`;
  return $i18n.t('zenlayerCa.label.password');
});

const getNodeGroupDetail = async () => {
  const data = await $store.dispatch('clustermanager/nodeGroupDetail', {
    $nodeGroupID: props.nodeGroupID,
  });
  nodePoolData.value = data || {};
  if (!['CREATING', 'DELETING', 'UPDATING'].includes(nodePoolData.value.status)) {
    stop();
  }
};

const { start, stop } = useInterval(getNodeGroupDetail, 5000);

const handleEditPool = () => {
  $router.push({
    name: 'zenlayerEditNodePool',
    params: {
      clusterId: props.clusterId,
      nodeGroupID: props.nodeGroupID,
    },
  }).catch((err) => {
    console.warn(err);
  });
};

onMounted(async () => {
  loading.value = true;
  try {
    await Promise.all([
      getNodeGroupDetail(),
      getClusterDetail(props.clusterId, true),
    ]);
    if (['CREATING', 'DELETING', 'UPDATING'].includes(nodePoolData.value.status)) {
      start();
    }
  } finally {
    loading.value = false;
  }
});

onBeforeUnmount(() => {
  stop();
});
</script>
<style lang="postcss" scoped>
.node-pool-detail {
  background: #fff;
  border: 1px solid #DDE4EB;
  border-radius: 2px;
  padding: 16px 32px 58px 32px;
  .panel-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    .title {
      font-size: 14px;
      font-weight: bold;
      line-height: 22px;
    }
  }
  >>> .content-wrapper {
    display: flex;
    flex-wrap: wrap;
    .bk-form-item {
      width: 50%;
      margin-top: 0;
    }
    .bk-label {
      font-size: 12px;
      color: #979BA5;
      text-align: left;
    }
    .bk-form-content {
      font-size: 12px;
      color: #313238;
      display: flex;
      align-items: center;
    }
  }
}
</style>
