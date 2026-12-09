const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const ts = require('typescript');
const yaml = require('js-yaml');

const upgradeApiSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/cluster-upgrade-api.ts'),
  'utf8',
);
const composableSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/use-cluster-upgrade.ts'),
  'utf8',
);

const upgradeDialogPath = path.resolve(__dirname, '../src/views/cluster-manage/components/master-upgrade-dialog.vue');
const upgradeDialogSource = fs.readFileSync(upgradeDialogPath, 'utf8');
const clusterIndexSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/cluster/index.vue'),
  'utf8',
);
const actionCellSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/cluster/table-cell-action.vue'),
  'utf8',
);
const batchUpgradeSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/node-list/batch-upgrade.vue'),
  'utf8',
);
const masterTkeSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/detail/master/master-tke.vue'),
  'utf8',
);
const clusterRecordSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/detail/cluster-record.vue'),
  'utf8',
);
const upgradeActionsSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/cluster-upgrade-actions.ts'),
  'utf8',
);
const detailIndexSource = fs.readFileSync(
  path.resolve(__dirname, '../src/views/cluster-manage/detail/index.vue'),
  'utf8',
);
const bkuiCss = fs.readFileSync(
  path.resolve(__dirname, '../node_modules/bk-magic-vue/dist/bk-magic-vue.css'),
  'utf8',
);
const localeMessages = ['zh-CN', 'en-US'].map(locale => ({
  locale,
  messages: yaml.safeLoad(fs.readFileSync(path.resolve(__dirname, `../src/i18n/${locale}.yaml`), 'utf8')),
}));
const getMessage = (messages, key) => key.split('.').reduce((value, part) => value?.[part], messages);

const clusterManagerApiPath = path.resolve(__dirname, '../src/api/modules/cluster-manager.ts');
const clusterManagerApiSource = ts.createSourceFile(
  clusterManagerApiPath,
  fs.readFileSync(clusterManagerApiPath, 'utf8'),
  ts.ScriptTarget.Latest,
  true,
  ts.ScriptKind.TS,
);
const clusterUpgradeVersionsRequest = clusterManagerApiSource.statements
  .flatMap(statement => (ts.isVariableStatement(statement) ? statement.declarationList.declarations : []))
  .find(declaration => ts.isIdentifier(declaration.name) && declaration.name.text === 'clusterUpgradeVersions');

const {
  getUpgradeBlock,
  isDefinitiveUpgradeRejection,
  isSupportedUpgradeCluster,
  isUpgradeTaskRunning,
  matchUpgradeNodes,
  normalizeUpgradeTask,
  normalizeUpgradeVersion,
  operationTaskIDFrom,
  operationTaskQuery,
  readCreatedTaskID,
  parsePodPercent,
  serializeUpgradeArgs,
  hasKnownUpgradeReason,
  summarizeUpgradeTasks,
  uniqueNodeTarget,
  upgradeReasonI18nKey,
  upgradeReasonText,
} = require('../src/views/cluster-manage/cluster-upgrade-contract.ts');

const scope = { projectID: 'project-a', clusterID: 'BCS-K8S-1' };
const master = {
  version: '1.32.2-tke.15',
  canUpgrade: true,
  availableUpgradeMajorVersion: '1.34.1',
  availableUpgradePatchVersion: '1.32.2-tke.15',
  upgradePatchBlockReason: 'instance already the latest patch-version',
};
const first = {
  nodeID: 'ins-a', nodeIP: '192.0.2.1', version: '1.32.2-tke.7',
  canUpgrade: true, availableUpgradeVersion: '1.32.2-tke.15',
};
const from = (info = master, nodes = [first]) => normalizeUpgradeVersion({
  clusterId: scope.clusterID, clusterVersionInfo: info, NodeVersionInfo: nodes,
}, scope.clusterID);

test('fetches cluster upgrade versions from the cluster-specific version endpoint', () => {
  assert.ok(clusterUpgradeVersionsRequest);
  assert.equal(clusterUpgradeVersionsRequest.initializer.arguments[0].text, 'get');
  assert.equal(clusterUpgradeVersionsRequest.initializer.arguments[1].text, '/clusters/$clusterId/version');
});

test('lets BK Magic allocate the upgrade dialog layer instead of pinning it below side panels', () => {
  assert.equal(upgradeDialogSource.includes('z-index'), false);
});

test('provides every upgrade flow translation in both supported locales', () => {
  const requiredKeys = [
    'cluster.upgrade.patch', 'cluster.upgrade.major', 'cluster.upgrade.noNodeVersion',
    'cluster.upgrade.viewFailure', 'cluster.upgrade.viewProgress', 'cluster.upgrade.candidates',
    'cluster.upgrade.nodeUnavailable', 'cluster.upgrade.nodeNotReady', 'cluster.upgrade.noMatchingNodes',
    'cluster.upgrade.noSelectedNodes', 'cluster.upgrade.confirmNodeTitle',
    'cluster.upgrade.confirmNodeSubtitle',
    'cluster.upgrade.introTitle', 'cluster.upgrade.introDesc', 'cluster.upgrade.submit',
    'cluster.upgrade.masterVersion', 'cluster.upgrade.upgradeAction', 'cluster.upgrade.status.available', 'cluster.upgrade.status.awaiting',
    'cluster.upgrade.status.running', 'cluster.upgrade.status.failed',
    'cluster.upgrade.argsSuffix', 'cluster.upgrade.addArg', 'cluster.upgrade.majorHint', 'cluster.upgrade.patchHint',
    'cluster.upgrade.patchDoc', 'cluster.upgrade.majorDoc', 'cluster.upgrade.patchNoArgs',
    'cluster.upgrade.confirmMasterTitle', 'cluster.upgrade.confirmMasterContent',
    'cluster.upgrade.upgradeGuide', 'cluster.upgrade.option.patch', 'cluster.upgrade.option.major',
    'cluster.upgrade.option.patchUnavailable', 'cluster.upgrade.option.majorUnavailable',
    ...['unsupported', 'permission', 'loading', 'unknown', 'unavailable', 'running', 'failed', 'conflict',
      'clusterNotReady', 'noTarget', 'backend', 'patchLatest', 'minorLatest', 'minorOnly']
      .map(reason => `cluster.upgrade.reason.${reason}`),
    ...['blocked', 'changed', 'unavailable', 'unknown', 'rejected']
      .map(error => `cluster.upgrade.error.${error}`),
  ];
  localeMessages.forEach(({ locale, messages }) => {
    requiredKeys.forEach((key) => {
      assert.ok(getMessage(messages, key), `${locale} is missing ${key}`);
    });
  });
});

test('resolves every static translation used by the upgrade dialog', () => {
  const keys = new Set(
    [...upgradeDialogSource.matchAll(/(?:\$t|\$i18n\.t)\('([\w.]+)'/g)].map(match => match[1]),
  );
  assert.ok(keys.size > 10, 'no static translation keys found in the upgrade dialog');
  localeMessages.forEach(({ locale, messages }) => {
    keys.forEach((key) => {
      assert.ok(getMessage(messages, key), `${locale} is missing ${key}`);
    });
  });
});

test('links the three upgrade documents from the control-plane dialog', () => {
  [
    'https://cloud.tencent.com/document/product/457/32192',
    'https://cloud.tencent.com/document/product/457/47791',
    'https://cloud.tencent.com/document/product/457/9315',
  ].forEach((url) => {
    assert.ok(upgradeDialogSource.includes(url), `upgrade dialog is missing ${url}`);
  });
});

test('reads each target block reason from its own backend field', () => {
  const versions = from({
    ...master,
    availableUpgradePatchVersion: '1.32.2-tke.15',
    availableUpgradeMajorVersion: '1.34.1',
    upgradeMajorBlockReason: 'major-blocked',
    upgradePatchBlockReason: 'patch-blocked',
  });
  assert.equal(versions.master.options[0].reason, 'patch-blocked');
  assert.equal(versions.master.options[1].reason, 'major-blocked');
});

test('shows the backend reason verbatim when it has no local translation', () => {
  assert.equal(hasKnownUpgradeReason('instance already the latest patch-version'), true);
  assert.equal(hasKnownUpgradeReason('brand new backend wording'), false);
  assert.equal(
    upgradeReasonText('instance already the latest patch-version', key => `t:${key}`),
    't:cluster.upgrade.reason.patchLatest',
  );
  assert.equal(upgradeReasonText('brand new backend wording', key => `t:${key}`), 'brand new backend wording');
});

test('only offers the progress button while the upgrade is running', () => {
  const start = masterTkeSource.indexOf("$t('cluster.upgrade.masterVersion')");
  const actionBlock = masterTkeSource.slice(start, masterTkeSource.indexOf('</bk-form-item>', start));
  const runningBranch = actionBlock.match(/v-if="upgradeStatus === 'running'"[\s\S]*?<\/bcs-button>/);
  assert.ok(runningBranch, 'running branch not found');
  assert.match(runningBranch[0], /viewProgress/, 'running state must link to progress');
  const failedBranch = actionBlock.match(/upgradeStatus === 'failed'[\s\S]*?<\/bcs-button>/);
  assert.match(failedBranch[0], /viewFailure/, 'failed state must link to the failure reason');
  const availableBranch = actionBlock.match(/upgradeStatus === 'available'[\s\S]*?<\/bcs-button>/);
  assert.ok(availableBranch, 'available branch not found');
  assert.match(availableBranch[0], /upgradeAction/, 'available state must render the upgrade action');
  assert.equal(availableBranch[0].includes('viewProgress'), false, 'available state must not show the progress link');
  assert.equal(/v-if="taskID"/.test(actionBlock), false, 'buttons must not be driven by a leftover task id');
});

test('confirms a retry from the failed control-plane row before calling the retry API', () => {
  const start = masterTkeSource.indexOf("$t('cluster.upgrade.masterVersion')");
  const actionBlock = masterTkeSource.slice(start, masterTkeSource.indexOf('</bk-form-item>', start));
  assert.match(actionBlock, /upgradeStatus === 'failed'[\s\S]*?confirmRetry/, 'retry must render for the failed state');
  assert.match(actionBlock, /cluster\.upgrade\.retryAction/, 'retry button must use its own label');
  const confirmBlock = masterTkeSource.slice(
    masterTkeSource.indexOf('function confirmRetry'),
    masterTkeSource.indexOf('async function handleRetry'),
  );
  assert.match(confirmBlock, /\$bkInfo\(/, 'retry must ask for confirmation first');
  assert.match(confirmBlock, /confirmRetryTitle/, 'confirmation needs a title');
  assert.match(confirmBlock, /confirmRetryContent/, 'confirmation needs the resume description');
  assert.match(masterTkeSource, /retryUpgrade\(currentScope, currentTaskID/, 'confirmation must call retryUpgrade');
  localeMessages.forEach(({ locale, messages }) => {
    ['retryAction', 'confirmRetryTitle', 'confirmRetryContent'].forEach((name) => {
      assert.ok(getMessage(messages, `cluster.upgrade.${name}`), `${locale} missing cluster.upgrade.${name}`);
    });
  });
});

test('derives the upgrade status from the cluster status field', () => {
  const statusStart = masterTkeSource.indexOf('const upgradeStatus = computed');
  const statusBlock = masterTkeSource.slice(statusStart, masterTkeSource.indexOf('const masterTargetVersion', statusStart));
  assert.match(statusBlock, /clusterStatus\.value === 'UPGRADING'[\s\S]*?return 'running'/, 'UPGRADING maps to running');
  assert.match(statusBlock, /clusterStatus\.value === 'UPGRADE-FAILED'[\s\S]*?return 'failed'/, 'UPGRADE-FAILED maps to failed');
  assert.match(statusBlock, /!== 'RUNNING'[\s\S]*?'available'/, 'RUNNING maps to available only with a target');
  assert.equal(/receipt\.value\)\s*return 'awaiting'/.test(statusBlock), false, 'receipt must not decide the status');
  assert.match(masterTkeSource, /const clusterStatus = computed\(\(\) => String\([\s\S]*?status/, 'status comes from the cluster payload');
});

test('shows the running upgrade tag with the submitted target version and a spinner', () => {
  assert.match(masterTkeSource, /tasks\.value\?\.active\?\.targetVersion/, 'running tag must read the task target');
  assert.match(masterTkeSource, /viewProgress/, 'running state must link to the progress view');
  const iconsStart = masterTkeSource.indexOf('const upgradeStatusIcons');
  const iconsBlock = masterTkeSource.slice(iconsStart, masterTkeSource.indexOf('};', iconsStart));
  const iconNames = [...iconsBlock.matchAll(/'(icon-[a-z0-9-]+)/g)].map(match => match[1]);
  assert.ok(iconNames.includes('icon-close-circle-shape'), 'failed state must keep its icon');
  iconNames.forEach((name) => {
    assert.ok(bkuiCss.includes(`.${name}:before`), `${name} is missing from the BKUI icon font`);
  });
  assert.equal(/animate-spin/.test(masterTkeSource), false, 'Tailwind spin utility is not usable here');
  assert.match(masterTkeSource, /class="master-upgrade-spinner"/, 'running state must render its own spinner');
  assert.match(masterTkeSource, /@keyframes master-upgrade-spin/, 'the spinner must define its own keyframes');
  assert.match(
    masterTkeSource,
    /animation:\s*master-upgrade-spin\s+0?\.\d+s\s+linear\s+infinite/,
    'the spinner animation must set a non-zero duration',
  );
  const statusStart = masterTkeSource.indexOf(':label="$t(\'cluster.upgrade.masterVersion\')"');
  const statusBlock = masterTkeSource.slice(statusStart, masterTkeSource.indexOf('</bk-form-item>', statusStart));
  assert.equal(
    /reason\.\$\{block\}/.test(statusBlock),
    false,
    'the version row must not render the block reason text',
  );
  assert.match(statusBlock, /shrink-0 whitespace-nowrap/, 'the status tag must not shrink or wrap its text');
});

test('sends the logged-in user as operator on both upgrade submissions', () => {
  const paramsBlock = upgradeActionsSource.match(/const params = \{[\s\S]*?\n {4}\};/);
  assert.ok(paramsBlock, 'submit params not found');
  assert.match(paramsBlock[0], /operator:\s*\$store\.state\.user\?\.username/, 'operator is missing from the payload');
  assert.match(upgradeActionsSource, /upgradeCluster\(\{\s*\n\s*\.\.\.params/, 'master payload must include the shared params');
  assert.match(upgradeActionsSource, /upgradeClusterNodes\(\{\s*\n\s*\.\.\.params/, 'node payload must include the shared params');
});

test('keeps the operation-record panel free of injected upgrade summaries', () => {
  assert.equal(clusterRecordSource.includes('currentUpgradeSummary'), false, 'summary header must not be rendered');
  assert.equal(
    /upgradeTask\?\.message|upgradeTask\.value\?\.message/.test(clusterRecordSource),
    false,
    'task message must not be duplicated above the log viewer',
  );
  assert.equal(/upgradeError|retryError/.test(clusterRecordSource), false, 'no inline error block above the log');
  assert.equal(
    /cluster\.upgrade\.refresh/.test(clusterRecordSource),
    false,
    'the log panel must not render its own refresh button',
  );
});

test('resolves the latest upgrade task id from the operation log endpoint', () => {
  assert.deepEqual(operationTaskQuery(scope, 'master'), {
    v2: true,
    taskType: 'UpgradeCluster',
    page: 1,
    limit: 1,
    clusterID: scope.clusterID,
  });
  assert.deepEqual(operationTaskQuery(scope, 'node'), {
    v2: true,
    taskType: 'UpgradeNode',
    page: 1,
    limit: 1,
    clusterID: scope.clusterID,
  });
  assert.equal(operationTaskIDFrom({ results: [{ taskID: 'task-9' }], count: 1 }), 'task-9');
  assert.equal(operationTaskIDFrom({ results: [{ taskID: '' }], count: 1 }), '');
  assert.equal(operationTaskIDFrom({ results: [], count: 0 }), '');
  assert.equal(operationTaskIDFrom(null), '');
});

test('falls back to the operation log task id when task queries return nothing', () => {
  assert.match(upgradeApiSource, /export async function fetchUpgradeOperationTask/, 'api must expose the resolver');
  assert.match(upgradeApiSource, /clusterOperationLogs\(operationTaskQuery/, 'resolver must call operationlogs');
  assert.match(composableSource, /resolveTaskID/, 'composable must expose resolveTaskID');
  assert.match(masterTkeSource, /resolveTaskID\('master'\)/, 'control-plane row must resolve its task id');
  assert.match(upgradeDialogSource, /resolveTaskID\('master'\)/, 'upgrade dialog must resolve its task id');
});

test('opens the upgrade task record after switching to the operation-record tab', () => {
  assert.match(detailIndexSource, /'upgrade-task': taskID => emits\('upgrade-task', taskID\)/,
    'the detail page must forward the task id to the list container');
  assert.match(detailIndexSource, /upgradeTaskId: props\.upgradeTaskId/,
    'the record tab must receive the task id through its component config');
  assert.match(clusterIndexSource, /@upgrade-task="handleDetailUpgradeTask"/,
    'the list container must handle the upgrade-task event');
  assert.match(clusterIndexSource, /handleChangeDetail\(activeClusterID\.value, 'taskRecord', taskID\)/,
    'the handler must switch to the operation-record tab');
  assert.match(clusterIndexSource, /:upgrade-task-id="upgradeTaskId"/,
    'the task id must reach the detail page');
  assert.match(clusterRecordSource, /upgradeTaskId/, 'the record tab must accept the task id');
  assert.match(clusterRecordSource, /watch\(\(\) => props\.upgradeTaskId/,
    'the record tab must react to the incoming task id');
  assert.match(clusterRecordSource, /showTaskDetail\(\{ taskID/,
    'the record tab must open the slider for that task');
});

test('keeps the operation-record slider closed after a successful upgrade submission', () => {
  const createdStart = clusterIndexSource.indexOf('function handleUpgradeCreated');
  const createdBlock = clusterIndexSource.slice(
    createdStart,
    clusterIndexSource.indexOf('// 详情面板最大宽度', createdStart),
  );
  assert.ok(createdStart > -1 && createdBlock.length > 0, 'handleUpgradeCreated not found');
  assert.match(createdBlock, /handleChangeDetail\(task\.clusterID, 'master'\)/,
    'creating an upgrade must switch to the control-plane tab');
  assert.equal(/taskRecord/.test(createdBlock), false, 'creating an upgrade must not target the record tab');
  assert.equal(/handleDialogUpgradeTask/.test(createdBlock), false, 'creating an upgrade must not open the log slider');
  assert.match(createdBlock, /\$bkMessage\(/, 'creating an upgrade must still report success');
  assert.match(createdBlock, /showUpgradeDialog\.value = false/, 'creating an upgrade must close the dialog');
  assert.match(createdBlock, /triggerUpgradeRefresh\(/, 'creating an upgrade must refresh the upgrade state');

  const dialogTaskStart = clusterIndexSource.indexOf('function handleDialogUpgradeTask');
  const dialogTaskBlock = clusterIndexSource.slice(
    dialogTaskStart,
    clusterIndexSource.indexOf('function handleUpgradeCreated', dialogTaskStart),
  );
  assert.match(dialogTaskBlock, /handleChangeDetail\(upgradeClusterID\.value, 'taskRecord', taskID\)/,
    'the explicit progress/failure action must still open the record tab');
  assert.match(clusterIndexSource, /@task="handleDialogUpgradeTask"/,
    'only the explicit progress/failure action may open the record tab');
  assert.match(composableSource, /upgradeRevision\(/, 'the upgrade state must react to external refreshes');
});

test('offers both upgrade entries between WebConsole and delete in the cluster list', () => {
  const template = actionCellSource.slice(0, actionCellSource.indexOf('<script'));
  const webConsoleIndex = template.indexOf('handleGotoWebConsole(row)');
  const upgradeIndex = template.indexOf('v-for="item in upgradeItems"');
  const deleteIndex = template.lastIndexOf('handleDeleteCluster');
  assert.ok(webConsoleIndex > -1, 'WebConsole entry not found');
  assert.ok(upgradeIndex > -1, 'upgrade entries not found');
  assert.ok(deleteIndex > upgradeIndex, 'delete entry not found after the upgrade entries');
  assert.ok(webConsoleIndex < upgradeIndex, 'upgrade entries must follow WebConsole');
  assert.ok(upgradeIndex < deleteIndex, 'upgrade entries must precede delete');
  // 禁用原因与对应的控制面配置、节点列表 tab 使用同一套拦截逻辑
  assert.match(actionCellSource, /blocked\(kind\)/, 'upgrade entries must reuse the shared block rules');
  assert.match(actionCellSource, /cluster\.upgrade\.upgradeMaster/, 'control-plane entry needs its own label');
  assert.match(actionCellSource, /cluster\.upgrade\.upgradeNodes/, 'node entry needs its own label');
  localeMessages.forEach(({ locale, messages }) => {
    ['upgradeMaster', 'upgradeNodes'].forEach((name) => {
      assert.ok(getMessage(messages, `cluster.upgrade.${name}`), `${locale} is missing cluster.upgrade.${name}`);
    });
  });
});

test('returns to the node tab after a node upgrade from the cluster list', () => {
  const upgradeStart = clusterIndexSource.indexOf('function handleListUpgrade');
  const upgradeBlock = clusterIndexSource.slice(
    upgradeStart,
    clusterIndexSource.indexOf('function handleDetailUpgradeTask', upgradeStart),
  );
  assert.ok(upgradeStart > -1 && upgradeBlock.length > 0, 'handleListUpgrade not found');
  assert.match(upgradeBlock, /name: 'batchUpgradeNode'[\s\S]*?from: 'node'/,
    'the node entry must mark the batch upgrade page as opened from the node list');
  assert.match(batchUpgradeSource, /props\.from === 'node'[\s\S]*?active: 'node'/,
    'the batch upgrade page must return to the node tab after submission');
});

test('triggerUpgradeRefresh must replace the ref value so the revision watcher fires', () => {
  const start = upgradeApiSource.indexOf('export function triggerUpgradeRefresh');
  const block = upgradeApiSource.slice(start, upgradeApiSource.indexOf('\n}', start) + 2);
  assert.ok(start > -1 && block.length > 0, 'triggerUpgradeRefresh not found');
  // set(ref, key, value) 只挂到 ref 实例上，不会触发读取 ref.value 的 watcher
  assert.equal(/set\(\s*upgradeRevisions\s*,/.test(block), false,
    'triggerUpgradeRefresh must not call set() on the ref itself');
  assert.match(block, /upgradeRevisions\.value\s*=\s*\{/, 'triggerUpgradeRefresh must replace upgradeRevisions.value');
});

test('clears the previous round caches and stops reporting a settled upgrade as running', () => {
  const clearStart = upgradeApiSource.indexOf('export function clearUpgradeScope');
  const clearBlock = upgradeApiSource.slice(clearStart, upgradeApiSource.indexOf('\n}', clearStart) + 2);
  assert.ok(clearStart > -1 && clearBlock.length > 0, 'clearUpgradeScope not found');
  assert.match(clearBlock, /operationTaskCache\.delete/, 'the operation task cache must be cleared');
  assert.match(clearBlock, /versionBackfilled\.delete/, 'the target version cache must be cleared');

  assert.equal((composableSource.match(/clearUpgradeScope\(/g) || []).length >= 2, true,
    'both the refresh and the poll path must clear the caches once the task settles');
  assert.match(composableSource, /operationTaskIDs\.master = ''/,
    'resolved task ids must be dropped when the scope changes');

  const statusStart = masterTkeSource.indexOf('const upgradeStatus = computed');
  const statusBlock = masterTkeSource.slice(statusStart, masterTkeSource.indexOf('const masterTargetVersion', statusStart));
  assert.ok(statusStart > -1 && statusBlock.length > 0, 'upgradeStatus not found');
  assert.match(statusBlock, /isUpgradeTaskRunning\(masterTask\)/,
    'a settled task must win over a stale UPGRADING cluster status');
  assert.match(statusBlock, /clusterStatus\.value === 'UPGRADING' && !settled/,
    'UPGRADING may only map to running while no task has settled');
  assert.match(masterTkeSource, /watch\(terminal, \(task\) => \{\s*if \(task\) getClusterDetail/,
    'both successful and failed upgrades must refresh the cluster detail');
});

test('keeps upgrade state on server data only', () => {
  const sources = {
    api: fs.readFileSync(path.resolve(__dirname, '../src/views/cluster-manage/cluster-upgrade-api.ts'), 'utf8'),
    actions: upgradeActionsSource,
    composable: fs.readFileSync(path.resolve(__dirname, '../src/views/cluster-manage/use-cluster-upgrade.ts'), 'utf8'),
    contract: fs.readFileSync(path.resolve(__dirname, '../src/views/cluster-manage/cluster-upgrade-contract.ts'), 'utf8'),
    record: clusterRecordSource,
    dialog: upgradeDialogSource,
    master: masterTkeSource,
  };
  Object.entries(sources).forEach(([name, source]) => {
    assert.equal(/receipt|Receipt/i.test(source), false, `${name} must not keep frontend upgrade receipts`);
  });
  assert.equal(/sessionStorage/.test(sources.api), false, 'upgrade state must not be persisted in the browser');
});

test('renders the control-plane version after cluster type using a bcs-tag', () => {
  const template = masterTkeSource.slice(0, masterTkeSource.indexOf('<script'));
  const clusterTypeIndex = template.indexOf("$t('cluster.labels.clusterType')");
  const versionIndex = template.indexOf("$t('cluster.upgrade.masterVersion')");
  assert.ok(clusterTypeIndex > -1 && versionIndex > -1, 'cluster type and master version labels not found');
  assert.ok(clusterTypeIndex < versionIndex, 'control-plane version must follow cluster type');
  assert.match(template, /<bcs-tag[\s\S]*?upgradeStatusText[\s\S]*?<\/bcs-tag>/);
  assert.equal(template.includes('upgradeStatusClass'), false);
  assert.equal(template.includes('rounded-[2px] px-[6px]'), false);
});

test('localizes known backend version-block reasons', () => {
  assert.equal(upgradeReasonI18nKey('instance already the latest patch-version'), 'cluster.upgrade.reason.patchLatest');
  assert.equal(upgradeReasonI18nKey('Hot upgrade only supports upgrades in *Minor* versions'), 'cluster.upgrade.reason.minorOnly');
  assert.equal(upgradeReasonI18nKey(
    'Hot upgrade only supports upgrades in *Minor* versionsinstance already the latest minor-version in 1.32.2',
  ), 'cluster.upgrade.reason.minorLatest');
  assert.equal(upgradeReasonI18nKey('unrecognized backend reason'), 'cluster.upgrade.reason.backend');
});

test('keeps the upgrade dialog mounted so BKUI assigns a layer and mask when it opens', () => {
  const dialogTag = (clusterIndexSource.match(/<MasterUpgradeDialog[\s\S]*?\/>/) || [''])[0];
  assert.ok(dialogTag, 'MasterUpgradeDialog usage not found');
  assert.equal(/\bv-if=/.test(dialogTag), false);
  assert.equal(/\s:key=/.test(dialogTag), false);
  assert.match(upgradeDialogSource, /cluster:\s*\{[\s\S]*?default:/);
});

test('only offers upgrades for owned independent and managed internal TKE clusters', () => {
  const cluster = { ...scope, provider: 'tencentCloud', clusterType: 'single' };
  for (const manageType of ['INDEPENDENT_CLUSTER', 'MANAGED_CLUSTER']) {
    assert.equal(isSupportedUpgradeCluster({ ...cluster, manageType }, scope.projectID), true);
  }
  const managed = { ...cluster, manageType: 'MANAGED_CLUSTER' };
  assert.equal(isSupportedUpgradeCluster({ ...managed, provider: 'tencentPublicCloud' }, scope.projectID), false);
  assert.equal(isSupportedUpgradeCluster({ ...managed, is_shared: true }, scope.projectID), false);
  assert.equal(isSupportedUpgradeCluster(managed, 'project-b'), false);
});

test('preserves reported versions and respects individual and overall upgrade blocks', () => {
  const { master: version } = from();
  assert.equal(version.currentVersion, '1.32.2-tke.15');
  assert.deepEqual(version.options.map(({ type, enabled }) => [type, enabled]), [['patch', false], ['major', true]]);
  assert.equal(version.options[0].reason, 'instance already the latest patch-version');
  assert.equal(from({ ...master, canUpgrade: false }).master.options.every(option => !option.enabled), true);
});

test('distinguishes no nodes from missing, malformed or mismatched upgrade data', () => {
  assert.deepEqual(from(master, []).nodes, []);
  assert.equal(from(master, null).nodes, null);
  assert.equal(from(master, [{ ...first, canUpgrade: 'true' }]).nodes, null);
  assert.equal(from({ ...master, version: '' }).master, null);
  assert.equal(normalizeUpgradeVersion({ clusterID: 'BCS-K8S-2', ClusterVersionInfo: master }, scope.clusterID), null);
});

test('only accepts a single target among eligible nodes', () => {
  const second = { ...first, nodeID: 'ins-b', nodeIP: '192.0.2.2' };
  const another = { ...second, availableUpgradeVersion: '1.32.2-tke.16' };
  assert.deepEqual(uniqueNodeTarget(from(master, [first, second]).nodes), { version: '1.32.2-tke.15', conflict: false });
  assert.deepEqual(uniqueNodeTarget(from(master, [first, another]).nodes), { version: '', conflict: true });
  assert.deepEqual(uniqueNodeTarget(from(master, [first, { ...another, upgradeBlockReason: 'blocked' }]).nodes), {
    version: '1.32.2-tke.15', conflict: false,
  });
});

test('reads the node target version and block reason from the generic node fields', () => {
  const node = from(master, [first]).nodes[0];
  assert.equal(node.targetVersion, '1.32.2-tke.15');
  assert.equal(node.enabled, true);
  assert.equal(node.reason, '');
  const blocked = from(master, [{ ...first, canUpgrade: false, upgradeBlockReason: 'instance already the latest patch-version' }]).nodes[0];
  assert.equal(blocked.enabled, false);
  assert.equal(blocked.reason, 'instance already the latest patch-version');
  // Patch 专用字段已弃用，不再解析
  const dropped = from(master, [{
    nodeID: 'ins-c', nodeIP: '192.0.2.3', version: '1.32.2-tke.7', canUpgrade: true, availableUpgradePatchVersion: '1.32.2-tke.15',
  }]);
  assert.equal(dropped.nodes, null);
});

test('matches node IDs first and only falls back to an unambiguous IP without conflicting IDs', () => {
  const { nodes } = from();
  const plain = { innerIP: first.nodeIP };
  assert.equal(matchUpgradeNodes([{ ...plain, nodeID: first.nodeID }], nodes)[0].upgrade.enabled, true);
  assert.equal(matchUpgradeNodes([plain], nodes)[0].upgrade.enabled, true);
  assert.equal(matchUpgradeNodes([{ ...plain, nodeID: 'different' }], nodes)[0].upgrade, null);
  assert.equal(matchUpgradeNodes([plain, plain], nodes).every(row => !row.upgrade), true);
  assert.equal(matchUpgradeNodes([plain], [...nodes, ...nodes])[0].upgrade, null);
});

test('requires valid Pod percentages and only allows explicit zero when confirmed', () => {
  for (const value of ['', ' ', '-1', '101', 'NaN', 'Infinity', '0x14']) {
    assert.equal(parsePodPercent(value), null);
  }
  assert.equal(parsePodPercent('0'), null);
  assert.equal(parsePodPercent('0', true), 0);
  assert.equal(parsePodPercent('20'), 20);
  assert.equal(parsePodPercent('20.5'), 20.5);
  assert.equal(parsePodPercent('100'), 100);
});

test('reads the target version from serialized params and alternative key names', () => {
  const base = {
    taskID: 'task-2',
    taskType: 'qcloud-UpgradeCluster',
    status: 'RUNNING',
    projectID: scope.projectID,
    clusterID: scope.clusterID,
  };
  assert.equal(normalizeUpgradeTask({
    ...base,
    commonParams: JSON.stringify({ targetVersion: '1.34.1-tke.9' }),
  }, scope).targetVersion, '1.34.1-tke.9');
  assert.equal(normalizeUpgradeTask({
    ...base,
    commonParams: { TargetVersion: '1.34.1-tke.9' },
  }, scope).targetVersion, '1.34.1-tke.9');
  assert.equal(normalizeUpgradeTask({
    ...base,
    commonParams: {},
    steps: { 'qcloud-UpgradeClusterTask': { params: '{"target_version":"1.34.1-tke.9"}' } },
  }, scope).targetVersion, '1.34.1-tke.9');
});

test('reads the target version from task steps when commonParams omits it', () => {
  const base = {
    taskID: 'task-1',
    taskType: 'qcloud-UpgradeCluster',
    status: 'RUNNING',
    projectID: scope.projectID,
    clusterID: scope.clusterID,
  };
  assert.equal(normalizeUpgradeTask({ ...base, commonParams: { targetVersion: '1.34.1' } }, scope).targetVersion, '1.34.1');
  assert.equal(normalizeUpgradeTask({
    ...base,
    commonParams: { clusterID: scope.clusterID },
    steps: { 'qcloud-UpgradeClusterTask': { params: { targetVersion: '1.34.1-tke.9' } } },
  }, scope).targetVersion, '1.34.1-tke.9');
  assert.equal(normalizeUpgradeTask({
    ...base,
    commonParams: {},
    steps: {
      'qcloud-PreCheckTask': { params: {} },
      'qcloud-UpgradeClusterTask': { params: { constants: '{"${target_version}":"1.34.1-tke.9"}' } },
    },
  }, scope).targetVersion, '1.34.1-tke.9');
});

test('serializes multiple arguments per component and rejects ambiguous or incomplete parameters', () => {
  assert.deepEqual(serializeUpgradeArgs({
    KubeAPIServer: [{ key: 'max-requests-inflight', value: '200' }],
    KubeScheduler: [{ key: '', value: '' }],
  }), { KubeAPIServer: 'max-requests-inflight=200' });
  assert.deepEqual(serializeUpgradeArgs({
    KubeAPIServer: [
      { key: 'max-requests-inflight', value: '200' },
      { key: 'kube-api-burst', value: '300' },
    ],
    KubeScheduler: [{ key: 'kube-api-qps', value: '50' }],
  }), {
    KubeAPIServer: 'max-requests-inflight=200 kube-api-burst=300',
    KubeScheduler: 'kube-api-qps=50',
  });
  assert.equal(serializeUpgradeArgs({ KubeAPIServer: [{ key: 'flag', value: '' }] }), null);
  assert.equal(serializeUpgradeArgs({ KubeAPIServer: [{ key: 'flag', value: 'a;b' }] }), null);
  assert.equal(serializeUpgradeArgs({ KubeAPIServer: [{ key: 'flag', value: 'a b' }] }), null);
  assert.equal(serializeUpgradeArgs({ KubeAPIServer: [{ key: 'flag', value: 'a' }, { key: 'flag', value: 'b' }] }), null);
});

test('confirms the upgrade in a separate info dialog instead of reusing the upgrade dialog', () => {
  assert.ok(upgradeDialogSource.includes('$bkInfo('), 'upgrade confirmation must open $bkInfo');
  assert.equal(upgradeDialogSource.includes('confirming'), false);
  assert.equal(upgradeDialogSource.includes('confirmation = null'), false);
});

test('closes the upgrade dialog after the submit request finishes', () => {
  const submitStart = upgradeDialogSource.indexOf('async function handleSubmit');
  const submitSource = upgradeDialogSource.slice(submitStart, submitStart + 1200);
  assert.match(submitSource, /emit\('input', false\)/, 'submit must close the upgrade dialog');
  assert.match(submitSource, /message(Error|Warn)\(/, 'submit must report the non-success result while closing');
});

const task = (taskID, status, taskType = 'qcloud-UpgradeCluster') => ({
  ...scope, taskID, status, taskType,
});

test('rejects tasks from another scope or an unknown task type', () => {
  assert.equal(normalizeUpgradeTask({ ...task('a', 'FAILED'), projectID: 'other-project' }, scope), null);
  assert.equal(normalizeUpgradeTask(task('a', 'FAILED', 'qcloud-CreateCluster'), scope), null);
  assert.equal(normalizeUpgradeTask(task('a', 'unexpected'), scope), null);
  assert.equal(normalizeUpgradeTask(task('a', 'FAILURE'), scope).status, 'FAILED');
});

test('blocks both upgrades while any upgrade is running and blocks another control-plane upgrade after failure', () => {
  const failed = normalizeUpgradeTask(task('a', 'FAILED'), scope);
  const running = normalizeUpgradeTask(task('b', 'INITIALIZING', 'qcloud-UpgradeNode'), scope);
  const active = summarizeUpgradeTasks([failed], [running]);
  assert.equal(getUpgradeBlock('master', active), 'running');
  assert.equal(getUpgradeBlock('node', active), 'running');
  const idle = summarizeUpgradeTasks([failed], []);
  assert.equal(getUpgradeBlock('master', idle), 'failed');
  assert.equal(getUpgradeBlock('node', idle), '');
  assert.equal(getUpgradeBlock('node', null), 'unavailable');
});

test('keeps queued tasks active and treats partial failure as terminal', () => {
  assert.equal(isUpgradeTaskRunning(normalizeUpgradeTask(task('queued', 'NOTSTARTED'), scope)), true);
  assert.equal(isUpgradeTaskRunning(normalizeUpgradeTask(task('partial', 'PART_FAILURE'), scope)), false);
});

test('retrieves the creation ID from a minimal response without accepting contradictory task scope', () => {
  assert.equal(readCreatedTaskID({ task: { taskID: 'new-id' } }, scope, 'master'), 'new-id');
  assert.equal(readCreatedTaskID({ task: { ...task('new-id', 'RUNNING'), projectID: 'other' } }, scope, 'master'), '');
  assert.equal(readCreatedTaskID({ task: task('new-id', 'RUNNING', 'qcloud-UpgradeNode') }, scope, 'master'), '');
});

test('does not treat dispatch, server errors or transport timeouts as definitive rejections', () => {
  assert.equal(isDefinitiveUpgradeRejection(1405401, 200), true);
  assert.equal(isDefinitiveUpgradeRejection(undefined, 403), true);
  assert.equal(isDefinitiveUpgradeRejection(1405401, 500), false);
  assert.equal(isDefinitiveUpgradeRejection(1405425, 200), false);
  assert.equal(isDefinitiveUpgradeRejection(undefined, 408), false);
  assert.equal(isDefinitiveUpgradeRejection(undefined, undefined), false);
});

test('does not let an older task list reopen a completed task or mask a different running task', () => {
  const finished = normalizeUpgradeTask({ ...task('a', 'SUCCESS'), lastUpdate: '2026-11-01T10:02:00Z' }, scope);
  const old = normalizeUpgradeTask({ ...task('a', 'RUNNING'), lastUpdate: '2026-11-01T10:01:00Z' }, scope);
  const retry = normalizeUpgradeTask({ ...task('a', 'RUNNING'), lastUpdate: '2026-11-01T10:03:00Z' }, scope);
  const other = normalizeUpgradeTask(task('b', 'RUNNING', 'qcloud-UpgradeNode'), scope);
  assert.deepEqual(summarizeUpgradeTasks([old], [other], finished), { master: finished, node: other, active: other });
  assert.equal(summarizeUpgradeTasks([retry], [], finished).active, retry);
});
