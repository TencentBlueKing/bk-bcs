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
 */

package cloudcollector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/common/conf"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	mockcloud "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

var logDir string

func TestMain(m *testing.M) {
	logDir, _ = os.MkdirTemp("", "cc-log")
	blog.InitLogs(conf.LogConfig{LogDir: logDir, LogMaxSize: 10, LogMaxNum: 2, StdErrThreshold: "3"})
	code := m.Run()
	_ = os.RemoveAll(logDir)
	os.Exit(code)
}

func readLogs(t *testing.T) string {
	blog.CloseLogs()
	files, _ := filepath.Glob(filepath.Join(logDir, "*"))
	var sb strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		assert.NoError(t, err)
		sb.Write(b)
	}
	return sb.String()
}

// listErrClient fails List of the selected kinds.
type listErrClient struct {
	client.Client
	ingressErr, poolErr error
}

func (c *listErrClient) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	switch list.(type) {
	case *networkextensionv1.IngressList:
		if c.ingressErr != nil {
			return c.ingressErr
		}
	case *networkextensionv1.PortPoolList:
		if c.poolErr != nil {
			return c.poolErr
		}
	}
	return c.Client.List(ctx, list, opts...)
}

// batch is the fake cloud answer of one region; key of the sample is "lb-<region>".
type batch struct {
	err error
	nil bool
}

func sample(region string) map[string][]*cloud.BackendHealthStatus {
	return map[string][]*cloud.BackendHealthStatus{"lb-" + region: {{ListenerID: region}}}
}

func newIngress(regions ...string) *networkextensionv1.Ingress {
	ing := &networkextensionv1.Ingress{}
	ing.Name, ing.Namespace = "ing", "ns"
	for _, r := range regions {
		ing.Status.Loadbalancers = append(ing.Status.Loadbalancers,
			networkextensionv1.IngressLoadBalancer{Region: r, LoadbalancerID: "lb-" + r})
	}
	return ing
}

func newPool(region string) *networkextensionv1.PortPool {
	pool := &networkextensionv1.PortPool{}
	pool.Name, pool.Namespace = "pool", "ns"
	pool.Status.PoolItemStatuses = []*networkextensionv1.PortPoolItemStatus{{
		PoolItemLoadBalancers: []*networkextensionv1.IngressLoadBalancer{
			{Region: region, LoadbalancerID: "lb-" + region}},
	}}
	return pool
}

func TestUpdateBatchResults(t *testing.T) {
	old := map[string][]*cloud.BackendHealthStatus{"lb-old": {{ListenerID: "old"}}}
	tests := []struct {
		name       string
		objs       []runtime.Object
		batches    map[string]batch
		ingressErr error
		poolErr    error
		initFlag   float64
		initCache  map[string][]*cloud.BackendHealthStatus
		wantCalls  int
		wantFlag   float64
		wantKeys   []string
		wantLog    string
	}{
		{
			name: "all success including nil map", objs: []runtime.Object{newIngress("r1", "r2")},
			batches:   map[string]batch{"r1": {}, "r2": {nil: true}},
			initFlag:  1,
			wantCalls: 2, wantFlag: 0, wantKeys: []string{"lb-r1"},
		},
		{
			name: "no target", initFlag: 1, initCache: old,
			wantCalls: 0, wantFlag: 1,
		},
		{
			name: "all failed", objs: []runtime.Object{newIngress("r1", "r2")},
			batches:   map[string]batch{"r1": {err: errors.New("boom-all")}, "r2": {err: errors.New("boom-all")}},
			initCache: old,
			wantCalls: 1, wantKeys: []string{"lb-old"}, wantLog: "describe backend status of region",
		},
		{
			name: "recovered", objs: []runtime.Object{newIngress("r1")},
			batches:  map[string]batch{"r1": {}},
			initFlag: 1, wantCalls: 1, wantFlag: 0, wantKeys: []string{"lb-r1"},
		},
		{
			name: "ingress list failed keeps flag and cache", objs: []runtime.Object{newIngress("r1")},
			ingressErr: errors.New("list-ingress"), initFlag: 1, initCache: old,
			wantCalls: 0, wantFlag: 1, wantKeys: []string{"lb-old"},
		},
		{
			name: "pool list failed continues", objs: []runtime.Object{newIngress("r1"), newPool("r2")},
			batches: map[string]batch{"r1": {}}, poolErr: errors.New("list-pool-boom"), initCache: old,
			wantCalls: 1, wantFlag: 0, wantKeys: []string{"lb-r1"}, wantLog: "list-pool-boom",
		},
		{
			name: "pool list failed with failing batch", objs: []runtime.Object{newIngress("r1")},
			batches: map[string]batch{"r1": {err: errors.New("boom-pool")}}, poolErr: errors.New("list-pool"),
			wantCalls: 1, wantLog: "describe backend status of region r1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			assert.NoError(t, networkextensionv1.AddToScheme(scheme))
			k8s := &listErrClient{Client: fake.NewFakeClientWithScheme(scheme, tt.objs...),
				ingressErr: tt.ingressErr, poolErr: tt.poolErr}

			var mu sync.Mutex
			calls := 0
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			lb := mockcloud.NewMockLoadBalance(ctrl)
			lb.EXPECT().DescribeBackendStatus(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
				func(region, ns string, ids []string) (map[string][]*cloud.BackendHealthStatus, error) {
					mu.Lock()
					defer mu.Unlock()
					calls++
					b := tt.batches[region]
					if b.err != nil {
						// a failed batch may return partial data which must not be adopted
						return sample("partial-" + region), b.err
					}
					if b.nil {
						return nil, nil
					}
					return sample(region), nil
				})

			cc := NewCloudCollector(lb, k8s, 30)
			fetchBackendStatusMetric.Set(tt.initFlag)
			cc.cache.UpdateCache(tt.initCache)
			cc.update()

			assert.Equal(t, tt.wantCalls, calls)
			assert.Equal(t, tt.wantFlag, testutil.ToFloat64(fetchBackendStatusMetric))
			gotKeys := []string{}
			for k := range cc.cache.Get() {
				gotKeys = append(gotKeys, k)
			}
			sort.Strings(gotKeys)
			wantKeys := append([]string{}, tt.wantKeys...)
			assert.Equal(t, wantKeys, gotKeys)
			if tt.wantLog != "" {
				assert.Contains(t, readLogs(t), tt.wantLog)
			}
		})
	}
}

func TestFetchFlagHelp(t *testing.T) {
	assert.Contains(t, fetchBackendStatusMetric.Desc().String(),
		"status flag for fetch cloud loadbalance status")
}

func TestUpdateNamespaceBatches(t *testing.T) {
	ingress := newIngress("r1", "r2")
	ingress.Namespace = "first"
	otherIngress := newIngress("r1")
	otherIngress.Namespace = "second"
	pool := newPool("r1")
	pool.Namespace = "third"
	scheme := runtime.NewScheme()
	assert.NoError(t, networkextensionv1.AddToScheme(scheme))
	k8s := fake.NewFakeClientWithScheme(scheme, ingress, otherIngress, pool)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	lb := mockcloud.NewMockLoadBalance(ctrl)
	calls := map[string]int{}
	lb.EXPECT().DescribeBackendStatus(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(region, ns string, ids []string) (map[string][]*cloud.BackendHealthStatus, error) {
			calls[region+"/"+ns]++
			assert.Equal(t, []string{"lb-" + region}, ids)
			return map[string][]*cloud.BackendHealthStatus{
				"lb-" + region: {{ListenerID: "listener", Namespace: ns}},
			}, nil
		})
	cc := NewCloudCollector(lb, k8s, 30)
	cc.update()
	assert.Equal(t, map[string]int{"r1/first": 1, "r1/second": 1, "r1/third": 1, "r2/first": 1}, calls)
	require.Len(t, cc.cache.Get()["lb-r1"], 1)
	assert.Contains(t, []string{"first", "second", "third"}, cc.cache.Get()["lb-r1"][0].Namespace)
	assert.Equal(t, "first", cc.cache.Get()["lb-r2"][0].Namespace)
}

type namespaceHealthMock struct{ cloud.LoadBalance }

// BackendHealthScopedByNamespace marks health results in this fake as namespace-specific.
func (namespaceHealthMock) BackendHealthScopedByNamespace() bool { return true }

// TestAliyunSharedLBMetrics checks that both namespaces survive one scrape of a shared LB.
func TestAliyunSharedLBMetrics(t *testing.T) {
	first, second := newIngress("region"), newIngress("region")
	first.Namespace, second.Namespace = "first", "second"
	scheme := runtime.NewScheme()
	assert.NoError(t, networkextensionv1.AddToScheme(scheme))
	lb := mockcloud.NewMockLoadBalance(gomock.NewController(t))
	fail := false
	lb.EXPECT().DescribeBackendStatus("region", gomock.Any(), []string{"lb-region"}).AnyTimes().DoAndReturn(
		func(_ string, ns string, _ []string) (map[string][]*cloud.BackendHealthStatus, error) {
			if fail {
				return nil, errors.New("health query failed")
			}
			status := cloud.BackendHealthStatusHealthy
			if ns == "first" {
				status = cloud.BackendHealthStatusUnhealthy
			}
			return map[string][]*cloud.BackendHealthStatus{
				"lb-region": {{ListenerID: "listener", Namespace: ns, Status: status}},
			}, nil
		})
	cc := NewCloudCollector(namespaceHealthMock{lb}, fake.NewFakeClientWithScheme(scheme, first, second), 30)
	registry := prometheus.NewRegistry()
	registry.MustRegister(cc)
	cc.update()
	assertAliyunSharedLBScrape(t, registry)
	fail = true
	cc.update()
	assertAliyunSharedLBScrape(t, registry)
}

// assertAliyunSharedLBScrape checks unique Prometheus labels and conservative health.
func assertAliyunSharedLBScrape(t *testing.T, registry *prometheus.Registry) {
	t.Helper()
	metrics, err := registry.Gather()
	if !assert.NoError(t, err) || !assert.Len(t, metrics, 1) {
		return
	}
	values := make(map[string]float64)
	for _, metric := range metrics[0].GetMetric() {
		for _, label := range metric.GetLabel() {
			if label.GetName() == "namespace" {
				values[label.GetValue()] = metric.GetGauge().GetValue()
			}
		}
	}
	assert.Equal(t, map[string]float64{"first": 0, "second": 1}, values)
}
