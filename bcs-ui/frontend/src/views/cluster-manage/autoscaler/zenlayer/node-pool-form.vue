<!-- eslint-disable max-len -->
<template>
  <bk-form
    class="zks-nodepool-form"
    :label-width="160"
    :model="form"
    :rules="formRules"
    ref="formRef">
    <DescList size="middle" :title="$t('generic.title.basicInfo')">
      <bk-form-item
        :label="$t('cluster.ca.nodePool.label.name')"
        property="name"
        error-display-type="normal"
        required>
        <bk-input
          v-model.trim="form.name"
          :maxlength="56"
          :placeholder="$t('zenlayerCa.placeholder.name')" />
        <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.nameRule') }}
        </p>
      </bk-form-item>

      <bk-form-item
        :label="$t('cluster.ca.nodePool.create.enableAutoscale.title')"
        :desc="$t('zenlayerCa.tips.enableAutoscale')">
        <bk-checkbox v-model="form.enableAutoscale" :disabled="isEdit">
          {{ $t('zenlayerCa.label.enableAutoscaleCheckbox') }}
        </bk-checkbox>
        <p v-if="isEdit" class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.editAutoscaleSwitch') }}
        </p>
      </bk-form-item>

      <bk-form-item
        v-if="!isEdit && !form.enableAutoscale"
        :label="$t('cluster.ca.nodePool.label.nodeCounts')"
        property="desiredSize"
        error-display-type="normal"
        required
        key="zks-np-desired-size">
        <div class="flex items-center gap-[16px]">
          <bk-input
            class="w-[140px]"
            type="number"
            int
            :min="0"
            :max="MAX_NODE_POOL_SIZE"
            v-model.number="form.desiredSize" />
          <span class="text-[12px] text-[#63656E]">
            {{ $t('zenlayerCa.label.maxSize') }}
          </span>
          <bk-input
            class="w-[140px]"
            type="number"
            int
            :min="Math.max(1, Number(form.desiredSize) || 0)"
            :max="MAX_NODE_POOL_SIZE"
            v-model.number="form.maxSize" />
        </div>
        <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.maxPoolCap', [MAX_NODE_POOL_SIZE]) }}
        </p>
      </bk-form-item>

      <bk-form-item
        v-else
        :label="$t('zenlayerCa.label.scalingRange')"
        property="scalingRange"
        error-display-type="normal"
        required
        key="zks-np-scaling-range">
        <div class="flex flex-wrap items-center gap-[12px]">
          <span class="text-[12px] text-[#63656E]">
            {{ $t('zenlayerCa.label.minSize') }}
          </span>
          <bk-input
            class="w-[120px]"
            type="number"
            int
            :min="0"
            :max="MAX_NODE_POOL_SIZE"
            v-model.number="form.minSize" />
          <span class="text-[12px] text-[#63656E]">
            {{ $t('zenlayerCa.label.maxSize') }}
          </span>
          <bk-input
            class="w-[120px]"
            type="number"
            int
            :min="Math.max(1, Number(form.minSize) || 0, isEdit ? currentDesiredSize : 0)"
            :max="MAX_NODE_POOL_SIZE"
            v-model.number="form.maxSize" />
          <span v-if="isEdit" class="text-[12px] text-[#979BA5]">
            ({{ $t('zenlayerCa.tips.currentDesired', [currentDesiredSize]) }})
          </span>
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
            v-model="form.zone"
            :loading="zoneLoading"
            :disabled="isEdit"
            :clearable="false"
            searchable
            :placeholder="$t('zenlayerCa.placeholder.zone')">
            <bcs-option
              v-for="item in zoneOptions"
              :key="item.zone"
              :id="item.zone"
              :name="item.zoneName && item.zoneName !== item.zone ? `${item.zoneName} (${item.zone})` : item.zone" />
          </bcs-select>
          <bk-button v-if="!isEdit" text class="shrink-0 whitespace-nowrap" :disabled="zoneLoading" @click="loadZones">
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
        <div class="flex items-center gap-[8px]">
          <bcs-select
            class="flex-1 min-w-0"
            v-model="form.subnetID"
            :loading="subnetLoading"
            :disabled="!vpcID"
            clearable
            searchable
            :placeholder="$t('zenlayerCa.placeholder.subnet')">
            <bcs-option
              v-for="item in subnets"
              :key="item.subnetID"
              :id="item.subnetID"
              :name="formatSubnetLabel(item)" />
          </bcs-select>
          <bk-button text class="shrink-0 whitespace-nowrap" :disabled="subnetLoading || !vpcID" @click="loadSubnets">
            {{ $t('generic.button.refresh') }}
          </bk-button>
        </div>
      </bk-form-item>

      <bk-form-item
        :label="$t('cluster.create.aws.securityGroup.text')"
        :desc="$t('zenlayerCa.tips.securityGroupDesc')"
        property="securityGroupID"
        error-display-type="normal">
        <div class="flex items-center gap-[8px]">
          <bcs-select
            class="flex-1 min-w-0"
            v-model="form.securityGroupID"
            :loading="sgLoading"
            clearable
            searchable
            :placeholder="$t('zenlayerCa.placeholder.securityGroup')">
            <bcs-option
              v-for="sg in securityGroups"
              :key="sg.securityGroupID"
              :id="sg.securityGroupID"
              :name="sg.securityGroupName ? `${sg.securityGroupName} (${sg.securityGroupID})` : sg.securityGroupID" />
          </bcs-select>
          <bk-button text class="shrink-0 whitespace-nowrap" :disabled="sgLoading" @click="loadSecurityGroups">
            {{ $t('generic.button.refresh') }}
          </bk-button>
        </div>
      </bk-form-item>
    </DescList>

    <DescList class="mt-[24px]" size="middle" :title="$t('zenlayerCa.section.instanceAndStorage')">
      <bk-form-item
        :label="$t('cluster.ca.nodePool.label.system')"
        property="imageID"
        error-display-type="normal"
        required>
        <div class="flex items-center gap-[8px]">
          <bcs-select
            class="flex-1 min-w-0"
            v-model="form.imageID"
            :loading="osLoading"
            :disabled="isEdit"
            :clearable="false"
            searchable
            :placeholder="$t('zenlayerCa.placeholder.image')">
            <bcs-option
              v-for="img in osImageOptions"
              :key="img.imageID"
              :id="img.imageID"
              :name="formatImageLabel(img)" />
          </bcs-select>
          <bk-button v-if="!isEdit" text class="shrink-0 whitespace-nowrap" :disabled="osLoading" @click="loadOsImages">
            {{ $t('generic.button.refresh') }}
          </bk-button>
        </div>
        <p v-if="minSystemDiskSize > 0" class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.imageMinDisk', [minSystemDiskSize]) }}
        </p>
      </bk-form-item>

      <bk-form-item
        :label="$t('zenlayerCa.label.runtime')"
        property="runtimeVersion"
        error-display-type="normal">
        <div class="flex items-center gap-[10px]">
          <bk-input class="w-[140px] shrink-0" value="containerd" disabled />
          <bcs-select
            class="flex-1 min-w-0"
            v-model="form.runtimeVersion"
            :loading="runtimeLoading"
            clearable
            searchable
            :placeholder="$t('zenlayerCa.placeholder.runtimeVersion')">
            <bcs-option
              v-for="ver in runtimeVersionOptions"
              :key="ver"
              :id="ver"
              :name="ver" />
          </bcs-select>
        </div>
        <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.runtimeNewNodesOnly') }}
        </p>
      </bk-form-item>

      <bk-form-item
        :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.title')"
        property="instanceType"
        error-display-type="normal"
        class="unset-form-content-width"
        required>
        <div v-if="isEdit" class="max-w-[600px]">
          <bk-input
            :value="selectedInstanceSpecText ? `${form.instanceType} (${selectedInstanceSpecText})` : form.instanceType"
            disabled />
        </div>
        <div v-else class="max-w-[820px]">
          <div class="flex flex-wrap items-center gap-[8px] mb-[12px]">
            <div class="flex items-center">
              <span class="prefix">CPU</span>
              <bcs-select
                v-model="filterCPU"
                :clearable="false"
                :placeholder="' '"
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
                :placeholder="' '"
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
            <bk-button text :disabled="instanceLoading || !form.zone" @click="loadInstanceTypes">
              {{ $t('generic.button.refresh') }}
            </bk-button>
          </div>
          <p v-if="instanceLoadError" role="alert" class="text-[12px] text-[#EA3636] mb-[8px]">
            {{ $t('zenlayerCa.tips.instanceLoadFailed') }}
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
              min-width="180"
              show-overflow-tooltip>
              <template #default="{ row }">
                <bcs-radio
                  :value="form.instanceType === row.nodeType"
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
            <bcs-table-column label="CPU" prop="cpu" width="84" align="right">
              <template #default="{ row }">{{ `${row.cpu}${$t('units.suffix.cores')}` }}</template>
            </bcs-table-column>
            <bcs-table-column :label="$t('generic.label.mem')" prop="memory" width="84" align="right">
              <template #default="{ row }">{{ `${row.memory}G` }}</template>
            </bcs-table-column>
            <bcs-table-column :label="$t('generic.label.status')" width="88">
              <template #default="{ row }">
                <span :class="row.status === 'SELL' ? 'text-[#2DCB56]' : 'text-[#979BA5]'">
                  {{ row.status === 'SELL'
                    ? $t('cluster.ca.nodePool.create.instanceTypeConfig.status.sell')
                    : $t('cluster.ca.nodePool.create.instanceTypeConfig.status.soldOut') }}
                </span>
              </template>
            </bcs-table-column>
          </bcs-table>
          <p class="text-[12px] text-[#979BA5] mt-[6px] leading-[18px]">
            {{ $t('zenlayerCa.tips.instancePodIpHint') }}
          </p>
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
            :disabled="isEdit"
            :loading="diskLoading"
            :clearable="false"
            v-model="form.systemDisk.diskType">
            <bcs-option
              v-for="disk in diskCategoryOptions"
              :key="disk.diskType"
              :id="disk.diskType"
              :name="disk.diskTypeName || disk.diskType" />
          </bcs-select>
          <bk-input
            class="w-[110px] ml-[10px]"
            type="number"
            int
            :disabled="isEdit"
            :min="effectiveMinSystemDiskSize"
            :max="32768"
            v-model.number="form.systemDisk.diskSize" />
          <span class="ml-[6px] text-[12px] text-[#63656E]">GiB</span>
        </div>
      </bk-form-item>

      <bk-form-item
        :label="$t('cluster.ca.nodePool.create.instanceTypeConfig.disk.data')"
        property="dataDisks"
        error-display-type="normal"
        class="unset-form-content-width">
        <bk-checkbox
          v-model="enableDataDisks"
          :disabled="isEdit"
          @change="handleToggleDataDisks">
          {{ $t('cluster.ca.nodePool.create.instanceTypeConfig.label.purchaseDataDisk') }}
        </bk-checkbox>
        <div v-if="enableDataDisks" class="mt-[10px] space-y-[8px]">
          <div
            v-for="(disk, idx) in form.dataDisks"
            :key="idx"
            class="flex flex-wrap items-center gap-[8px]">
            <bcs-select
              class="w-[200px]"
              :disabled="isEdit"
              :clearable="false"
              v-model="disk.diskType">
              <bcs-option
                v-for="item in diskCategoryOptions"
                :key="item.diskType"
                :id="item.diskType"
                :name="item.diskTypeName || item.diskType" />
            </bcs-select>
            <bk-input
              class="w-[100px]"
              type="number"
              int
              :disabled="isEdit"
              :min="1"
              :max="32768"
              v-model.number="disk.diskSize" />
            <span class="text-[12px] text-[#63656E]">GiB</span>
            <bk-checkbox
              v-model="disk.autoFormatAndMount"
              :disabled="isEdit"
              @change="val => handleDataDiskFormatChange(idx, val)">
              {{ $t('zenlayerCa.label.formatAndMount') }}
            </bk-checkbox>
            <bk-input
              v-if="disk.autoFormatAndMount"
              class="w-[180px]"
              :disabled="isEdit"
              v-model.trim="disk.mountTarget"
              :placeholder="$t('zenlayerCa.placeholder.mountPoint')" />
            <bk-button
              v-if="!isEdit"
              text
              theme="danger"
              @click="handleRemoveDataDisk(idx)">
              {{ $t('generic.button.delete') }}
            </bk-button>
          </div>
          <bk-button
            v-if="!isEdit && form.dataDisks.length < 8"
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
        <bk-checkbox v-model="form.internetAccess.publicIPAssigned">
          {{ $t('cluster.ca.nodePool.create.instanceTypeConfig.publicIPAssigned.text') }}
        </bk-checkbox>
        <bk-alert
          v-if="showPublicNetworkWarning"
          class="mt-[8px]"
          type="warning"
          :title="$t('zenlayerCa.tips.publicNetworkRequiredWithoutNat')" />
        <div v-if="form.internetAccess.publicIPAssigned" class="flex flex-wrap items-center gap-[10px] mt-[8px]">
          <bcs-select
            class="w-[190px]"
            clearable
            v-model="form.internetAccess.internetChargeType"
            :placeholder="$t('zenlayerCa.placeholder.chargeType')">
            <bcs-option id="ByTrafficPackage" :name="$t('zenlayerCa.chargeType.byTrafficPackage')" />
            <bcs-option id="ByBandwidth" :name="$t('zenlayerCa.chargeType.byBandwidth')" />
            <bcs-option id="BandwidthCluster" :name="$t('zenlayerCa.chargeType.bandwidthCluster')" />
          </bcs-select>
          <div
            v-if="form.internetAccess.internetChargeType !== 'BandwidthCluster'"
            class="flex items-center gap-[6px]">
            <bk-input
              class="w-[110px]"
              type="number"
              int
              :min="0"
              :max="10000"
              v-model.number="form.internetAccess.internetMaxBandwidth" />
            <span class="text-[12px] text-[#63656E]">Mbps</span>
          </div>
          <bk-input
            v-if="form.internetAccess.internetChargeType === 'BandwidthCluster'"
            class="w-[220px]"
            v-model.trim="form.internetAccess.bandwidthPackageId"
            :placeholder="$t('zenlayerCa.placeholder.bandwidthClusterId')" />
        </div>
      </bk-form-item>
    </DescList>

    <DescList class="mt-[24px]" size="middle" :title="$t('zenlayerCa.section.securityAndK8s')">
      <bk-form-item
        v-if="!isEdit"
        :label="$t('zenlayerCa.label.loginType')"
        property="login"
        error-display-type="normal"
        required>
        <div class="bk-button-group">
          <bk-button
            :class="{ 'is-selected': form.loginType === 'password' }"
            @click="form.loginType = 'password'">
            {{ $t('zenlayerCa.label.password') }}
          </bk-button>
          <bk-button
            :class="{ 'is-selected': form.loginType === 'ssh' }"
            @click="form.loginType = 'ssh'">
            {{ $t('zenlayerCa.label.sshKeyPair') }}
          </bk-button>
        </div>

        <div class="bg-[#F5F7FA] mt-[12px] p-[16px] rounded-[2px]">
          <template v-if="form.loginType === 'password'">
            <div class="mb-[12px]">
              <div class="text-[12px] text-[#63656E] mb-[4px]">{{ $t('zenlayerCa.label.setPassword') }}</div>
              <bcs-input
                type="password"
                autocomplete="new-password"
                :maxlength="16"
                v-model="form.initLoginPassword" />
            </div>
            <div>
              <div class="text-[12px] text-[#63656E] mb-[4px]">{{ $t('zenlayerCa.label.confirmPassword') }}</div>
              <bcs-input
                type="password"
                autocomplete="new-password"
                :maxlength="16"
                v-model="form.confirmPassword" />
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
              v-model="form.keyPairID"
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
                v-model="form.keyPairSecret" />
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
              v-model.trim="form.initLoginUsername" />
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
          v-model="form.labels"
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

      <bk-form-item
        :label="$t('k8s.taint')"
        property="taints"
        error-display-type="normal"
        class="unset-form-content-width">
        <div class="max-w-[680px]">
          <span
            v-if="!form.taints.length"
            class="inline-flex items-center text-[12px] text-[#3A84FF] cursor-pointer"
            @click="handleAddTaint">
            <i class="bk-icon icon-plus-circle-shape mr-[4px]"></i>
            {{ $t('generic.button.add') }}
          </span>
          <Taints
            v-else
            :effect-options="taintEffectOptions"
            :min-item="0"
            v-model="form.taints" />
        </div>
      </bk-form-item>

      <bk-form-item
        v-if="!isEdit"
        :label="$t('zenlayerCa.label.instanceTags')"
        property="tags"
        error-display-type="normal">
        <KeyValue
          v-model="form.tags"
          :min-item="0" />
        <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.instanceTagRule') }}
        </p>
      </bk-form-item>

      <bk-form-item
        v-if="!isEdit"
        :label="$t('zenlayerCa.label.initScript')"
        property="initScript"
        error-display-type="normal">
        <bk-input
          type="textarea"
          :rows="4"
          v-model="form.initScript"
          :placeholder="$t('zenlayerCa.placeholder.initScript')" />
        <p class="text-[12px] text-[#979BA5] mt-[4px] leading-[18px]">
          {{ $t('zenlayerCa.tips.initScriptRule') }}
        </p>
      </bk-form-item>
    </DescList>
  </bk-form>
</template>
<script setup lang="ts">
import { cloneDeep, sortBy } from 'lodash';
import { computed, onMounted, PropType, ref, watch } from 'vue';

import {
  cloudDiskTypes,
  cloudInstanceTypes,
  cloudKeyPairs,
  cloudOsImage,
  cloudSecurityGroups,
  cloudsRuntimeInfo,
  cloudSubnets,
  cloudsZones,
} from '@/api/modules/cluster-manager';
import { LABEL_KEY_DOMAIN, LABEL_KEY_MAXL, LABEL_KEY_PATH, LABEL_KEY_REGEXP, TAINT_VALUE } from '@/common/constant';
import DescList from '@/components/desc-list.vue';
import usePage from '@/composables/use-page';
import $i18n from '@/i18n/i18n-setup';
import $store from '@/store';
import KeyValue from '@/views/cluster-manage/components/key-value.vue';
import Taints, { ITaint } from '@/views/cluster-manage/components/new-taints.vue';
import {
  IImageItem,
  IInstanceType,
  IKeyItem,
  ISecurityGroup,
  ISubnet,
} from '@/views/cluster-manage/types/types';

const MAX_NODE_POOL_SIZE = 50;
const MAX_INIT_SCRIPT_BYTES = 24576;
const DEFAULT_DISK_CATEGORY = 'Standard NVMe SSD';
const MIN_SYSTEM_DISK_PREFIX = 'minSystemDiskSize=';
const NODE_POOL_NAME_REGEXP = /^[a-z0-9]([a-z0-9-]{0,54}[a-z0-9])?$/;
const PASSWORD_SPECIAL_CHARS = '`~!@$^*-_=+|;:,.?';
const RESERVED_LABEL_DOMAINS = ['kubernetes.io', 'k8s.io', 'zks.zenlayer.com'];
const FORBIDDEN_MOUNT_POINTS = new Set([
  '/', '/bin', '/boot', '/dev', '/etc', '/lib', '/lib64', '/proc',
  '/root', '/run', '/sbin', '/sys', '/tmp', '/usr', '/var',
  '/var/lib/containerd', '/var/lib/kubelet', '/var/log/pods',
]);
const taintEffectOptions = ['NoSchedule', 'PreferNoSchedule', 'NoExecute'];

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
  if (!key) return true;
  const slashIdx = key.indexOf('/');
  if (slashIdx < 0) return true;
  const prefix = key.slice(0, slashIdx).toLowerCase();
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

interface NodePoolFormState {
  name: string
  enableAutoscale: boolean
  desiredSize: number
  minSize: number
  maxSize: number
  zone: string
  subnetID: string
  securityGroupID: string
  imageID: string
  runtimeVersion: string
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
  taints: ITaint[]
  tags: Record<string, string>
  initScript: string
}

const props = defineProps({
  cluster: {
    type: Object as PropType<Record<string, any>>,
    default: () => ({}),
  },
  defaultValues: {
    type: Object as PropType<Record<string, any> | null>,
    default: null,
  },
  isEdit: {
    type: Boolean,
    default: false,
  },
});

const user = computed(() => $store.state.user);
const cloudID = computed(() => props.cluster?.provider || 'zenlayer');
const clusterID = computed(() => props.cluster?.clusterID || '');
const region = computed(() => props.cluster?.region || '');
const cloudAccountID = computed(() => props.cluster?.cloudAccountID || '');
const vpcID = computed(() => props.cluster?.vpcID || '');
const currentDesiredSize = computed<number>(() => Number(props.defaultValues?.autoScaling?.desiredSize || 0));
const showPublicNetworkWarning = computed(() => (
  props.cluster?.extraInfo?.natGatewayEnabled !== 'true'
  && !form.value.internetAccess.publicIPAssigned
));

const buildInitialForm = (): NodePoolFormState => {
  const dv = props.defaultValues;
  const rawDataDisks: any[] = dv?.nodeTemplate?.dataDisks?.length
    ? dv.nodeTemplate.dataDisks
    : (dv?.launchTemplate?.dataDisks || []);
  const dataDisks: DataDiskFormItem[] = rawDataDisks.map((d: any) => ({
    diskType: d.diskType || DEFAULT_DISK_CATEGORY,
    diskSize: Number(d.diskSize) || 100,
    autoFormatAndMount: Boolean(d.autoFormatAndMount),
    mountTarget: d.mountTarget || '',
  }));
  const existingKeyID = dv?.launchTemplate?.keyPair?.keyID || '';
  const imageID = dv?.launchTemplate?.imageInfo?.imageID || dv?.nodeTemplate?.image?.imageID || dv?.nodeOS || '';
  const labels = cloneDeep(dv?.nodeTemplate?.labels || dv?.labels || {});
  const taints: ITaint[] = Array.isArray(dv?.nodeTemplate?.taints)
    ? dv.nodeTemplate.taints.map((t: any) => ({
      key: t.key || '',
      value: t.value || '',
      effect: t.effect || 'NoSchedule',
    }))
    : [];

  return {
    name: dv?.name || '',
    enableAutoscale: Boolean(dv?.enableAutoscale),
    desiredSize: dv ? Number(dv.autoScaling?.desiredSize ?? 0) : 0,
    minSize: dv ? Number(dv.autoScaling?.minSize ?? 0) : 0,
    maxSize: dv ? Number(dv.autoScaling?.maxSize ?? 10) : 10,
    zone: Array.isArray(dv?.autoScaling?.zones) ? (dv.autoScaling.zones[0] || '') : '',
    subnetID: Array.isArray(dv?.autoScaling?.subnetIDs) ? (dv.autoScaling.subnetIDs[0] || '') : '',
    securityGroupID: Array.isArray(dv?.launchTemplate?.securityGroupIDs)
      ? (dv.launchTemplate.securityGroupIDs[0] || '')
      : '',
    imageID,
    runtimeVersion: dv?.nodeTemplate?.runtime?.runtimeVersion || '',
    instanceType: dv?.launchTemplate?.instanceType || '',
    systemDisk: {
      diskType: dv?.launchTemplate?.systemDisk?.diskType || DEFAULT_DISK_CATEGORY,
      diskSize: Number(dv?.launchTemplate?.systemDisk?.diskSize) || 50,
    },
    dataDisks,
    internetAccess: {
      publicIPAssigned: Boolean(dv?.launchTemplate?.internetAccess?.publicIPAssigned),
      internetChargeType: dv?.launchTemplate?.internetAccess?.internetChargeType || '',
      internetMaxBandwidth: Number(dv?.launchTemplate?.internetAccess?.internetMaxBandwidth) || 0,
      bandwidthPackageId: dv?.launchTemplate?.internetAccess?.bandwidthPackageId || '',
    },
    loginType: existingKeyID ? 'ssh' : 'password',
    initLoginUsername: dv?.launchTemplate?.initLoginUsername || '',
    initLoginPassword: '',
    confirmPassword: '',
    keyPairID: existingKeyID,
    keyPairSecret: '',
    labels,
    taints,
    tags: cloneDeep(dv?.tags || {}),
    initScript: dv?.nodeTemplate?.preStartUserScript || dv?.nodeTemplate?.userScript || '',
  };
};

const form = ref<NodePoolFormState>(buildInitialForm());
const enableDataDisks = ref(form.value.dataDisks.length > 0);

const zones = ref<IZoneItem[]>([]);
const zoneLoading = ref(false);
const subnets = ref<ISubnet[]>([]);
const subnetLoading = ref(false);
const securityGroups = ref<ISecurityGroup[]>([]);
const sgLoading = ref(false);
const osImages = ref<IImageItem[]>([]);
const osLoading = ref(false);
const runtimeVersions = ref<string[]>([]);
const runtimeLoading = ref(false);
const allInstances = ref<IInstanceType[]>([]);
const instanceLoading = ref(false);
const instanceLoadError = ref(false);
const diskCategories = ref<IDiskCategoryItem[]>([]);
const diskLoading = ref(false);
const keyPairs = ref<IKeyItem[]>([]);
const keyPairLoading = ref(false);

const zoneOptions = computed<IZoneItem[]>(() => {
  if (!form.value.zone || zones.value.some(z => z.zone === form.value.zone)) {
    return zones.value;
  }
  return [{ zone: form.value.zone, zoneName: form.value.zone }, ...zones.value];
});

const osImageOptions = computed<Array<Pick<IImageItem, 'imageID' | 'alias' | 'osName'>>>(() => {
  if (!form.value.imageID || osImages.value.some(img => img.imageID === form.value.imageID)) {
    return osImages.value;
  }
  return [
    { imageID: form.value.imageID, alias: form.value.imageID, osName: form.value.imageID },
    ...osImages.value,
  ];
});

const runtimeVersionOptions = computed<string[]>(() => {
  if (!form.value.runtimeVersion || runtimeVersions.value.includes(form.value.runtimeVersion)) {
    return runtimeVersions.value;
  }
  return [form.value.runtimeVersion, ...runtimeVersions.value];
});

const diskCategoryOptions = computed<IDiskCategoryItem[]>(() => {
  const defaults: IDiskCategoryItem[] = [
    { diskType: 'Standard NVMe SSD', diskTypeName: 'Standard NVMe SSD' },
    { diskType: 'Basic NVMe SSD', diskTypeName: 'Basic NVMe SSD' },
  ];
  return diskCategories.value.length ? diskCategories.value : defaults;
});

const parseMinSystemDisk = (img?: Pick<IImageItem, 'imageID' | 'alias' | 'osName'>): number => {
  const raw = (img as any)?.osCustomizeType || '';
  if (!raw.startsWith(MIN_SYSTEM_DISK_PREFIX)) return 0;
  const parsed = Number(raw.slice(MIN_SYSTEM_DISK_PREFIX.length));
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
};

const selectedImage = computed(() => osImages.value.find(img => img.imageID === form.value.imageID));
const minSystemDiskSize = computed(() => parseMinSystemDisk(selectedImage.value));
const effectiveMinSystemDiskSize = computed(() => Math.max(20, minSystemDiskSize.value));

const formatImageLabel = (img: Pick<IImageItem, 'imageID' | 'alias' | 'osName'>): string => {
  const minDisk = parseMinSystemDisk(img);
  const name = img.alias || img.osName || img.imageID;
  return minDisk > 0 ? `${name} (≥ ${minDisk} GiB)` : name;
};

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

const curInstance = computed(() => allInstances.value.find(i => i.nodeType === form.value.instanceType));

const selectedInstanceSpecText = computed(() => {
  const cpu = curInstance.value?.cpu ?? props.defaultValues?.launchTemplate?.CPU;
  const mem = curInstance.value?.memory ?? props.defaultValues?.launchTemplate?.Mem;
  if (!cpu && !mem) return '';
  return `${cpu}${$i18n.t('units.suffix.cores')} / ${mem} GiB`;
});

const instanceRowClass = ({ row }: { row: IInstanceType }) => (row.status === 'SELL' ? 'table-row-enable' : 'table-row-disabled');

const handleSelectInstanceType = (row: IInstanceType) => {
  if (row.status !== 'SELL') return;
  form.value.instanceType = row.nodeType;
};

const ensureSelectedInstanceValid = () => {
  if (props.isEdit && form.value.instanceType) return;
  const stillAvailable = filteredInstances.value.some(item => item.nodeType === form.value.instanceType
    && item.status === 'SELL');
  if (!stillAvailable) {
    const preferred = filteredInstances.value.find(item => item.status === 'SELL' && Number(item.cpu) >= 4)
      || filteredInstances.value.find(item => item.status === 'SELL');
    form.value.instanceType = preferred?.nodeType || '';
  }
};

watch(() => form.value.internetAccess.internetChargeType, (chargeType) => {
  if (chargeType === 'ByBandwidth' && !(Number(form.value.internetAccess.internetMaxBandwidth) > 0)) {
    form.value.internetAccess.internetMaxBandwidth = 5;
  }
});

watch([filterCPU, filterMem, instanceKeyword], () => {
  handleResetPage();
  ensureSelectedInstanceValid();
});

watch(minSystemDiskSize, (minSize) => {
  if (!props.isEdit && minSize > 0 && form.value.systemDisk.diskSize < minSize) {
    form.value.systemDisk.diskSize = minSize;
  }
});

watch(() => form.value.loginType, (type) => {
  if (props.isEdit) return;
  if (type === 'password') {
    form.value.keyPairID = '';
  } else {
    form.value.initLoginPassword = '';
    form.value.confirmPassword = '';
  }
});

const loadZones = async () => {
  if (!region.value || !cloudAccountID.value) return;
  zoneLoading.value = true;
  try {
    const res = await cloudsZones({
      $cloudId: cloudID.value,
      region: region.value,
      accountID: cloudAccountID.value,
    }).catch(() => []);
    zones.value = Array.isArray(res) ? res : [];
    if (!props.isEdit && !form.value.zone && zones.value.length > 0) {
      form.value.zone = zones.value[0].zone;
    }
  } finally {
    zoneLoading.value = false;
  }
};

const loadSubnets = async () => {
  if (!region.value || !cloudAccountID.value || !vpcID.value) return;
  subnetLoading.value = true;
  try {
    const res = await cloudSubnets({
      $cloudId: cloudID.value,
      region: region.value,
      accountID: cloudAccountID.value,
      vpcID: vpcID.value,
    }).catch(() => []);
    subnets.value = Array.isArray(res) ? res : [];
  } finally {
    subnetLoading.value = false;
  }
};

const loadSecurityGroups = async () => {
  if (!cloudAccountID.value) return;
  sgLoading.value = true;
  try {
    const res = await cloudSecurityGroups({
      $cloudId: cloudID.value,
      region: region.value,
      accountID: cloudAccountID.value,
    }).catch(() => []);
    securityGroups.value = Array.isArray(res) ? res : [];
  } finally {
    sgLoading.value = false;
  }
};

const loadOsImages = async () => {
  if (!clusterID.value || !cloudAccountID.value) return;
  osLoading.value = true;
  try {
    const res = await cloudOsImage({
      $cloudId: cloudID.value,
      region: region.value,
      accountID: cloudAccountID.value,
      clusterID: clusterID.value,
      provider: 'PUBLIC_IMAGE',
    }).catch(() => []);
    osImages.value = Array.isArray(res) ? res : [];
    if (!props.isEdit && !form.value.imageID && osImages.value.length > 0) {
      form.value.imageID = osImages.value[0].imageID;
    }
  } finally {
    osLoading.value = false;
  }
};

const loadRuntimes = async () => {
  if (!clusterID.value) return;
  runtimeLoading.value = true;
  try {
    const res = await cloudsRuntimeInfo({
      $cloudId: cloudID.value,
      clusterID: clusterID.value,
    }).catch(() => ({}));
    const list = res?.containerd?.version || [];
    runtimeVersions.value = Array.isArray(list) ? list : [];
  } finally {
    runtimeLoading.value = false;
  }
};

const loadInstanceTypes = async () => {
  if (props.isEdit || !form.value.zone || !cloudAccountID.value) return;
  instanceLoading.value = true;
  instanceLoadError.value = false;
  try {
    const res = await cloudInstanceTypes({
      $cloudId: cloudID.value,
      region: region.value,
      zone: form.value.zone,
      accountID: cloudAccountID.value,
    });
    allInstances.value = Array.isArray(res) ? res : [];
    handleResetPage();
    ensureSelectedInstanceValid();
  } catch {
    allInstances.value = [];
    instanceLoadError.value = true;
  } finally {
    instanceLoading.value = false;
  }
};

const loadDiskTypes = async () => {
  if (props.isEdit || !form.value.zone || !cloudAccountID.value) return;
  diskLoading.value = true;
  try {
    const res = await cloudDiskTypes({
      $cloudId: cloudID.value,
      region: region.value,
      accountID: cloudAccountID.value,
      zones: [form.value.zone],
      instanceFamilies: [curInstance.value?.nodeFamily || 'default'],
      diskChargeType: 'POSTPAID_BY_HOUR',
      cpu: curInstance.value?.cpu || 1,
      memory: curInstance.value?.memory || 1,
    }).catch(() => []);
    diskCategories.value = Array.isArray(res) ? res : [];
    if (diskCategories.value.length > 0
      && !diskCategories.value.some(d => d.diskType === form.value.systemDisk.diskType)) {
      form.value.systemDisk.diskType = diskCategories.value[0].diskType;
    }
  } finally {
    diskLoading.value = false;
  }
};

const loadKeyPairs = async () => {
  if (props.isEdit || !cloudAccountID.value) return;
  keyPairLoading.value = true;
  try {
    const res = await cloudKeyPairs({
      $cloudId: cloudID.value,
      region: region.value,
      accountID: cloudAccountID.value,
    }).catch(() => []);
    keyPairs.value = Array.isArray(res) ? res : [];
  } finally {
    keyPairLoading.value = false;
  }
};

watch(() => form.value.zone, (zone) => {
  if (!zone || props.isEdit) return;
  loadInstanceTypes();
  loadDiskTypes();
}, { immediate: true });

const handleDataDiskFormatChange = (idx: number, checked: boolean) => {
  if (!checked && form.value.dataDisks[idx]) {
    form.value.dataDisks[idx].mountTarget = '';
  }
};

const handleToggleDataDisks = (checked: boolean) => {
  if (checked && form.value.dataDisks.length === 0) {
    form.value.dataDisks.push({
      diskType: diskCategoryOptions.value[0]?.diskType || DEFAULT_DISK_CATEGORY,
      diskSize: 100,
      autoFormatAndMount: true,
      mountTarget: '/data',
    });
  }
};

const handleAddDataDisk = () => {
  const nextIdx = form.value.dataDisks.length + 1;
  form.value.dataDisks.push({
    diskType: diskCategoryOptions.value[0]?.diskType || DEFAULT_DISK_CATEGORY,
    diskSize: 100 + nextIdx * 10,
    autoFormatAndMount: true,
    mountTarget: `/data${nextIdx}`,
  });
};

const handleRemoveDataDisk = (idx: number) => {
  form.value.dataDisks.splice(idx, 1);
  if (form.value.dataDisks.length === 0) {
    enableDataDisks.value = false;
  }
};

const handleAddTaint = () => {
  form.value.taints.push({
    key: '',
    value: '',
    effect: 'NoSchedule',
  });
};

const formRules = computed(() => ({
  name: [
    {
      required: true,
      message: $i18n.t('generic.validate.required'),
      trigger: 'blur',
    },
    {
      message: $i18n.t('zenlayerCa.tips.nameRule'),
      trigger: 'blur',
      validator: (val: string) => NODE_POOL_NAME_REGEXP.test(val || ''),
    },
  ],
  desiredSize: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.desiredRange', [MAX_NODE_POOL_SIZE]),
      validator: () => {
        const d = Number(form.value.desiredSize);
        const max = Number(form.value.maxSize);
        return Number.isInteger(d) && Number.isInteger(max)
          && d >= 0 && max >= 1 && d <= max && max <= MAX_NODE_POOL_SIZE;
      },
    },
  ],
  scalingRange: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.scalingRange', [MAX_NODE_POOL_SIZE]),
      validator: () => {
        const min = Number(form.value.minSize);
        const max = Number(form.value.maxSize);
        if (!Number.isInteger(min) || !Number.isInteger(max)) return false;
        if (min < 0 || max < 1 || min > max || max > MAX_NODE_POOL_SIZE) return false;
        if (props.isEdit && max < currentDesiredSize.value) return false;
        return true;
      },
    },
  ],
  zone: [
    {
      required: true,
      message: $i18n.t('generic.validate.required'),
      trigger: 'change',
    },
  ],
  imageID: [
    {
      required: true,
      message: $i18n.t('generic.validate.required'),
      trigger: 'change',
    },
  ],
  instanceType: [
    {
      required: true,
      message: $i18n.t('zenlayerCa.validate.instanceRequired'),
      trigger: 'change',
    },
  ],
  systemDisk: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.systemDiskSize', [effectiveMinSystemDiskSize.value]),
      validator: () => {
        const size = Number(form.value.systemDisk.diskSize);
        return Number.isInteger(size) && size >= effectiveMinSystemDiskSize.value && size <= 32768;
      },
    },
  ],
  dataDisks: [
    {
      trigger: 'change',
      message: $i18n.t('zenlayerCa.validate.dataDiskInvalid'),
      validator: () => {
        if (!enableDataDisks.value) return true;
        const formattedSizes = new Set<number>();
        const mountPoints = new Set<string>();
        for (const d of form.value.dataDisks) {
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
        const net = form.value.internetAccess;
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
        if (props.isEdit) return true;
        const username = (form.value.initLoginUsername || '').trim();
        if (username && !/^[a-zA-Z0-9._-]{1,32}$/.test(username)) {
          return false;
        }
        if (form.value.loginType === 'ssh') {
          return Boolean(form.value.keyPairID);
        }
        return isValidZenlayerPassword(form.value.initLoginPassword)
          && form.value.initLoginPassword === form.value.confirmPassword;
      },
    },
  ],
  taints: [
    {
      trigger: 'custom',
      message: $i18n.t('zenlayerCa.validate.duplicateTaint'),
      validator: () => {
        const keys = form.value.taints.map(item => `${item.key}:${item.effect}`);
        return keys.length === new Set(keys).size;
      },
    },
    {
      trigger: 'custom',
      message: $i18n.t('generic.validate.labelKey'),
      validator: () => {
        const domainRe = new RegExp(LABEL_KEY_DOMAIN);
        const maxRe = new RegExp(LABEL_KEY_MAXL);
        const pathRe = new RegExp(LABEL_KEY_PATH);
        const valRe = new RegExp(TAINT_VALUE);
        return form.value.taints.every(item => domainRe.test(item.key)
          && maxRe.test(item.key)
          && pathRe.test(item.key)
          && (!item.value || valRe.test(item.value)));
      },
    },
  ],
  tags: [
    {
      trigger: 'custom',
      message: $i18n.t('zenlayerCa.tips.instanceTagRule'),
      validator: () => {
        const entries = Object.entries(form.value.tags || {});
        return entries.every(([k, v]) => k.length >= 1 && k.length <= 64
          && !k.toLowerCase().startsWith('zks:')
          && String(v || '').length >= 1 && String(v || '').length <= 64);
      },
    },
  ],
  initScript: [
    {
      trigger: 'blur',
      message: $i18n.t('zenlayerCa.tips.initScriptRule'),
      validator: () => {
        if (!form.value.initScript) return true;
        return new Blob([form.value.initScript]).size <= MAX_INIT_SCRIPT_BYTES;
      },
    },
  ],
}));

const formRef = ref();
const validate = async () => {
  const result = await formRef.value?.validate().catch(() => false);
  return !!result;
};

const getData = () => {
  const np = form.value;
  const disks = enableDataDisks.value
    ? np.dataDisks.map(d => ({
      diskType: d.diskType,
      diskSize: String(d.diskSize),
      autoFormatAndMount: Boolean(d.autoFormatAndMount),
      mountTarget: d.autoFormatAndMount ? d.mountTarget.trim() : '',
    }))
    : [];
  const labels = cloneDeep(np.labels);
  const taints = np.taints.map(t => ({
    key: t.key,
    value: t.value || '',
    effect: t.effect,
  }));
  const cpu = curInstance.value?.cpu ?? props.defaultValues?.launchTemplate?.CPU ?? 0;
  const mem = curInstance.value?.memory ?? props.defaultValues?.launchTemplate?.Mem ?? 0;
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
  const runtime = {
    containerRuntime: 'containerd',
    runtimeVersion: np.runtimeVersion || '',
  };
  const imageName = selectedImage.value?.alias || selectedImage.value?.osName || np.imageID;

  if (props.isEdit) {
    return {
      name: np.name,
      labels,
      tags: cloneDeep(props.defaultValues?.tags || {}),
      autoScaling: {
        vpcID: vpcID.value,
        subnetIDs: np.subnetID ? [np.subnetID] : [],
        zones: np.zone ? [np.zone] : [],
        minSize: Number(np.minSize),
        maxSize: Number(np.maxSize),
      },
      launchTemplate: {
        CPU: cpu,
        Mem: mem,
        instanceType: np.instanceType,
        securityGroupIDs: np.securityGroupID ? [np.securityGroupID] : [],
        internetAccess,
      },
      nodeTemplate: {
        labels,
        taints,
        runtime,
        annotations: cloneDeep(props.defaultValues?.nodeTemplate?.annotations || {}),
        userScript: props.defaultValues?.nodeTemplate?.userScript || '',
        preStartUserScript: props.defaultValues?.nodeTemplate?.preStartUserScript || '',
        scaleInPreScript: props.defaultValues?.nodeTemplate?.scaleInPreScript || '',
        scaleInPostScript: props.defaultValues?.nodeTemplate?.scaleInPostScript || '',
      },
    };
  }

  return {
    name: np.name,
    clusterID: clusterID.value,
    region: region.value,
    provider: cloudID.value,
    creator: user.value.username,
    nodeOS: np.imageID,
    enableAutoscale: np.enableAutoscale,
    labels,
    tags: cloneDeep(np.tags),
    autoScaling: {
      vpcID: vpcID.value,
      subnetIDs: np.subnetID ? [np.subnetID] : [],
      zones: [np.zone],
      minSize: np.enableAutoscale ? Number(np.minSize) : 0,
      maxSize: Number(np.maxSize),
      desiredSize: np.enableAutoscale ? Number(np.minSize) : Number(np.desiredSize),
    },
    launchTemplate: {
      CPU: cpu,
      Mem: mem,
      instanceType: np.instanceType,
      imageInfo: {
        imageID: np.imageID,
        imageName,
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
      taints,
      runtime,
      dataDisks: disks,
      image: {
        imageID: np.imageID,
        imageName,
        imageType: 'OFFICIAL',
      },
      preStartUserScript: np.initScript || '',
      userScript: '',
      scaleInPreScript: '',
      scaleInPostScript: '',
    },
  };
};

onMounted(async () => {
  await Promise.all([
    loadZones(),
    loadSubnets(),
    loadSecurityGroups(),
    loadOsImages(),
    loadRuntimes(),
    loadKeyPairs(),
  ]);
});

defineExpose({
  validate,
  getData,
});
</script>
<style lang="postcss" scoped>
.zks-nodepool-form {
  padding: 20px 24px 80px 24px;
  >>> .bk-form-content {
    max-width: 600px;
    padding-right: 24px;
  }
  >>> .unset-form-content-width .bk-form-content {
    max-width: none;
  }
  >>> .prefix {
    display: inline-block;
    height: 32px;
    line-height: 32px;
    background: #F0F1F5;
    border: 1px solid #C4C6CC;
    border-radius: 2px 0 0 2px;
    padding: 0 8px;
    font-size: 12px;
    color: #63656E;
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
