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
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	v1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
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

// TestAliyunProbeReplacementError forces a failed deployment after replacing a stopped task.
// Aliyun surfaces the error so Listener status can stay unsynced.
// The legacy provider case keeps the returned replacement ID for compatibility.
func TestAliyunProbeReplacementError(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []string{constant.CloudAliyun, constant.CloudAWS} {
		t.Run(provider, func(t *testing.T) {
			monitor := &probeMonitor{}
			helper, listener := fixedProbe(monitor, constant.ProtocolTCP, provider)
			if _, err := helper.EnsureUptimeCheck(ctx, listener); err != nil {
				t.Fatal(err)
			}
			monitor.task.Status = "stopped"
			monitor.deployErr = errors.New("deployment failed")
			id, err := helper.EnsureUptimeCheck(ctx, listener)
			if calls := [3]int{len(monitor.deleted), len(monitor.created), len(monitor.deployed)}; calls != [3]int{1, 2, 2} {
				t.Fatalf("expected old probe deletion and replacement deployment, got %+v", monitor)
			}
			if provider == constant.CloudAliyun {
				if id != 0 || err == nil || !strings.Contains(err.Error(), monitor.deployErr.Error()) {
					t.Fatalf("replacement returned (%d, %v), want deployment failure", id, err)
				}
			} else if id != probeID || err != nil {
				t.Fatalf("legacy replacement returned (%d, %v), want (%d, nil)", id, err, probeID)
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
	helper := &MonitorHelper{apiCli: m, lbIDCache: cache, cloudProvider: provider}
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
	helper := &PortBindingItemMonitorHelper{apiCli: m}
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
// Aliyun TCP and UDP need published zone IPs even when a DNS address is available.
// An explicit URL exercises the override before cache-based target selection.
func TestFixedProbeTargets(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, provider, wantProtocol string
		urls, ips                              []string
	}{
		{"HTTPS", constant.ProtocolHTTPS, constant.CloudAliyun, constant.ProtocolHTTP, []string{"https://web.example.invalid/health"}, nil},
		{"HTTPS inferred from DNS", "https", constant.CloudAliyun, constant.ProtocolHTTP, []string{"https://nlb.example.invalid"}, nil},
		{"Tencent HTTPS inferred from DNS", "https", constant.CloudTencent, constant.ProtocolHTTP, []string{"https://nlb.example.invalid"}, nil},
		{"TCP", constant.ProtocolTCP, constant.CloudAliyun, constant.ProtocolTCP, nil, []string{"192.0.2.40"}},
		{"UDP", constant.ProtocolUDP, constant.CloudAliyun, constant.ProtocolUDP, nil, []string{"192.0.2.40"}},
		{"Tencent DNS", constant.ProtocolTCP, constant.CloudTencent, constant.ProtocolTCP, []string{"http://nlb.example.invalid"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &probeMonitor{}
			helper, listener := fixedProbe(m, tc.protocol, tc.provider)
			if tc.protocol == constant.ProtocolHTTPS {
				helper.lbIDCache = nil
				listener.Spec.ListenerAttribute.UptimeCheck.URLList = tc.urls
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
