<template>
  <BcsContent :title="$t('cluster.upgrade.node')" :cluster-id="clusterId">
    <main class="text-[12px]" v-bkloading="{ isLoading: loading || loadingNodes }">
      <!-- 顶部说明区 -->
      <bk-alert type="info" class="mb-[16px]">
        <template #title>
          <span class="text-[#63656e]">
            {{ $t('cluster.upgrade.nodeIntro', { version: currentVersion || '--' }) }}
          </span>
          <a
            class="bk-text-button"
            :href="NODE_UPGRADE_GUIDE_URL"
            target="_blank"
            rel="noopener noreferrer">
            {{ $t('cluster.upgrade.nodeDoc') }}
            <i class="bcs-icon bcs-icon-reset"></i>
          </a>
        </template>
      </bk-alert>

      <!-- 表单区 -->
      <section class="bg-white px-[40px] py-[24px] shadow-[0_2px_4px_0_rgba(25,25,41,.05)]">
        <!-- 目标版本 -->
        <div class="flex flex-wrap gap-y-[8px]">
          <div class="w-[140px] shrink-0 whitespace-nowrap pr-[16px] text-right leading-[32px] text-[#63656E]">
            {{ $t('cluster.upgrade.targetVersion') }}
          </div>
          <div class="min-w-[240px] flex-1">
            <bk-radio-group v-model="versionMode" class="flex flex-wrap gap-y-[8px]">
              <bk-radio-button value="highest" :disabled="submitting">
                {{ $t('cluster.upgrade.highestNodeVersion') }}
                <span class="font-mono">{{ target.version || '--' }}</span>
              </bk-radio-button>
            </bk-radio-group>
            <p class="mt-[8px] leading-[16px] text-[#979BA5]">{{ $t('cluster.upgrade.nodeVersionHint') }}</p>
          </div>
        </div>

        <!-- 选择节点 -->
        <div class="mt-[24px] flex flex-wrap gap-y-[8px]">
          <div class="w-[140px] shrink-0 whitespace-nowrap pr-[16px] text-right leading-[20px] text-[#63656E]">
            {{ $t('cluster.upgrade.selectNodes') }}
          </div>
          <div class="min-w-[240px] flex-1">
            <p class="leading-[20px] text-[#63656e]">
              <i18n path="cluster.upgrade.availableNodes">
                <template #total>{{ rows.length }}</template>
                <template #selected>
                  <span class="font-bold text-[#3A84FF]">{{ selectedRows.length }}</span>
                </template>
              </i18n>
            </p>
            <div v-if="block && !loading && !loadingNodes" class="mt-[8px] flex items-center gap-[8px]" role="status">
              <span class="text-[#63656E]">{{ $t(`cluster.upgrade.reason.${block}`) }}</span>
              <bcs-button v-if="block === 'unavailable'" text @click="reload">
                <span class="text-[12px]">{{ $t('cluster.upgrade.refresh') }}</span>
              </bcs-button>
              <bcs-button v-if="block === 'running'" text @click="goToRecords">
                <span class="text-[12px]">{{ $t('cluster.upgrade.viewRecords') }}</span>
              </bcs-button>
            </div>

            <div v-if="canManage && rawNodes !== null" class="mt-[12px] flex flex-wrap items-center gap-[16px]">
              <!-- 待选节点 -->
              <section
                class="upgrade-table flex h-[320px] min-w-0 flex-[1_1_420px] flex-col overflow-hidden">
                <div class="shrink-0 p-[8px] border border-b-[0px] border-[#dfe0e5] mb-[-1px]">
                  <bcs-input
                    v-model="keyword"
                    class="w-full"
                    clearable
                    right-icon="bk-icon icon-search"
                    :aria-label="$t('cluster.upgrade.searchNodes')"
                    :placeholder="$t('cluster.upgrade.searchNodes')" />
                </div>
                <bcs-table
                  :data="filtered"
                  class="min-h-0 flex-1"
                  size="small"
                  row-key="ip"
                  :max-height="268"
                  :row-class-name="candidateRowClass"
                  :aria-label="$t('cluster.upgrade.candidates')"
                  @cell-mouse-enter="handleRowEnter"
                  @mouseover.native="handleTableOver"
                  @mouseleave.native="rowTip = null"
                  @wheel.native="rowTip = null">
                  <bcs-table-column
                    width="150"
                    :resizable="false"
                    :render-header="candidateHeader">
                    <template #default="{ row }">
                      <div class="flex items-start gap-[8px] leading-[16px]">
                        <bcs-checkbox
                          :value="selectedIPs.has(row.ip)"
                          :disabled="!!block || submitting || !!row.reason"
                          :aria-label="row.ip"
                          @change="selectNode(row.ip, $event)" />
                        <div class="min-w-0">
                          <div class="truncate" :class="row.reason ? '' : 'text-[#3A84FF]'">
                            {{ row.ip || '--' }}
                          </div>
                          <div class="truncate text-[#979BA5]">{{ row.pool }}</div>
                        </div>
                      </div>
                    </template>
                  </bcs-table-column>
                  <bcs-table-column min-width="130" :label="versionColumnLabel">
                    <template #default="{ row }">
                      <div class="font-mono leading-[16px]">
                        <div class="truncate">
                          {{ $t('cluster.upgrade.versionCurrentValue', { version: row.version }) }}
                        </div>
                        <div v-if="row.targetVersion" class="truncate text-[#3A84FF]">
                          {{ $t('cluster.upgrade.versionTargetValue', { version: row.targetVersion }) }}
                        </div>
                        <div v-else-if="row.reason" class="truncate">{{ row.reason }}</div>
                      </div>
                    </template>
                  </bcs-table-column>
                  <bcs-table-column min-width="130" :label="$t('cluster.upgrade.runtimeVersion')">
                    <template #default="{ row }">
                      <div class="font-mono leading-[16px]">
                        <div class="truncate">{{ row.runtime || '--' }}</div>
                        <div v-if="!row.reason" class="truncate text-[#979BA5]">
                          {{ $t('cluster.upgrade.runtimeLatest') }}
                        </div>
                      </div>
                    </template>
                  </bcs-table-column>
                  <template #empty>
                    <div class="py-[40px] text-center text-[#63656E]">
                      {{ $t('cluster.upgrade.noMatchingNodes') }}
                    </div>
                  </template>
                </bcs-table>
              </section>

              <!-- 转移方向箭头，居中对齐两个表格 -->
              <i
                class="bcs-icon bcs-icon-arrows-right text-[12px] text-[#979BA5]"
                aria-hidden="true"></i>

              <!-- 已选节点，标题直接作为表格首列表头 -->
              <section
                class="upgrade-table flex h-[320px] min-w-0 flex-[1_1_420px] flex-col overflow-hidden">
                <bcs-table
                  :data="selectedRows"
                  class="min-h-0 flex-1"
                  size="small"
                  row-key="ip"
                  :max-height="316"
                  :aria-label="$t('cluster.upgrade.selectedTitle')">
                  <bcs-table-column min-width="150" :label="$t('cluster.upgrade.selectedTitle')">
                    <template #default="{ row }">
                      <div class="leading-[16px]">
                        <div class="truncate text-[#3A84FF]">{{ row.ip || '--' }}</div>
                        <div class="truncate text-[#979BA5]">{{ row.pool }}</div>
                      </div>
                    </template>
                  </bcs-table-column>
                  <bcs-table-column min-width="130" :label="versionColumnLabel">
                    <template #default="{ row }">
                      <div class="font-mono leading-[16px]">
                        <div class="truncate">
                          {{ $t('cluster.upgrade.versionCurrentValue', { version: row.version }) }}
                        </div>
                        <div v-if="row.targetVersion" class="truncate text-[#3A84FF]">
                          {{ $t('cluster.upgrade.versionTargetValue', { version: row.targetVersion }) }}
                        </div>
                      </div>
                    </template>
                  </bcs-table-column>
                  <bcs-table-column min-width="130" :label="$t('cluster.upgrade.runtimeVersion')">
                    <template #default="{ row }">
                      <div class="font-mono leading-[16px]">
                        <div class="truncate">{{ row.runtime || '--' }}</div>
                        <div class="truncate text-[#979BA5]">{{ $t('cluster.upgrade.runtimeLatest') }}</div>
                      </div>
                    </template>
                  </bcs-table-column>
                  <bcs-table-column width="48" :resizable="false" :label="''">
                    <template #default="{ row }">
                      <bcs-button
                        text
                        class="!p-[0px]"
                        :disabled="submitting"
                        :aria-label="$t('cluster.upgrade.removeNode')"
                        v-bk-tooltips="$t('cluster.upgrade.removeNode')"
                        @click="selectNode(row.ip, false)">
                        <i
                          class="bk-icon icon-close-circle-shape text-[14px] text-[#c4c6cc] hover:text-[#ea3636]"
                          aria-hidden="true">
                        </i>
                      </bcs-button>
                    </template>
                  </bcs-table-column>
                  <template #empty>
                    <div class="py-[40px] text-center text-[#63656E]">
                      {{ $t('cluster.upgrade.noSelectedNodes') }}
                    </div>
                  </template>
                </bcs-table>
              </section>
            </div>
          </div>
        </div>

        <!-- 最大不可用 Pod 占比 -->
        <div class="mt-[24px] flex flex-wrap gap-y-[8px]">
          <div class="w-[140px] shrink-0 whitespace-nowrap pr-[16px] text-right leading-[32px] text-[#63656E]">
            {{ $t('cluster.upgrade.podPercent') }}
          </div>
          <div class="min-w-[240px] flex-1">
            <div class="flex flex-wrap items-center gap-[8px]">
              <input
                id="upgrade-pod-percent"
                v-model="percent"
                type="text"
                inputmode="decimal"
                class="bk-form-input w-[110px]"
                aria-describedby="upgrade-pod-percent-hint"
                :aria-invalid="parsedPercent === null"
                :disabled="submitting" />
              <span aria-hidden="true">%</span>
              <span class="text-[#979BA5]">{{ $t('cluster.upgrade.podPercentDesc') }}</span>
            </div>
            <p
              id="upgrade-pod-percent-hint"
              :class="['mt-[6px] leading-[16px]',
                       percentValid ? 'text-[#FF9C01]' : 'text-[#EA3636]']">
              {{ $t(percentValid ? 'cluster.upgrade.podPercentHint' : 'cluster.upgrade.podPercentInvalid') }}
            </p>
            <p v-if="error" class="mt-[8px] break-words leading-[16px] text-[#EA3636]" role="alert">{{ error }}</p>
          </div>
        </div>
      </section>

      <!-- 底部操作区，与表单内容列左对齐 -->
      <div class="mt-[16px] flex flex-wrap items-center gap-[8px] xl:pl-[140px]">
        <bcs-button
          theme="primary"
          class="mw88"
          :disabled="!canSubmit"
          :loading="submitting"
          @click="confirmUpgrade">
          {{ $t('cluster.upgrade.submit') }}
        </bcs-button>
        <bcs-button class="mw88" :disabled="submitting" @click="goBack()">
          {{ $t('generic.button.cancel') }}
        </bcs-button>
      </div>

      <!-- 行级提示，样式与 bk-tooltips 保持一致 -->
      <div
        v-if="rowTip"
        :class="['pointer-events-none fixed z-[9999] max-w-[320px] -translate-x-1/2 -translate-y-full',
                 'rounded-[2px] bg-[#313238] px-[10px] py-[6px] text-[12px] leading-[20px] text-white']"
        :style="{ left: `${rowTip.left}px`, top: `${rowTip.top - 8}px` }"
        role="tooltip">
        {{ rowTip.content }}
        <span
          :class="['absolute left-1/2 top-full h-[0px] w-[0px] -translate-x-1/2 border-[5px]',
                   'border-transparent border-t-[#313238]']"
          aria-hidden="true"></span>
      </div>
    </main>
  </BcsContent>
</template>

<script lang="ts" setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue';

import { NodeSubmission, submitUpgrade } from '../cluster-upgrade-actions';
import { fetchUpgradeNodes, takeNodeUpgradeSelection, upgradeScopeKey } from '../cluster-upgrade-api';
import {
  matchUpgradeNodes,
  NODE_UPGRADE_GUIDE_URL,
  parsePodPercent,
  UpgradeNodeIdentity,
  upgradeReasonI18nKey,
  upgradeReasonText,
} from '../cluster-upgrade-contract';
import useClusterUpgrade from '../use-cluster-upgrade';

import $bkMessage from '@/common/bkmagic';
import $bkInfo from '@/components/bk-magic-2.0/bk-info';
import BcsContent from '@/components/layout/Content.vue';
import { useCluster } from '@/composables/use-app';
import $i18n from '@/i18n/i18n-setup';
import t from '@/i18n/translate';
import $router from '@/router';

const props = defineProps<{ clusterId: string, from?: string }>();
const { clusterList } = useCluster();
const cluster = computed(() => clusterList.value.find(item => item.clusterID === props.clusterId));
const upgrade = useClusterUpgrade(() => cluster.value, undefined, true);
const { scope, canManage, loading, versions, tasks, submitting, target, blocked, refresh, terminal } = upgrade;
const currentVersion = computed(() => versions.value?.master?.currentVersion || '');
const rawNodes = ref<UpgradeNodeIdentity[] | null>(null);
const loadingNodes = ref(false);
const key = computed(() => (scope.value && canManage.value ? upgradeScopeKey(scope.value) : ''));
const keyword = ref('');
// 节点仅支持升级到当前大版本的最高小版本，目标版本单选项目前只有一项
const versionMode = ref('highest');
const selectedIPs = ref(new Set<string>());
const preselection = ref<UpgradeNodeIdentity[]>([]);
const percent = ref('20');
// 允许设置为 0，表示跳过 Pod 状态检查
const parsedPercent = computed(() => parsePodPercent(percent.value, true));
const percentValid = computed(() => parsedPercent.value !== null);
const error = ref('');
// 行级提示：不可升级节点 hover 整行时展示
const rowTip = ref<{ content: string, left: number, top: number } | null>(null);
let revision = 0;
let mounted = true;
const text = (name: string) => t(`cluster.upgrade.${name}`);

// 不可升级节点整行置灰
const candidateRowClass = ({ row }: { row: { reason: string } }) => (row.reason ? 'upgrade-row-disabled' : '');
const versionColumnLabel = computed(() => `Kubernetes ${$i18n.t('cluster.upgrade.version')}`);
// bcs-table-column 不支持表头插槽，首列的全选框通过 render-header 渲染
type CreateVNode = (tag: string, data?: Record<string, unknown>, children?: unknown) => unknown;
const candidateHeader = (h: CreateVNode) => h('div', { class: 'flex items-center gap-[8px]' }, [
  h('bcs-checkbox', {
    props: {
      value: allFilteredSelected.value,
      indeterminate: someFilteredSelected.value && !allFilteredSelected.value,
      disabled: !!block.value || submitting.value || !filteredEligible.value.length,
    },
    attrs: { 'aria-label': t('cluster.upgrade.filteredSelection') },
    on: { change: selectFiltered },
  }),
  h('span', {}, t('cluster.upgrade.nameID')),
]);

const matchedNodes = computed(() => matchUpgradeNodes(rawNodes.value || [], versions.value?.nodes || []));
const rows = computed(() => matchedNodes.value.map(({ node, upgrade }) => {
  const backendReason = upgrade?.reason || '';
  const backendText = backendReason ? upgradeReasonText(backendReason, t) : '';
  const notReady = !!upgrade && node.status !== 'RUNNING';
  const latest = !!upgrade && !upgrade.enabled && !notReady;
  // 行内展示简短原因，hover 时提示完整说明
  const reason = backendText
    || (!upgrade ? text('nodeUnavailable') : '')
    || (notReady ? text('nodeNotReady') : '')
    || (latest ? text('nodeLatest') : '');
  const needLatestTip = !!upgrade && !notReady
    && (latest || upgradeReasonI18nKey(backendReason) === 'cluster.upgrade.reason.patchLatest');
  const tip = needLatestTip ? text('nodeLatestTip') : reason;
  return {
    ip: node.innerIP || '',
    pool: node.nodeGroupName || node.nodeGroupID || '--',
    version: upgrade?.currentVersion || '--',
    targetVersion: upgrade?.targetVersion && upgrade.targetVersion !== upgrade.currentVersion
      ? upgrade.targetVersion
      : '',
    runtime: node.containerRuntime || '',
    nodeID: node.nodeID || upgrade?.nodeID || '',
    reason,
    tip,
  };
}).sort((pre, next) => pre.ip.localeCompare(next.ip, 'en', { numeric: true })));
const eligible = computed(() => new Map(rows.value.filter(row => !row.reason).map(row => [row.ip, row])));
const selectedRows = computed(() => rows.value.filter(row => !row.reason && selectedIPs.value.has(row.ip)));
const filtered = computed(() => {
  const query = keyword.value.trim().toLowerCase();
  return rows.value.filter(row => row.ip.toLowerCase().includes(query) || row.pool.toLowerCase().includes(query));
});
const filteredEligible = computed(() => filtered.value.filter(row => !row.reason));
const allFilteredSelected = computed(() => !!filteredEligible.value.length
  && filteredEligible.value.every(row => selectedIPs.value.has(row.ip)));
const someFilteredSelected = computed(() => filteredEligible.value.some(row => selectedIPs.value.has(row.ip)));
const block = computed(() => {
  const reason = blocked('node');
  if (reason) return reason;
  if (loadingNodes.value) return 'loading';
  if (rawNodes.value === null) return 'unavailable';
  return eligible.value.size ? '' : 'noTarget';
});
const canSubmit = computed(() => !block.value && !submitting.value
  && !!selectedRows.value.length && parsedPercent.value !== null);

async function loadNodes() {
  revision += 1;
  const sequence = revision;
  // 先复位：切换集群或切到不可用状态时，不能让上一次请求的 loading 遗留
  loadingNodes.value = false;
  if (!key.value || !scope.value) return;
  const requestKey = key.value;
  loadingNodes.value = true;
  try {
    const nodes = await fetchUpgradeNodes(scope.value);
    if (mounted && sequence === revision && key.value === requestKey) rawNodes.value = nodes;
  } finally {
    // 只有最新一次请求负责关闭 loading，旧请求不能覆盖新请求的状态
    if (mounted && sequence === revision) loadingNodes.value = false;
  }
}
function reload() {
  return Promise.all([refresh(), loadNodes()]);
}
watch(key, () => {
  rawNodes.value = null;
  loadingNodes.value = false;
  keyword.value = '';
  percent.value = '20';
  selectedIPs.value = new Set();
  preselection.value = props.from === 'node' && scope.value && key.value ? takeNodeUpgradeSelection(scope.value) : [];
  error.value = '';
  loadNodes();
}, { immediate: true });
watch([eligible, loading, loadingNodes], () => {
  if (loading.value || loadingNodes.value || !rawNodes.value || !versions.value?.nodes) return;
  const next = new Set([...selectedIPs.value].filter(ip => eligible.value.has(ip)));
  const byID = new Map([...eligible.value.values()].filter(row => row.nodeID).map(row => [row.nodeID, row]));
  preselection.value.forEach((node) => {
    const row = node.nodeID ? byID.get(node.nodeID) : eligible.value.get(node.innerIP || '');
    if (row && (!node.innerIP || row.ip === node.innerIP)) next.add(row.ip);
  });
  preselection.value = [];
  selectedIPs.value = next;
});
watch(terminal, (task) => {
  if (task?.status === 'SUCCESS') loadNodes();
});
onBeforeUnmount(() => {
  mounted = false;
});

function selectNode(ip: string, checked: boolean) {
  const next = new Set(selectedIPs.value);
  if (!checked) next.delete(ip);
  else if (!block.value && eligible.value.has(ip)) next.add(ip);
  selectedIPs.value = next;
}
// 不可升级的行 hover 任意单元格都以整行为锚点展示提示
function handleRowEnter(
  row: { reason: string, tip: string },
  _column: unknown,
  cell: HTMLElement,
) {
  if (!row.reason) {
    rowTip.value = null;
    return;
  }
  const rowEl = cell?.parentElement;
  if (!rowEl) return;
  const rect = rowEl.getBoundingClientRect();
  rowTip.value = { content: row.tip, left: rect.left + rect.width / 2, top: rect.top };
}
// 指针移到非禁用行、表头或空白处时收起提示
function handleTableOver(event: MouseEvent) {
  const rowEl = (event.target as HTMLElement)?.closest('tr');
  if (!rowEl?.classList.contains('upgrade-row-disabled')) rowTip.value = null;
}
function selectFiltered(checked: boolean) {
  if (block.value || submitting.value) return;
  const next = new Set(selectedIPs.value);
  filteredEligible.value.forEach(({ ip }) => (checked ? next.add(ip) : next.delete(ip)));
  selectedIPs.value = next;
}
function goBack(created = false) {
  if (submitting.value) return;
  const query = props.from === 'node' && upgrade.supported.value ? { clusterId: props.clusterId, active: 'node' } : {};
  $router.replace({ name: 'clusterMain', query: { ...query, ...(created ? { highlightClusterId: props.clusterId } : {}) } });
}
function goToRecords() {
  const taskID = tasks.value?.active?.taskID;
  $router.replace({ name: 'clusterMain', query: { clusterId: props.clusterId, active: 'taskRecord', upgradeTaskId: taskID } });
}
function confirmUpgrade() {
  if (!canSubmit.value || !scope.value || parsedPercent.value === null) return;
  const currentScope = scope.value;
  const requestKey = key.value;
  const command: NodeSubmission = {
    kind: 'node',
    currentVersion: currentVersion.value,
    targetVersion: target.value.version,
    maxNotReadyPercent: parsedPercent.value,
    nodes: selectedRows.value.map(({ nodeID, ip, version }) => ({ nodeID, nodeIP: ip, nodeVersion: version })),
  };
  $bkInfo({
    type: 'warning',
    title: $i18n.t('cluster.upgrade.confirmNodeTitle', { count: command.nodes.length }),
    subTitle: $i18n.t('cluster.upgrade.confirmNodeSubtitle', { version: command.targetVersion }),
    defaultInfo: true,
    clsName: 'custom-info-confirm',
    width: 560,
    confirmFn: async () => {
      const current = () => mounted && key.value === requestKey;
      if (!current() || !canSubmit.value) return;
      error.value = '';
      const result = await submitUpgrade(currentScope, command, () => current() && cluster.value?.status === 'RUNNING');
      if (!current()) return;
      if ('taskID' in result) {
        $bkMessage({ theme: 'success', message: text('created') });
        goBack(true);
      } else {
        error.value = result.message || text(`error.${result.error}`);
        reload();
      }
    },
  });
}
</script>

<style lang="postcss" scoped>
/* 目标版本单选按钮与页面 12px 字号、32px 行高保持一致 */
:deep(.bk-form-radio-button .bk-radio-button-text) {
  height: 26px;
  padding: 0 12px;
  font-size: 12px;
  line-height: 24px;
}
/* 不可升级节点整行置灰 */
:deep(.upgrade-row-disabled td) {
  color: #c4c6cc;
}
/* 表格单元格为两行文本，收窄上下内边距 */
:deep(.bk-table-body td) {
  padding-top: 6px;
  padding-bottom: 6px;
}
</style>
