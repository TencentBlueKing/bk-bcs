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
	"cmp"
	"context"
	"fmt"
	"os"
	"reflect"
	"slices"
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
	apiCli       IMonitorApiClient
	lbIDCache    *gocache.Cache
	lbClient     cloud.LoadBalance
	bcsClusterID string
	probeTargets cloud.UptimeProbeTargets

	IndependentDataID bool
	Disabled          bool
}

// NewMonitorHelper return new monitor helper
func NewMonitorHelper(lbIDCache *gocache.Cache, lbClient cloud.LoadBalance, disabled bool) *MonitorHelper {
	probeTargets, _ := lbClient.(cloud.UptimeProbeTargets)
	return &MonitorHelper{
		apiCli:       NewBkmApiClient(),
		lbIDCache:    lbIDCache,
		lbClient:     lbClient,
		bcsClusterID: os.Getenv(constant.EnvNameBkBCSClusterID),
		probeTargets: probeTargets,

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
			if cloudTask.Status == "running" {
				return cloudTask.ID, nil
			}
			return cloudTask.ID, deployUptimeProbe(ctx, m.apiCli, cloudTask.ID)
		}
		if err := m.apiCli.DeleteUptimeCheckTask(ctx, cloudTask.ID); err != nil {
			return 0, fmt.Errorf("delete uptime check task failed, err: %v", err)
		}
	}
	resp, err := m.apiCli.CreateUptimeCheckTask(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("create uptime check task failed, err: %v", err)
	}
	if err := deployUptimeProbe(ctx, m.apiCli, resp.Data.ID); err != nil {
		if m.probeTargets != nil {
			// Keep the created ID for retry and cleanup before the probe starts.
			return resp.Data.ID, err
		}
		if cloudTask == nil {
			return 0, err
		}
	}
	return resp.Data.ID, nil
}

func deployUptimeProbe(ctx context.Context, cli IMonitorApiClient, id int64) error {
	if err := cli.DeployUptimeCheckTask(ctx, id); err != nil {
		return fmt.Errorf("deploy uptime check task failed, err: %v", err)
	}
	return nil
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
		// Preserve the owner fields on existing probes from providers using the legacy policy.
		ownerMetadata := listener.Annotations
		if m.probeTargets != nil {
			ownerMetadata = listener.Labels
		}
		req.IndependentDataID = true
		req.Labels = map[string]string{
			"bcs_cluster_id":       m.bcsClusterID,
			"bcs_owner_name":       ownerMetadata[networkextensionv1.LabelKeyForOwnerName],
			"bcs_owner_kind":       ownerMetadata[networkextensionv1.LabelKeyForOwnerKind],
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
	lbObj, err := m.uptimeCheckLB(listener)
	if err != nil {
		return err
	}
	return m.setProbeTargetFromLB(req, listener, lbObj)
}

func (m *MonitorHelper) uptimeCheckLB(listener *networkextensionv1.Listener) (*cloud.LoadBalanceObject, error) {
	// Use the same namespace scope as the load balancer lookup that populated the cache.
	region, id := listener.GetRegion(), listener.Spec.LoadbalancerID
	key := cloud.LBCacheKey(m.lbClient, listener.Namespace, region, id)
	if m.lbIDCache != nil {
		if obj, found := m.lbIDCache.Get(key); found {
			lb, ok := obj.(*cloud.LoadBalanceObject)
			if !ok {
				return nil, fmt.Errorf("get obj from lb id cache is not LoadBalanceObject")
			}
			return lb, nil
		}
	}
	if m.probeTargets == nil || m.lbClient == nil {
		return nil, fmt.Errorf("wait for listener's lb[%s/%s] be cached", region, id)
	}
	lb, err := m.lbClient.DescribeLoadBalancerWithNs(listener.Namespace, region, id, "", "")
	if err == nil && m.lbIDCache != nil {
		m.lbIDCache.SetDefault(key, lb)
	}
	return lb, err
}

func (m *MonitorHelper) setProbeTargetFromLB(req *CreateOrUpdateUptimeCheckTaskRequest,
	listener *networkextensionv1.Listener, lbObj *cloud.LoadBalanceObject) error {
	// Use zone IPs for TCP, UDP and ICMP probes even when the load balancer publishes DNS.
	requiresIP := m.probeTargets != nil && m.probeTargets.UseLBProbeIPs(req.Protocol)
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
	if req.Protocol == "" {
		req.Protocol = m.defaultProbeProtocol(listener.Spec.Protocol)
	}
	fillProbeDefaults(req, uptimeCheckConfig, listener.Spec.Port, listener.Spec.EndPort)
}

func fillProbeDefaults(req *CreateOrUpdateUptimeCheckTaskRequest, uptimeCheckConfig *networkextensionv1.UptimeCheckConfig,
	start, end int) {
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
	if req.Config.Port == "" || req.Config.Port == "0" {
		req.Config.Port = strconv.Itoa(start)
		if uptimeCheckConfig.GetPortDefine() == networkextensionv1.PortDefineLast && end != 0 {
			req.Config.Port = strconv.Itoa(end)
		}
	}

	req.Config.Method = uptimeCheckConfig.Method
	if req.Config.Method == "" {
		req.Config.Method = httpMethodGet
	}
	fillHTTPProbeOptions(req, uptimeCheckConfig)
}

func (m *MonitorHelper) defaultProbeProtocol(protocol string) string {
	if m.probeTargets != nil {
		return m.probeTargets.DefaultProbeProtocol(protocol)
	}
	if strings.EqualFold(protocol, constant.ProtocolHTTPS) {
		return constant.ProtocolHTTP
	}
	return protocol
}

func fillHTTPProbeOptions(req *CreateOrUpdateUptimeCheckTaskRequest, uptimeCheckConfig *networkextensionv1.UptimeCheckConfig) {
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

	for _, param := range uptimeCheckConfig.QueryParams {
		req.Config.QueryParams = append(req.Config.QueryParams, &Params{
			IsEnabled: param.IsEnabled,
			Key:       param.Key,
			Value:     param.Value,
			Desc:      param.Desc,
		})
	}

	for _, param := range uptimeCheckConfig.Headers {
		req.Config.Headers = append(req.Config.Headers, &Params{
			IsEnabled: param.IsEnabled,
			Key:       param.Key,
			Value:     param.Value,
			Desc:      param.Desc,
		})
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
	if m.probeTargets != nil && aliyunProbeConfigChanged(cloudTask.Protocol, createReq.Protocol,
		cloudTask.Config, createReq.Config) {
		return true
	}
	if probeNodesChanged(cloudTask.Nodes, createReq.NodeIDList) {
		return true
	}

	if m.IndependentDataID {
		if cloudTask.IndependentDataID != createReq.IndependentDataID || !reflect.DeepEqual(cloudTask.Labels,
			createReq.Labels) {
			return true
		}
	}

	// Aliyun can deploy a stopped task again when the configuration still matches.
	return m.probeTargets == nil && cloudTask.Status != "running"
}

func probeNodesChanged(nodes []Node, ids []int64) bool {
	if len(nodes) != len(ids) {
		return true
	}
	for _, node := range nodes {
		if !slices.Contains(ids, node.ID) {
			return true
		}
	}
	return false
}

func aliyunProbeConfigChanged(taskProtocol, reqProtocol string, task, req Config) bool {
	if !strings.EqualFold(taskProtocol, reqProtocol) ||
		task.Port != req.Port || task.Period != req.Period || task.Timeout != req.Timeout ||
		!slices.Equal(slices.Sorted(slices.Values(task.IPList)), slices.Sorted(slices.Values(req.IPList))) ||
		probeURLsChanged(task.URLList, req.URLList) {
		return true
	}
	return protocolProbeConfigChanged(reqProtocol, task, req)
}

func protocolProbeConfigChanged(protocol string, task, req Config) bool {
	switch strings.ToUpper(protocol) {
	case constant.ProtocolHTTP:
		return httpProbeConfigChanged(task, req)
	case constant.ProtocolTCP:
		return probePayloadChanged(task.Response, task.ResponseFormat, req.Response, req.ResponseFormat)
	case constant.ProtocolUDP:
		return probePayloadChanged(task.Request, task.RequestFormat, req.Request, req.RequestFormat) ||
			probePayloadChanged(task.Response, task.ResponseFormat, req.Response, req.ResponseFormat)
	default:
		return false
	}
}

func probePayloadChanged(task, taskFormat, req, reqFormat string) bool {
	return task != req || task != "" && cmp.Or(taskFormat, uptimeCheckFormatRaw) != cmp.Or(reqFormat, uptimeCheckFormatRaw)
}

func probeURLsChanged(task, req []string) bool {
	return !slices.Equal(slices.Compact(slices.Sorted(slices.Values(task))),
		slices.Compact(slices.Sorted(slices.Values(req))))
}

func httpProbeConfigChanged(task, req Config) bool {
	taskAuthType, taskAuth := effectiveProbeAuth(task.Authorize)
	reqAuthType, reqAuth := effectiveProbeAuth(req.Authorize)
	taskBody, reqBody := effectiveProbeBody(task.Body), effectiveProbeBody(req.Body)
	return cmp.Or(task.Method, httpMethodGet) != cmp.Or(req.Method, httpMethodGet) ||
		cmp.Or(task.ResponseCode, "200") != cmp.Or(req.ResponseCode, "200") ||
		taskAuthType != reqAuthType || taskAuth != reqAuth ||
		taskBody.DataType != reqBody.DataType || taskBody.Content != reqBody.Content ||
		taskBody.ContentType != reqBody.ContentType || !equalProbeParams(taskBody.Params, reqBody.Params) ||
		!equalProbeParams(task.QueryParams, req.QueryParams) || !equalProbeParams(task.Headers, req.Headers)
}

func effectiveProbeAuth(auth *Authorize) (string, AuthConfig) {
	if auth == nil {
		return "", AuthConfig{}
	}
	var config AuthConfig
	if auth.AuthConfig != nil {
		config = *auth.AuthConfig
	}
	switch auth.AuthType {
	case "basic_auth":
		return auth.AuthType, AuthConfig{UserName: config.UserName, PassWord: config.PassWord}
	case "bearer_token":
		return auth.AuthType, AuthConfig{Token: config.Token}
	default:
		return "", AuthConfig{}
	}
}

func effectiveProbeBody(body *Body) Body {
	if body == nil {
		return Body{}
	}
	switch body.DataType {
	case "raw":
		return Body{DataType: body.DataType, Content: body.Content, ContentType: body.ContentType}
	case "form_data", "x_www_form_urlencoded":
		return Body{DataType: body.DataType, Params: body.Params}
	default:
		return Body{}
	}
}

// equalProbeParams compares enabled key/value pairs in order, preserving repeated keys.
func equalProbeParams(task, req []*Params) bool {
	enabled := func(param *Params) bool { return param != nil && param.IsEnabled }
	for _, param := range task {
		if !enabled(param) {
			continue
		}
		next := slices.IndexFunc(req, enabled)
		if next < 0 || param.Key != req[next].Key || param.Value != req[next].Value {
			return false
		}
		req = req[next+1:]
	}
	return !slices.ContainsFunc(req, enabled)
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
