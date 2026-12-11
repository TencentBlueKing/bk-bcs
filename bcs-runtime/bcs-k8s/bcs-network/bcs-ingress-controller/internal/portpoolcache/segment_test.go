package portpoolcache

import (
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
)

// TestDualProtocolSlotReady requires both protocols to be ready at the same port.
func TestDualProtocolSlotReady(t *testing.T) {
	for _, blocked := range []string{constant.ProtocolTCP, constant.ProtocolUDP} {
		t.Run(blocked, func(t *testing.T) {
			cache := NewCache(constant.CloudAliyun)
			cache.RequireExplicitSlotReady()
			poolKey := "pool.default"
			status := &netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: 38084,
				SegmentLength: 2, Protocol: []string{constant.ProtocolTCP, constant.ProtocolUDP}}
			require.NoError(t, cache.AddPortPoolItem(poolKey, netextv1.PortPoolAllocatePolicyDefault, status))
			item := cache.GetPortPoolMap()[poolKey].ItemList[0]
			ready := constant.ProtocolTCP
			if blocked == ready {
				ready = constant.ProtocolUDP
			}
			item.SetSlotReady(ready, 38080, 38081, true)
			_, _, err := cache.AllocateAllProtocolPortBinding(poolKey, status.ItemName)
			require.Error(t, err)
			require.Nil(t, item.PortListMap[blocked].Allocate(38080, 38081))
			require.Zero(t, item.PortListMap[blocked].AllocatedPortNum)
			require.True(t, item.PortListMap[ready].IsPortFree(38080, 38081))

			_, port, err := cache.AllocatePortBinding(poolKey, ready, status.ItemName)
			require.NoError(t, err)
			require.Equal(t, 38080, port.StartPort)
			item.SetSlotReady(constant.ProtocolTCP, 38082, 38083, true)
			item.SetSlotReady(constant.ProtocolUDP, 38082, 38083, true)
			_, ports, err := cache.AllocateAllProtocolPortBinding(poolKey, status.ItemName)
			require.NoError(t, err)
			require.Equal(t, 38082, ports[constant.ProtocolTCP].StartPort)
			require.Equal(t, 38082, ports[constant.ProtocolUDP].StartPort)
		})
	}
}

func TestSegmentAllocationGate(t *testing.T) {
	for _, policy := range []string{netextv1.PortPoolAllocatePolicyDefault, netextv1.PortPoolAllocatePolicyAverage} {
		for _, mode := range []string{"automatic", "named item", "direct item"} {
			t.Run(policy+"/"+mode, func(t *testing.T) {
				cache := NewCache(constant.CloudIBM)
				status := &netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: 38084, SegmentLength: 2, Protocol: []string{constant.ProtocolTCP}, Status: constant.PortPoolItemStatusNotReady}
				require.NoError(t, cache.AddPortPoolItem("pool.default", policy, status))
				item := cache.GetPortPoolMap()["pool.default"].ItemList[0]
				for _, state := range []string{constant.PortPoolItemStatusNotReady, constant.PortPoolItemStatusReady, constant.PortPoolItemStatusNotReady} {
					next := status.DeepCopy()
					next.Status = state
					require.NoError(t, cache.SetPortPoolItemStatus("pool.default", next))
					if mode == "direct item" {
						port := item.Allocate(constant.ProtocolTCP)
						if state == constant.PortPoolItemStatusReady {
							require.NotNil(t, port)
							require.Equal(t, 38080, port.StartPort)
							require.Equal(t, 38081, port.EndPort)
						} else {
							require.Nil(t, port)
						}
					} else {
						name := ""
						if mode == "named item" {
							name = "item"
						}
						_, port, err := cache.AllocatePortBinding("pool.default", constant.ProtocolTCP, name)
						if state == constant.PortPoolItemStatusReady {
							require.NoError(t, err)
							require.Equal(t, 38080, port.StartPort)
							require.Equal(t, 38081, port.EndPort)
						} else {
							require.Error(t, err)
						}
					}
					want := 0
					if state == constant.PortPoolItemStatusReady {
						want = 1
					}
					require.Equal(t, want, item.GetAllocatablePortNum(constant.ProtocolTCP))
				}
			})
		}
	}
}
