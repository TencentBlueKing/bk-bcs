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

package portpoolcache

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ingresscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

func TestCacheReadiness(t *testing.T) {
	for _, policy := range []string{networkextensionv1.PortPoolAllocatePolicyDefault, networkextensionv1.PortPoolAllocatePolicyAverage} {
		for _, tc := range []struct {
			protocol string
			expected int
			release  []string
		}{
			{"TCP", 38081, []string{"TCP"}},
			{"UDP", 38080, []string{"UDP"}},
			{"", 38081, []string{"TCP", "UDP"}},
		} {
			for _, itemName := range []string{"", "item"} {
				for _, initial := range []string{"", constant.PortPoolItemStatusNotReady} {
					t.Run(fmt.Sprintf("%s/%s/specified=%t/%s", policy, tc.protocol, itemName != "", initial), func(t *testing.T) {
						cache := NewCache(constant.CloudIBM)
						poolKey := ingresscommon.GetNamespacedNameKey("pool", "default")
						status := &networkextensionv1.PortPoolItemStatus{ItemName: "item", Protocol: []string{"TCP", "UDP"}, StartPort: 38080, EndPort: 38083, Status: initial}
						require.NoError(t, cache.AddPortPoolItem(poolKey, policy, status))
						item := cache.GetPortPoolMap()[poolKey].ItemList[0]
						require.True(t, cache.IsItemExisted(poolKey, status.GetKey()), "unready item must remain cached")
						cache.SetPortBindingUsed(&networkextensionv1.PortBindingItem{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: "TCP", StartPort: 38080}, networkextensionv1.PortBindingTypePod, "default", "pod")
						allocate := func() (int, error) {
							if tc.protocol == "" {
								_, ports, err := cache.AllocateAllProtocolPortBinding(poolKey, itemName)
								if err != nil {
									return 0, err
								}
								require.Len(t, ports, 2)
								require.Equal(t, ports["TCP"].StartPort, ports["UDP"].StartPort)
								return ports["TCP"].StartPort, nil
							}
							_, port, err := cache.AllocatePortBinding(poolKey, tc.protocol, itemName)
							return port.StartPort, err
						}
						assert.Zero(t, item.GetAllocatablePortNum(tc.protocol))
						_, err := allocate()
						require.Error(t, err, "unready item allocated")
						require.EqualValues(t, 3, item.PortListMap["TCP"].AvailablePortNum)
						require.EqualValues(t, 1, item.PortListMap["TCP"].AllocatedPortNum)
						ready := *status
						ready.Status = constant.PortPoolItemStatusReady
						require.NoError(t, cache.SetPortPoolItemStatus(poolKey, &ready))
						port, err := allocate()
						require.NoError(t, err)
						require.Equal(t, tc.expected, port)
						unready := ready
						unready.Status = constant.PortPoolItemStatusNotReady
						require.NoError(t, cache.SetPortPoolItemStatus(poolKey, &unready))
						_, err = allocate()
						require.Error(t, err, "degraded item allocated")
						require.Zero(t, item.GetAllocatablePortNum(tc.protocol), "degraded item has allocatable capacity")
						for _, p := range tc.release {
							cache.ReleasePortBinding(poolKey, status.GetKey(), p, port, 0)
						}
						require.NoError(t, cache.SetPortPoolItemStatus(poolKey, &ready))
						recovered, err := allocate()
						require.NoError(t, err)
						require.Equal(t, tc.expected, recovered)
						require.True(t, item.PortListMap["TCP"].Ports[0].IsUsed(), "restored occupation disappeared")
					})
				}
			}
		}
	}
}

func TestCacheReadySelection(t *testing.T) {
	for _, policy := range []string{networkextensionv1.PortPoolAllocatePolicyDefault, networkextensionv1.PortPoolAllocatePolicyAverage} {
		for _, protocol := range []string{"TCP", "UDP", ""} {
			t.Run(policy+"/"+protocol, func(t *testing.T) {
				cache := NewCache(constant.CloudIBM)
				poolKey := "pool.default"
				for _, status := range []*networkextensionv1.PortPoolItemStatus{
					{ItemName: "unready", Protocol: []string{"TCP", "UDP"}, StartPort: 38080, EndPort: 38180, Status: constant.PortPoolItemStatusNotReady},
					{ItemName: "ready", Protocol: []string{"TCP", "UDP"}, StartPort: 38080, EndPort: 38081, Status: constant.PortPoolItemStatusReady},
				} {
					if err := cache.AddPortPoolItem(poolKey, policy, status); err != nil {
						t.Fatal(err)
					}
				}
				var selected *networkextensionv1.PortPoolItemStatus
				var err error
				if protocol == "" {
					selected, _, err = cache.AllocateAllProtocolPortBinding(poolKey, "")
				} else {
					selected, _, err = cache.AllocatePortBinding(poolKey, protocol, "")
				}
				if err != nil || selected == nil || selected.ItemName != "ready" {
					t.Fatalf("selected %v, error %v; want ready item", selected, err)
				}
			})
		}
	}
}

func TestNonIBMReadiness(t *testing.T) {
	for _, cloud := range []string{"", constant.CloudAWS, constant.CloudTencent} {
		for _, policy := range []string{
			networkextensionv1.PortPoolAllocatePolicyDefault, networkextensionv1.PortPoolAllocatePolicyAverage,
		} {
			for _, protocol := range []string{"TCP", "UDP", ""} {
				for _, specified := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/%s/named=%t", cloud, policy, protocol, specified), func(t *testing.T) {
						cache := NewCache(cloud)
						poolKey := ingresscommon.GetNamespacedNameKey("pool", "default")
						status := &networkextensionv1.PortPoolItemStatus{
							ItemName: "item", Protocol: []string{"TCP", "UDP"}, StartPort: 38080, EndPort: 38083,
						}
						if err := cache.AddPortPoolItem(poolKey, policy, status); err != nil {
							t.Fatal(err)
						}
						cache.SetPortBindingUsed(&networkextensionv1.PortBindingItem{
							PoolName: "pool", PoolNamespace: "default", PoolItemName: "item",
							Protocol: "TCP", StartPort: 38080,
						}, networkextensionv1.PortBindingTypePod, "default", "pod")
						item := cache.GetPortPoolMap()[poolKey].ItemList[0]
						itemName := ""
						if specified {
							itemName = "item"
						}
						for _, state := range []string{"", constant.PortPoolItemStatusReady, constant.PortPoolItemStatusNotReady} {
							next := status.DeepCopy()
							next.Status = state
							if err := cache.SetPortPoolItemStatus(poolKey, next); err != nil {
								t.Fatal(err)
							}
							expected := 38081
							if protocol == "UDP" {
								expected = 38080
							}
							if got := item.GetAllocatablePortNum(protocol); got <= 0 {
								t.Fatalf("state %q has no allocatable capacity: %d", state, got)
							}
							if protocol == "" {
								_, ports, err := cache.AllocateAllProtocolPortBinding(poolKey, itemName)
								if err != nil || len(ports) != 2 || ports["TCP"].StartPort != expected || ports["UDP"].StartPort != expected {
									t.Fatalf("state %q ports=%v error=%v", state, ports, err)
								}
								for p, port := range ports {
									cache.ReleasePortBinding(poolKey, status.GetKey(), p, port.StartPort, port.EndPort)
								}
							} else {
								_, port, err := cache.AllocatePortBinding(poolKey, protocol, itemName)
								if err != nil || port.StartPort != expected {
									t.Fatalf("state %q port=%v error=%v", state, port, err)
								}
								cache.ReleasePortBinding(poolKey, status.GetKey(), protocol, port.StartPort, port.EndPort)
							}
						}
						if !item.PortListMap["TCP"].Ports[0].IsUsed() {
							t.Fatal("restored binding lost its occupied port")
						}
					})
				}
			}
		}
	}
}

func TestAllocationDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, cloud, state, protocol, item string
		protocols                          []string
		occupied, wantReason               bool
	}{
		{"matching TCP", constant.CloudIBM, "NotReady", "TCP", "", []string{"TCP"}, false, true},
		{"matching UDP", constant.CloudIBM, "NotReady", "UDP", "item", []string{"UDP"}, false, true},
		{"initial status", constant.CloudIBM, "", "TCP", "item", []string{"TCP"}, false, true},
		{"all protocols", constant.CloudIBM, "NotReady", "", "item", []string{"TCP", "UDP"}, false, true},
		{"other item", constant.CloudIBM, "NotReady", "TCP", "other", []string{"TCP"}, false, false},
		{"other protocol", constant.CloudIBM, "NotReady", "UDP", "", []string{"TCP"}, false, false},
		{"missing protocol", constant.CloudIBM, "NotReady", "", "", []string{"TCP"}, false, false},
		{"ready exhaustion", constant.CloudIBM, "Ready", "TCP", "item", []string{"TCP"}, true, false},
		{"AWS exhaustion", constant.CloudAWS, "NotReady", "TCP", "item", []string{"TCP"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := NewCachePool("pool/default", networkextensionv1.PortPoolAllocatePolicyDefault, tc.cloud)
			status := &networkextensionv1.PortPoolItemStatus{
				ItemName: "item", Protocol: tc.protocols, StartPort: 38080, EndPort: 38081,
				Status: tc.state, Message: "listener synchronization is pending",
			}
			if err := pool.AddPoolItem(status); err != nil {
				t.Fatal(err)
			}
			if tc.occupied {
				for _, port := range []int{38080, 38081} {
					pool.SetPortBindingUsed(status.GetKey(), "TCP", port, 0, "pod", "default", "backend")
				}
			}
			var err error
			want := "no available port in pool pool/default for protocol " + tc.protocol
			if tc.protocol == "" {
				_, _, err = pool.AllocateAllProtocolPortBinding(tc.item)
				want = "no suitable item in pool pool/default"
			} else {
				_, _, err = pool.AllocatePortBinding(tc.protocol, tc.item)
			}
			if err == nil {
				t.Fatal("allocation unexpectedly succeeded")
			}
			if tc.wantReason {
				want += fmt.Sprintf("; IBM item item is not Ready (status=%q): %s", tc.state, status.Message)
			}
			if err.Error() != want {
				t.Fatalf("allocation error=%q, want %q", err, want)
			}
		})
	}
}
