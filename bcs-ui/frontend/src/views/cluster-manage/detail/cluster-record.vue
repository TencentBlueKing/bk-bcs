<template>
  <div>
    <Row>
      <template #left>
        <DatePicker
          :placeholder="$t('generic.placeholder.searchDate')"
          class="bg-[#fff]"
          :model-value="zoneDate"
          :timezone="timezone"
          @update:modelValue="handleValueChange"
          @update:timezone="handleTimezoneChange"
        />
      </template>
      <template #right>
        <bcs-search-select
          clearable
          class="bg-[#fff] min-w-[360px] ml-[10px]"
          :data="searchSelectData"
          :show-condition="false"
          :show-popover-tag-change="false"
          :placeholder="$t('cluster.operateRecord.placeholder.searchRecord')"
          ref="searchSelect"
          v-model="searchSelectValue"
          @change="searchSelectChange"
          @clear="handleClear">
        </bcs-search-select>
      </template>
    </Row>
    <bcs-table
      v-bkloading="{ isLoading }"
      :data="list"
      :pagination="pagination"
      class="mt-[16px]"
      ref="tableRef"
      @page-change="pageChange"
      @page-limit-change="pageLimitChange"
      @header-dragend="handleHeaderDragend(tableRef)">
      <bk-table-column :label="$t('generic.label.time')" prop="createTime" width="200" fixed resizable>
        <template #default="{ row }">
          {{ formatTimeWithTimezone(row.createTime, timezone) }}
        </template>
      </bk-table-column>
      <bk-table-column :label="$t('generic.label.resourceName')" prop="resourceName" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.resourceName || '--' }}
        </template>
      </bk-table-column>
      <bk-table-column :label="$t('generic.label.resourceID')" prop="resourceID" width="180"></bk-table-column>
      <bk-table-column :label="$t('generic.label.status')" width="120">
        <template #default="{ row }">
          <StatusIcon
            :status="row.status"
            :status-color-map="statusColorMap"
            :status-text-map="statusTextMap"
            :pending="row.status === 'RUNNING'">
          </StatusIcon>
        </template>
      </bk-table-column>
      <bk-table-column :label="$t('projects.operateAudit.operator')" prop="opUser" width="120" show-overflow-tooltip>
        <template #default="{ row }">
          <bk-user-display-name :user-id="row.opUser"></bk-user-display-name>
        </template>
      </bk-table-column>
      <bk-table-column :label="$t('cluster.create.label.desc')" prop="message" show-overflow-tooltip min-width="160">
      </bk-table-column>
      <bcs-table-column :label="$t('generic.label.action')" width="100" fixed="right" :resizable="false">
        <template #default="{ row }">
          <template v-if="row.taskID">
            <bcs-button
              text
              v-if="row.taskID"
              @click="showTaskDetail(row)">{{ $t("generic.button.detail") }}</bcs-button>
            <bcs-button
              text
              v-if="row.taskID && !hideRetryStatus.includes(row.status) && row.allowRetry"
              class="ml-[8px]"
              @click="handleRetryTask(row)">
              {{ $t("generic.button.retry") }}
            </bcs-button>
          </template>
          <span v-else>--</span>
        </template>
      </bcs-table-column>
      <template #empty>
        <BcsEmptyTableStatus
          :type="searchSelectValue?.length ? 'search-empty' : 'empty'"
          @clear="handleClear" />
      </template>
    </bcs-table>
    <bcs-sideslider
      :title="$t('cluster.title.opRecord')"
      :is-show.sync="isShowTaskDetail"
      :width="960"
      quick-close
      transfer
      @hidden="isShowTaskDetail = false">
      <template #content>
        <TaskLog
          :status="taskConfig.status"
          :title="taskConfig.title"
          type="multi-task"
          :data="taskConfig.data"
          :loading="taskLoading"
          :height="'calc(100vh - 92px)'"
          :enable-statistics="true"
          :rolling-loading="false"
          :enable-rolling-loading="false"
          :show-step-retry-fn="handleShowStepRetry"
          :show-step-skip-fn="handleShowStepSkip"
          @refresh="showTaskDetail(curRow)"
          @auto-refresh="handleAutoRefresh"
          @download="getDownloadTaskRecords"
          @retry="handleRetry"
          @skip="handleSkip" />
      </template>
    </bcs-sideslider>
  </div>
</template>
<script lang="ts" setup>
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

import DatePicker from '@blueking/date-picker/vue2';
import TaskLog from '@blueking/task-log/vue2';

import { useTask } from '../cluster/use-cluster';

import '@blueking/task-log/vue2/vue2.css';
import '@blueking/date-picker/vue2/vue2.css';
import { clusterOperationLogs, clusterTaskRecords, taskLogsDownloadURL, taskRetry } from '@/api/modules/cluster-manager';
import { parseUrl } from '@/api/request';
import $bkMessage from '@/common/bkmagic';
import { formatTimeWithTimezone, getBrowserTimezoneId, getDateInTimezone, timezoneToUTC } from '@/common/util';
import $bkInfo from '@/components/bk-magic-2.0/bk-info';
import Row from '@/components/layout/Row.vue';
import StatusIcon from '@/components/status-icon';
import useInterval from '@/composables/use-interval';
import useRequestUnit from '@/composables/use-request-unit';
import { handleHeaderDragend, setTableColWByMemory } from '@/composables/use-table-col-w-memory';
import useTableSearchSelect, { ISearchSelectData } from '@/composables/use-table-search-select';
import $i18n from '@/i18n/i18n-setup';
import t from '@/i18n/translate';
import $router from '@/router';
import $store from '@/store/index';

interface Props {
  clusterId: string
  upgradeTaskId?: string
}
const props = defineProps<Props>();

const hideRetryStatus = ref(['SUCCESS', 'RUNNING']);

const timeRange = ref<Date[]>([]);

const list = ref<any[]>([]);
const pagination = ref({
  current: 1,
  limit: 10,
  count: 0,
  showTotalCount: true,
});
const user = computed(() => $store.state.user);
// 规则列表
const statusColorMap = ref({
  FAILURE: 'red',
  SUCCESS: 'green',
});
const statusTextMap = {
  FAILURE: $i18n.t('generic.status.failed'),
  SUCCESS: $i18n.t('generic.status.success'),
  RUNNING: $i18n.t('generic.status.loading'),
  INITIALIZING: $i18n.t('generic.status.loading'),
  PART_FAILURE: $i18n.t('generic.status.halfSuccess'),
  NOTSTARTED: $i18n.t('generic.status.waiting'),
  TIMEOUT: $i18n.t('generic.status.terminate'),
};

// 状态
const status = Object.keys(statusTextMap).map(item => ({
  id: item,
  name: statusTextMap[item],
  text: statusTextMap[item],
  value: item,
}));
// searchSelect数据源配置
const searchSelectDataSource = ref<ISearchSelectData[]>([
  {
    name: $i18n.t('generic.label.resourceName'),
    id: 'resourceName',
    placeholder: $i18n.t('generic.placeholder.input'),
  },
  {
    name: $i18n.t('generic.label.resourceID'),
    id: 'resourceID',
    placeholder: $i18n.t('generic.placeholder.input'),
  },
  {
    name: $i18n.t('generic.label.status'),
    id: 'status',
    children: status,
  },
  {
    name: $i18n.t('projects.operateAudit.operator'),
    id: 'opUser',
    placeholder: $i18n.t('generic.placeholder.input'),
  },
]);

const {
  searchSelectData,
  searchSelectValue,
  handleFilterChange,
} = useTableSearchSelect({
  searchSelectDataSource,
});

// 检索参数
const searchParams = ref({});
function searchSelectChange(inputList) {
  const params = {};
  inputList.forEach((item) => {
    params[item.id] = item.values && item.values.length > 0 ? item?.values[0]?.id ?? '' : '';
  });
  searchParams.value = params;
}
function handleClear() {
  searchSelectValue.value = [];
  searchParams.value = {};
}

const searchSelect = ref();

// 列表查询参数快照：分页、时间、筛选条件一次性构造，避免请求期间状态被并发修改
function buildLogsQuery() {
  return {
    startTime: timezoneToUTC(timeRange.value[0], timezone.value),
    endTime: timezoneToUTC(timeRange.value[1], timezone.value),
    clusterID: props.clusterId,
    limit: pagination.value.limit,
    page: pagination.value.current,
    v2: true,
    taskIDNull: true,
    ...searchParams.value,
  };
}

// 列表请求：时间/筛选/分页/操作后刷新统一走这里，同一时刻只会有一个请求在途
const logsUnit = useRequestUnit<Record<string, any>, any>({
  fetcher: (params, config) => clusterOperationLogs(params, config),
  onSuccess: (res) => {
    list.value = res?.results || [];
    pagination.value.count = res?.count || 0;
    // 列表数据就绪后用操作记录的 message 回填侧栏标题
    syncOpenedTaskTitle();
  },
  onError: () => {
    list.value = [];
    pagination.value.count = 0;
    syncOpenedTaskTitle();
  },
});
const isLoading = logsUnit.loading;

// 唯一的列表数据入口
function refreshList(resetPage = false) {
  if (!props.clusterId) return Promise.resolve(false);
  if (resetPage) pagination.value.current = 1;
  return logsUnit.run(buildLogsQuery());
}

// 侧栏标题取操作记录的 message；跳转打开时列表尚未加载完成，需等列表返回后再回填
function syncOpenedTaskTitle() {
  if (!isShowTaskDetail.value || !curRow.value.taskID) return;
  const message = findListedMessage(curRow.value.taskID);
  if (!message) return;
  taskConfig.value.title = message;
}

// 下载集群操作日志
async function getDownloadTaskRecords() {
  if (!props.clusterId) return;

  const { url } = parseUrl('get', taskLogsDownloadURL, {
    startTime: timezoneToUTC(timeRange.value[0], timezone.value),
    endTime: timezoneToUTC(timeRange.value[1], timezone.value),
    clusterID: props.clusterId,
    limit: pagination.value.limit,
    page: pagination.value.current,
    v2: true,
  });
  url && window.open(url);
}

function pageChange(page) {
  pagination.value.current = page;
  refreshList();
}

function pageLimitChange(limit) {
  pagination.value.current = 1;
  pagination.value.limit = limit;
  refreshList();
}

const tableRef = ref();
watch(tableRef, () => setTableColWByMemory(tableRef.value));

// 显示任务详情
const curRow = ref<Record<string, any>>({});
const isShowTaskDetail = ref(false);
const taskConfig = ref<{
  data: any[]
  status: string
  title: string
}>({
  data: [],
  status: '',
  title: '',
});
const defaultTaskTitle = () => t('cluster.title.opRecord');
// 在已加载的操作记录里查找该任务对应的描述
const findListedMessage = (taskID: string) => list.value
  .find(item => item?.taskID === taskID && item?.message)?.message || '';

// 详情请求：打开、手动刷新、自动刷新、重试/跳过后的刷新统一走这里
const detailUnit = useRequestUnit<{ taskID: string }, any>({
  fetcher: ({ taskID }, config) => clusterTaskRecords({ taskID }, config),
  onSuccess: (res) => {
    taskConfig.value.data = Array.isArray(res?.step) ? res.step : [];
    taskConfig.value.status = res?.status || '';
  },
  onError: () => {
    // 请求失败时按空数据处理，避免详情侧栏一直停留在加载态
    taskConfig.value.data = [];
    taskConfig.value.status = '';
  },
});
// 重试/跳过等主动操作的 loading，与详情请求的 loading 合并
const actionLoading = ref(false);
const taskLoading = computed(() => detailUnit.loading.value || actionLoading.value);

// 刷新任务详情；silent 用于轮询，避免 loading 反复闪烁
function refreshDetail(row, silent = false) {
  if (!row?.taskID) return Promise.resolve(false);
  return detailUnit.run({ taskID: row.taskID }, { silent });
}

async function showTaskDetail(row, loading = true) {
  if (!row?.taskID) return;
  // 切换任务时重置标题与数据，同一任务的刷新保留已有内容避免闪烁
  const switched = curRow.value.taskID !== row.taskID;
  curRow.value = row;
  isShowTaskDetail.value = true;
  taskConfig.value.title = row.message
    || findListedMessage(row.taskID)
    || (switched ? '' : taskConfig.value.title)
    || defaultTaskTitle();
  if (switched) {
    taskConfig.value.data = [];
    taskConfig.value.status = '';
  }
  await refreshDetail(row, !loading);
}
// 跳转到操作记录页签后，自动打开对应任务的详情侧栏
let pendingOpenTaskID = '';
watch(() => props.upgradeTaskId, async (taskID) => {
  if (!taskID) return;
  if (isShowTaskDetail.value && curRow.value.taskID === taskID) return;
  pendingOpenTaskID = taskID;
  // 先清掉路由参数再打开详情，避免组件因 props 变化重建导致任务详情请求丢失
  const query = { ...$router.currentRoute.query };
  delete query.upgradeTaskId;
  $router.replace({ query });
  // BKUI 侧滑只在 is-show 由 false 变为 true 时才挂载遮罩并分配层级，
  // 首帧即打开会丢失遮罩，故等组件挂载完成后再由 false 置为 true
  await nextTick();
  if (pendingOpenTaskID !== taskID) return;
  // 标题等操作记录列表加载完成后由 syncOpenedTaskTitle 用 message 回填
  showTaskDetail({ taskID, message: '' });
}, { immediate: true });

// 任务重试
async function handleRetryTask(row) {
  const result = await taskRetry({
    $taskId: row.taskID,
    updater: user.value.username,
  }).catch(() => false);
  result && refreshList();
}

// 自动刷新
const { start, stop } = useInterval(async () => {
  await refreshDetail(curRow.value, true);
}, 5000);
function handleAutoRefresh(v: boolean) {
  if (v) {
    start();
  } else {
    stop();
  }
}

const { skipTask, retryTask } = useTask();

// 任务重试
function handleShowStepRetry(item) {
  return item?.step?.status === 'FAILED' && item?.step?.allowRetry;
}
function handleRetry(data) {
  if (!data?.step?.allowRetry || !curRow.value.taskID) {
    $bkMessage({
      theme: 'warning',
      message: $i18n.t('cluster.title.allowRetry'),
    });
    return;
  }
  $bkInfo({
    type: 'warning',
    title: $i18n.t('cluster.title.retryTask'),
    clsName: 'custom-info-confirm default-info',
    subTitle: data?.step?.name,
    confirmFn: async () => {
      actionLoading.value = true;
      try {
        const result = await retryTask(curRow.value.taskID);
        if (!result) return;
        await Promise.all([
          refreshDetail(curRow.value),
          refreshList(),
        ]);
      } finally {
        actionLoading.value = false;
      }
    },
  });
}

// 任务跳过
function handleShowStepSkip(item) {
  return item?.step?.status === 'FAILED' && item?.step?.allowSkip;
}
function handleSkip(data) {
  if (!data?.step?.allowSkip || !curRow.value.taskID) {
    $bkMessage({
      theme: 'warning',
      message: $i18n.t('cluster.title.cantSkip'),
    });
    return;
  }
  $bkInfo({
    type: 'warning',
    title: $i18n.t('cluster.title.skipTask'),
    clsName: 'custom-info-confirm default-info',
    subTitle: data?.step?.name,
    confirmFn: async () => {
      actionLoading.value = true;
      try {
        const result = await skipTask(curRow.value.taskID);
        if (!result) return;
        await Promise.all([
          refreshDetail(curRow.value),
          refreshList(),
        ]);
      } finally {
        actionLoading.value = false;
      }
    },
  });
}

// 时间选择
const zoneDate = ref([]);
const timezone = ref(user.value?.time_zone || getBrowserTimezoneId());
function handleValueChange(v, info) {
  if (v.length === 0) {
    return;
  }
  const [start, end] = info;
  const nextRange = [start.formatText, end.formatText];
  zoneDate.value = v;
  // 区间未变化时不刷新列表，避免日期组件初始化回填导致重复请求
  const curStart = timezoneToUTC(timeRange.value[0], timezone.value);
  const curEnd = timezoneToUTC(timeRange.value[1], timezone.value);
  if (curStart === timezoneToUTC(nextRange[0], timezone.value)
    && curEnd === timezoneToUTC(nextRange[1], timezone.value)) return;
  timeRange.value = nextRange;
}
function handleTimezoneChange(value) {
  zoneDate.value = [];
  timezone.value = value;
}

// 初始化默认时间与 url 上的筛选条件
function initFilterParams() {
  const end = getDateInTimezone(timezone.value);
  const start = getDateInTimezone(timezone.value);
  start.setTime(start.getTime() - 3600 * 1000 * 24 * 7);
  timeRange.value = [
    start,
    end,
  ];
  // 获取 query 参数
  const { query } = $router.currentRoute;
  const keys = Object.keys(query);
  searchParams.value = searchSelectDataSource.value.reduce((acc, cur) => {
    if (keys.includes(cur.id)) {
      acc[cur.id] = query[cur.id];
    }
    return acc;
  }, {});
  handleFilterChange(searchParams.value);
}
initFilterParams();

// 查询条件入口：初始化（immediate）以及集群/时间/筛选条件变化时回到第一页刷新列表
watch(
  () => [
    props.clusterId,
    timeRange.value,
    searchParams.value,
  ],
  () => {
    refreshList(true);
    searchSelect.value?.hidePopper();
  },
  { immediate: true },
);

onBeforeUnmount(() => {
  stop();
});
</script>
