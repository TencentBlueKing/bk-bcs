<!-- eslint-disable max-len -->
<template>
  <bk-form
    class="k8s-form zks-create-nodes-form"
    :label-width="160"
    :model="nodePool"
    :rules="nodePoolRules"
    ref="formRef">
    <DescList size="middle" :title="$t('createZenlayerCloud.nodePool.sectionBasic')">
      <bk-form-item :label="$t('createZenlayerCloud.nodePool.skipLabel')">
        <bk-radio-group v-model="skipNodePool">
          <bk-radio :value="false" class="mr-[24px]">
            {{ $t('createZenlayerCloud.nodePool.skipFalse') }}
          </bk-radio>
          <bk-radio :value="true">
            {{ $t('createZenlayerCloud.nodePool.skipTrue') }}
          </bk-radio>
        </bk-radio-group>
        <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[20px]">
          {{ skipNodePool
            ? $t('createZenlayerCloud.nodePool.skipTrueTip')
            : $t('createZenlayerCloud.nodePool.skipFalseTip') }}
        </p>
      </bk-form-item>

      <bk-form-item
        :label="$t('tke.label.nodeModule.text')"
        :desc="$t('tke.label.nodeModule.desc')"
        property="workerModuleID"
        error-display-type="normal"
        required>
        <TopoSelector
          :placeholder="$t('generic.placeholder.select')"
          v-model="nodePool.workerModuleID"
          class="max-w-[600px]" />
      </bk-form-item>

      <template v-if="!skipNodePool">
        <bk-form-item
          :label="$t('cluster.ca.nodePool.label.name')"
          property="name"
          error-display-type="normal"
          required>
          <bk-input
            v-model.trim="nodePool.name"
            :maxlength="56"
            :placeholder="$t('zenlayerCa.placeholder.name')" />
          <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
            {{ $t('zenlayerCa.tips.nameRule') }}
          </p>
        </bk-form-item>

        <bk-form-item
          :label="$t('cluster.ca.nodePool.label.nodeCounts')"
          property="desiredSize"
          error-display-type="normal"
          required>
          <div class="flex items-center gap-[16px]">
            <bk-input
              class="w-[140px]"
              type="number"
              int
              :min="0"
              :max="MAX_NODE_POOL_SIZE"
              v-model.number="nodePool.desiredSize" />
            <span class="text-[12px] text-[#63656E]">
              {{ $t('zenlayerCa.label.maxSize') }}
            </span>
            <bk-input
              class="w-[140px]"
              type="number"
              int
              :min="Math.max(1, Number(nodePool.desiredSize) || 0)"
              :max="MAX_NODE_POOL_SIZE"
              v-model.number="nodePool.maxSize" />
          </div>
          <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
            {{ $t('zenlayerCa.tips.maxPoolCap', [MAX_NODE_POOL_SIZE]) }}
          </p>
        </bk-form-item>

        <bk-form-item
          :label="$t('zenlayerCa.label.zone')"
          property="zone"
          error-display-type="normal"
          required>
          <div class="flex items-center gap-[8px]">
            <bcs-select
              class="flex-1 min-w-0"
              v-model="nodePool.zone"
              :loading="zoneLoading"
              :clearable="false"
              searchable
              :placeholder="$t('zenlayerCa.placeholder.zone')">
              <bcs-option
                v-for="item in zones"
                :key="item.zone"
                :id="item.zone"
                :name="item.zoneName ? `${item.zoneName} (${item.zone})` : item.zone" />
            </bcs-select>
            <bk-button text :disabled="zoneLoading" @click="loadZones">
              {{ $t('generic.button.refresh') }}
            </bk-button>
          </div>
          <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
            {{ $t('zenlayerCa.tips.singleZone') }}
          </p>
        </bk-form-item>

        <bk-form-item
          :label="$t('zenlayerCa.label.subnet')"
          :desc="$t('zenlayerCa.tips.subnetDesc')"
          property="subnetID"
          error-display-type="normal">
          <div v-if="vpcID" class="flex items-center gap-[8px]">
            <bcs-select
              class="flex-1 min-w-0"
              v-model="nodePool.subnetID"
              :loading="subnetLoading"
              clearable
              searchable
              :placeholder="$t('zenlayerCa.placeholder.subnet')">
              <bcs-option
                v-for="item in subnets"
                :key="item.subnetID"
                :id="item.subnetID"
                :name="formatSubnetLabel(item)" />
            </bcs-select>
            <bk-button text :disabled="subnetLoading" @click="loadSubnets">
              {{ $t('generic.button.refresh') }}
            </bk-button>
          </div>
          <div v-else class="text-[12px] text-[#63656E] leading-[32px]">
            {{ $t('createZenlayerCloud.nodePool.autoSubnetDesc') }}
          </div>
        </bk-form-item>

        <bk-form-item :label="$t('cluster.ca.nodePool.label.system')">
          <div class="text-[12px] text-[#313238] leading-[22px] pt-[5px]">
            {{ $t('createZenlayerCloud.nodePool.autoOfficialImage') }}
          </div>
          <p class="text-[12px] text-[#979BA5] mt-[2px] leading-[18px]">
            {{ $t('createZenlayerCloud.nodePool.autoOfficialImageDesc') }}
          </p>
        </bk-form-item>

        <bk-form-item
          :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.title')"
          property="instanceType"
          error-display-type="normal"
          class="unset-form-content-width"
          required>
          <div class="max-w-[780px]">
            <div class="flex flex-wrap items-center gap-[12px] mb-[12px]">
              <div class="flex items-center">
                <span class="prefix">CPU</span>
                <bcs-select
                  v-model="filterCPU"
                  :clearable="false"
                  class="w-[100px] ml-[-1px] bg-[#fff]">
                  <bcs-option id="ALL" :name="$t('generic.label.total')" />
                  <bcs-option v-for="c in cpuOptions" :key="c" :id="c" :name="`${c}${$t('units.suffix.cores')}`" />
                </bcs-select>
              </div>
              <div class="flex items-center">
                <span class="prefix">{{ $t('generic.label.mem') }}</span>
                <bcs-select
                  v-model="filterMem"
                  :clearable="false"
                  class="w-[100px] ml-[-1px] bg-[#fff]">
                  <bcs-option id="ALL" :name="$t('generic.label.total')" />
                  <bcs-option v-for="m in memOptions" :key="m" :id="m" :name="`${m}G`" />
                </bcs-select>
              </div>
              <bk-input
                class="w-[220px]"
                clearable
                v-model.trim="instanceKeyword"
                :placeholder="$t('zenlayerCa.placeholder.instanceSearch')" />
              <bk-button text :disabled="instanceLoading || !nodePool.zone" @click="loadInstanceTypes">
                {{ $t('generic.button.refresh') }}
              </bk-button>
            </div>
            <p class="text-[12px] text-[#979BA5] mb-[8px] leading-[18px]">
              {{ $t('zenlayerCa.tips.instancePodIpHint') }}
            </p>
            <p v-if="instanceLoadError" role="alert" class="text-[12px] text-[#EA3636] mb-[8px]">
              {{ $t('zenlayerCa.tips.instanceLoadFailed') }}
              <bk-button text :disabled="instanceLoading" @click="loadInstanceTypes">
                {{ $t('generic.button.retry') }}
              </bk-button>
            </p>
            <bcs-table
              :data="pagedInstances"
              v-bkloading="{ isLoading: instanceLoading }"
              :pagination="pagination"
              :row-class-name="instanceRowClass"
              @page-change="pageChange"
              @page-limit-change="pageSizeChange"
              @row-click="handleSelectInstanceType">
              <bcs-table-column
                :label="$t('generic.label.specifications')"
                min-width="200"
                show-overflow-tooltip>
                <template #default="{ row }">
                  <bcs-radio
                    :value="nodePool.instanceType === row.nodeType"
                    :disabled="row.status !== 'SELL'">
                    <span>{{ row.nodeType }}</span>
                  </bcs-radio>
                </template>
              </bcs-table-column>
              <bcs-table-column
                :label="$t('generic.ipSelector.label.serverModel')"
                prop="nodeFamily"
                min-width="110"
                show-overflow-tooltip />
              <bcs-table-column label="CPU" prop="cpu" width="80" align="right">
                <template #default="{ row }">{{ `${row.cpu}${$t('units.suffix.cores')}` }}</template>
              </bcs-table-column>
              <bcs-table-column :label="$t('generic.label.mem')" prop="memory" width="80" align="right">
                <template #default="{ row }">{{ `${row.memory}G` }}</template>
              </bcs-table-column>
              <bcs-table-column label="GPU" prop="gpu" width="68" align="right">
                <template #default="{ row }">{{ row.gpu || '--' }}</template>
              </bcs-table-column>
              <bcs-table-column :label="$t('generic.label.status')" width="84">
                <template #default="{ row }">
                  <span :class="row.status === 'SELL' ? 'text-[#2DCB56]' : 'text-[#979BA5]'">
                    {{ row.status === 'SELL'
                      ? $t('cluster.ca.nodePool.create.instanceTypeConfig.status.sell')
                      : $t('cluster.ca.nodePool.create.instanceTypeConfig.status.soldOut') }}
                  </span>
                </template>
              </bcs-table-column>
            </bcs-table>
          </div>
        </bk-form-item>

        <bk-form-item
          :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.disk.system')"
          property="systemDisk"
          error-display-type="normal"
          required>
          <div class="flex items-center">
            <bcs-select
              class="w-[220px]"
              :loading="diskLoading"
              :clearable="false"
              v-model="nodePool.systemDisk.diskType">
              <bcs-option
                v-for="disk in diskCategoryOptions"
                :key="disk.diskType"
                :id="disk.diskType"
                :name="disk.diskTypeName || disk.diskType" />
            </bcs-select>
            <bk-input
              class="w-[100px] ml-[10px]"
              type="number"
              int
              :min="20"
              :max="32768"
              v-model.number="nodePool.systemDisk.diskSize" />
            <span class="ml-[6px] text-[12px] text-[#63656E]">GiB</span>
          </div>
        </bk-form-item>

        <bk-form-item
          :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.disk.data')"
          property="dataDisks"
          error-display-type="normal">
          <bk-checkbox v-model="enableDataDisks" @change="handleToggleDataDisks">
            {{ $t('cluster.ca.nodePool.create.instanceTypeConfig.label.purchaseDataDisk') }}
          </bk-checkbox>
          <div v-if="enableDataDisks" class="mt-[10px] space-y-[8px]">
            <div
              v-for="(disk, idx) in nodePool.dataDisks"
              :key="idx"
              class="flex flex-wrap items-center gap-[8px]">
              <bcs-select
                class="w-[180px]"
                :clearable="false"
                v-model="disk.diskType">
                <bcs-option
                  v-for="item in diskCategoryOptions"
                  :key="item.diskType"
                  :id="item.diskType"
                  :name="item.diskTypeName || item.diskType" />
              </bcs-select>
              <bk-input
                class="w-[96px]"
                type="number"
                int
                :min="1"
                :max="32768"
                v-model.number="disk.diskSize" />
              <span class="text-[12px] text-[#63656E]">GiB</span>
              <bk-checkbox
                v-model="disk.autoFormatAndMount"
                @change="val => handleDataDiskFormatChange(idx, val)">
                {{ $t('zenlayerCa.label.formatAndMount') }}
              </bk-checkbox>
              <bk-input
                v-if="disk.autoFormatAndMount"
                class="w-[140px]"
                v-model.trim="disk.mountTarget"
                :placeholder="$t('zenlayerCa.placeholder.mountPoint')" />
              <bk-button
                text
                theme="danger"
                @click="handleRemoveDataDisk(idx)">
                {{ $t('generic.button.delete') }}
              </bk-button>
            </div>
            <bk-button
              v-if="nodePool.dataDisks.length < 8"
              text
              @click="handleAddDataDisk">
              + {{ $t('cluster.ca.nodePool.create.instanceTypeConfig.button.addDataDisks') }}
            </bk-button>
            <p class="text-[12px] text-[#979BA5] leading-[18px]">
              {{ $t('zenlayerCa.tips.dataDiskRule') }}
            </p>
          </div>
        </bk-form-item>

        <bk-form-item
          :label="$t('zenlayerCa.label.publicNetwork')"
          property="internetAccess"
          error-display-type="normal">
          <bk-checkbox v-model="nodePool.internetAccess.publicIPAssigned">
            {{ $t('cluster.ca.nodePool.create.instanceTypeConfig.publicIPAssigned.text') }}
          </bk-checkbox>
          <bk-alert
            v-if="showPublicNetworkWarning"
            class="mt-[8px]"
            type="warning"
            :title="$t('zenlayerCa.tips.publicNetworkRequiredWithoutNat')" />
          <div
            v-if="nodePool.internetAccess.publicIPAssigned"
            class="flex flex-wrap items-center gap-[10px] mt-[8px]">
            <bcs-select
              class="w-[190px]"
              clearable
              v-model="nodePool.internetAccess.internetChargeType"
              :placeholder="$t('zenlayerCa.placeholder.chargeType')">
              <bcs-option id="ByTrafficPackage" :name="$t('zenlayerCa.chargeType.byTrafficPackage')" />
              <bcs-option id="ByBandwidth" :name="$t('zenlayerCa.chargeType.byBandwidth')" />
              <bcs-option id="BandwidthCluster" :name="$t('zenlayerCa.chargeType.bandwidthCluster')" />
            </bcs-select>
            <div
              v-if="nodePool.internetAccess.internetChargeType !== 'BandwidthCluster'"
              class="flex items-center gap-[6px]">
              <bk-input
                class="w-[110px]"
                type="number"
                int
                :min="0"
                :max="10000"
                v-model.number="nodePool.internetAccess.internetMaxBandwidth" />
              <span class="text-[12px] text-[#63656E]">Mbps</span>
            </div>
            <bk-input
              v-if="nodePool.internetAccess.internetChargeType === 'BandwidthCluster'"
              class="w-[220px]"
              v-model.trim="nodePool.internetAccess.bandwidthPackageId"
              :placeholder="$t('zenlayerCa.placeholder.bandwidthClusterId')" />
          </div>
        </bk-form-item>
      </template>
    </DescList>

    <DescList
      v-if="!skipNodePool"
      class="mt-[24px]"
      size="middle"
      :title="$t('zenlayerCa.section.securityAndK8s')">
      <bk-form-item
        :label="$t('tke.label.securityGroup.text')"
        :desc="$t('zenlayerCa.tips.securityGroupDesc')"
        property="securityGroupID"
        error-display-type="normal">
        <div class="flex items-center gap-[8px]">
          <bcs-select
            class="flex-1 min-w-0"
            v-model="nodePool.securityGroupID"
            :loading="sgLoading"
            clearable
            searchable
            :placeholder="$t('zenlayerCa.placeholder.securityGroup')">
            <bcs-option
              v-for="item in securityGroups"
              :key="item.securityGroupID"
              :id="item.securityGroupID"
              :name="item.securityGroupName
                ? `${item.securityGroupName} (${item.securityGroupID})`
                : item.securityGroupID" />
          </bcs-select>
          <bk-button text :disabled="sgLoading" @click="loadSecurityGroups">
            {{ $t('generic.button.refresh') }}
          </bk-button>
        </div>
      </bk-form-item>

      <bk-form-item
        :label="$t('zenlayerCa.label.loginType')"
        property="login"
        error-display-type="normal"
        required>
        <div class="bk-button-group">
          <bk-button
            :class="{ 'is-selected': nodePool.loginType === 'password' }"
            @click="nodePool.loginType = 'password'">
            {{ $t('zenlayerCa.label.password') }}
          </bk-button>
          <bk-button
            :class="{ 'is-selected': nodePool.loginType === 'ssh' }"
            @click="nodePool.loginType = 'ssh'">
            {{ $t('zenlayerCa.label.sshKeyPair') }}
          </bk-button>
        </div>

        <div class="bg-[#F5F7FA] mt-[12px] p-[16px] rounded-[2px]">
          <template v-if="nodePool.loginType === 'password'">
            <div class="mb-[12px]">
              <div class="text-[12px] text-[#63656E] mb-[4px]">{{ $t('zenlayerCa.label.setPassword') }}</div>
              <bcs-input
                type="password"
                autocomplete="new-password"
                :maxlength="16"
                v-model="nodePool.initLoginPassword" />
            </div>
            <div>
              <div class="text-[12px] text-[#63656E] mb-[4px]">{{ $t('zenlayerCa.label.confirmPassword') }}</div>
              <bcs-input
                type="password"
                autocomplete="new-password"
                :maxlength="16"
                v-model="nodePool.confirmPassword" />
            </div>
            <p class="text-[12px] text-[#979BA5] mt-[8px] leading-[18px]">
              {{ $t('zenlayerCa.tips.passwordRule') }}
            </p>
          </template>
          <template v-else>
            <div class="flex items-center justify-between mb-[4px]">
              <span class="text-[12px] text-[#63656E]">{{ $t('zenlayerCa.label.sshKeyPair') }}</span>
              <bk-button text :disabled="keyPairLoading" @click="loadKeyPairs">
                {{ $t('generic.button.refresh') }}
              </bk-button>
            </div>
            <bcs-select
              class="bg-[#fff]"
              v-model="nodePool.keyPairID"
              :loading="keyPairLoading"
              searchable
              :placeholder="$t('zenlayerCa.placeholder.keyPair')">
              <bcs-option
                v-for="kp in keyPairs"
                :key="kp.KeyID"
                :id="kp.KeyID"
                :name="kp.KeyName ? `${kp.KeyName} (${kp.KeyID})` : kp.KeyID" />
            </bcs-select>
            <div class="mt-[12px]">
              <div class="text-[12px] text-[#63656E] mb-[4px]">
                {{ $t('zenlayerCa.label.sshPrivateKey') }}
              </div>
              <bcs-input
                class="bg-[#fff]"
                type="textarea"
                :rows="4"
                :placeholder="$t('cluster.ca.nodePool.create.loginType.ssh.placeholder.privateKey')"
                v-model="nodePool.keyPairSecret" />
              <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
                {{ $t('zenlayerCa.tips.sshPrivateKeyDesc') }}
              </p>
            </div>
          </template>
          <div class="mt-[12px] pt-[12px] border-t border-[#DCDEE5]">
            <div class="text-[12px] text-[#63656E] mb-[4px]">
              {{ $t('zenlayerCa.label.loginUsername') }}
            </div>
            <bcs-input
              class="bg-[#fff]"
              :maxlength="32"
              :placeholder="$t('zenlayerCa.placeholder.loginUsername')"
              v-model.trim="nodePool.initLoginUsername" />
            <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
              {{ $t('zenlayerCa.tips.loginUsernameDesc') }}
            </p>
          </div>
        </div>
      </bk-form-item>

      <bk-form-item
        :label="$t('k8s.label')"
        property="labels"
        error-display-type="normal">
        <KeyValue
          v-model="nodePool.labels"
          :min-item="0"
          :key-rules="[
            {
              message: $t('generic.validate.label'),
              validator: LABEL_KEY_REGEXP,
            },
            {
              message: $t('zenlayerCa.validate.reservedLabelDomain'),
              validator: validateNonReservedLabelKey,
            },
          ]"
          :value-rules="[
            {
              message: $t('generic.validate.label'),
              validator: LABEL_KEY_REGEXP,
            },
          ]" />
      </bk-form-item>
    </DescList>

    <div class="flex items-center h-[48px] bg-[#FAFBFD] px-[24px] fixed bottom-0 left-0 w-full bcs-border-top">
      <bk-button class="min-w-[88px]" :disabled="submitting" @click="handlePreStep">
        {{ $t('generic.button.pre') }}
      </bk-button>
      <bk-button
        theme="primary"
        class="ml10 min-w-[88px]"
        :loading="submitting"
        @click="handleConfirm">
        {{ $t('generic.button.confirm') }}
      </bk-button>
      <bk-button class="ml10" :disabled="submitting" @click="handleCancel">
        {{ $t('generic.button.cancel') }}
      </bk-button>
    </div>
  </bk-form>
</template>
<script setup lang="ts">
import { cloneDeep, sortBy } from 'lodash';
import { computed, PropType, ref, watch } from 'vue';

import { IInstanceType, IKeyItem, ISecurityGroup, ISubnet } from '../../../types/types';

import {
  cloudDiskTypes,
  cloudInstanceTypes,
  cloudKeyPairs,
  cloudSecurityGroups,
  cloudSubnets,
  cloudsZones,
} from '@/api/modules/cluster-manager';
import { LABEL_KEY_REGEXP } from '@/common/constant';
import DescList from '@/components/desc-list.vue';
import { useFocusOnErrorField } from '@/composables/use-focus-on-error-field';
import usePage from '@/composables/use-page';
import $i18n from '@/i18n/i18n-setup';
import $store from '@/store';
import TopoSelector from '@/views/cluster-manage/autoscaler/components/topo-select-tree.vue';
import KeyValue from '@/views/cluster-manage/components/key-value.vue';

const MAX_NODE_POOL_SIZE = 50;
const DEFAULT_DISK_CATEGORY = 'Standard NVMe SSD';
const PASSWORD_SPECIAL_CHARS = '`~!@$^*-_=+|;:,.?';
const NODE_POOL_NAME_RE = /^[a-z0-9]([a-z0-9-]{0,54}[a-z0-9])?$/;
const RESERVED_LABEL_DOMAINS = ['kubernetes.io', 'k8s.io', 'zks.zenlayer.com'];
const FORBIDDEN_MOUNT_POINTS = new Set([
  '/', '/bin', '/boot', '/dev', '/etc', '/lib', '/lib64', '/proc',
  '/root', '/run', '/sbin', '/sys', '/tmp', '/usr', '/var',
  '/var/lib/containerd', '/var/lib/kubelet', '/var/log/pods',
]);

const isValidZenlayerPassword = (pwd: string): boolean => {
  if (!pwd || pwd.length < 8 || pwd.length > 16) return false;
  let hasLetter = false;
  let hasDigit = false;
  let hasSpecial = false;
  for (const ch of pwd) {
    if ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
      hasLetter = true;
    } else if (ch >= '0' && ch <= '9') {
      hasDigit = true;
    } else if (PASSWORD_SPECIAL_CHARS.includes(ch)) {
      hasSpecial = true;
    } else {
      return false;
    }
  }
  return hasLetter && hasDigit && hasSpecial;
};

const validateNonReservedLabelKey = (key: string): boolean => {
  if (!key || !key.includes('/')) return true;
  const prefix = key.split('/')[0].toLowerCase();
  return !RESERVED_LABEL_DOMAINS.some(d => prefix === d || prefix.endsWith(`.${d}`));
};

interface IZoneItem {
  zone: string
  zoneName?: string
}

interface IDiskCategoryItem {
  diskType: string
  diskTypeName?: string
}

interface DataDiskFormItem {
  diskType: string
  diskSize: number
  autoFormatAndMount: boolean
  mountTarget: string
}

interface NodePoolForm {
  workerModuleID: string
  name: string
  desiredSize: number
  maxSize: number
  zone: string
  subnetID: string
  securityGroupID: string
  instanceType: string
  systemDisk: {
    diskType: string
    diskSize: number
  }
  dataDisks: DataDiskFormItem[]
  internetAccess: {
    publicIPAssigned: boolean
    internetChargeType: string
    internetMaxBandwidth: number
    bandwidthPackageId: string
  }
  loginType: 'password' | 'ssh'
  initLoginUsername: string
  initLoginPassword: string
  confirmPassword: string
  keyPairID: string
  keyPairSecret: string
  labels: Record<string, string>
}

const props = defineProps({
  cloudID: {
    type: String as PropType<CloudID>,
    default: 'zenlayer',
  },
  region: {
    type: String,
    default: '',
  },
  cloudAccountID: {
    type: String,
    default: '',
  },
  vpcID: {
    type: String,
    default: '',
  },
  natGatewayEnabled: {
    type: Boolean,
    default: false,
  },
  bkCloudID: {
    type: Number,
    default: 0,
  },
  active: {
    type: Boolean,
    default: false,
  },
  submitting: {
    type: Boolean,
    default: false,
  },
});

const emits = defineEmits(['pre', 'confirm', 'cancel']);

const user = computed(() => $store.state.user);
const skipNodePool = ref(false);
const enableDataDisks = ref(false);

const nodePool = ref<NodePoolForm>({
  workerModuleID: '',
  name: 'default-pool',
  desiredSize: 1,
  maxSize: 10,
  zone: '',
  subnetID: '',
  securityGroupID: '',
  instanceType: '',
  systemDisk: {
    diskType: DEFAULT_DISK_CATEGORY,
    diskSize: 50,
  },
  dataDisks: [],
  internetAccess: {
    publicIPAssigned: false,
    internetChargeType: '',
    internetMaxBandwidth: 0,
    bandwidthPackageId: '',
  },
  loginType: 'password',
  initLoginUsername: '',
  initLoginPassword: '',
  confirmPassword: '',
  keyPairID: '',
  keyPairSecret: '',
  labels: {},
});

const showPublicNetworkWarning = computed(() => (
  !props.natGatewayEnabled && !nodePool.value.internetAccess.publicIPAssigned
));

const zones = ref<IZoneItem[]>([]);
const zoneLoading = ref(false);
const subnets = ref<ISubnet[]>([]);
const subnetLoading = ref(false);
const securityGroups = ref<ISecurityGroup[]>([]);
const sgLoading = ref(false);
const allInstances = ref<IInstanceType[]>([]);
const instanceLoading = ref(false);
const instanceLoadError = ref(false);
const diskCategories = ref<IDiskCategoryItem[]>([]);
const diskLoading = ref(false);
const keyPairs = ref<IKeyItem[]>([]);
const keyPairLoading = ref(false);

const diskCategoryOptions = computed<IDiskCategoryItem[]>(() => {
  const defaults: IDiskCategoryItem[] = [
    { diskType: 'Standard NVMe SSD', diskTypeName: 'Standard NVMe SSD' },
    { diskType: 'Basic NVMe SSD', diskTypeName: 'Basic NVMe SSD' },
  ];
  return diskCategories.value.length ? diskCategories.value : defaults;
});

const formatSubnetLabel = (item: ISubnet): string => [
  item.subnetName || item.subnetID,
  item.subnetID,
  item.cidrRange,
].filter(Boolean).join(' · ');

const filterCPU = ref<number | 'ALL'>('ALL');
const filterMem = ref<number | 'ALL'>('ALL');
const instanceKeyword = ref('');

const cpuOptions = computed(() => sortBy(Array.from(new Set(allInstances.value.map(i => i.cpu)))));
const memOptions = computed(() => sortBy(Array.from(new Set(allInstances.value.map(i => i.memory)))));

const filteredInstances = computed(() => {
  const kw = instanceKeyword.value.toLowerCase();
  return allInstances.value.filter((item) => {
    if (filterCPU.value !== 'ALL' && item.cpu !== filterCPU.value) return false;
    if (filterMem.value !== 'ALL' && item.memory !== filterMem.value) return false;
    if (kw && !item.nodeType.toLowerCase().includes(kw) && !(item.nodeFamily || '').toLowerCase().includes(kw)) {
      return false;
    }
    return true;
  });
});

const {
  pagination,
  curPageData: pagedInstances,
  pageChange,
  pageSizeChange,
  handleResetPage,
} = usePage(filteredInstances);

const curInstance = computed(() => allInstances.value.find(i => i.nodeType === nodePool.value.instanceType));

const instanceRowClass = ({ row }: { row: IInstanceType }) => (row.status === 'SELL' ? 'table-row-enable' : 'table-row-disabled');

const handleSelectInstanceType = (row: IInstanceType) => {
  if (row.status !== 'SELL') return;
  nodePool.value.instanceType = row.nodeType;
};

const ensureSelectedInstanceValid = () => {
  const stillAvailable = filteredInstances.value.some(item => item.nodeType === nodePool.value.instanceType
    && item.status === 'SELL');
  if (!stillAvailable) {
    const preferred = filteredInstances.value.find(item => item.status === 'SELL' && Number(item.cpu) >= 4)
      || filteredInstances.value.find(item => item.status === 'SELL');
    nodePool.value.instanceType = preferred?.nodeType || '';
  }
};

let zoneReqSeq = 0;
const loadZones = async () => {
  if (!props.region || !props.cloudAccountID) return;
  zoneReqSeq += 1;
  const seq = zoneReqSeq;
  zoneLoading.value = true;
  try {
    const res = await cloudsZones({
      $cloudId: props.cloudID,
      region: props.region,
      accountID: props.cloudAccountID,
    }).catch(() => []);
    if (seq !== zoneReqSeq) return;
    zones.value = Array.isArray(res) ? res : [];
    if (!zones.value.some(z => z.zone === nodePool.value.zone)) {
      nodePool.value.zone = zones.value[0]?.zone || '';
    }
  } finally {
    if (seq === zoneReqSeq) {
      zoneLoading.value = false;
    }
  }
};

let subnetReqSeq = 0;
const loadSubnets = async () => {
  if (!props.region || !props.cloudAccountID || !props.vpcID) {
    subnets.value = [];
    nodePool.value.subnetID = '';
    return;
  }
  subnetReqSeq += 1;
  const seq = subnetReqSeq;
  subnetLoading.value = true;
  try {
    const res = await cloudSubnets({
      $cloudId: props.cloudID,
      region: props.region,
      accountID: props.cloudAccountID,
      vpcID: props.vpcID,
    }).catch(() => []);
    if (seq !== subnetReqSeq) return;
    subnets.value = Array.isArray(res) ? res : [];
    if (nodePool.value.subnetID && !subnets.value.some(s => s.subnetID === nodePool.value.subnetID)) {
      nodePool.value.subnetID = '';
    }
  } finally {
    if (seq === subnetReqSeq) {
      subnetLoading.value = false;
    }
  }
};

let sgReqSeq = 0;
const loadSecurityGroups = async () => {
  if (!props.cloudAccountID) return;
  sgReqSeq += 1;
  const seq = sgReqSeq;
  sgLoading.value = true;
  try {
    const res = await cloudSecurityGroups({
      $cloudId: props.cloudID,
      region: props.region,
      accountID: props.cloudAccountID,
    }).catch(() => []);
    if (seq !== sgReqSeq) return;
    securityGroups.value = Array.isArray(res) ? res : [];
  } finally {
    if (seq === sgReqSeq) {
      sgLoading.value = false;
    }
  }
};

let instReqSeq = 0;
const loadInstanceTypes = async () => {
  if (!nodePool.value.zone || !props.cloudAccountID || !props.region) return;
  instReqSeq += 1;
  const seq = instReqSeq;
  instanceLoading.value = true;
  instanceLoadError.value = false;
  try {
    const res = await cloudInstanceTypes({
      $cloudId: props.cloudID,
      region: props.region,
      zone: nodePool.value.zone,
      accountID: props.cloudAccountID,
    });
    if (seq !== instReqSeq) return;
    allInstances.value = Array.isArray(res) ? res : [];
    handleResetPage();
    ensureSelectedInstanceValid();
  } catch {
    if (seq !== instReqSeq) return;
    allInstances.value = [];
    instanceLoadError.value = true;
  } finally {
    if (seq === instReqSeq) {
      instanceLoading.value = false;
    }
  }
};

let diskReqSeq = 0;
const loadDiskTypes = async () => {
  if (!nodePool.value.zone || !props.cloudAccountID || !props.region) return;
  diskReqSeq += 1;
  const seq = diskReqSeq;
  diskLoading.value = true;
  try {
    const res = await cloudDiskTypes({
      $cloudId: props.cloudID,
      region: props.region,
      accountID: props.cloudAccountID,
      zones: [nodePool.value.zone],
      instanceFamilies: [curInstance.value?.nodeFamily || 'default'],
      diskChargeType: 'POSTPAID_BY_HOUR',
      cpu: curInstance.value?.cpu || 1,
      memory: curInstance.value?.memory || 1,
    }).catch(() => []);
    if (seq !== diskReqSeq) return;
    diskCategories.value = Array.isArray(res) ? res : [];
    if (diskCategories.value.length > 0
      && !diskCategories.value.some(d => d.diskType === nodePool.value.systemDisk.diskType)) {
      nodePool.value.systemDisk.diskType = diskCategories.value[0].diskType;
    }
  } finally {
    if (seq === diskReqSeq) {
      diskLoading.value = false;
    }
  }
};

let kpReqSeq = 0;
const loadKeyPairs = async () => {
  if (!props.cloudAccountID) return;
  kpReqSeq += 1;
  const seq = kpReqSeq;
  keyPairLoading.value = true;
  try {
    const res = await cloudKeyPairs({
      $cloudId: props.cloudID,
      region: props.region,
      accountID: props.cloudAccountID,
    }).catch(() => []);
    if (seq !== kpReqSeq) return;
    keyPairs.value = Array.isArray(res) ? res : [];
  } finally {
    if (seq === kpReqSeq) {
      keyPairLoading.value = false;
    }
  }
};

const loadStepResources = () => {
  if (!props.region || !props.cloudAccountID) return;
  loadZones();
  loadSecurityGroups();
  loadKeyPairs();
  if (props.vpcID) {
    loadSubnets();
  }
};

watch([() => props.region, () => props.cloudAccountID], () => {
  zones.value = [];
  subnets.value = [];
  securityGroups.value = [];
  allInstances.value = [];
  diskCategories.value = [];
  keyPairs.value = [];
  nodePool.value.zone = '';
  nodePool.value.subnetID = '';
  nodePool.value.securityGroupID = '';
  nodePool.value.instanceType = '';
  nodePool.value.keyPairID = '';
  if (props.active && !skipNodePool.value) {
    loadStepResources();
  }
});

watch(() => props.vpcID, () => {
  nodePool.value.subnetID = '';
  subnets.value = [];
  if (props.active && !skipNodePool.value && props.vpcID) {
    loadSubnets();
  }
});

watch([() => props.active, skipNodePool], ([isActive, skipped]) => {
  if (isActive && !skipped && zones.value.length === 0) {
    loadStepResources();
  }
});

watch(() => nodePool.value.zone, (zone) => {
  if (!zone || skipNodePool.value) return;
  loadInstanceTypes();
  loadDiskTypes();
});

watch(() => nodePool.value.internetAccess.internetChargeType, (chargeType) => {
  if (chargeType === 'ByBandwidth' && !(Number(nodePool.value.internetAccess.internetMaxBandwidth) > 0)) {
    nodePool.value.internetAccess.internetMaxBandwidth = 5;
  }
});

watch([filterCPU, filterMem, instanceKeyword], () => {
  handleResetPage();
  ensureSelectedInstanceValid();
});

watch(() => nodePool.value.loginType, (type) => {
  if (type === 'password') {
    nodePool.value.keyPairID = '';
    nodePool.value.keyPairSecret = '';
  } else {
    nodePool.value.initLoginPassword = '';
    nodePool.value.confirmPassword = '';
  }
});

const handleDataDiskFormatChange = (idx: number, checked: boolean) => {
  if (!checked && nodePool.value.dataDisks[idx]) {
    nodePool.value.dataDisks[idx].mountTarget = '';
  }
};

const handleToggleDataDisks = (checked: boolean) => {
  if (checked && nodePool.value.dataDisks.length === 0) {
    nodePool.value.dataDisks.push({
      diskType: diskCategoryOptions.value[0]?.diskType || DEFAULT_DISK_CATEGORY,
      diskSize: 100,
      autoFormatAndMount: true,
      mountTarget: '/data',
    });
  }
};

const handleAddDataDisk = () => {
  const nextIdx = nodePool.value.dataDisks.length + 1;
  nodePool.value.dataDisks.push({
    diskType: diskCategoryOptions.value[0]?.diskType || DEFAULT_DISK_CATEGORY,
    diskSize: 100 + nextIdx * 10,
    autoFormatAndMount: true,
    mountTarget: `/data${nextIdx}`,
  });
};

const handleRemoveDataDisk = (idx: number) => {
  nodePool.value.dataDisks.splice(idx, 1);
  if (nodePool.value.dataDisks.length === 0) {
    enableDataDisks.value = false;
  }
};

const nodePoolRules = computed(() => ({
  workerModuleID: [
    {
      required: true,
      message: $i18n.t('generic.validate.required'),
      trigger: 'change',
    },
  ],
  name: [
    {
      trigger: 'blur',
      message: $i18n.t('zenlayerCa.tips.nameRule'),
      validator: () => skipNodePool.value || NODE_POOL_NAME_RE.test(nodePool.value.name || ''),
    },
  ],
  desiredSize: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.desiredRange', [MAX_NODE_POOL_SIZE]),
      validator: () => {
        if (skipNodePool.value) return true;
        const desired = Number(nodePool.value.desiredSize);
        const max = Number(nodePool.value.maxSize);
        return Number.isInteger(desired) && Number.isInteger(max)
          && desired >= 0 && desired <= MAX_NODE_POOL_SIZE
          && max >= 1 && max <= MAX_NODE_POOL_SIZE
          && desired <= max;
      },
    },
  ],
  zone: [
    {
      trigger: 'change',
      message: $i18n.t('generic.validate.required'),
      validator: () => skipNodePool.value || Boolean(nodePool.value.zone),
    },
  ],
  instanceType: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.instanceRequired'),
      validator: () => skipNodePool.value || Boolean(nodePool.value.instanceType),
    },
  ],
  systemDisk: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.systemDiskSize', [20]),
      validator: () => {
        if (skipNodePool.value) return true;
        const size = Number(nodePool.value.systemDisk.diskSize);
        return Boolean(nodePool.value.systemDisk.diskType)
          && Number.isInteger(size) && size >= 20 && size <= 32768;
      },
    },
  ],
  dataDisks: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.dataDiskInvalid'),
      validator: () => {
        if (skipNodePool.value || !enableDataDisks.value) return true;
        const mountPoints = new Set<string>();
        const formattedSizes = new Set<number>();
        for (const d of nodePool.value.dataDisks) {
          const size = Number(d.diskSize);
          if (!Number.isInteger(size) || size < 1 || size > 32768) return false;
          if (d.autoFormatAndMount) {
            const mp = (d.mountTarget || '').trim();
            if (!mp.startsWith('/') || FORBIDDEN_MOUNT_POINTS.has(mp) || mountPoints.has(mp)) {
              return false;
            }
            if (formattedSizes.has(size)) return false;
            mountPoints.add(mp);
            formattedSizes.add(size);
          } else if ((d.mountTarget || '').trim()) {
            return false;
          }
        }
        return true;
      },
    },
  ],
  internetAccess: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.publicNetworkInvalid'),
      validator: () => {
        if (skipNodePool.value) return true;
        const net = nodePool.value.internetAccess;
        if (!net.publicIPAssigned) return true;
        if (net.internetChargeType === 'ByBandwidth') {
          return Number.isInteger(Number(net.internetMaxBandwidth)) && Number(net.internetMaxBandwidth) > 0;
        }
        if (net.internetChargeType === 'BandwidthCluster') {
          return Boolean((net.bandwidthPackageId || '').trim());
        }
        return Number(net.internetMaxBandwidth) >= 0;
      },
    },
  ],
  login: [
    {
      trigger: 'blur',
      message: $i18n.t('zenlayerCa.validate.loginInvalid'),
      validator: () => {
        if (skipNodePool.value) return true;
        const username = (nodePool.value.initLoginUsername || '').trim();
        if (username && !/^[a-zA-Z0-9._-]{1,32}$/.test(username)) {
          return false;
        }
        if (nodePool.value.loginType === 'ssh') {
          return Boolean(nodePool.value.keyPairID);
        }
        return isValidZenlayerPassword(nodePool.value.initLoginPassword)
          && nodePool.value.initLoginPassword === nodePool.value.confirmPassword;
      },
    },
  ],
}));

const formRef = ref<any>();
const validate = async () => {
  const result = await formRef.value?.validate().catch(() => false);
  return !!result;
};

const buildPayload = () => {
  const np = nodePool.value;
  const basePayload: Record<string, any> = {
    clusterBasicSettings: {
      module: {
        workerModuleID: np.workerModuleID,
      },
    },
    nodeGroups: [],
  };
  if (skipNodePool.value) {
    return basePayload;
  }

  const disks = enableDataDisks.value
    ? np.dataDisks.map(d => ({
      diskType: d.diskType,
      diskSize: String(d.diskSize),
      autoFormatAndMount: Boolean(d.autoFormatAndMount),
      mountTarget: d.autoFormatAndMount ? d.mountTarget.trim() : '',
    }))
    : [];
  const labels = cloneDeep(np.labels);
  const internetAccess = {
    publicIPAssigned: np.internetAccess.publicIPAssigned,
    internetChargeType: np.internetAccess.publicIPAssigned ? np.internetAccess.internetChargeType : '',
    internetMaxBandwidth: np.internetAccess.publicIPAssigned && np.internetAccess.internetChargeType !== 'BandwidthCluster'
      ? String(np.internetAccess.internetMaxBandwidth || 0)
      : '0',
    bandwidthPackageId: np.internetAccess.publicIPAssigned && np.internetAccess.internetChargeType === 'BandwidthCluster'
      ? np.internetAccess.bandwidthPackageId.trim()
      : '',
  };

  basePayload.nodeGroups = [
    {
      name: np.name,
      status: 'CREATING',
      region: props.region,
      provider: props.cloudID,
      creator: user.value.username,
      nodeOS: '',
      enableAutoscale: false,
      area: {
        bkCloudID: props.bkCloudID || 0,
      },
      labels,
      autoScaling: {
        vpcID: props.vpcID || '',
        subnetIDs: props.vpcID && np.subnetID ? [np.subnetID] : [],
        zones: [np.zone],
        minSize: 0,
        maxSize: Number(np.maxSize),
        desiredSize: Number(np.desiredSize),
      },
      launchTemplate: {
        CPU: curInstance.value?.cpu || 0,
        Mem: curInstance.value?.memory || 0,
        instanceType: np.instanceType,
        instanceChargeType: 'POSTPAID_BY_HOUR',
        imageInfo: {
          imageID: '',
          imageName: '',
          imageType: 'OFFICIAL',
        },
        systemDisk: {
          diskType: np.systemDisk.diskType,
          diskSize: String(np.systemDisk.diskSize),
        },
        internetAccess,
        securityGroupIDs: np.securityGroupID ? [np.securityGroupID] : [],
        initLoginUsername: np.initLoginUsername.trim(),
        initLoginPassword: np.loginType === 'password' ? np.initLoginPassword : '',
        ...(np.loginType === 'ssh'
          ? {
            keyPair: {
              keyID: np.keyPairID,
              ...(np.keyPairSecret.trim() ? { keySecret: np.keyPairSecret.trim() } : {}),
            },
          }
          : {}),
      },
      nodeTemplate: {
        labels,
        taints: [],
        runtime: {
          containerRuntime: 'containerd',
          runtimeVersion: '',
        },
        dataDisks: disks,
        image: {
          imageID: '',
          imageName: '',
          imageType: 'OFFICIAL',
        },
        preStartUserScript: '',
        userScript: '',
        scaleInPreScript: '',
        scaleInPostScript: '',
      },
    },
  ];
  return basePayload;
};

const handlePreStep = () => {
  emits('pre');
};

const { focusOnErrorField } = useFocusOnErrorField();
const handleConfirm = async () => {
  const valid = await validate();
  if (!valid) {
    focusOnErrorField();
    return;
  }
  emits('confirm', buildPayload());
};

const handleCancel = () => {
  emits('cancel');
};

defineExpose({
  validate,
});
</script>
<style scoped lang="postcss">
.zks-create-nodes-form {
  padding-bottom: 64px;
  >>> .unset-form-content-width .bk-form-content {
    max-width: none;
  }
  >>> .table-row-enable {
    cursor: pointer;
  }
  >>> .table-row-disabled {
    cursor: not-allowed;
    color: #C4C6CC;
  }
}
</style>
