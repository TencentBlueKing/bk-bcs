package portpoolcache

import (
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
)

func TestPortSlotLookup(t *testing.T) {
	list, err := NewCachePortList(constant.ProtocolTCP, 38080, 38084, 2)
	require.NoError(t, err)
	for _, tt := range []struct {
		name      string
		startPort int
		endPort   int
	}{
		{name: "before range", startPort: 38079, endPort: 38081},
		{name: "unaligned start", startPort: 38081, endPort: 38082},
		{name: "mismatched end", startPort: 38080, endPort: 38082},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.False(t, list.IsPortFree(tt.startPort, tt.endPort))
		})
	}
	require.True(t, list.IsPortFree(38080, 38081))

	require.False(t, list.IsPortFree(38084, 38085))
	require.NoError(t, list.IncreaseEndPort(38086))
	require.True(t, list.IsPortFree(38084, 38085))
	require.NotNil(t, list.Allocate(38084, 38085))
	require.False(t, list.IsPortFree(38084, 38085))
	list.Release(38084, 38085)
	require.True(t, list.IsPortFree(38084, 38085))

	var empty CachePortList
	require.False(t, empty.IsPortFree(38080, 38081))
}

func TestDualProtocolFreeSegment(t *testing.T) {
	for _, cloud := range []string{constant.CloudAliyun, constant.CloudTencent} {
		t.Run(cloud, func(t *testing.T) {
			cache := NewCache(cloud)
			const poolKey = "pool.default"
			status := &netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: 38084,
				SegmentLength: 2, Protocol: []string{constant.ProtocolTCP, constant.ProtocolUDP},
				Status: constant.PortPoolItemStatusNotReady}
			require.NoError(t, cache.AddPortPoolItem(poolKey, netextv1.PortPoolAllocatePolicyDefault, status))
			item := cache.GetPortPoolMap()[poolKey].ItemList[0]
			require.Equal(t, 2, item.GetAllocatablePortNum(""))

			_, port, err := cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, status.ItemName)
			require.NoError(t, err)
			require.Equal(t, 38080, port.StartPort)
			require.Equal(t, 38081, port.EndPort)
			require.Equal(t, 1, item.GetAllocatablePortNum(""))

			_, ports, err := cache.AllocateAllProtocolPortBinding(poolKey, status.ItemName)
			require.NoError(t, err)
			for _, protocol := range status.Protocol {
				require.Equal(t, 38082, ports[protocol].StartPort)
				require.Equal(t, 38083, ports[protocol].EndPort)
			}

			cache.ReleasePortBinding(poolKey, status.GetKey(), constant.ProtocolTCP, port.StartPort, port.EndPort)
			_, ports, err = cache.AllocateAllProtocolPortBinding(poolKey, status.ItemName)
			require.NoError(t, err)
			for _, protocol := range status.Protocol {
				require.Equal(t, 38080, ports[protocol].StartPort)
				require.Equal(t, 38081, ports[protocol].EndPort)
				cache.ReleasePortBinding(poolKey, status.GetKey(), protocol, ports[protocol].StartPort, ports[protocol].EndPort)
			}
			require.Equal(t, 1, item.GetAllocatablePortNum(""))

			deleting := status.DeepCopy()
			deleting.Status = constant.PortPoolItemStatusDeleting
			require.NoError(t, cache.SetPortPoolItemStatus(poolKey, deleting))
			require.Zero(t, item.GetAllocatablePortNum(""))
			require.Zero(t, item.GetAllocatablePortNum(constant.ProtocolTCP))
			_, _, err = cache.AllocateAllProtocolPortBinding(poolKey, status.ItemName)
			require.Error(t, err)
			_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, status.ItemName)
			require.Error(t, err)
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
