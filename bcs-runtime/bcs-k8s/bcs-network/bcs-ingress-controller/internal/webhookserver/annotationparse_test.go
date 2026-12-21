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

package webhookserver

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm"
	cloudmock "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	k8scorev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestParserAnnotation(t *testing.T) {
	tests := []struct {
		name            string
		value           string
		annotationPorts []*annotationPort
		exceptedError   error
	}{
		{
			name:  "sample",
			value: "portpool-sample TCP 8000",
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "",
					poolName:      "portpool-sample",
					protocol:      "TCP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
			},
		},
		{
			name:  "tcp and udp",
			value: "portpool-sample TCP_UDP 8000",
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "",
					poolName:      "portpool-sample",
					protocol:      "TCP_UDP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
			},
		},
		{
			name:  "with namespace",
			value: "portpool1.ns1 TCP 8000",
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "TCP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
			},
		},
		{
			name:  "with port name",
			value: "portpool1.ns1 TCP httpport",
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "TCP",
					portIntOrStr:  "httpport",
					hostPort:      false,
				},
			},
		},
		{
			name:          "no protocol",
			value:         "portpool1.ns1 httpport",
			exceptedError: fmt.Errorf("protocol %s is invalid", ""),
		},
		{
			name:  "mutil port in one line",
			value: "portpool1.ns1 TCP 8000;portpool1.ns1 UDP 8000;portpool2.ns1 TCP 8080",
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "TCP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "UDP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
				{
					poolNamespace: "ns1",
					poolName:      "portpool2",
					protocol:      "TCP",
					portIntOrStr:  "8080",
					hostPort:      false,
				},
			},
		},
		{
			name: "mutil port",
			value: `portpool1.ns1 TCP 8000
			portpool1.ns1 UDP 8000
			portpool2.ns1 TCP 8080`,
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "TCP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "UDP",
					portIntOrStr:  "8000",
					hostPort:      false,
				},
				{
					poolNamespace: "ns1",
					poolName:      "portpool2",
					protocol:      "TCP",
					portIntOrStr:  "8080",
					hostPort:      false,
				},
			},
		},
		{
			name:  "hostport",
			value: "portpool1.ns1 TCP 8080/hostport",
			annotationPorts: []*annotationPort{
				{
					poolNamespace: "ns1",
					poolName:      "portpool1",
					protocol:      "TCP",
					portIntOrStr:  "8080",
					hostPort:      true,
				},
			},
		},
	}

	for _, s := range tests {
		t.Run(s.name, func(t *testing.T) {
			annotationPorts, err := parserAnnotation(s.value)
			if !isSameError(err, s.exceptedError) {
				t.Errorf("parserAnnotation(%s) error, excepted: %v, actual: %v", s.value, s.exceptedError, err)
			}
			if !reflect.DeepEqual(annotationPorts, s.annotationPorts) {
				t.Errorf("parserAnnotation(%s) error, excepted: %v, actual: %v", s.value, s.annotationPorts, annotationPorts)
			}
		})
	}
}

func isSameError(err1, err2 error) bool {
	if err1 != nil && err2 == nil {
		return false
	}
	if err1 == nil && err2 != nil {
		return false
	}
	if err1 != nil && err2 != nil && err1.Error() != err2.Error() {
		return false
	}
	return true
}

func TestPodHostPortAdmission(t *testing.T) {
	configs := []struct {
		name     string
		suffix   string
		hostPort int32
		want     string
	}{
		{name: "missing suffix", hostPort: 38080, want: "/hostport"},
		{name: "missing host port", suffix: "/hostport", want: "spec.containers[].ports[].hostPort"},
		{name: "negative host port", suffix: "/hostport", hostPort: -1, want: "spec.containers[].ports[].hostPort"},
		{name: "unscheduled", suffix: "/hostport", hostPort: 38080},
	}
	for _, cloudName := range []string{constant.CloudIBM, constant.CloudAWS} {
		for _, port := range []string{"8080", "http"} {
			for _, existing := range []bool{false, true} {
				for _, tc := range configs {
					t.Run(fmt.Sprintf("%s/%s/existing=%t/%s", cloudName, port, existing, tc.name), func(t *testing.T) {
						scheme := runtime.NewScheme()
						require.NoError(t, networkextensionv1.AddToScheme(scheme))
						cli := k8sfake.NewFakeClientWithScheme(scheme)
						pod := &k8scorev1.Pod{
							ObjectMeta: metav1.ObjectMeta{Name: "hostport-example", Namespace: "default", Annotations: map[string]string{
								constant.AnnotationForPortPoolPorts:                         "pool TCP " + port + tc.suffix,
								networkextensionv1.PortPoolBindingAnnotationKeyKeepDuration: "60",
							}},
							Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Name: "backend", Ports: []k8scorev1.ContainerPort{{
								Name: "http", ContainerPort: 8080, HostPort: tc.hostPort, Protocol: k8scorev1.ProtocolTCP,
							}}}}},
						}
						pool := &networkextensionv1.PortPool{
							ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
							Spec:       networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{ItemName: "item"}}},
						}
						require.NoError(t, cli.Create(context.Background(), pool))
						cache := portpoolcache.NewCache(cloudName)
						require.NoError(t, cache.AddPortPoolItem("pool/default", networkextensionv1.PortPoolAllocatePolicyDefault,
							&networkextensionv1.PortPoolItemStatus{ItemName: "item", Protocol: []string{"TCP"},
								StartPort: 30080, EndPort: 30081, Status: constant.PortBindingStatusReady}))
						if existing {
							binding := &networkextensionv1.PortBinding{
								ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace, Annotations: map[string]string{
									networkextensionv1.PortPoolBindingAnnotationKeyKeepDuration: "60",
								}},
								Spec: networkextensionv1.PortBindingSpec{PortBindingList: []*networkextensionv1.PortBindingItem{{
									PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: "TCP",
									RsStartPort: 8080, StartPort: 30080, EndPort: 30080,
								}}},
							}
							require.NoError(t, cli.Create(context.Background(), binding))
						}
						mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
						mockCloud.EXPECT().IsNamespaced().Return(false)
						converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: cloudName},
							cli, nil, mockCloud, nil, nil, nil, nil)
						require.NoError(t, err)
						var validater cloud.Validater
						if cloudName == constant.CloudIBM {
							validater = ibm.NewValidater()
						}
						server := &Server{k8sClient: cli, poolCache: cache, ingressConverter: converter, ingressValidater: validater}
						patches, err := server.mutatingPod(pod)
						want := tc.want
						if cloudName != constant.CloudIBM {
							want = ""
						}
						if want != "" {
							require.Error(t, err)
							assert.Contains(t, err.Error(), want)
							assert.Contains(t, err.Error(), port)
							assert.Empty(t, patches)
							_, allocated, err := cache.AllocatePortBinding("pool/default", "TCP", "item")
							require.NoError(t, err)
							assert.Equal(t, 30080, allocated.StartPort, "rejected pod consumed the only available port")
						} else {
							assert.NoError(t, err)
							assert.NotEmpty(t, patches)
						}
						bindings := &networkextensionv1.PortBindingList{}
						require.NoError(t, cli.List(context.Background(), bindings))
						count := 0
						if existing {
							count = 1
						}
						assert.Len(t, bindings.Items, count)
						require.Empty(t, pod.Status.HostIP, "test must cover an unscheduled pod")
					})
				}
			}
		}
	}
}

func TestHostPortRanges(t *testing.T) {
	for _, cloudName := range []string{constant.CloudIBM, constant.CloudAWS} {
		for _, tc := range []struct {
			name      string
			hostPorts []int32
			end       int
			invalid   bool
		}{
			{name: "single zero end", hostPorts: []int32{38080}},
			{name: "single explicit end", hostPorts: []int32{38080}, end: 30080},
			{name: "continuous", hostPorts: []int32{38080, 38081, 38082}, end: 30082},
			{name: "missing middle", hostPorts: []int32{38080, 0, 38082}, end: 30082, invalid: true},
			{name: "noncontinuous", hostPorts: []int32{38080, 38082, 38083}, end: 30082, invalid: true},
			{name: "zero start", hostPorts: []int32{0}, invalid: true},
			{name: "negative start", hostPorts: []int32{-1}, invalid: true},
		} {
			t.Run(cloudName+"/"+tc.name, func(t *testing.T) {
				scheme := runtime.NewScheme()
				if err := networkextensionv1.AddToScheme(scheme); err != nil {
					t.Fatal(err)
				}
				pool := &networkextensionv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
					Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{ItemName: "item"}}}}
				cli := k8sfake.NewFakeClientWithScheme(scheme, pool)
				mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
				mockCloud.EXPECT().IsNamespaced().Return(false)
				converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: cloudName}, cli, nil, mockCloud, nil, nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				var validater cloud.Validater
				if cloudName == constant.CloudIBM {
					validater = ibm.NewValidater()
				}
				server := &Server{k8sClient: cli, ingressConverter: converter, ingressValidater: validater}
				pod := &k8scorev1.Pod{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"preserve": "value"}},
					Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
						{ContainerPort: 8080, HostPort: 48080, Protocol: k8scorev1.ProtocolUDP},
					}}}}}
				for offset, hostPort := range tc.hostPorts {
					if offset > 0 && hostPort == 0 {
						continue
					}
					pod.Spec.Containers[0].Ports = append(pod.Spec.Containers[0].Ports, k8scorev1.ContainerPort{
						ContainerPort: 8080 + int32(offset), HostPort: hostPort, Protocol: k8scorev1.ProtocolTCP})
				}
				item := &networkextensionv1.PortBindingItem{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item",
					Protocol: "TCP", RsStartPort: 8080, StartPort: 30080, EndPort: tc.end, HostPort: true}
				binding := &networkextensionv1.PortBinding{Spec: networkextensionv1.PortBindingSpec{PortBindingList: []*networkextensionv1.PortBindingItem{item}}}
				for _, reuse := range []bool{false, true} {
					candidate := pod.DeepCopy()
					before := candidate.DeepCopy()
					bindingBefore := binding.DeepCopy()
					var patch PatchOperation
					if reuse {
						patch, err = server.generatePortsAnnoPatchByBinding(candidate, binding)
					} else {
						patch, err = server.generatePortsAnnotationPatch(candidate, candidate.Annotations,
							[]*networkextensionv1.PortPoolItemStatus{{ItemName: "item"}},
							[][]portpoolcache.AllocatedPortItem{{{PoolKey: "pool/default", Protocol: "TCP", StartPort: 30080, EndPort: tc.end}}},
							[]*portEntry{{Port: 8080, HostPort: true}})
					}
					if tc.invalid && cloudName == constant.CloudIBM {
						if err == nil || !strings.Contains(err.Error(), "hostPort") {
							t.Errorf("reuse=%t: want hostPort error, got %v", reuse, err)
						}
						if !reflect.DeepEqual(candidate, before) || !reflect.DeepEqual(binding, bindingBefore) {
							t.Errorf("reuse=%t: rejection modified pod or binding", reuse)
						}
					} else if err != nil || patch.Value == nil {
						t.Errorf("reuse=%t: want annotation patch, got %v, %v", reuse, patch, err)
					}
				}
				if cloudName == constant.CloudIBM {
					patch, err := server.generatePortsAnnotationPatch(nil, map[string]string{},
						[]*networkextensionv1.PortPoolItemStatus{{ItemName: "item"}},
						[][]portpoolcache.AllocatedPortItem{{{PoolKey: "pool/default", Protocol: "TCP", StartPort: 30080, EndPort: tc.end}}},
						[]*portEntry{{Port: 8080}})
					if err != nil || patch.Value == nil {
						t.Errorf("Node path must skip Pod validation: %v, %v", patch, err)
					}
				}
			})
		}
	}
}

func TestPodProtocolAdmission(t *testing.T) {
	mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	mockCloud.EXPECT().IsNamespaced().Return(false)
	converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM}, nil, nil, mockCloud, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// No client or allocator: reaching either after a non-TCP annotation would panic.
	server := &Server{ingressConverter: converter, ingressValidater: ibm.NewValidater()}
	for _, protocol := range []string{"UDP", "TCP_UDP", "TCP_SSL"} {
		t.Run(protocol, func(t *testing.T) {
			pod := &k8scorev1.Pod{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constant.AnnotationForPortPoolPorts: "pool " + protocol + " 8080/hostport"}},
				Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
					{ContainerPort: 8080, HostPort: 38080, Protocol: k8scorev1.ProtocolTCP},
					{ContainerPort: 8080, HostPort: 48080, Protocol: k8scorev1.ProtocolUDP},
				}}}}}
			patches, err := server.mutatingPod(pod)
			if err == nil || !strings.Contains(err.Error(), "IBM only supports TCP") || len(patches) != 0 {
				t.Fatalf("want early IBM TCP rejection, got %v, %v", patches, err)
			}
		})
	}
	for _, last := range []k8scorev1.Protocol{k8scorev1.ProtocolTCP, k8scorev1.ProtocolUDP} {
		pod := &k8scorev1.Pod{Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{
			{Ports: []k8scorev1.ContainerPort{{ContainerPort: 8080, HostPort: 38080, Protocol: k8scorev1.ProtocolTCP}}},
			{Ports: []k8scorev1.ContainerPort{{ContainerPort: 8080, HostPort: 48080, Protocol: last}}},
		}}}
		entries, err := getPortEntryListFromPod(pod, []*annotationPort{{poolName: "pool", portIntOrStr: "8080", hostPort: true}}, ibm.NewValidater())
		if last == k8scorev1.ProtocolUDP {
			if err == nil || !strings.Contains(err.Error(), "IBM only supports TCP") {
				t.Errorf("last container's matching UDP must be inferred, got %v, %v", entries, err)
			}
		} else if err != nil || len(entries) != 1 || entries[0].Protocol != "TCP" {
			t.Errorf("last container's matching TCP must be inferred, got %v, %v", entries, err)
		}
	}
}

// TestPortBatchAllocationRollback releases partial allocations while the batch holds the cache lock.
func TestPortBatchAllocationRollback(t *testing.T) {
	cache := portpoolcache.NewCache(constant.CloudAliyun)
	require.NoError(t, cache.AddPortPoolItem("pool/default", networkextensionv1.PortPoolAllocatePolicyDefault,
		&networkextensionv1.PortPoolItemStatus{
			ItemName: "item", Protocol: []string{"TCP"}, StartPort: 30080, EndPort: 30081,
		}))
	server := &Server{poolCache: cache}
	entry := &portEntry{PoolName: "pool", PoolNamespace: "default", Protocol: constant.ProtocolTCP, ItemName: "item"}
	_, _, err := server.portAllocate([]*portEntry{entry, entry})
	require.Error(t, err)
	_, allocations, err := server.portAllocate([]*portEntry{entry})
	require.NoError(t, err)
	require.Equal(t, 30080, allocations[0][0].StartPort)
}

func TestHostPortAllocRollback(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := networkextensionv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pool := &networkextensionv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
		Spec: networkextensionv1.PortPoolSpec{PoolItems: []*networkextensionv1.PortPoolItem{{ItemName: "item"}}}}
	cli := k8sfake.NewFakeClientWithScheme(scheme, pool)
	cache := portpoolcache.NewCache(constant.CloudIBM)
	if err := cache.AddPortPoolItem("pool/default", networkextensionv1.PortPoolAllocatePolicyDefault,
		&networkextensionv1.PortPoolItemStatus{ItemName: "item", Protocol: []string{"TCP"}, StartPort: 30080, EndPort: 30086, SegmentLength: 3, Status: constant.PortBindingStatusReady}); err != nil {
		t.Fatal(err)
	}
	mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	mockCloud.EXPECT().IsNamespaced().Return(false)
	converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM}, cli, nil, mockCloud, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{k8sClient: cli, ingressConverter: converter, ingressValidater: ibm.NewValidater(), poolCache: cache}
	pod := &k8scorev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", Annotations: map[string]string{
		constant.AnnotationForPortPoolPorts: "pool TCP 8080/hostport;pool TCP 9090/hostport"}},
		Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
			{ContainerPort: 8080, HostPort: 38080, Protocol: k8scorev1.ProtocolTCP},
			{ContainerPort: 8081, HostPort: 38081, Protocol: k8scorev1.ProtocolTCP},
			{ContainerPort: 8082, HostPort: 38082, Protocol: k8scorev1.ProtocolTCP},
			{ContainerPort: 9090, HostPort: 39090, Protocol: k8scorev1.ProtocolTCP},
			{ContainerPort: 9092, HostPort: 39092, Protocol: k8scorev1.ProtocolTCP},
		}}}}}
	before := pod.DeepCopy()
	patches, err := server.mutatingPod(pod)
	if err == nil || !strings.Contains(err.Error(), "hostPort") || len(patches) != 0 {
		t.Fatalf("want range rejection, got %v, %v", patches, err)
	}
	if !reflect.DeepEqual(pod, before) {
		t.Fatal("rejected allocation modified pod")
	}
	for _, start := range []int{30080, 30083} {
		_, item, err := cache.AllocatePortBinding("pool/default", "TCP", "item")
		if err != nil || item.StartPort != start {
			t.Errorf("allocated interval was not released: want %d, got %v, %v", start, item, err)
		}
	}
}

func TestPodUnreadyPoolDiagnostic(t *testing.T) {
	for _, state := range []string{"", constant.PortPoolItemStatusNotReady} {
		t.Run(state, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := networkextensionv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			pool := &networkextensionv1.PortPool{
				ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
				Spec: networkextensionv1.PortPoolSpec{
					PoolItems: []*networkextensionv1.PortPoolItem{{ItemName: "item"}},
				},
			}
			cli := k8sfake.NewFakeClientWithScheme(scheme, pool)
			cache := portpoolcache.NewCache(constant.CloudIBM)
			if err := cache.AddPortPoolItem("pool/default", networkextensionv1.PortPoolAllocatePolicyDefault,
				&networkextensionv1.PortPoolItemStatus{
					ItemName: "item", Protocol: []string{"TCP"}, StartPort: 38080, EndPort: 38081,
					Status: state, Message: "listener synchronization is pending",
				}); err != nil {
				t.Fatal(err)
			}
			mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
			mockCloud.EXPECT().IsNamespaced().Return(false)
			converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM},
				cli, nil, mockCloud, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			server := &Server{k8sClient: cli, ingressConverter: converter, ingressValidater: ibm.NewValidater(), poolCache: cache}
			pod := &k8scorev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", Annotations: map[string]string{
					constant.AnnotationForPortPoolPorts: "pool TCP 8080/hostport",
				}},
				Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
					{ContainerPort: 8080, HostPort: 38080, Protocol: k8scorev1.ProtocolTCP},
				}}}},
			}
			patches, err := server.mutatingPod(pod)
			if err == nil || len(patches) != 0 {
				t.Fatalf("unready allocation returned patches=%v, error=%v", patches, err)
			}
			for _, want := range []string{"pool/default", "item", "not Ready", "listener synchronization is pending"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("pod error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestPodPortEntryMultiContainer(t *testing.T) {
	pod := &k8scorev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "multi"},
		Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{
			{Name: "first", Ports: []k8scorev1.ContainerPort{{ContainerPort: 8080, HostPort: 38080, Protocol: k8scorev1.ProtocolTCP}}},
			{Name: "second", Ports: []k8scorev1.ContainerPort{{ContainerPort: 8080, HostPort: 48080, Protocol: k8scorev1.ProtocolUDP}}},
		}},
	}
	cases := []struct {
		name      string
		validater cloud.Validater
		wantErr   string
	}{
		{name: "without validater", validater: nil},
		{name: "with ibm validater", validater: ibm.NewValidater(), wantErr: "IBM only supports TCP"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := getPortEntryListFromPod(pod, []*annotationPort{
				{poolName: "pool", portIntOrStr: "8080", hostPort: true},
			}, tc.validater)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, 8080, entries[0].Port)
			assert.Equal(t, "UDP", entries[0].Protocol)
		})
	}
}
