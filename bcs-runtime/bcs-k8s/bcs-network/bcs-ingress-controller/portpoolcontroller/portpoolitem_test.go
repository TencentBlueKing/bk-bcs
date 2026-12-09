package portpoolcontroller

import (
	"context"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestItemListenerReadiness(t *testing.T) {
	for _, config := range []struct{ name, protocol, cloud string }{
		{"default TCP", constant.ProtocolTCP, ""},
		{"AWS TCP", constant.ProtocolTCP, constant.CloudAWS},
		{"Tencent TCP", constant.ProtocolTCP, constant.CloudTencent},
		{"IBM default", "", constant.CloudIBM},
	} {
		for _, tc := range []struct {
			name, id, status, message string
			ready                     bool
		}{
			{name: "missing ID", status: netextv1.ListenerStatusSynced},
			{name: "old ID unsynced", id: "listener-id", status: netextv1.ListenerStatusNotSynced},
			{name: "old ID unknown status", id: "listener-id"},
			{name: "confirmed", id: "listener-id", status: netextv1.ListenerStatusSynced, ready: true},
			{
				name: "confirmed with warning", id: "listener-id", status: netextv1.ListenerStatusSynced,
				message: "optional setting unsupported", ready: true,
			},
		} {
			t.Run(config.name+"/"+tc.name, func(t *testing.T) {
				h := &PortPoolItemHandler{
					Cloud: config.cloud, PortPoolName: "pool", Namespace: "default", DefaultRegion: "region",
					lbIDCache: gocache.New(gocache.NoExpiration, 0), lbNameCache: gocache.New(gocache.NoExpiration, 0),
				}
				h.lbIDCache.SetDefault("region:lb", &cloud.LoadBalanceObject{LbID: "lb", Region: "region"})
				item := &netextv1.PortPoolItem{
					ItemName: "item", LoadBalancerIDs: []string{"lb"}, StartPort: 38080, EndPort: 38081,
					Protocol: config.protocol,
				}
				ln := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38080, 0, nil)
				ln.Status = netextv1.ListenerStatus{ListenerID: tc.id, Status: tc.status, Msg: tc.message}
				h.K8sClient = newPoolFake(t, ln)
				got, retry := h.ensurePortPoolItem(item, nil)
				ready := tc.id != "" && (config.cloud != constant.CloudIBM || tc.ready)
				require.Equal(t, !ready, retry)
				want := constant.PortPoolItemStatusNotReady
				if ready {
					want = constant.PortPoolItemStatusReady
				}
				require.Equal(t, want, got.Status)
				require.Equal(t, []string{constant.ProtocolTCP}, got.Protocol)
				listeners := &netextv1.ListenerList{}
				require.NoError(t, h.K8sClient.List(context.Background(), listeners))
				require.Len(t, listeners.Items, 1)
				require.Equal(t, constant.ProtocolTCP, listeners.Items[0].Spec.Protocol)
				cache := portpoolcache.NewCache(config.cloud)
				key := common.GetNamespacedNameKey("pool", "default")
				require.NoError(t, cache.AddPortPoolItem(key, "", got))
				_, _, err := cache.AllocatePortBinding(key, constant.ProtocolTCP, "item")
				require.Equal(t, tc.ready || config.cloud != constant.CloudIBM, err == nil)
			})
		}
	}
}

func TestItemBoundListenerReadiness(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		change                                func(*netextv1.PortBinding)
		missing, secondUnready, nonIBM, ready bool
	}{
		{name: "valid cross namespace", ready: true},
		{name: "inclusive range", ready: true, change: func(b *netextv1.PortBinding) {
			b.Spec.PortBindingList[0].EndPort = 38081
			b.Status.PortBindingStatusList[0].EndPort = 38081
		}},
		{name: "wrong pool", change: func(b *netextv1.PortBinding) {
			b.Spec.PortBindingList[0].PoolName = "other"
			b.Status.PortBindingStatusList[0].PoolName = "other"
		}},
		{name: "wrong pool namespace", change: func(b *netextv1.PortBinding) {
			b.Spec.PortBindingList[0].PoolNamespace = "other"
			b.Status.PortBindingStatusList[0].PoolNamespace = "other"
		}},
		{name: "wrong item", change: func(b *netextv1.PortBinding) {
			b.Spec.PortBindingList[0].PoolItemName = "other"
			b.Status.PortBindingStatusList[0].PoolItemName = "other"
		}},
		{name: "wrong range", change: func(b *netextv1.PortBinding) {
			b.Spec.PortBindingList[0].StartPort = 39000
			b.Status.PortBindingStatusList[0].StartPort = 39000
		}},
		{name: "status wrong pool", change: func(b *netextv1.PortBinding) {
			b.Status.PortBindingStatusList[0].PoolName = "other"
		}},
		{name: "status wrong namespace", change: func(b *netextv1.PortBinding) {
			b.Status.PortBindingStatusList[0].PoolNamespace = "other"
		}},
		{name: "status wrong item", change: func(b *netextv1.PortBinding) {
			b.Status.PortBindingStatusList[0].PoolItemName = "other"
		}},
		{name: "status wrong start", change: func(b *netextv1.PortBinding) { b.Status.PortBindingStatusList[0].StartPort++ }},
		{name: "status wrong end", change: func(b *netextv1.PortBinding) {
			b.Status.PortBindingStatusList[0].EndPort = 38081
		}},
		{name: "no spec", change: func(b *netextv1.PortBinding) { b.Spec.PortBindingList = nil }},
		{name: "no status", change: func(b *netextv1.PortBinding) { b.Status.PortBindingStatusList = nil }},
		{name: "cleaned object", change: func(b *netextv1.PortBinding) {
			b.Status.Status = constant.PortBindingStatusCleaned
		}},
		{name: "cleaned matching status", change: func(b *netextv1.PortBinding) {
			b.Status.PortBindingStatusList[0].Status = constant.PortBindingItemStatusCleaned
			other := b.Status.PortBindingStatusList[0].DeepCopy()
			other.StartPort++
			other.Status = constant.PortBindingItemStatusReady
			b.Status.PortBindingStatusList = append(b.Status.PortBindingStatusList, other)
		}},
		{name: "unbound listener still gates", secondUnready: true},
		{name: "bound missing listener created", missing: true},
		{name: "non IBM still gates", nonIBM: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &PortPoolItemHandler{Cloud: constant.CloudIBM, PortPoolName: "pool", Namespace: "default"}
			if tc.nonIBM {
				h.Cloud = constant.CloudAWS
			}
			item := &netextv1.PortPoolItem{ItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 38080, EndPort: 38082}
			first := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38080, 0, nil)
			second := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38081, 0, nil)
			if !tc.secondUnready {
				second.Status.ListenerID = "confirmed"
				second.Status.Status = netextv1.ListenerStatusSynced
			}
			binding := &netextv1.PortBinding{
				ObjectMeta: metav1.ObjectMeta{
					Name: "binding", Namespace: "node-bindings",
					Labels: map[string]string{utils.GenPortBindingLabel("pool", "default"): "item"},
				},
				Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{{
					PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", StartPort: 38080,
				}}},
				Status: netextv1.PortBindingStatus{PortBindingStatusList: []*netextv1.PortBindingStatusItem{{
					PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", StartPort: 38080,
				}}},
			}
			if tc.change != nil {
				tc.change(binding)
			}
			h.K8sClient = newPoolFake(t, binding, second)
			if !tc.missing {
				require.NoError(t, h.K8sClient.Create(context.Background(), first))
			}
			err := h.ensureListeners("region", "lb", item)
			require.Equal(t, tc.ready, err == nil)
			if tc.missing {
				created := &netextv1.Listener{}
				require.NoError(t, h.K8sClient.Get(context.Background(),
					types.NamespacedName{Namespace: first.Namespace, Name: first.Name}, created))
			}
		})
	}
}

func TestItemBindingReadFailure(t *testing.T) {
	for _, provider := range []string{constant.CloudIBM, constant.CloudAWS} {
		t.Run(provider, func(t *testing.T) {
			h := &PortPoolItemHandler{Cloud: provider, PortPoolName: "pool", Namespace: "default"}
			item := &netextv1.PortPoolItem{ItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 38080, EndPort: 38081}
			ln := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38080, 0, nil)
			ln.Status.ListenerID, ln.Status.Status = "confirmed", netextv1.ListenerStatusSynced
			h.K8sClient = &failingPoolReader{Client: newPoolFake(t, ln), fail: "*v1.PortBindingList"}
			err := h.ensureListeners("region", "lb", item)
			if provider == constant.CloudIBM {
				require.ErrorContains(t, err, "pool default/pool item item")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
