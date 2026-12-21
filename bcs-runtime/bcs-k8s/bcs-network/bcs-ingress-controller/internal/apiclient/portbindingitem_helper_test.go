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
	"slices"
	"strings"
	"testing"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
)

// TestIBMMonitorTargetSync checks dynamic probe target changes and replacement errors.
func TestIBMMonitorTargetSync(t *testing.T) {
	const first, second = "https://first.example.com", "https://second.example.com"
	for _, tt := range []struct {
		name       string
		cloud      string
		current    Config
		desired    Config
		wantUpdate bool
	}{
		{"IBM target added", constant.CloudIBM,
			Config{URLList: []string{first}}, Config{URLList: []string{first, second}}, true},
		{"IBM target removed", constant.CloudIBM,
			Config{URLList: []string{first, second}}, Config{URLList: []string{first}}, true},
		{"IBM target replaced", constant.CloudIBM,
			Config{URLList: []string{first, first}}, Config{URLList: []string{first, second}}, true},
		{"IBM targets reordered", constant.CloudIBM,
			Config{URLList: []string{first, second}}, Config{URLList: []string{second, first}}, false},
		{"IBM target repeated", constant.CloudIBM,
			Config{URLList: []string{first, second}}, Config{URLList: []string{second, first, second}}, false},
		{"IBM nil and empty targets", constant.CloudIBM,
			Config{}, Config{URLList: []string{}}, false},
		{"IP cloud ignores URLs", constant.CloudAWS,
			Config{URLList: []string{first}}, Config{URLList: []string{second}}, false},
		{"IP cloud updates IPs", constant.CloudAWS,
			Config{IPList: []string{"198.18.32.1"}}, Config{IPList: []string{"198.18.32.2"}}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			helper := PortBindingItemMonitorHelper{cloud: tt.cloud, probeTargets: probePolicyForTest(tt.cloud)}
			task := &UptimeCheckTask{Config: tt.current}
			req := &CreateOrUpdateUptimeCheckTaskRequest{Config: tt.desired}
			if got := helper.compareUptimeCheckTask(task, req); got != tt.wantUpdate {
				t.Errorf("compareUptimeCheckTask() = %t, want %t", got, tt.wantUpdate)
			}
		})
	}

	t.Run("IBM replacement returns deployment error", func(t *testing.T) {
		testMonitorReplacementDeployError(t, constant.CloudIBM, true)
	})
	t.Run("Aliyun replacement returns deployment error", func(t *testing.T) {
		testMonitorReplacementDeployError(t, constant.CloudAliyun, true)
	})
	t.Run("IP replacement preserves deployment result", func(t *testing.T) {
		testMonitorReplacementDeployError(t, constant.CloudAWS, false)
	})
}

func testMonitorReplacementDeployError(t *testing.T, cloud string, wantErr bool) {
	t.Helper()
	item := &networkextensionv1.PortBindingItem{
		StartPort: 8080,
		UptimeCheck: &networkextensionv1.UptimeCheckConfig{
			Enabled: true,
			URLList: []string{"http://monitor.example.com"},
		},
	}
	status := &networkextensionv1.PortBindingStatusItem{
		UptimeCheckStatus: &networkextensionv1.UptimeCheckTaskStatus{ID: 1},
	}
	helper := PortBindingItemMonitorHelper{cloud: cloud, probeTargets: probePolicyForTest(cloud)}
	monitor := &replacementMonitor{
		task: &UptimeCheckTask{
			ID:   1,
			Name: helper.genUptimeCheckTaskName(item, helper.bcsClusterID),
			// A node difference triggers replacement before URL comparison is implemented.
			Nodes: []Node{{ID: 1}},
		},
		deployErr: errors.New("monitor deployment failed"),
	}
	helper.apiCli = monitor

	id, err := helper.ensureItemUptimeCheck(context.Background(), item, status, &networkextensionv1.PortBinding{})
	if want := []string{"delete", "create", "deploy"}; !slices.Equal(monitor.writes, want) {
		t.Errorf("monitor writes = %v, want %v", monitor.writes, want)
	}
	if wantErr {
		if id != 2 || err == nil || !strings.Contains(err.Error(), monitor.deployErr.Error()) {
			t.Errorf("ensureItemUptimeCheck() = (%d, %v), want (2, deployment error)", id, err)
		}
	} else if id != 2 || err != nil {
		t.Errorf("ensureItemUptimeCheck() = (%d, %v), want (2, nil)", id, err)
	}
}

// TestPortBindingProbeDeployRetry covers reconciliation after a probe deployment error.
func TestPortBindingProbeDeployRetry(t *testing.T) {
	for _, tt := range []struct {
		name        string
		cloud       string
		replacement bool
		running     bool
	}{
		{name: "initial deployment", cloud: constant.CloudAWS},
		{name: "Aliyun replacement", cloud: constant.CloudAliyun, replacement: true},
		{name: "IBM replacement already running", cloud: constant.CloudIBM, replacement: true, running: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			monitor := &probeMonitor{deployErr: errors.New("monitor deployment failed")}
			helper, binding := poolProbe(monitor)
			helper.cloud = tt.cloud
			helper.probeTargets = probePolicyForTest(tt.cloud)
			item := binding.Spec.PortBindingList[0]
			item.UptimeCheck.URLList = []string{"https://probe.example.invalid"}
			status := binding.Status.PortBindingStatusList[0]
			var wantDeleted []int64
			if tt.replacement {
				const oldID int64 = 1
				monitor.task = &UptimeCheckTask{ID: oldID, Name: helper.genUptimeCheckTaskName(item, helper.bcsClusterID)}
				status.UptimeCheckStatus = &networkextensionv1.UptimeCheckTaskStatus{
					ID: oldID, Status: networkextensionv1.ListenerStatusSynced,
				}
				wantDeleted = []int64{oldID}
			}

			require.True(t, helper.EnsureUptimeCheck(ctx, binding))
			require.Equal(t, &networkextensionv1.UptimeCheckTaskStatus{
				ID: probeID, Status: networkextensionv1.ListenerStatusNotSynced,
				Msg: "deploy uptime check task failed, err: " + monitor.deployErr.Error(),
			}, status.UptimeCheckStatus)

			wantDeployed := []int64{probeID}
			if tt.running {
				monitor.task.Status = "running"
			} else {
				wantDeployed = append(wantDeployed, probeID)
			}
			monitor.deployErr = nil
			require.False(t, helper.EnsureUptimeCheck(ctx, binding))
			require.Equal(t, &networkextensionv1.UptimeCheckTaskStatus{
				ID: probeID, Status: networkextensionv1.ListenerStatusSynced,
			}, status.UptimeCheckStatus)
			require.Len(t, monitor.created, 1)
			require.Equal(t, wantDeleted, monitor.deleted)
			require.Equal(t, wantDeployed, monitor.deployed)
		})
	}
}

// TestPortBindingProbeErrorKeepsID checks that configuration errors preserve the task ID.
func TestPortBindingProbeErrorKeepsID(t *testing.T) {
	monitor := &probeMonitor{}
	helper, binding := poolProbe(monitor)
	item := binding.Spec.PortBindingList[0]
	item.UptimeCheck.Nodes = []string{"missing-node"}
	status := binding.Status.PortBindingStatusList[0]
	status.UptimeCheckStatus = &networkextensionv1.UptimeCheckTaskStatus{
		ID: probeID, Status: networkextensionv1.ListenerStatusSynced,
	}

	require.True(t, helper.EnsureUptimeCheck(context.Background(), binding))
	require.Equal(t, probeID, status.UptimeCheckStatus.ID)
	require.Equal(t, networkextensionv1.ListenerStatusNotSynced, status.UptimeCheckStatus.Status)
}

type replacementMonitor struct {
	IMonitorApiClient
	task      *UptimeCheckTask
	writes    []string
	deployErr error
}

// ListNode returns an empty list of monitor nodes.
func (m *replacementMonitor) ListNode(context.Context) (*ListNodeResponse, error) {
	return &ListNodeResponse{}, nil
}

// ListUptimeCheckTask returns the existing monitor task.
func (m *replacementMonitor) ListUptimeCheckTask(context.Context,
	*ListUptimeCheckRequest) (*ListUptimeCheckResponse, error) {
	return &ListUptimeCheckResponse{Data: []*UptimeCheckTask{m.task}}, nil
}

// DeleteUptimeCheckTask records deletion of the existing monitor task.
func (m *replacementMonitor) DeleteUptimeCheckTask(context.Context, int64) error {
	m.writes = append(m.writes, "delete")
	return nil
}

// CreateUptimeCheckTask records creation of the replacement monitor task.
func (m *replacementMonitor) CreateUptimeCheckTask(context.Context,
	*CreateOrUpdateUptimeCheckTaskRequest) (*CreateOrUpdateUptimeCheckTaskResponse, error) {
	m.writes = append(m.writes, "create")
	return &CreateOrUpdateUptimeCheckTaskResponse{Data: &UptimeCheckTask{ID: 2}}, nil
}

// DeployUptimeCheckTask records deployment and returns the configured error.
func (m *replacementMonitor) DeployUptimeCheckTask(context.Context, int64) error {
	m.writes = append(m.writes, "deploy")
	return m.deployErr
}

func TestTransUptimeCheckIBMTargets(t *testing.T) {
	helper := PortBindingItemMonitorHelper{cloud: constant.CloudIBM, apiCli: &replacementMonitor{}}
	pb := &networkextensionv1.PortBinding{}

	t.Run("prefers uptimeCheck protocol and keeps IPList nil", func(t *testing.T) {
		item := &networkextensionv1.PortBindingItem{
			Protocol: constant.ProtocolTCP,
			PoolItemLoadBalancers: []*networkextensionv1.IngressLoadBalancer{{
				LoadbalancerID: "lb-1", DNSName: "alb.example.invalid",
			}},
			UptimeCheck: &networkextensionv1.UptimeCheckConfig{Enabled: true, Protocol: "HTTPS"},
		}
		req, err := helper.transUptimeCheckTask(context.Background(), item, pb)
		if err != nil {
			t.Fatalf("transUptimeCheckTask() error = %v", err)
		}
		if req.Config.IPList != nil {
			t.Errorf("IPList = %v, want nil", req.Config.IPList)
		}
		if want := []string{"https://alb.example.invalid"}; !slices.Equal(req.Config.URLList, want) {
			t.Errorf("URLList = %v, want %v", req.Config.URLList, want)
		}
	})

	t.Run("empty load balancers returns error", func(t *testing.T) {
		item := &networkextensionv1.PortBindingItem{
			UptimeCheck: &networkextensionv1.UptimeCheckConfig{Enabled: true},
		}
		if _, err := helper.transUptimeCheckTask(context.Background(), item, pb); err == nil {
			t.Errorf("transUptimeCheckTask() error = nil, want non-nil")
		}
	})
}
