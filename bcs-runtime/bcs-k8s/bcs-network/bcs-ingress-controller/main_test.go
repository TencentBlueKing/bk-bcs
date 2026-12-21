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

package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	"github.com/golang/mock/gomock"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/namespacedlb"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloudcollector"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	listenerctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/listenercontroller"
	portbindingctrl "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/portbindingcontroller"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
)

// TestParseExemptNamespaces checks that comma-separated input is parsed into a set,
// empty / whitespace-only entries are skipped, and empty input returns nil.
func TestParseExemptNamespaces(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want map[string]struct{}
	}{
		{
			name: "empty string returns nil",
			raw:  "",
			want: nil,
		},
		{
			name: "single namespace",
			raw:  "bcs-system",
			want: map[string]struct{}{"bcs-system": {}},
		},
		{
			name: "multiple namespaces",
			raw:  "bcs-system,kube-system,default",
			want: map[string]struct{}{
				"bcs-system":  {},
				"kube-system": {},
				"default":     {},
			},
		},
		{
			name: "trims whitespace around entries",
			raw:  " bcs-system , kube-system ",
			want: map[string]struct{}{
				"bcs-system":  {},
				"kube-system": {},
			},
		},
		{
			name: "skips empty segments",
			raw:  "bcs-system,,kube-system,",
			want: map[string]struct{}{
				"bcs-system":  {},
				"kube-system": {},
			},
		},
		{
			name: "only commas and whitespace returns nil",
			raw:  " , , ",
			want: nil,
		},
		{
			name: "duplicate entries collapse",
			raw:  "bcs-system,bcs-system",
			want: map[string]struct{}{"bcs-system": {}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := option.ParseExemptNamespaces(c.raw)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("option.ParseExemptNamespaces(%q) = %v, want %v", c.raw, got, c.want)
			}
		})
	}
}

// TestUptimeControllerRegistration covers both Aliyun registrations through the manager.
func TestUptimeControllerRegistration(t *testing.T) {
	for _, provider := range []string{constant.CloudAliyun, constant.CloudTencent} {
		t.Run(provider, func(t *testing.T) {
			mgr := &uptimeRegistrationManager{}
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
			opts := &option.ControllerOption{Cloud: provider, UptimeCheckDisabled: true}
			ctx := context.Background()
			if err := setupListenerControllers(ctx, opts, mgr, lb, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := setupPortControllers(ctx, opts, mgr, lb, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			if !mgr.listenerBypass || !mgr.bindingBypass {
				t.Fatalf("unexpected registration for %s: %+v", provider, mgr)
			}
		})
	}
}

type uptimeRegistrationManager struct {
	manager.Manager
	listenerBypass, bindingBypass bool
}

// Add accepts controllers without starting watches or clients.
func (*uptimeRegistrationManager) Add(manager.Runnable) error { return nil }

// GetConfig provides the inert config required by the controller builder.
func (*uptimeRegistrationManager) GetConfig() *rest.Config { return &rest.Config{} }

// GetClient leaves the client unused during controller registration.
func (*uptimeRegistrationManager) GetClient() client.Client { return nil }

// GetLogger discards registration logs.
func (*uptimeRegistrationManager) GetLogger() logr.Logger { return log.NullLogger{} }

// GetScheme provides the existing controller object registrations.
func (*uptimeRegistrationManager) GetScheme() *runtime.Scheme { return scheme }

// GetEventRecorderFor provides an in-memory event recorder.
func (*uptimeRegistrationManager) GetEventRecorderFor(string) record.EventRecorder {
	return record.NewFakeRecorder(1)
}

// SetFields records the reconcilers passed to the controller builder.
func (m *uptimeRegistrationManager) SetFields(target interface{}) error {
	switch target.(type) {
	case *listenerctrl.ListenerBypassReconciler:
		m.listenerBypass = true
	case *portbindingctrl.PortBindingByPassReconciler:
		m.bindingBypass = true
	}
	return nil
}

// TestCloudCollectorRegistration verifies that Aliyun and Tencent register the same metric collector.
func TestCloudCollectorRegistration(t *testing.T) {
	original := metrics.Registry
	t.Cleanup(func() { metrics.Registry = original })
	for _, provider := range []string{constant.CloudAliyun, constant.CloudTencent} {
		t.Run(provider, func(t *testing.T) {
			registry := prometheus.NewRegistry()
			metrics.Registry = registry
			initCloudCollector(&option.ControllerOption{Cloud: provider}, nil, nil)
			probe := cloudcollector.NewCloudCollector(nil, nil, 0)
			var duplicate prometheus.AlreadyRegisteredError
			require.ErrorAs(t, registry.Register(probe), &duplicate)
			require.IsType(t, probe, duplicate.ExistingCollector)
		})
	}
}

// TestAliyunBackendHealthScope checks both Aliyun clients advertise namespace-scoped health.
func TestAliyunBackendHealthScope(t *testing.T) {
	lb, err := aliyun.NewAliyunWithSecret(map[string][]byte{
		aliyun.EnvNameAliyunAccessKeyID: []byte("test-id"), aliyun.EnvNameAliyunAccessKeySecret: []byte("test-secret"),
	}, nil, "cn-test")
	require.NoError(t, err)
	for _, client := range []cloud.LoadBalance{lb, &namespacedlb.ScopedMetadataLB{}} {
		scope, ok := client.(cloud.BackendHealthNamespaceScope)
		require.True(t, ok, "%T", client)
		require.True(t, scope.BackendHealthScopedByNamespace(), "%T", client)
	}
}
