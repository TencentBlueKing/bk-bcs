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
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	v1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const probeID int64 = 19

type probeMonitor struct {
	IMonitorApiClient
	task              *UptimeCheckTask
	created           []*CreateOrUpdateUptimeCheckTaskRequest
	deployed, deleted []int64
	deployErr         error
}

// ListNode provides one probe node to both helper paths.
func (*probeMonitor) ListNode(context.Context) (*ListNodeResponse, error) {
	return &ListNodeResponse{Data: []*Node{{ID: 7, Name: "local-node", IP: "192.0.2.20"}}}, nil
}

// ListUptimeCheckTask returns the existing task by ID or name.
func (m *probeMonitor) ListUptimeCheckTask(_ context.Context, req *ListUptimeCheckRequest) (*ListUptimeCheckResponse, error) {
	if m.task != nil && (req.Id == m.task.ID || req.Name == m.task.Name) {
		return &ListUptimeCheckResponse{Data: []*UptimeCheckTask{m.task}}, nil
	}
	return &ListUptimeCheckResponse{}, nil
}

// CreateUptimeCheckTask captures the request and the task identity.
func (m *probeMonitor) CreateUptimeCheckTask(_ context.Context, req *CreateOrUpdateUptimeCheckTaskRequest) (
	*CreateOrUpdateUptimeCheckTaskResponse, error) {
	m.created = append(m.created, req)
	m.task = &UptimeCheckTask{ID: probeID, Name: req.Name, Protocol: req.Protocol, Config: req.Config,
		Nodes: []Node{{ID: 7}}, IndependentDataID: req.IndependentDataID, Labels: req.Labels}
	return &CreateOrUpdateUptimeCheckTaskResponse{Data: m.task}, nil
}

// DeployUptimeCheckTask records deployment and marks the task running.
func (m *probeMonitor) DeployUptimeCheckTask(_ context.Context, id int64) error {
	m.deployed = append(m.deployed, id)
	if m.deployErr != nil {
		return m.deployErr
	}
	m.task.Status = "running"
	return nil
}

// TestAliyunProbeReplacementError forces a failed deployment when a matching task is stopped.
// Aliyun surfaces the error so Listener status can stay unsynced.
// The legacy provider continues to replace a stopped task.
func TestAliyunProbeReplacementError(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		provider string
		wantErr  bool
		calls    [3]int
	}{
		{constant.CloudAliyun, true, [3]int{0, 1, 2}},
		{constant.CloudAWS, false, [3]int{1, 2, 2}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			monitor := &probeMonitor{}
			helper, listener := fixedProbe(monitor, constant.ProtocolTCP, tc.provider)
			if _, err := helper.EnsureUptimeCheck(ctx, listener); err != nil {
				t.Fatal(err)
			}
			monitor.task.Status = "stopped"
			monitor.deployErr = errors.New("deployment failed")
			id, err := helper.EnsureUptimeCheck(ctx, listener)
			if id != probeID || (err != nil) != tc.wantErr {
				t.Fatalf("ensure returned (%d, %v), want probe ID %d and error=%t", id, err, probeID, tc.wantErr)
			}
			if calls := [3]int{len(monitor.deleted), len(monitor.created), len(monitor.deployed)}; calls != tc.calls {
				t.Fatalf("probe delete/create/deploy = %v, want %v", calls, tc.calls)
			}
		})
	}
}

// DeleteUptimeCheckTask records the requested ID and removes a matching task.
func (m *probeMonitor) DeleteUptimeCheckTask(_ context.Context, id int64) error {
	m.deleted = append(m.deleted, id)
	if m.task != nil && m.task.ID == id {
		m.task = nil
	}
	return nil
}

// fixedProbe seeds both DNS and IP so assertions identify which target form the provider chose.
// The test Listener represents a populated target group and uses matching cache identity.
func fixedProbe(m *probeMonitor, protocol, provider string) (*MonitorHelper, *v1.Listener) {
	cache := gocache.New(gocache.NoExpiration, 0)
	helper := &MonitorHelper{apiCli: m, lbIDCache: cache, probeTargets: probePolicyForTest(provider)}
	listener := &v1.Listener{
		ObjectMeta: metav1.ObjectMeta{Name: "listener", Namespace: "target", Labels: map[string]string{
			v1.LabelKeyForLoadbalanceRegion: "region",
		}},
		Spec: v1.ListenerSpec{LoadbalancerID: "nlb-test", Port: 3000, Protocol: protocol,
			ListenerAttribute: &v1.IngressListenerAttribute{UptimeCheck: probeConfig()},
			TargetGroup:       &v1.ListenerTargetGroup{Backends: []v1.ListenerBackend{{IP: "192.0.2.30", Port: 8080}}},
		},
	}
	cache.SetDefault("region:nlb-test", &cloud.LoadBalanceObject{
		LbID: "nlb-test", Region: "region", DNSName: "nlb.example.invalid", IPs: []string{"192.0.2.40"},
	})
	return helper, listener
}

// poolProbe carries the registered pool target under a ready binding status.
// An enabled probe waits for readiness before looking up its monitor task.
func poolProbe(m *probeMonitor) (*PortBindingItemMonitorHelper, *v1.PortBinding) {
	helper := &PortBindingItemMonitorHelper{apiCli: m, cloud: constant.CloudAliyun, probeTargets: probePolicyForTest(constant.CloudAliyun)}
	item := &v1.PortBindingItem{
		PoolName: "pool", PoolNamespace: "pool-ns", PoolItemName: "tcp", Protocol: constant.ProtocolTCP,
		StartPort: 3000, UptimeCheck: probeConfig(),
		PoolItemLoadBalancers: []*v1.IngressLoadBalancer{{IPs: []string{"192.0.2.40"}}, {IPs: []string{"192.0.2.41"}}},
	}
	status := &v1.PortBindingStatusItem{PoolName: "pool", PoolNamespace: "pool-ns", PoolItemName: "tcp",
		Status: constant.PortBindingItemStatusReady}
	return helper, &v1.PortBinding{Spec: v1.PortBindingSpec{PortBindingList: []*v1.PortBindingItem{item}},
		Status: v1.PortBindingStatus{PortBindingStatusList: []*v1.PortBindingStatusItem{status}}}
}

// probeConfig supplies the minimum configuration needed to enable a monitor task.
func probeConfig() *v1.UptimeCheckConfig {
	return &v1.UptimeCheckConfig{Enabled: true, Nodes: []string{"local-node"}}
}

// TestProbeSwitches checks resource-level and controller-level disable behavior.
// Probe methods share the same fake so a write from either implementation is visible.
func TestProbeSwitches(t *testing.T) {
	m := &probeMonitor{}
	fixed, listener := fixedProbe(m, constant.ProtocolTCP, constant.CloudAliyun)
	pool, binding := poolProbe(m)
	fixed.Disabled, pool.Disabled = true, true
	assertNoProbe(t, fixed, listener, pool, binding)
	fixed.Disabled, pool.Disabled = false, false
	listener.Spec.ListenerAttribute.UptimeCheck.Enabled = false
	binding.Spec.PortBindingList[0].UptimeCheck.Enabled = false
	assertNoProbe(t, fixed, listener, pool, binding)
	binding.Spec.PortBindingList[0].UptimeCheck.Enabled = true
	binding.Status.PortBindingStatusList[0].Status = constant.PortBindingItemStatusNotReady
	assertNoProbe(t, fixed, listener, pool, binding)
	if len(m.created)+len(m.deployed)+len(m.deleted) != 0 {
		t.Fatalf("monitor calls while disabled or unready: %+v", m)
	}
}

// assertNoProbe checks that skipped fixed probes return no task ID or error.
// The binding helper must also report that no retry is needed.
func assertNoProbe(t *testing.T, fixed *MonitorHelper, listener *v1.Listener, pool *PortBindingItemMonitorHelper, binding *v1.PortBinding) {
	t.Helper()
	if id, err := fixed.EnsureUptimeCheck(context.Background(), listener); id != 0 || err != nil {
		t.Fatalf("disabled listener = %d, %v", id, err)
	}
	if pool.EnsureUptimeCheck(context.Background(), binding) {
		t.Fatal("unexpected retry for disabled or unready binding")
	}
}

// TestFixedProbeTargets compares derived URL and IP target selection across transports.
// Aliyun TCP, UDP and ICMP use published zone IPs even when a DNS address is available.
// An explicit URL exercises the override before cache-based target selection.
func TestFixedProbeTargets(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, provider, wantProtocol string
		probeProtocol, explicitURL             string
		urls, ips                              []string
	}{
		{"HTTPS", constant.ProtocolHTTPS, constant.CloudAliyun, constant.ProtocolHTTP, "", "https://web.example.invalid/health", []string{"https://web.example.invalid/health"}, nil},
		{"TCP", constant.ProtocolTCP, constant.CloudAliyun, constant.ProtocolTCP, "", "", nil, []string{"192.0.2.40"}},
		{"UDP", constant.ProtocolUDP, constant.CloudAliyun, constant.ProtocolUDP, "", "", nil, []string{"192.0.2.40"}},
		{"ICMP", constant.ProtocolTCP, constant.CloudAliyun, "icmp", "icmp", "", nil, []string{"192.0.2.40"}},
		{"ICMP explicit URL", constant.ProtocolTCP, constant.CloudAliyun, "ICMP", "ICMP", "https://web.example.invalid/health", []string{"https://web.example.invalid/health"}, nil},
		{"TCP_SSL", constant.ProtocolTCPSSL, constant.CloudAliyun, constant.ProtocolTCP, "", "", nil, []string{"192.0.2.40"}},
		{"QUIC", constant.ProtocolQUIC, constant.CloudAliyun, constant.ProtocolUDP, "", "", nil, []string{"192.0.2.40"}},
		{"Tencent DNS", constant.ProtocolTCP, constant.CloudTencent, constant.ProtocolTCP, "", "", []string{"http://nlb.example.invalid"}, nil},
		{"HTTPS inferred from DNS", "https", constant.CloudAliyun, constant.ProtocolHTTP, "", "", []string{"https://nlb.example.invalid"}, nil},
		{"Tencent HTTPS inferred from DNS", "https", constant.CloudTencent, constant.ProtocolHTTP, "", "", []string{"https://nlb.example.invalid"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &probeMonitor{}
			helper, listener := fixedProbe(m, tc.protocol, tc.provider)
			listener.Spec.ListenerAttribute.UptimeCheck.Protocol = tc.probeProtocol
			if tc.explicitURL != "" {
				helper.lbIDCache = nil
				listener.Spec.ListenerAttribute.UptimeCheck.URLList = []string{tc.explicitURL}
			}
			id, err := helper.EnsureUptimeCheck(context.Background(), listener)
			if id != probeID || err != nil {
				t.Fatalf("EnsureUptimeCheck = %d, %v", id, err)
			}
			assertProbeRequest(t, m, tc.wantProtocol, "3000", tc.ips, tc.urls)
		})
	}
}

// TestFixedProbeMissingTarget checks that an unusable load balancer leaves the monitor task untouched.
func TestFixedProbeMissingTarget(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, provider, dnsName string
	}{
		{"Aliyun HTTP without DNS or IP", constant.ProtocolHTTP, constant.CloudAliyun, ""},
		{"Tencent HTTP without DNS or IP", constant.ProtocolHTTP, constant.CloudTencent, ""},
		{"Aliyun TCP with DNS only", constant.ProtocolTCP, constant.CloudAliyun, "nlb.example.invalid"},
		{"Aliyun UDP with DNS only", constant.ProtocolUDP, constant.CloudAliyun, "nlb.example.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &probeMonitor{task: &UptimeCheckTask{ID: probeID, Status: "stopped"}}
			helper, listener := fixedProbe(m, tc.protocol, tc.provider)
			listener.Status.UptimeCheckStatus = &v1.UptimeCheckTaskStatus{ID: probeID}
			helper.lbIDCache.SetDefault("region:nlb-test", &cloud.LoadBalanceObject{DNSName: tc.dnsName})
			id, err := helper.EnsureUptimeCheck(context.Background(), listener)
			if id != 0 || err == nil || !strings.Contains(err.Error(), "no IP available") {
				t.Errorf("EnsureUptimeCheck = %d, %v, want no target error", id, err)
			}
			if len(m.created)+len(m.deployed)+len(m.deleted) != 0 {
				t.Errorf("monitor writes with missing target: creates = %d, deploys = %d, deletes = %d",
					len(m.created), len(m.deployed), len(m.deleted))
			}
		})
	}
}

// TestAliyunProbeTargetChanges checks the replacement decision for fixed and dynamic probes.
func TestAliyunProbeTargetChanges(t *testing.T) {
	fixed := &MonitorHelper{probeTargets: probePolicyForTest(constant.CloudAliyun)}
	dynamic := &PortBindingItemMonitorHelper{probeTargets: probePolicyForTest(constant.CloudAliyun)}
	for _, helper := range []struct {
		name    string
		changed func(*UptimeCheckTask, *CreateOrUpdateUptimeCheckTaskRequest) bool
	}{
		{"fixed Listener", fixed.compareUptimeCheckTask},
		{"dynamic PortBinding", dynamic.compareUptimeCheckTask},
	} {
		for _, tc := range []struct {
			name           string
			oldIPs, newIPs []string
			want           bool
		}{
			{"reordered IPs", []string{"192.0.2.40", "192.0.2.41"}, []string{"192.0.2.41", "192.0.2.40"}, false},
			{"changed members", []string{"192.0.2.40", "192.0.2.41"}, []string{"192.0.2.41", "192.0.2.42"}, true},
			{"changed multiplicity", []string{"192.0.2.40", "192.0.2.40"}, []string{"192.0.2.40", "192.0.2.41"}, true},
			{"empty IPs", nil, []string{}, false},
		} {
			t.Run(helper.name+"/"+tc.name, func(t *testing.T) {
				task := &UptimeCheckTask{Status: "running", Protocol: constant.ProtocolTCP,
					Config: Config{IPList: tc.oldIPs, Port: "3000"}}
				req := &CreateOrUpdateUptimeCheckTaskRequest{Protocol: constant.ProtocolTCP,
					Config: Config{IPList: tc.newIPs, Port: "3000"}}
				oldIPs, newIPs := slices.Clone(tc.oldIPs), slices.Clone(tc.newIPs)
				if got := helper.changed(task, req); got != tc.want {
					t.Errorf("probe replacement = %t, want %t", got, tc.want)
				}
				if !slices.Equal(task.Config.IPList, oldIPs) || !slices.Equal(req.Config.IPList, newIPs) {
					t.Error("probe comparison modified IP targets")
				}
			})
		}
	}
}

// TestAliyunPoolProbeDeployRetry checks recovery on the same task and idempotency once running.
func TestAliyunPoolProbeDeployRetry(t *testing.T) {
	ctx := context.Background()
	m := &probeMonitor{deployErr: errors.New("deployment failed")}
	helper, binding := poolProbe(m)
	status := binding.Status.PortBindingStatusList[0]
	wantFailure := v1.UptimeCheckTaskStatus{
		ID: probeID, Status: v1.ListenerStatusNotSynced, Msg: "deploy uptime check task failed, err: deployment failed",
	}
	for range 2 {
		if !helper.EnsureUptimeCheck(ctx, binding) || *status.UptimeCheckStatus != wantFailure {
			t.Fatalf("failed deployment status = %+v, want %+v and retry", status.UptimeCheckStatus, wantFailure)
		}
	}
	m.deployErr = nil
	want := v1.UptimeCheckTaskStatus{ID: probeID, Status: v1.ListenerStatusSynced}
	for range 2 {
		if helper.EnsureUptimeCheck(ctx, binding) || *status.UptimeCheckStatus != want {
			t.Fatalf("recovered deployment status = %+v, want Synced for probe %d", status.UptimeCheckStatus, probeID)
		}
	}
	if len(m.created) != 1 || len(m.deleted) != 0 || !reflect.DeepEqual(m.deployed, []int64{probeID, probeID, probeID}) {
		t.Fatalf("creates = %d, deletes = %v, deployments = %v", len(m.created), m.deleted, m.deployed)
	}
}

// TestAliyunProbeListReadback keeps equivalent probes from a monitor task list.
func TestAliyunProbeListReadback(t *testing.T) {
	for _, tc := range []struct {
		protocol, fields string
	}{
		{constant.ProtocolHTTP, `"method":"GET","ip_list":[],"url_list":["http://probe.example.invalid"]`},
		{constant.ProtocolTCP, `"ip_list":["192.0.2.40"],"url_list":[]`},
		{constant.ProtocolUDP, `"ip_list":["192.0.2.40"],"url_list":[]`},
		{"ICMP", `"ip_list":["192.0.2.40"],"url_list":[]`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			monitor := &probeMonitor{}
			fixed, listener := fixedProbe(monitor, constant.ProtocolTCP, constant.CloudAliyun)
			pool, binding := poolProbe(monitor)
			item := binding.Spec.PortBindingList[0]
			item.UptimeCheck.Protocol = tc.protocol
			listener.Spec.ListenerAttribute.UptimeCheck.Protocol = tc.protocol
			item.PoolItemLoadBalancers = item.PoolItemLoadBalancers[:1]
			if tc.protocol == constant.ProtocolHTTP {
				listener.Spec.ListenerAttribute.UptimeCheck.URLList = []string{"http://probe.example.invalid"}
				item.UptimeCheck.URLList = listener.Spec.ListenerAttribute.UptimeCheck.URLList
			}
			for _, path := range []struct {
				name, taskName string
				ensure         func(*testing.T)
			}{
				{"fixed", fixed.genUptimeCheckTaskName(listener, fixed.bcsClusterID), func(t *testing.T) {
					if id, err := fixed.EnsureUptimeCheck(context.Background(), listener); id != probeID || err != nil {
						t.Fatalf("fixed probe = %d, %v", id, err)
					}
				}},
				{"dynamic", pool.genUptimeCheckTaskName(item, pool.bcsClusterID), func(t *testing.T) {
					if pool.EnsureUptimeCheck(context.Background(), binding) {
						t.Fatal("binding probe unexpectedly needs retry")
					}
				}},
			} {
				t.Run(path.name, func(t *testing.T) {
					// Decode the monitor list response with explicit empty arrays and omitted request fields.
					var list ListUptimeCheckResponse
					err := json.Unmarshal([]byte(`{"result":true,"data":[{"id":19,"status":"running","nodes":[{"id":7}],
						"config":{"period":60,"timeout":3000,"port":"3000","query_params":[],
						"headers":[],"output_fields":[],`+tc.fields+`}}]}`), &list)
					if err != nil {
						t.Fatal(err)
					}
					*monitor = probeMonitor{task: list.Data[0]}
					monitor.task.Name, monitor.task.Protocol = path.taskName, tc.protocol
					for range 2 {
						path.ensure(t)
					}
					if len(monitor.deleted)+len(monitor.created)+len(monitor.deployed) != 0 {
						t.Fatalf("equivalent tasks caused writes: deleted=%v created=%d deployed=%v",
							monitor.deleted, len(monitor.created), monitor.deployed)
					}
				})
			}
		})
	}
}

// TestProbeComparisonFields checks the comparison contract for both helpers.
func TestProbeComparisonFields(t *testing.T) {
	fixed := &MonitorHelper{probeTargets: probePolicyForTest(constant.CloudAliyun)}
	dynamic := &PortBindingItemMonitorHelper{probeTargets: probePolicyForTest(constant.CloudAliyun)}
	tencentFixed := &MonitorHelper{}
	tencentDynamic := &PortBindingItemMonitorHelper{cloud: constant.CloudTencent}
	ibmDynamic := &PortBindingItemMonitorHelper{cloud: constant.CloudIBM}
	for _, tc := range []struct {
		name       string
		change     func(*UptimeCheckTask)
		wantAliyun bool
		wantIBM    bool
	}{
		{"protocol capitalization", func(t *UptimeCheckTask) { t.Protocol = "http" }, false, false},
		{"protocol", func(t *UptimeCheckTask) { t.Protocol = constant.ProtocolTCP }, true, false},
		{"port", func(t *UptimeCheckTask) { t.Config.Port = "8081" }, true, false},
		{"period", func(t *UptimeCheckTask) { t.Config.Period++ }, true, false},
		{"timeout", func(t *UptimeCheckTask) { t.Config.Timeout++ }, true, false},
		{"method", func(t *UptimeCheckTask) { t.Config.Method = "POST" }, true, false},
		{"response code", func(t *UptimeCheckTask) { t.Config.ResponseCode = "201" }, true, false},
		{"query parameter key", func(t *UptimeCheckTask) {
			t.Config.QueryParams = []*Params{{IsEnabled: true, Key: "changed"}}
		}, true, false},
		{"header value", func(t *UptimeCheckTask) {
			t.Config.Headers = []*Params{{IsEnabled: true, Key: "same", Value: "changed"}}
		}, true, false},
		{"header disabled", func(t *UptimeCheckTask) {
			t.Config.Headers = []*Params{{Key: "same"}}
		}, true, false},
		{"query parameter description", func(t *UptimeCheckTask) {
			t.Config.QueryParams = []*Params{{IsEnabled: true, Key: "same", Desc: "changed"}}
		}, false, false},
		{"equal parameter values", func(t *UptimeCheckTask) {
			t.Config.QueryParams = []*Params{{IsEnabled: true, Key: "same"}}
			t.Config.Headers = []*Params{{IsEnabled: true, Key: "same"}}
		}, false, false},
		{"URL order and duplicates", func(t *UptimeCheckTask) {
			t.Config.URLList = []string{"http://a.example.invalid", "http://b.example.invalid", "http://a.example.invalid"}
		}, false, false},
		{"URL changes", func(t *UptimeCheckTask) { t.Config.URLList = nil }, true, true},
		{"omitted request fields", func(t *UptimeCheckTask) {
			t.Config.Body, t.Config.OutputFields = &Body{Content: "ignored"}, []string{"ignored"}
			t.Config.Urls, t.Config.RequestFormat, t.Config.WaitEmptyResponse = "ignored", "raw", true
		}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &UptimeCheckTask{Status: "running", Protocol: constant.ProtocolHTTP, Config: Config{
				Port: "8080", Period: 60, Timeout: 3000, Method: "GET", ResponseCode: "200",
				QueryParams: []*Params{{IsEnabled: true, Key: "same"}}, Headers: []*Params{{IsEnabled: true, Key: "same"}},
				URLList: []string{"http://b.example.invalid", "http://a.example.invalid"},
			}}
			req := &CreateOrUpdateUptimeCheckTaskRequest{Protocol: task.Protocol, Config: task.Config}
			tc.change(task)
			taskURLs, reqURLs := slices.Clone(task.Config.URLList), slices.Clone(req.Config.URLList)
			got := [5]bool{fixed.compareUptimeCheckTask(task, req), dynamic.compareUptimeCheckTask(task, req),
				tencentFixed.compareUptimeCheckTask(task, req), tencentDynamic.compareUptimeCheckTask(task, req),
				ibmDynamic.compareUptimeCheckTask(task, req)}
			want := [5]bool{tc.wantAliyun, tc.wantAliyun, false, false, tc.wantIBM}
			if got != want {
				t.Errorf("replacement for Aliyun fixed/dynamic, Tencent fixed/dynamic and IBM dynamic = %v, want %v", got, want)
			}
			if !slices.Equal(task.Config.URLList, taskURLs) || !slices.Equal(req.Config.URLList, reqURLs) {
				t.Error("probe comparison modified URL targets")
			}
		})
	}
}

// TestAliyunProbeProtocolFields checks configured protocol options against monitor readback.
func TestAliyunProbeProtocolFields(t *testing.T) {
	fixed := &MonitorHelper{probeTargets: probePolicyForTest(constant.CloudAliyun)}
	dynamic := &PortBindingItemMonitorHelper{probeTargets: probePolicyForTest(constant.CloudAliyun)}
	for _, tc := range []struct {
		name, protocol, taskConfig, reqConfig string
		changed                               bool
	}{
		{"TCP response", "TCP", `{"response":"before"}`, `{"response":"after"}`, true},
		{"TCP response format", "TCP", `{"response":"ok","response_format":"in"}`, `{"response":"ok","response_format":"reg"}`, true},
		{"TCP ignores UDP fields", "TCP", `{"request":"ignore","request_format":"hex"}`, `{}`, false},
		{"UDP request", "UDP", `{"request":"ping"}`, `{"request":"pong"}`, true},
		{"UDP request format", "UDP", `{"request":"ab","request_format":"raw"}`, `{"request":"ab","request_format":"hex"}`, true},
		{"UDP response removed", "UDP", `{"response":"ab","response_format":"hex|in"}`, `{}`, true},
		{"UDP response format", "UDP", `{"response":"ab","response_format":"hex|in"}`, `{"response":"ab","response_format":"hex|nin"}`, true},
		{"UDP ignores unused defaults", "UDP", `{"response_format":"raw|in","request_format":"raw","method":"GET"}`, `{}`, false},
		{"ICMP ignores transport options", "ICMP", `{"request":"ignore","response":"ignore","method":"GET"}`, `{}`, false},
		{"auth type", "HTTP", `{"authorize":{"auth_type":"basic_auth"}}`, `{"authorize":{"auth_type":"bearer_token"}}`, true},
		{"basic username", "HTTP", `{"authorize":{"auth_type":"basic_auth","auth_config":{"username":"before"}}}`,
			`{"authorize":{"auth_type":"basic_auth","auth_config":{"username":"after"}}}`, true},
		{"basic password", "HTTP", `{"authorize":{"auth_type":"basic_auth","auth_config":{"password":"before"}}}`,
			`{"authorize":{"auth_type":"basic_auth","auth_config":{"password":"after"}}}`, true},
		{"bearer token", "HTTP", `{"authorize":{"auth_type":"bearer_token","auth_config":{"token":"before"}}}`,
			`{"authorize":{"auth_type":"bearer_token","auth_config":{"token":"after"}}}`, true},
		{"auth removed", "HTTP", `{"authorize":{"auth_type":"bearer_token","auth_config":{"token":"value"}}}`, `{}`, true},
		{"unused auth fields", "HTTP",
			`{"authorize":{"auth_type":"bearer_token","auth_config":{"username":"ignore","password":"ignore"},"insecure_skip_verify":true}}`,
			`{"authorize":{"auth_type":"bearer_token"}}`, false},
		{"raw body content", "HTTP", `{"body":{"data_type":"raw","content":"before"}}`, `{"body":{"data_type":"raw","content":"after"}}`, true},
		{"raw body content type", "HTTP", `{"body":{"data_type":"raw","content_type":"text/plain"}}`,
			`{"body":{"data_type":"raw","content_type":"application/json"}}`, true},
		{"form body removed", "HTTP", `{"body":{"data_type":"form_data","params":[{"is_enabled":true,"key":"k","value":"v"}]}}`, `{}`, true},
		{"form body values", "HTTP", `{"body":{"data_type":"form_data","params":[{"is_enabled":true,"key":"k","value":"before"}]}}`,
			`{"body":{"data_type":"form_data","params":[{"is_enabled":true,"key":"k","value":"after"}]}}`, true},
		{"URL-encoded body values", "HTTP",
			`{"body":{"data_type":"x_www_form_urlencoded","params":[{"is_enabled":true,"key":"k","value":"before"}]}}`,
			`{"body":{"data_type":"x_www_form_urlencoded","params":[{"is_enabled":true,"key":"k","value":"after"}]}}`, true},
		{"disabled form parameters", "HTTP",
			`{"body":{"data_type":"form_data","params":[{"key":"before","value":"before"},{"is_enabled":true,"key":"k"}]}}`,
			`{"body":{"data_type":"form_data","params":[{"is_enabled":true,"key":"k"},{"key":"after","value":"after"}]}}`, false},
		{"enabled duplicate query key", "HTTP", `{"query_params":[{"is_enabled":true,"key":"k"}]}`,
			`{"query_params":[{"is_enabled":true,"key":"k"},{"is_enabled":true,"key":"k"}]}`, true},
		{"duplicate query key order", "HTTP", `{"query_params":[{"is_enabled":true,"key":"k","value":"a"},{"is_enabled":true,"key":"k","value":"b"}]}`,
			`{"query_params":[{"is_enabled":true,"key":"k","value":"b"},{"is_enabled":true,"key":"k","value":"a"}]}`, true},
		{"empty form parameters", "HTTP", `{"body":{"data_type":"form_data","params":[],"content":"ignore"}}`,
			`{"body":{"data_type":"form_data"}}`, false},
		{"unused raw parameters", "HTTP", `{"body":{"data_type":"raw","params":[{"key":"ignore"}]}}`, `{"body":{"data_type":"raw"}}`, false},
		{"HTTP defaults and empty collections", "HTTP",
			`{"method":"GET","response_code":"200","authorize":{},"body":{"data_type":"default","content":"ignore"},"query_params":[],"headers":[]}`,
			`{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &UptimeCheckTask{Status: "running", Protocol: tc.protocol}
			req := &CreateOrUpdateUptimeCheckTaskRequest{Protocol: tc.protocol}
			if err := json.Unmarshal([]byte(tc.taskConfig), &task.Config); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.reqConfig), &req.Config); err != nil {
				t.Fatal(err)
			}
			if got := fixed.compareUptimeCheckTask(task, req); got != tc.changed {
				t.Errorf("fixed probe replacement = %t, want %t", got, tc.changed)
			}
			if got := dynamic.compareUptimeCheckTask(task, req); got != tc.changed {
				t.Errorf("dynamic probe replacement = %t, want %t", got, tc.changed)
			}
		})
	}
}

// TestAliyunProbeConfigChange recreates a stale probe when its protocol or configuration changes.
func TestAliyunProbeConfigChange(t *testing.T) {
	for _, tc := range []string{"protocol", "config"} {
		t.Run(tc, func(t *testing.T) {
			ctx, monitor := context.Background(), &probeMonitor{}
			helper, listener := fixedProbe(monitor, constant.ProtocolTCP, constant.CloudAliyun)
			if _, err := helper.EnsureUptimeCheck(ctx, listener); err != nil {
				t.Fatal(err)
			}
			if tc == "protocol" {
				monitor.task.Protocol = constant.ProtocolUDP
			} else {
				listener.Spec.ListenerAttribute.UptimeCheck.Period = 180
			}
			for range 2 {
				if _, err := helper.EnsureUptimeCheck(ctx, listener); err != nil {
					t.Fatal(err)
				}
			}
			if got := len(monitor.created); got != 2 {
				t.Fatalf("created %d tasks, want initial and replacement", got)
			}
		})
	}
}

// TestLegacyProbeOwnerAnnotations keeps a running task with annotation-derived labels.
func TestLegacyProbeOwnerAnnotations(t *testing.T) {
	ctx, monitor := context.Background(), &probeMonitor{}
	helper, listener := fixedProbe(monitor, constant.ProtocolTCP, constant.CloudTencent)
	helper.IndependentDataID = true
	listener.Annotations = map[string]string{
		v1.LabelKeyForOwnerKind: constant.KindIngress,
		v1.LabelKeyForOwnerName: "legacy-owner",
	}
	listener.Labels[v1.LabelKeyForOwnerName] = "current-owner"
	listener.Labels[v1.LabelKeyForOwnerKind] = "current-kind"
	listener.Status.UptimeCheckStatus = &v1.UptimeCheckTaskStatus{ID: probeID}
	monitor.task = &UptimeCheckTask{
		ID: probeID, Name: helper.genUptimeCheckTaskName(listener, ""),
		Status: "running", Nodes: []Node{{ID: 7}}, IndependentDataID: true,
		Labels: map[string]string{
			"bcs_cluster_id": "", "bcs_owner_kind": constant.KindIngress, "bcs_owner_name": "legacy-owner",
			"bcs_owner_namespace": "target", "bcs_source_namespace": "target", "bcs_source_name": "",
			"bcs_loadbalancer_id": "nlb-test",
		},
	}
	id, err := helper.EnsureUptimeCheck(ctx, listener)
	if id != probeID || err != nil {
		t.Fatalf("EnsureUptimeCheck = %d, %v", id, err)
	}
	if len(monitor.deleted)+len(monitor.created)+len(monitor.deployed) != 0 {
		t.Fatalf("running probe changed: deleted=%v, created=%d, deployed=%v", monitor.deleted,
			len(monitor.created), monitor.deployed)
	}
}

// TestAliyunProbeCacheMiss reads through the namespace's load balancer client once.
func TestAliyunProbeCacheMiss(t *testing.T) {
	ctx, monitor := context.Background(), &probeMonitor{}
	helper, listener := fixedProbe(monitor, constant.ProtocolTCPSSL, constant.CloudAliyun)
	listener.Labels[v1.LabelKeyForOwnerKind] = constant.KindIngress
	listener.Labels[v1.LabelKeyForOwnerName] = "example"
	listener.Annotations = map[string]string{
		v1.LabelKeyForOwnerKind: "legacy-kind",
		v1.LabelKeyForOwnerName: "legacy-owner",
	}
	helper.IndependentDataID = true
	lb := mock.NewMockLoadBalance(gomock.NewController(t))
	lb.EXPECT().IsNamespaced().Return(true).AnyTimes()
	lb.EXPECT().DescribeLoadBalancerWithNs(listener.Namespace, listener.GetRegion(), listener.Spec.LoadbalancerID, "", "").
		Return(&cloud.LoadBalanceObject{IPs: []string{"192.0.2.40"}}, nil).Times(1)
	helper.lbClient = scopedProbeLB{lb}
	for range 2 {
		if _, err := helper.EnsureUptimeCheck(ctx, listener); err != nil {
			t.Fatal(err)
		}
	}
	assertProbeRequest(t, monitor, constant.ProtocolTCP, "3000", []string{"192.0.2.40"}, nil)
	if labels := monitor.task.Labels; labels["bcs_owner_kind"] != constant.KindIngress || labels["bcs_owner_name"] != "example" {
		t.Fatalf("unexpected probe owner labels: %v", labels)
	}
}

// TestProbePorts checks the port sent to the monitor for fixed listeners and allocated segments.
// The probe receives a single port even when the listener maps several ports.
func TestProbePorts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		end      int
		define   string
		explicit int64
		want     string
	}{
		{"single", 0, "", 0, "3000"},
		{"segment default", 3002, "", 0, "3000"},
		{"segment first", 3002, v1.PortDefineFirst, 0, "3000"},
		{"segment last", 3002, v1.PortDefineLast, 0, "3002"},
		{"explicit overrides last", 3002, v1.PortDefineLast, 3010, "3010"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fm, pm := &probeMonitor{}, &probeMonitor{}
			fixed, listener := fixedProbe(fm, constant.ProtocolTCP, constant.CloudAliyun)
			pool, binding := poolProbe(pm)
			item := binding.Spec.PortBindingList[0]
			listener.Spec.EndPort, item.EndPort = tc.end, tc.end
			for _, cfg := range []*v1.UptimeCheckConfig{listener.Spec.ListenerAttribute.UptimeCheck, item.UptimeCheck} {
				cfg.PortDefine, cfg.Port = tc.define, tc.explicit
			}
			if id, err := fixed.EnsureUptimeCheck(context.Background(), listener); id != probeID || err != nil {
				t.Fatalf("listener probe = %d, %v", id, err)
			}
			if pool.EnsureUptimeCheck(context.Background(), binding) {
				t.Fatal("binding probe requests retry")
			}
			assertProbeRequest(t, fm, constant.ProtocolTCP, tc.want, []string{"192.0.2.40"}, nil)
			assertProbeRequest(t, pm, constant.ProtocolTCP, tc.want, []string{"192.0.2.40", "192.0.2.41"}, nil)
		})
	}
}

// assertProbeRequest verifies the effective transport, port and mutually exclusive target fields.
// Count write and deployment calls as well as comparing their arguments.
func assertProbeRequest(t *testing.T, m *probeMonitor, protocol, port string, ips, urls []string) {
	t.Helper()
	if len(m.created) != 1 || !reflect.DeepEqual(m.deployed, []int64{probeID}) {
		t.Fatalf("creates = %d, deployed = %v", len(m.created), m.deployed)
	}
	req := m.created[0]
	if req.Config.Port != port || req.Protocol != protocol || !reflect.DeepEqual(req.NodeIDList, []int64{7}) ||
		!reflect.DeepEqual(req.Config.IPList, ips) || !reflect.DeepEqual(req.Config.URLList, urls) {
		t.Fatalf("probe request = %+v, want protocol=%s port=%s ips=%v urls=%v", req, protocol, port, ips, urls)
	}
}

// TestProbeLifecycle checks monitor cleanup after probes have already been created.
// Disabling a probe can exercise a different cleanup path from deleting its owning resource.
func TestProbeLifecycle(t *testing.T) {
	for _, closeCheck := range []bool{true, false} {
		name := "delete"
		if closeCheck {
			name = "close"
		}
		t.Run(name, func(t *testing.T) {
			testFixedProbeLifecycle(t, closeCheck)
			testPoolProbeLifecycle(t, closeCheck)
		})
	}
}

// testFixedProbeLifecycle copies the returned monitor ID to status before exercising cleanup.
// The persisted ID mirrors what the Listener reconciler records outside the helper.
func testFixedProbeLifecycle(t *testing.T, closeCheck bool) {
	t.Helper()
	ctx, m := context.Background(), &probeMonitor{}
	helper, listener := fixedProbe(m, constant.ProtocolUDP, constant.CloudAliyun)
	for i := 0; i < 2; i++ {
		id, err := helper.EnsureUptimeCheck(ctx, listener)
		if id != probeID || err != nil {
			t.Fatalf("reconcile %d = %d, %v", i, id, err)
		}
		listener.Status.UptimeCheckStatus = &v1.UptimeCheckTaskStatus{ID: id}
	}
	if closeCheck {
		listener.Spec.ListenerAttribute.UptimeCheck.Enabled = false
	}
	if err := helper.DeleteUptimeCheckTask(ctx, listener); err != nil {
		t.Fatal(err)
	}
	assertProbeRequest(t, m, constant.ProtocolUDP, "3000", []string{"192.0.2.40"}, nil)
	assertProbeDeletion(t, m)
}

// testPoolProbeLifecycle verifies that the binding helper stores the probe ID it later deletes.
func testPoolProbeLifecycle(t *testing.T, closeCheck bool) {
	t.Helper()
	ctx, m := context.Background(), &probeMonitor{}
	helper, binding := poolProbe(m)
	binding.Spec.PortBindingList[0].Protocol = constant.ProtocolTCPSSL
	for i := 0; i < 2; i++ {
		if helper.EnsureUptimeCheck(ctx, binding) {
			t.Fatalf("reconcile %d requests retry", i)
		}
	}
	if closeCheck {
		binding.Spec.PortBindingList[0].UptimeCheck.Enabled = false
		if helper.EnsureUptimeCheck(ctx, binding) {
			t.Fatal("close requests retry")
		}
	} else if err := helper.DeleteUptimeCheckTask(ctx, binding); err != nil {
		t.Fatal(err)
	}
	assertProbeRequest(t, m, constant.ProtocolTCP, "3000", []string{"192.0.2.40", "192.0.2.41"}, nil)
	assertProbeDeletion(t, m)
}

// assertProbeDeletion checks that cleanup removes the task and records one deletion.
func assertProbeDeletion(t *testing.T, m *probeMonitor) {
	t.Helper()
	if !reflect.DeepEqual(m.deleted, []int64{probeID}) || m.task != nil {
		t.Fatalf("deletions = %v, task = %v", m.deleted, m.task)
	}
}

func probePolicyForTest(provider string) cloud.UptimeProbeTargets {
	if provider == constant.CloudAliyun {
		return aliyun.ProbeTargets{}
	}
	return nil
}

type scopedProbeLB struct{ cloud.LoadBalance }

func (scopedProbeLB) LBCacheNamespace(ns string) string { return ns }

// TestAliyunFailedProbeCleanup verifies that cleanup can use an ID before deployment ever succeeds.
func TestAliyunFailedProbeCleanup(t *testing.T) {
	ctx := context.Background()
	t.Run("fixed", func(t *testing.T) {
		m := &probeMonitor{deployErr: errors.New("deployment failed")}
		helper, listener := fixedProbe(m, constant.ProtocolTCP, constant.CloudAliyun)
		id, err := helper.EnsureUptimeCheck(ctx, listener)
		if id != probeID || err == nil {
			t.Fatalf("ensure = (%d, %v), want created ID and deploy error", id, err)
		}
		listener.Status.UptimeCheckStatus = &v1.UptimeCheckTaskStatus{ID: id}
		if err := helper.DeleteUptimeCheckTask(ctx, listener); err != nil {
			t.Fatal(err)
		}
		assertProbeDeletion(t, m)
	})
	t.Run("dynamic", func(t *testing.T) {
		m := &probeMonitor{deployErr: errors.New("deployment failed")}
		helper, binding := poolProbe(m)
		if !helper.EnsureUptimeCheck(ctx, binding) {
			t.Fatal("expected retry after failed deployment")
		}
		if err := helper.DeleteUptimeCheckTask(ctx, binding); err != nil {
			t.Fatal(err)
		}
		assertProbeDeletion(t, m)
	})
}
