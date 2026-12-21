/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 *
 */

package apiclient

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
)

// PortBindingItemMonitorHelper helper func for monitor client
type PortBindingItemMonitorHelper struct {
	apiCli       IMonitorApiClient
	bcsClusterID string
	probeTargets cloud.UptimeProbeTargets
	cloud        string

	IndependentDataID bool
	Disabled          bool
}

// NewPortBindingItemMonitorHelper return new monitor helper
func NewPortBindingItemMonitorHelper(disabled bool, provider string, lbClient cloud.LoadBalance) *PortBindingItemMonitorHelper {
	probeTargets, _ := lbClient.(cloud.UptimeProbeTargets)
	return &PortBindingItemMonitorHelper{
		apiCli:       NewBkmApiClient(),
		bcsClusterID: os.Getenv(constant.EnvNameBkBCSClusterID),
		probeTargets: probeTargets,
		cloud:        provider,

		IndependentDataID: true,
		Disabled:          disabled,
	}
}

// EnsureUptimeCheck ensure uptime check, return true if need retry
func (m *PortBindingItemMonitorHelper) EnsureUptimeCheck(ctx context.Context,
	portBinding *networkextensionv1.PortBinding) bool {
	if portBinding == nil {
		return false
	}
	if m.Disabled {
		blog.V(4).Infof("uptime check disabled, skip EnsureUptimeCheck for portBinding '%s/%s'",
			portBinding.GetNamespace(), portBinding.GetName())
		return false
	}
	needRetry := false

	for _, item := range portBinding.Spec.PortBindingList {
		var itemStatus *networkextensionv1.PortBindingStatusItem
		statusList := portBinding.Status.PortBindingStatusList
		index := slices.IndexFunc(statusList, func(status *networkextensionv1.PortBindingStatusItem) bool {
			return status.GetFullKey() == item.GetFullKey()
		})
		if index >= 0 {
			itemStatus = statusList[index]
		}

		// 用户关闭了拨测配置
		if !item.UptimeCheck.IsEnabled() {
			if err := m.deleteItemUptimeCheckTask(ctx, itemStatus); err != nil {
				blog.Warnf("delete portBinding[%s/%s] item[%s] uptime check failed, err: %v",
					portBinding.GetNamespace(), portBinding.GetName(), item.GetFullKey(), err.Error())
				needRetry = true
			}
			continue
		}

		// Wait for the PortBinding controller to finish binding the backend before creating a probe.
		if itemStatus == nil || itemStatus.Status != constant.PortBindingItemStatusReady {
			blog.Infof("wait portBinding[%s/%s] item[%s] status to be ready...", portBinding.GetNamespace(),
				portBinding.GetName(), item.GetFullKey())
			continue
		}

		if m.syncItemUptimeCheck(ctx, item, itemStatus, portBinding) {
			needRetry = true
		}
	}

	return needRetry
}

// syncItemUptimeCheck reconciles a binding item's probe and records its result.
func (m *PortBindingItemMonitorHelper) syncItemUptimeCheck(ctx context.Context, item *networkextensionv1.PortBindingItem,
	itemStatus *networkextensionv1.PortBindingStatusItem, portBinding *networkextensionv1.PortBinding) bool {
	taskID, err := m.ensureItemUptimeCheck(ctx, item, itemStatus, portBinding)
	if err != nil {
		blog.Warnf("ensure portBinding[%s/%s] item[%s] uptime check failed, err: %v",
			portBinding.GetNamespace(), portBinding.GetName(), item.GetFullKey(), err.Error())
		if taskID == 0 && itemStatus.UptimeCheckStatus != nil {
			taskID = itemStatus.UptimeCheckStatus.ID
		}
		itemStatus.UptimeCheckStatus = &networkextensionv1.UptimeCheckTaskStatus{
			Status: networkextensionv1.ListenerStatusNotSynced,
			Msg:    err.Error(),
			ID:     taskID,
		}
		return true
	}

	itemStatus.UptimeCheckStatus = &networkextensionv1.UptimeCheckTaskStatus{
		ID:     taskID,
		Status: networkextensionv1.ListenerStatusSynced,
	}
	return false
}

func (m *PortBindingItemMonitorHelper) ensureItemUptimeCheck(ctx context.Context, item *networkextensionv1.PortBindingItem,
	itemStatus *networkextensionv1.PortBindingStatusItem, portBinding *networkextensionv1.PortBinding) (int64, error) {
	cloudTask, err := m.getCloudTask(ctx, item, itemStatus)
	if err != nil {
		return 0, err
	}

	createTaskReq, err := m.transUptimeCheckTask(ctx, item, portBinding)
	if err != nil {
		return 0, err
	}
	if cloudTask != nil && !m.compareUptimeCheckTask(cloudTask, createTaskReq) {
		previous := itemStatus.UptimeCheckStatus
		if previous == nil || previous.Status != networkextensionv1.ListenerStatusNotSynced || cloudTask.Status == "running" {
			return cloudTask.ID, nil
		}
		return m.deployItemUptimeCheck(ctx, cloudTask.ID, true)
	}

	return m.replaceItemUptimeCheck(ctx, cloudTask, createTaskReq)
}

// replaceItemUptimeCheck creates a probe and removes the obsolete task when present.
func (m *PortBindingItemMonitorHelper) replaceItemUptimeCheck(ctx context.Context, cloudTask *UptimeCheckTask,
	req *CreateOrUpdateUptimeCheckTaskRequest) (int64, error) {
	if cloudTask != nil {
		if err := m.apiCli.DeleteUptimeCheckTask(ctx, cloudTask.ID); err != nil {
			return 0, fmt.Errorf("delete uptime check task failed, err: %v", err)
		}
	}

	resp, err := m.apiCli.CreateUptimeCheckTask(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("create uptime check task failed, err: %v", err)
	}
	// Legacy providers ignore deployment errors when replacing an existing task.
	reportDeployError := cloudTask == nil || m.cloud == constant.CloudIBM || m.cloud == constant.CloudAliyun
	return m.deployItemUptimeCheck(ctx, resp.Data.ID, reportDeployError)
}

// deployItemUptimeCheck preserves the task ID when deployment fails.
func (m *PortBindingItemMonitorHelper) deployItemUptimeCheck(ctx context.Context, taskID int64,
	reportError bool) (int64, error) {
	if err := deployUptimeProbe(ctx, m.apiCli, taskID); err != nil && reportError {
		return taskID, err
	}
	return taskID, nil
}

// DeleteUptimeCheckTask delete uptime check task
func (m *PortBindingItemMonitorHelper) DeleteUptimeCheckTask(ctx context.Context,
	portBinding *networkextensionv1.PortBinding) error {
	if portBinding == nil {
		return nil
	}
	if m.Disabled {
		blog.V(4).Infof("uptime check disabled, skip DeleteUptimeCheckTask for portBinding '%s/%s'",
			portBinding.GetNamespace(), portBinding.GetName())
		return nil
	}
	var e error

	for _, itemStatus := range portBinding.Status.PortBindingStatusList {
		if itemStatus.UptimeCheckStatus == nil || itemStatus.UptimeCheckStatus.ID == 0 {
			continue
		}

		if err := m.apiCli.DeleteUptimeCheckTask(ctx, itemStatus.UptimeCheckStatus.ID); err != nil {
			e = fmt.Errorf("delete portBinding[%s/%s] item[%s] uptime check task failed, err: %s",
				portBinding.GetNamespace(), portBinding.GetName(), itemStatus.GetFullKey(), err.Error())
			continue
		}

		itemStatus.UptimeCheckStatus = &networkextensionv1.UptimeCheckTaskStatus{
			ID:     0,
			Status: networkextensionv1.ListenerStatusSynced,
			Msg:    "",
		}
	}

	return e
}

// if portbinding has no uptime check task, skipped and return nil err
func (m *PortBindingItemMonitorHelper) deleteItemUptimeCheckTask(ctx context.Context,
	itemStatus *networkextensionv1.PortBindingStatusItem) error {
	if itemStatus == nil || itemStatus.UptimeCheckStatus == nil || itemStatus.UptimeCheckStatus.ID == 0 {
		return nil
	}

	if err := m.apiCli.DeleteUptimeCheckTask(ctx, itemStatus.UptimeCheckStatus.ID); err != nil {
		blog.Errorf("delete item[%s] uptime check task failed, err: %s",
			itemStatus.GetFullKey(), err.Error())
		return err
	}

	itemStatus.UptimeCheckStatus = &networkextensionv1.UptimeCheckTaskStatus{
		ID:     0,
		Status: networkextensionv1.ListenerStatusSynced,
		Msg:    "",
	}

	return nil
}

// transUptimeCheckTask trans portbinding item to create or update uptime check request
func (m *PortBindingItemMonitorHelper) transUptimeCheckTask(ctx context.Context,
	item *networkextensionv1.PortBindingItem, portBinding *networkextensionv1.PortBinding) (
	*CreateOrUpdateUptimeCheckTaskRequest, error) {
	if portBinding == nil || item == nil || item.UptimeCheck == nil || item.UptimeCheck.IsEnabled() == false {
		return nil, nil
	}

	uptimeCheckConfig := item.UptimeCheck

	nodeIDList, err := m.getNodeIDList(ctx, uptimeCheckConfig.Nodes)
	if err != nil {
		return nil, fmt.Errorf("get node id list for item '%s' failed, err: %v", item.GetFullKey(), err)
	}
	req := &CreateOrUpdateUptimeCheckTaskRequest{
		Protocol:   uptimeCheckConfig.Protocol,
		NodeIDList: nodeIDList,
		Config: Config{
			// IPList:            uptimeCheckConfig.Target, // set target from lb.IP or dnsName
			Period:            uptimeCheckConfig.Period,
			ResponseFormat:    uptimeCheckConfig.ResponseFormat,
			Response:          uptimeCheckConfig.Response,
			Timeout:           uptimeCheckConfig.Timeout,
			Port:              strconv.FormatInt(uptimeCheckConfig.Port, 10), // 对于端口段监听器， 也只拨测首端口
			Request:           uptimeCheckConfig.Request,
			RequestFormat:     uptimeCheckConfig.RequestFormat,
			WaitEmptyResponse: true,
		},
		Name:        m.genUptimeCheckTaskName(item, m.bcsClusterID),
		GroupIDList: []int64{},
	}
	if m.IndependentDataID {
		req.IndependentDataID = true
		req.Labels = map[string]string{
			"bcs_cluster_id":       m.bcsClusterID,
			"bcs_owner_kind":       constant.KindPortPool,
			"bcs_owner_name":       item.PoolName,
			"bcs_owner_namespace":  item.PoolNamespace,
			"bcs_source_namespace": portBinding.GetNamespace(),
			"bcs_source_name":      portBinding.GetName(),
		}
	}

	m.fillCreateOrUpdateReqDefault(req, item)
	if err := m.setUptimeCheckTarget(req, item); err != nil {
		return nil, err
	}
	return req, nil
}

func (m *PortBindingItemMonitorHelper) setUptimeCheckTarget(req *CreateOrUpdateUptimeCheckTaskRequest,
	item *networkextensionv1.PortBindingItem) error {
	if urls := item.UptimeCheck.URLList; len(urls) != 0 {
		req.Config.URLList = urls
	} else if m.cloud == constant.CloudIBM {
		urls, err := ibm.UptimeCheckURLs(item)
		if err != nil {
			return err
		}
		req.Config.URLList = urls
	} else {
		ipList := make([]string, 0)
		for _, lb := range item.PoolItemLoadBalancers {
			ipList = append(ipList, lb.IPs...)
		}
		req.Config.IPList = ipList
	}
	if len(req.Config.URLList) != 0 {
		req.Config.DNSCheckMode = dnsCheckModeAll
		req.Config.TargetIPType = 4
	}

	return nil
}

func (m *PortBindingItemMonitorHelper) fillCreateOrUpdateReqDefault(req *CreateOrUpdateUptimeCheckTaskRequest,
	item *networkextensionv1.PortBindingItem) {
	if req.Protocol == "" {
		req.Protocol = item.Protocol
		if m.probeTargets != nil {
			req.Protocol = m.probeTargets.DefaultProbeProtocol(item.Protocol)
		}
	}
	fillProbeDefaults(req, item.UptimeCheck, item.StartPort, item.EndPort)
}

// getNodeIDList nodes can be node ip or node name
func (m *PortBindingItemMonitorHelper) getNodeIDList(ctx context.Context, nodes []string) ([]int64, error) {
	listNodeResp, err := m.apiCli.ListNode(ctx)
	if err != nil {
		return nil, fmt.Errorf("list check node failed, err :%v", err)
	}
	nodeNameMap := make(map[string]int64)
	nodeIPMap := make(map[string]int64)
	for _, node := range listNodeResp.Data {
		nodeNameMap[node.Name] = node.ID
		nodeIPMap[node.IP] = node.ID
	}

	res := make([]int64, 0, len(nodes))
	for _, node := range nodes {
		if ip, ok := nodeIPMap[node]; ok {
			res = append(res, ip)
			continue
		}

		if ip, ok := nodeNameMap[node]; ok {
			res = append(res, ip)
			continue
		}
		return nil, fmt.Errorf("not found node %s", node)
	}

	return res, nil
}

// return true if need update
func (m *PortBindingItemMonitorHelper) compareUptimeCheckTask(cloudTask *UptimeCheckTask, createReq *CreateOrUpdateUptimeCheckTaskRequest) bool {
	if cloudTask.Name != createReq.Name || probeNodesChanged(cloudTask.Nodes, createReq.NodeIDList) {
		return true
	}

	if m.IndependentDataID {
		if cloudTask.IndependentDataID != createReq.IndependentDataID || !reflect.DeepEqual(cloudTask.Labels,
			createReq.Labels) {
			return true
		}
	}

	if m.probeTargets != nil {
		return aliyunProbeConfigChanged(cloudTask.Protocol, createReq.Protocol, cloudTask.Config, createReq.Config)
	}
	return !compareStringList(cloudTask.Config.IPList, createReq.Config.IPList) ||
		m.cloud == constant.CloudIBM && probeURLsChanged(cloudTask.Config.URLList, createReq.Config.URLList)
}

func compareStringList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, item := range a {
		if !slices.Contains(b, item) {
			return false
		}
	}
	return true
}

func (m *PortBindingItemMonitorHelper) genUptimeCheckTaskName(item *networkextensionv1.PortBindingItem,
	bcsClusterID string) string {
	port := item.StartPort
	if item.UptimeCheck.GetPortDefine() == networkextensionv1.PortDefineLast && item.EndPort != 0 {
		port = item.EndPort
	}
	return fmt.Sprintf("bcs-%s/%s/%s/%d/%s", item.PoolNamespace, item.PoolName, item.PoolItemName, port, bcsClusterID)
}

func (m *PortBindingItemMonitorHelper) getCloudTask(ctx context.Context, item *networkextensionv1.PortBindingItem,
	status *networkextensionv1.PortBindingStatusItem) (*UptimeCheckTask, error) {
	var cloudTask *UptimeCheckTask
	taskName := m.genUptimeCheckTaskName(item, m.bcsClusterID)
	// 优先使用状态中记录的ID寻找， 如果没有记录的话， 使用Name再次确认
	if status.UptimeCheckStatus != nil && status.UptimeCheckStatus.ID != 0 {
		taskID := status.UptimeCheckStatus.ID
		taskResp, err := m.apiCli.ListUptimeCheckTask(ctx, &ListUptimeCheckRequest{Id: taskID})
		if err != nil {
			return nil, err
		}
		if len(taskResp.Data) > 1 {
			return nil, fmt.Errorf("get uptime check task by ID[%d] more than 1, task count: %d",
				taskID, len(taskResp.Data))
		}
		if len(taskResp.Data) == 1 {
			cloudTask = taskResp.Data[0]
		}
	}
	if cloudTask == nil {
		taskResp, err := m.apiCli.ListUptimeCheckTask(ctx, &ListUptimeCheckRequest{Name: taskName})
		if err != nil {
			return nil, err
		}
		if len(taskResp.Data) > 1 {
			return nil, fmt.Errorf("get uptime check task by Name[%s] more than 1, task count: %d",
				taskName, len(taskResp.Data))
		}
		if len(taskResp.Data) == 1 {
			cloudTask = taskResp.Data[0]
		}
	}

	return cloudTask, nil
}
