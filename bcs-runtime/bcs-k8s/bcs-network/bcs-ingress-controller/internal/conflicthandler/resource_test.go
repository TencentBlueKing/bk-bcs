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

package conflicthandler

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

func TestIsConflict(t *testing.T) {
	for _, tc := range []struct {
		name, cloud, occupied string
		reuse, conflict       bool
	}{
		{"IBM UDP reuse", constant.CloudIBM, "UDP", true, false},
		{"IBM TCP reuse", constant.CloudIBM, "TCP", true, true},
		{"IBM UDP no reuse", constant.CloudIBM, "UDP", false, true},
		{"AWS UDP reuse", constant.CloudAWS, "UDP", true, true},
		{"default UDP reuse", "", "UDP", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false)
			converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: tc.cloud},
				nil, nil, lb, nil, nil, nil, nil)
			require.NoError(t, err)
			h := NewConflictHandler(true, tc.reuse, "test-region", nil, converter, nil)
			resources, err := h.getPortPoolResourceMap(&networkextensionv1.PortPool{
				Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{
					LoadBalancerIDs: []string{"lb-example"}, StartPort: 49080, EndPort: 49090,
				}}},
			})
			require.NoError(t, err)
			occupied := &resource{usedPort: map[int]portStruct{
				49085: {val: 49085, Protocols: []string{tc.occupied}},
			}}
			require.Equal(t, tc.conflict, resources["test-region:lb-example"].IsConflict(tc.reuse, occupied))
		})
	}

	testCases := []struct {
		res           resource
		otherRes      resource
		isTCPUDPReuse bool
		hasConflict   bool
	}{
		{
			res: resource{
				usedPort: map[int]portStruct{
					49085: {
						val:       49085,
						Protocols: []string{"TCP"},
					},
				},
			},
			otherRes: resource{
				usedPort: map[int]portStruct{
					49085: {
						val:       49085,
						Protocols: []string{"UDP"},
					},
				},
			},
			isTCPUDPReuse: false,
			hasConflict:   true,
		},
		{
			res: resource{
				usedPort: map[int]portStruct{
					49085: {
						val:       49085,
						Protocols: []string{"TCP"},
					},
				},
			},
			otherRes: resource{
				usedPort: map[int]portStruct{
					49085: {
						val:       49085,
						Protocols: []string{"UDP"},
					},
				},
			},
			isTCPUDPReuse: true,
			hasConflict:   false,
		},
		{
			res: resource{
				usedPort: map[int]portStruct{
					49085: {
						val:       49085,
						Protocols: []string{"TCP"},
					},
				},
			},
			otherRes: resource{
				usedPortSegment: []portSegment{
					{
						Start:     49080,
						End:       49090,
						Protocols: []string{"UDP"},
					},
				},
			},
			isTCPUDPReuse: false,
			hasConflict:   true,
		},
		{
			res: resource{
				usedPort: map[int]portStruct{
					49085: {
						val:       49085,
						Protocols: []string{"TCP"},
					},
				},
			},
			otherRes: resource{
				usedPortSegment: []portSegment{
					{
						Start:     49080,
						End:       49090,
						Protocols: []string{"UDP"},
					},
				},
			},
			isTCPUDPReuse: true,
			hasConflict:   false,
		},
		{
			res: resource{
				usedPort: map[int]portStruct{
					49080: {
						val:       49080,
						Protocols: []string{"TCP"},
					},
				},
				usedPortSegment: []portSegment{
					{
						Start:     30000,
						End:       30001,
						Protocols: []string{"TCP"},
					},
					{
						Start:     30002,
						End:       30003,
						Protocols: []string{"TCP"},
					},
					{
						Start:     30004,
						End:       30005,
						Protocols: []string{"TCP"},
					},
				},
			},
			otherRes: resource{
				usedPortSegment: []portSegment{
					{
						Start:     29998,
						End:       30002,
						Protocols: []string{"TCP"},
					},
				},
			},
			isTCPUDPReuse: true,
			hasConflict:   true,
		},
		{
			res: resource{
				usedPort: map[int]portStruct{
					49080: {
						val:       49080,
						Protocols: []string{"TCP"},
					},
				},
				usedPortSegment: []portSegment{
					{
						Start:     30000,
						End:       30001,
						Protocols: []string{"TCP"},
					},
					{
						Start:     30002,
						End:       30003,
						Protocols: []string{"TCP"},
					},
					{
						Start:     30004,
						End:       30005,
						Protocols: []string{"TCP"},
					},
				},
			},
			otherRes: resource{
				usedPortSegment: []portSegment{
					{
						Start:     29998,
						End:       30002,
						Protocols: []string{"HTTP"},
					},
				},
			},
			isTCPUDPReuse: true,
			hasConflict:   true,
		},
	}

	for idx, testCase := range testCases {
		res := &testCase.res
		otherRes := &testCase.otherRes
		if res.IsConflict(testCase.isTCPUDPReuse, otherRes) != testCase.hasConflict {
			t.Errorf("idx %d, should conflict %v", idx, testCase.hasConflict)
		}
	}
}

// TestAliyunSharedPortConflicts checks that all shared-port declarations are considered.
func TestAliyunSharedPortConflicts(t *testing.T) {
	for _, tc := range []struct {
		protocols []string
		probe     string
		conflict  bool
	}{
		{[]string{"TCP", "UDP"}, "TCP", true},
		{[]string{"UDP", "TCP"}, "UDP", true},
		{[]string{"TCP_SSL"}, "UDP", false},
		{[]string{"HTTPS"}, "QUIC", false},
		{[]string{"HTTP"}, "QUIC", true},
		{[]string{"QUIC"}, "HTTP", true},
		{[]string{"HTTP"}, "HTTPS", true},
	} {
		t.Run(tc.protocols[0]+"/"+tc.probe, func(t *testing.T) {
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false)
			converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudAliyun},
				nil, aliyun.NewAliyunValidater(true), lb, nil, nil, nil, nil)
			require.NoError(t, err)
			h := NewConflictHandler(true, true, "test-region", nil, converter, nil)
			targets := []*cloud.LoadBalanceObject{{LbID: "lb-example", Region: "test-region"}}
			ingress := &networkextensionv1.Ingress{}
			for _, protocol := range tc.protocols {
				ingress.Spec.Rules = append(ingress.Spec.Rules, networkextensionv1.IngressRule{Port: 443, Protocol: protocol})
			}
			occupied, err := h.getIngressResourceMap(ingress, targets)
			require.NoError(t, err)
			want := &resource{usedPort: map[int]portStruct{443: {val: 443, Protocols: []string{tc.probe}}}}
			require.Equal(t, tc.conflict, occupied["test-region:lb-example"].IsConflict(true, want))
		})
	}
}

func TestIBMIngressResourceConflicts(t *testing.T) {
	for _, tc := range []struct {
		name             string
		kind             string
		port             int
		helper, conflict bool
	}{
		{"helper with ingress", "rule", 9443, true, true},
		{"helper with another helper", "helper", 9443, true, true},
		{"helper with mapping", "mapping", 9443, true, true},
		{"helper with port pool", "pool", 9443, true, true},
		{"adjacent mapping", "mapping", 9444, true, false},
		{"empty mapping has no occupancy", "empty", 9443, true, false},
		{"invalid mapping rejected", "invalid", 9443, true, true},
		{"no helper has no occupancy", "rule", 9443, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, networkextensionv1.AddToScheme(scheme))
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
			lb.EXPECT().DescribeLoadBalancer("test-region", "lb-example", "", constant.ProtocolLayerTransport).
				Return(&cloud.LoadBalanceObject{LbID: "lb-example", Region: "test-region"}, nil).AnyTimes()
			cache := gocache.New(time.Minute, time.Minute)
			cache.SetDefault("test-region:lb-example", &cloud.LoadBalanceObject{LbID: "lb-example", Region: "test-region"})
			ingress := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "source", Namespace: "default", Annotations: map[string]string{
					networkextensionv1.AnnotationKeyForLoadbalanceIDs: "lb-example",
				}},
				Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{
					Port: 8080, Protocol: "TCP",
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{SniSwitch: 1},
					Routes: []networkextensionv1.Layer7Route{{
						Certificate:       &networkextensionv1.IngressListenerCertificate{CertID: "certificate-placeholder"},
						ListenerAttribute: &networkextensionv1.IngressListenerAttribute{IBMSNIListenerPort: 9443},
					}},
				}}},
			}
			if !tc.helper {
				ingress.Spec.Rules[0].Routes[0].Certificate = nil
			}
			other := ingress.DeepCopy()
			other.Name = "other"
			other.Spec = networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{Port: tc.port, Protocol: "TCP"}}}
			pool := &networkextensionv1.PortPool{
				ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
				Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{
					LoadBalancerIDs: []string{"lb-example"}, StartPort: uint32(tc.port), EndPort: uint32(tc.port + 1),
				}}},
			}
			switch tc.kind {
			case "mapping", "empty", "invalid":
				other.Spec = networkextensionv1.IngressSpec{PortMappings: []networkextensionv1.IngressPortMapping{{
					StartPort: tc.port, EndIndex: 2, Protocol: "TCP",
				}}}
				if tc.kind == "empty" {
					other.Spec.PortMappings[0].EndIndex = 0
				} else if tc.kind == "invalid" {
					other.Spec.PortMappings[0].StartPort = -1
				}
			case "helper":
				other = ingress.DeepCopy()
				other.Name = "other"
				other.Spec.Rules[0].Port = 8081
			}
			for _, reverse := range []bool{false, true} {
				objects := []runtime.Object{other}
				if tc.kind == "pool" {
					objects = []runtime.Object{pool}
				}
				if reverse {
					objects = []runtime.Object{ingress}
				}
				cli := fake.NewFakeClientWithScheme(scheme, objects...)
				converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{
					Cloud: constant.CloudIBM, DefaultRegion: "test-region",
				}, cli, ibm.NewValidater(), lb, nil, cache, cache, nil)
				require.NoError(t, err)
				h := NewConflictHandler(true, true, "test-region", cli, converter, nil)
				if reverse && tc.kind == "pool" {
					err = h.IsPortPoolConflict(pool)
				} else if reverse {
					err = h.IsIngressConflict(other)
				} else {
					err = h.IsIngressConflict(ingress)
				}
				if tc.conflict {
					require.Error(t, err)
					if tc.kind == "invalid" {
						require.Contains(t, err.Error(), "portMappings")
					}
				} else {
					require.NoError(t, err)
				}
			}
		})
	}
}

// TestPortPoolListenerConflict checks live Listener claims during PortPool admission.
func TestPortPoolListenerConflict(t *testing.T) {
	for _, tc := range []struct {
		name, ownerProtocol, candidateLB, protocol string
		listener, reuse, conflict                  bool
		start, listenerEnd                         int
	}{
		{"removed item", "", "nlb-example", "TCP", true, true, true, 38080, 38082},
		{"changed item protocol", "UDP", "nlb-example", "TCP", true, true, true, 38080, 38082},
		{"detached LB", "TCP", "nlb-example", "TCP", true, true, true, 38080, 38082},
		{"released LB with stale status", "TCP", "nlb-example", "TCP", false, true, false, 38080, 38082},
		{"different region", "", "other-region:nlb-example", "TCP", true, true, false, 38080, 38082},
		{"UDP reuse", "", "nlb-example", "UDP", true, true, false, 38080, 38082},
		{"UDP without reuse", "", "nlb-example", "UDP", true, false, true, 38080, 38082},
		{"inclusive end port", "", "nlb-example", "TCP", true, true, true, 38082, 38082},
		{"adjacent range", "", "nlb-example", "TCP", true, true, false, 38083, 38082},
		{"single port", "", "nlb-example", "TCP", true, true, true, 38080, 0},
		{"adjacent single port", "", "nlb-example", "TCP", true, true, false, 38081, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, networkextensionv1.AddToScheme(scheme))
			owner := &networkextensionv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "owner", Namespace: "default"}}
			candidate := owner.DeepCopy()
			candidate.Name = "candidate"
			candidate.Spec.PoolItems = []*networkextensionv1.PortPoolItem{{ItemName: "item",
				LoadBalancerIDs: []string{tc.candidateLB}, Protocol: tc.protocol,
				StartPort: uint32(tc.start), EndPort: uint32(tc.start + 1)}}

			objects := []runtime.Object{owner}
			if tc.ownerProtocol != "" {
				lbIDs := []string{"nlb-kept"}
				if tc.ownerProtocol == "UDP" {
					lbIDs = []string{"nlb-example"}
				}
				owner.Spec.PoolItems = []*networkextensionv1.PortPoolItem{{ItemName: "item",
					LoadBalancerIDs: lbIDs, Protocol: tc.ownerProtocol, StartPort: 38080, EndPort: 38083}}
				owner.Status.PoolItemStatuses = []*networkextensionv1.PortPoolItemStatus{{ItemName: "item",
					LoadBalancerIDs: []string{"nlb-example", "nlb-kept"},
					Protocol:        []string{tc.ownerProtocol}, StartPort: 38080, EndPort: 38083}}
			}

			listener := &networkextensionv1.Listener{
				ObjectMeta: metav1.ObjectMeta{Name: "nlb-example-tcp-38080", Namespace: owner.Namespace,
					Labels: map[string]string{
						networkextensionv1.LabelKeyForPortPoolListener:  networkextensionv1.LabelValueTrue,
						networkextensionv1.LabelKeyForLoadbalanceRegion: "test-region",
						networkextensionv1.LabelKeyForOwnerKind:         constant.KindPortPool,
						networkextensionv1.LabelKeyForOwnerName:         owner.Name,
					}},
				Spec: networkextensionv1.ListenerSpec{LoadbalancerID: "nlb-example",
					Protocol: "TCP", Port: 38080, EndPort: tc.listenerEnd},
				Status: networkextensionv1.ListenerStatus{PortPool: owner.Name},
			}
			if tc.listener {
				objects = append(objects, listener)
			}
			if tc.ownerProtocol == "TCP" {
				kept := listener.DeepCopy()
				kept.Name = "nlb-kept-tcp-38080"
				kept.Spec.LoadbalancerID = "nlb-kept"
				objects = append(objects, kept)
			}
			cli := indexedPoolListenerClient{fake.NewFakeClientWithScheme(scheme, objects...)}
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false)
			converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudAliyun},
				nil, aliyun.NewAliyunValidater(tc.reuse), lb, nil, nil, nil, nil)
			require.NoError(t, err)
			h := NewConflictHandler(true, tc.reuse, "test-region", cli, converter, nil)
			errMsg := fmt.Sprintf(constant.PortConflictMsg, constant.KindPortPool,
				owner.Namespace, owner.Name, "test-region:nlb-example")
			err = h.IsPortPoolConflict(candidate)
			if tc.conflict {
				require.EqualError(t, err, errMsg)
			} else {
				require.NoError(t, err)
			}
			if tc.name == "removed item" {
				candidate.Name = owner.Name
				require.NoError(t, h.IsPortPoolConflict(candidate))
				candidate.Namespace = "different-ns"
				require.EqualError(t, h.IsPortPoolConflict(candidate), errMsg)
				delete(listener.Labels, networkextensionv1.LabelKeyForOwnerName)
				require.NoError(t, cli.Update(context.Background(), listener))
				require.NoError(t, h.IsPortPoolConflict(candidate))
			}
		})
	}
}

// indexedPoolListenerClient checks the field selector and emulates the cache index for fake clients.
type indexedPoolListenerClient struct{ client.Client }

// List applies the Listener field selector, which controller-runtime v0.6 fake ignores.
func (c indexedPoolListenerClient) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	listeners, ok := list.(*networkextensionv1.ListenerList)
	if !ok {
		return c.Client.List(ctx, list, opts...)
	}
	var options client.ListOptions
	options.ApplyOptions(opts)
	if options.FieldSelector == nil {
		return fmt.Errorf("missing pool Listener field selector")
	}
	key, exact := options.FieldSelector.RequiresExactMatch(poolListenerLBField)
	if !exact {
		return fmt.Errorf("missing exact region/LB match")
	}
	if err := c.Client.List(ctx, listeners, opts...); err != nil {
		return err
	}
	filtered := listeners.Items[:0]
	for _, l := range listeners.Items {
		if keys := poolListenerLBKeys(&l); len(keys) != 0 && keys[0] == key {
			filtered = append(filtered, l)
		}
	}
	listeners.Items = filtered
	return nil
}
