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
	"strconv"
	"strings"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
)

// MonitorHelper helper func for monitor client
type MonitorHelper struct {
	apiCli        IMonitorApiClient
	lbIDCache     *gocache.Cache
	lbClient      cloud.LoadBalance
	bcsClusterID  string
	cloudProvider string

	IndependentDataID bool
	Disabled          bool
}

// NewMonitorHelper return new monitor helper
func NewMonitorHelper(lbIDCache *gocache.Cache, lbClient cloud.LoadBalance, disabled bool, cloudProvider string) *MonitorHelper {
	return &MonitorHelper{
		apiCli:        NewBkmApiClient(),
		lbIDCache:     lbIDCache,
		lbClient:      lbClient,
		bcsClusterID:  os.Getenv(constant.EnvNameBkBCSClusterID),
		cloudProvider: cloudProvider,

		IndependentDataID: true,
		Disabled:          disabled,
	}
}

// EnsureUptimeCheck ensure uptime check
func (m *MonitorHelper) EnsureUptimeCheck(ctx context.Context, listener *networkextensionv1.Listener) (int64, error) {
	if listener == nil {
		return 0, nil
	}
	if m.Disabled {
		blog.V(4).Infof("uptime check disabled, skip EnsureUptimeCheck for listener '%s/%s'",
			listener.GetNamespace(), listener.GetName())
		return 0, nil
	}

	if !listener.IsUptimeCheckEnable() {
		return 0, nil
	}
	cloudTask, err := m.getCloudTask(ctx, listener)
	if err != nil {
		return 0, err
	}

	// Remove the probe when the listener loses its backends so it stops reporting failures.
	if listener.IsEmptyTargetGroup() {
		if cloudTask != nil {
			blog.Info("listener '%s/%s' empty targetGroup, delete uptime check task[%d]... ", listener.GetNamespace(),
				listener.GetName(), cloudTask.ID)
			if err := m.apiCli.DeleteUptimeCheckTask(ctx, cloudTask.ID); err != nil {
				return 0, fmt.Errorf("delete uptime check task %d failed: %w", cloudTask.ID, err)
			}
		}
		return 0, nil
	}

	req, err := m.transUptimeCheckTask(ctx, listener)
	if err != nil {
		return 0, err
	}
	return m.ensureProbeTask(ctx, cloudTask, req)
}

// ensureProbeTask keeps matching running tasks to preserve their monitoring history.
func (m *MonitorHelper) ensureProbeTask(ctx context.Context, cloudTask *UptimeCheckTask,
	req *CreateOrUpdateUptimeCheckTaskRequest) (int64, error) {
	if cloudTask != nil {
		if !m.compareUptimeCheckTask(cloudTask, req) {
			return cloudTask.ID, nil
		}
		if err := m.apiCli.DeleteUptimeCheckTask(ctx, cloudTask.ID); err != nil {
			return 0, fmt.Errorf("delete uptime check task failed, err: %v", err)
		}
	}
	resp, err := m.apiCli.CreateUptimeCheckTask(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("create uptime check task failed, err: %v", err)
	}
	// Legacy fixed probes only report deployment failures on initial creation.
	// Aliyun also reports replacement deployment failures so reconciliation can retry them.
	if err := m.apiCli.DeployUptimeCheckTask(ctx, resp.Data.ID); err != nil &&
		(cloudTask == nil || m.cloudProvider == constant.CloudAliyun) {
		return 0, fmt.Errorf("deploy uptime check task failed, err: %v", err)
	}
	return resp.Data.ID, nil
}

// DeleteUptimeCheckTask delete uptime check task
func (m *MonitorHelper) DeleteUptimeCheckTask(ctx context.Context, listener *networkextensionv1.Listener) error {
	if m.Disabled {
		blog.V(4).Infof("uptime check disabled, skip DeleteUptimeCheckTask for listener '%s/%s'",
			listener.GetNamespace(), listener.GetName())
		return nil
	}
	if listener.GetUptimeCheckTaskStatus().ID == 0 {
		return nil
	}
	return m.apiCli.DeleteUptimeCheckTask(ctx, listener.GetUptimeCheckTaskStatus().ID)
}

func (m *MonitorHelper) transUptimeCheckTask(ctx context.Context, listener *networkextensionv1.Listener) (
	*CreateOrUpdateUptimeCheckTaskRequest, error) {
	if !listener.IsUptimeCheckEnable() {
		return nil, nil
	}

	uptimeCheckConfig := listener.Spec.ListenerAttribute.UptimeCheck

	nodeIDList, err := m.getNodeIDList(ctx, uptimeCheckConfig.Nodes)
	if err != nil {
		return nil, fmt.Errorf("get node id list for listener '%s/%s' failed, err: %v", listener.GetNamespace(),
			listener.GetName(), err)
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
		Name:        m.genUptimeCheckTaskName(listener, m.bcsClusterID),
		GroupIDList: []int64{},
	}
	if m.IndependentDataID {
		req.IndependentDataID = true
		req.Labels = map[string]string{
			"bcs_cluster_id":       m.bcsClusterID,
			"bcs_owner_name":       listener.Annotations[networkextensionv1.LabelKeyForOwnerName],
			"bcs_owner_kind":       listener.Annotations[networkextensionv1.LabelKeyForOwnerKind],
			"bcs_owner_namespace":  listener.GetNamespace(),
			"bcs_source_namespace": listener.GetListenerSourceNamespace(),
			"bcs_source_name":      listener.GetListenerSourceName(),
			"bcs_loadbalancer_id":  listener.Spec.LoadbalancerID,
		}
	}

	// Resolve the probe protocol before choosing its target format.
	m.fillCreateOrUpdateReqDefault(req, listener)
	if err := m.setUptimeCheckTarget(req, listener); err != nil {
		return nil, err
	}
	return req, nil
}

// setUptimeCheckTarget gives configured URLs precedence over discovered load balancer endpoints.
func (m *MonitorHelper) setUptimeCheckTarget(req *CreateOrUpdateUptimeCheckTaskRequest,
	listener *networkextensionv1.Listener) error {
	if urls := listener.Spec.ListenerAttribute.UptimeCheck.URLList; len(urls) != 0 {
		req.Config.URLList = urls
		req.Config.DNSCheckMode = dnsCheckModeAll
		req.Config.TargetIPType = 4
		return nil
	}
	var lbObj *cloud.LoadBalanceObject
	// Use the same namespace scope as the load balancer lookup that populated the cache.
	key := cloud.LBCacheKey(m.cloudProvider, m.lbClient, listener.Namespace, listener.GetRegion(), listener.Spec.LoadbalancerID)
	obj, ok := m.lbIDCache.Get(key)
	if !ok {
		// The cache may still be warming up after a controller restart.
		return fmt.Errorf("wait for listener's lb[%s/%s] be cached", listener.GetRegion(), listener.Spec.LoadbalancerID)
	}
	lbObj, ok = obj.(*cloud.LoadBalanceObject)
	if !ok {
		return fmt.Errorf("get obj from lb id cache is not LoadBalanceObject")
	}
	return m.setProbeTargetFromLB(req, listener, lbObj)
}

func (m *MonitorHelper) setProbeTargetFromLB(req *CreateOrUpdateUptimeCheckTaskRequest,
	listener *networkextensionv1.Listener, lbObj *cloud.LoadBalanceObject) error {
	// NLB advertises both DNS and zone IPs. TCP and UDP probes require IP targets.
	requiresIP := m.cloudProvider == constant.CloudAliyun &&
		(strings.EqualFold(req.Protocol, constant.ProtocolTCP) || strings.EqualFold(req.Protocol, constant.ProtocolUDP))
	if requiresIP || lbObj.DNSName == "" {
		if len(lbObj.IPs) == 0 {
			return fmt.Errorf("no IP available for listener's lb[%s/%s]", listener.GetRegion(), listener.Spec.LoadbalancerID)
		}
		req.Config.IPList = lbObj.IPs
		return nil
	}
	// HTTPS listeners use the URL scheme to select TLS when the probe protocol defaults to HTTP.
	protocol := "http"
	if strings.EqualFold(listener.Spec.Protocol, constant.ProtocolHTTPS) {
		protocol = "https"
	}
	req.Config.URLList = []string{protocol + "://" + lbObj.DNSName}
	req.Config.DNSCheckMode = dnsCheckModeAll
	req.Config.TargetIPType = 4
	return nil
}

func (m *MonitorHelper) fillCreateOrUpdateReqDefault(req *CreateOrUpdateUptimeCheckTaskRequest,
	listener *networkextensionv1.Listener) {
	uptimeCheckConfig := listener.Spec.ListenerAttribute.UptimeCheck
	// set default
	if req.Config.Period == 0 {
		req.Config.Period = 60
	}
	if req.Config.Timeout == 0 {
		req.Config.Timeout = 3000
	}
	if req.Config.RequestFormat == "" {
		req.Config.RequestFormat = uptimeCheckFormatRaw
	}
	if req.Config.ResponseFormat == "" {
		req.Config.ResponseFormat = uptimeCheckFormatRaw
	}
	if req.Protocol == "" {
		if strings.ToUpper(listener.Spec.Protocol) == constant.ProtocolHTTPS {
			req.Protocol = constant.ProtocolHTTP
		} else {
			req.Protocol = listener.Spec.Protocol
		}
	}
	if req.Config.Port == "" || req.Config.Port == "0" {
		req.Config.Port = strconv.Itoa(listener.Spec.Port)
		if uptimeCheckConfig.GetPortDefine() == networkextensionv1.PortDefineLast && listener.Spec.EndPort != 0 {
			req.Config.Port = strconv.Itoa(listener.Spec.EndPort)
		}
	}

	req.Config.Method = uptimeCheckConfig.Method
	if req.Config.Method == "" {
		req.Config.Method = httpMethodGet
	}

	if uptimeCheckConfig.Authorize != nil {
		req.Config.Authorize = &Authorize{
			AuthType: uptimeCheckConfig.Authorize.AuthType,
			AuthConfig: &AuthConfig{
				Token:    uptimeCheckConfig.Authorize.AuthConfig.Token,
				UserName: uptimeCheckConfig.Authorize.AuthConfig.UserName,
				PassWord: uptimeCheckConfig.Authorize.AuthConfig.PassWord,
			},
			InsecureSkipVerify: uptimeCheckConfig.Authorize.InsecureSkipVerify,
		}
	}
	if uptimeCheckConfig.Body != nil {
		req.Config.Body = &Body{
			DataType:    uptimeCheckConfig.Body.DataType,
			Content:     uptimeCheckConfig.Body.Content,
			ContentType: uptimeCheckConfig.Body.ContentType,
		}

		for _, param := range uptimeCheckConfig.Body.Params {
			req.Config.Body.Params = append(req.Config.Body.Params, &Params{
				IsEnabled: param.IsEnabled,
				Key:       param.Key,
				Value:     param.Value,
				Desc:      param.Desc,
			})
		}
	}

	if len(uptimeCheckConfig.QueryParams) != 0 {
		for _, param := range uptimeCheckConfig.QueryParams {
			req.Config.QueryParams = append(req.Config.QueryParams, &Params{
				IsEnabled: param.IsEnabled,
				Key:       param.Key,
				Value:     param.Value,
				Desc:      param.Desc,
			})
		}
	}

	if len(uptimeCheckConfig.Headers) != 0 {
		for _, param := range uptimeCheckConfig.Headers {
			req.Config.Headers = append(req.Config.Headers, &Params{
				IsEnabled: param.IsEnabled,
				Key:       param.Key,
				Value:     param.Value,
				Desc:      param.Desc,
			})
		}
	}

	if uptimeCheckConfig.ResponseCode != "" {
		req.Config.ResponseCode = uptimeCheckConfig.ResponseCode
	}
}

// getNodeIDList nodes can be node ip or node name
func (m *MonitorHelper) getNodeIDList(ctx context.Context, nodes []string) ([]int64, error) {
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
func (m *MonitorHelper) compareUptimeCheckTask(cloudTask *UptimeCheckTask, createReq *CreateOrUpdateUptimeCheckTaskRequest) bool {
	if cloudTask.Name != createReq.Name {
		return true
	}
	if len(cloudTask.Nodes) != len(createReq.NodeIDList) {
		return true
	}

	for _, node := range cloudTask.Nodes {
		found := false
		for _, nodeID := range createReq.NodeIDList {
			if node.ID == nodeID {
				found = true
				break
			}
		}

		if !found {
			return true
		}
	}

	if m.IndependentDataID {
		if cloudTask.IndependentDataID != createReq.IndependentDataID || !reflect.DeepEqual(cloudTask.Labels,
			createReq.Labels) {
			return true
		}
	}

	if cloudTask.Status != "running" {
		return true
	}

	return false
}

func (m *MonitorHelper) genUptimeCheckTaskName(listener *networkextensionv1.Listener, bcsClusterID string) string {
	port := listener.Spec.Port
	if listener.Spec.ListenerAttribute.UptimeCheck.GetPortDefine() == networkextensionv1.PortDefineLast && listener.Spec.
		EndPort != 0 {
		port = listener.Spec.EndPort
	}
	return fmt.Sprintf("bcs-%s-%s-%d/%s", listener.Spec.LoadbalancerID, listener.Spec.Protocol,
		port, bcsClusterID)
}

func (m *MonitorHelper) getCloudTask(ctx context.Context, listener *networkextensionv1.Listener) (*UptimeCheckTask, error) {
	var cloudTask *UptimeCheckTask
	taskName := m.genUptimeCheckTaskName(listener, m.bcsClusterID)
	if listener.GetUptimeCheckTaskStatus().ID != 0 {
		taskResp, err := m.apiCli.ListUptimeCheckTask(ctx, &ListUptimeCheckRequest{Id: listener.
			GetUptimeCheckTaskStatus().ID})
		if err != nil {
			return nil, err
		}
		if len(taskResp.Data) > 1 {
			return nil, fmt.Errorf("get uptime check task by ID[%d] more than 1, task count: %d",
				listener.GetUptimeCheckTaskStatus().ID, len(taskResp.Data))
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
