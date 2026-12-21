package portpoolcontroller

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestItemListenerReadiness(t *testing.T) {
	for _, config := range []struct{ name, protocol, cloud string }{
		{"default TCP", constant.ProtocolTCP, ""},
		{"AWS TCP", constant.ProtocolTCP, constant.CloudAWS},
		{"Tencent TCP", constant.ProtocolTCP, constant.CloudTencent},
		{"Aliyun TCP", constant.ProtocolTCP, constant.CloudAliyun},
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
				ln.Status.ListenerID, ln.Status.Status, ln.Status.Msg = tc.id, tc.status, tc.message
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
			require.Equal(t, tc.ready, err == nil, err)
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

// TestAliyunPoolCertResync checks that updated certificates are queued for sync.
func TestAliyunPoolCertResync(t *testing.T) {
	h := &PortPoolItemHandler{Cloud: constant.CloudAliyun, PortPoolName: "pool", Namespace: "default"}
	item := &netextv1.PortPoolItem{ItemName: "item", Protocol: constant.ProtocolTCPSSL, StartPort: 38080, EndPort: 38081,
		Certificate: &netextv1.IngressListenerCertificate{CertID: "cert-new"}}
	old := h.generateListener("region", "nlb-test", item.Protocol, item.ItemName, item.StartPort, 0,
		&netextv1.IngressListenerCertificate{CertID: "cert-old"})
	old.Status.ListenerID, old.Status.Status = "lsn-test", netextv1.ListenerStatusSynced
	h.K8sClient = newPoolFake(t, old)
	require.NoError(t, h.ensureListeners("region", "nlb-test", item))
	var found netextv1.Listener
	require.NoError(t, h.K8sClient.Get(context.Background(), types.NamespacedName{Namespace: old.Namespace, Name: old.Name}, &found))
	require.Equal(t, netextv1.ListenerStatusNotSynced, found.Status.Status)
	require.Equal(t, "lsn-test", found.Status.ListenerID)
	require.Equal(t, item.Certificate, found.Spec.Certificate)
}

// TestPoolListenerWithoutStatusPool repairs labels on the existing Listener.
func TestPoolListenerWithoutStatusPool(t *testing.T) {
	for _, provider := range []string{constant.CloudTencent, constant.CloudAliyun} {
		t.Run(provider, func(t *testing.T) {
			h := &PortPoolItemHandler{Cloud: provider, PortPoolName: "pool", Namespace: "default"}
			item := &netextv1.PortPoolItem{ItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 38080, EndPort: 38081}
			li := h.generateListener("region", "lb-test", item.Protocol, item.ItemName, item.StartPort, 0, nil)
			li.Status = netextv1.ListenerStatus{ListenerID: "lsn-test", Status: netextv1.ListenerStatusSynced}
			itemLabel := common.GetPortPoolListenerLabelKey(h.PortPoolName, item.ItemName)
			delete(li.Labels, itemLabel)
			if provider != constant.CloudAliyun {
				delete(li.Labels, netextv1.LabelKeyForOwnerKind)
				delete(li.Labels, netextv1.LabelKeyForOwnerName)
			}
			h.K8sClient = newPoolFake(t, li)

			require.NoError(t, h.ensureListeners("region", "lb-test", item))
			require.NoError(t, h.ensureListeners("region", "lb-test", item))
			var found netextv1.Listener
			key := types.NamespacedName{Namespace: li.Namespace, Name: li.Name}
			require.NoError(t, h.K8sClient.Get(context.Background(), key, &found))
			require.Equal(t, li.Status, found.Status)
			require.Equal(t, netextv1.LabelValueForPortPoolItemName, found.Labels[itemLabel])
			require.Equal(t, constant.KindPortPool, found.Labels[netextv1.LabelKeyForOwnerKind])
			require.Equal(t, h.PortPoolName, found.Labels[netextv1.LabelKeyForOwnerName])
		})
	}
}

// TestPoolMessageLimit keeps multibyte status messages valid within the byte limit.
func TestPoolMessageLimit(t *testing.T) {
	for _, msg := range []string{strings.Repeat("a", 1024), strings.Repeat("待", 400)} {
		got := poolItemMessage(msg)
		require.LessOrEqual(t, len(got), 1024)
		require.True(t, utf8.ValidString(got))
	}
}

// TestAliyunPoolDetachLB covers single-port and segment cleanup before replacing the old status.
func TestAliyunPoolDetachLB(t *testing.T) {
	for _, end := range []uint32{101, 103} {
		t.Run(fmt.Sprintf("%d ports", end-100), func(t *testing.T) {
			testAliyunPoolDetach(t, end)
		})
	}
}

func testAliyunPoolDetach(t *testing.T, end uint32) {
	t.Helper()
	ctx := context.Background()
	lb := mock.NewMockLoadBalance(gomock.NewController(t))
	lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
	for _, target := range []struct{ region, id string }{{"region", "nlb-a"}, {"other", "nlb-b"}} {
		lb.EXPECT().DescribeLoadBalancer(target.region, target.id, "", constant.ProtocolLayerTransport).
			Return(&cloud.LoadBalanceObject{LbID: target.id, Region: target.region, Name: target.id}, nil).Times(1)
	}
	h := slotHandler(lb, newPoolFake(t))
	item := slotItemSpec([]string{"region:nlb-a", "other:nlb-b"}, end)
	item.SegmentLength = end - item.StartPort
	lastPort := uint32(0)
	if end > 101 {
		lastPort = end - 1
	}
	keep := h.generateListener("region", "nlb-a", constant.ProtocolTCP, slotItem, 100, lastPort, nil)
	keep.Status.Status, keep.Status.ListenerID = netextv1.ListenerStatusSynced, "listener-a"
	keep.Spec.TargetGroup = &netextv1.ListenerTargetGroup{Backends: []netextv1.ListenerBackend{{IP: "192.0.2.3", Port: 8000}}}
	otherItem := h.generateListener("other", "nlb-b", constant.ProtocolTCP, "other-item", 200, 0, nil)
	for _, l := range []*netextv1.Listener{keep, otherItem} {
		if err := h.K8sClient.Create(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	before := &netextv1.PortPoolItemStatus{
		ItemName: slotItem, StartPort: item.StartPort, EndPort: item.EndPort, SegmentLength: item.SegmentLength,
		Protocol: []string{constant.ProtocolTCP}, LoadBalancerIDs: []string{"nlb-a"},
		PoolItemLoadBalancers: []*netextv1.IngressLoadBalancer{{Region: "region", LoadbalancerID: "nlb-a"}},
	}
	added, retry := h.ensurePortPoolItem(item, before)
	if !retry || len(added.PoolItemLoadBalancers) != 2 {
		t.Fatalf("pool expansion = %+v, retry = %t", added, retry)
	}
	detach := h.generateListener("other", "nlb-b", constant.ProtocolTCP, slotItem, 100, lastPort, nil)
	testAliyunPoolShrink(t, h, item, added, keep, detach, otherItem)
}

func testAliyunPoolShrink(t *testing.T, h *PortPoolItemHandler, item *netextv1.PortPoolItem,
	added *netextv1.PortPoolItemStatus, keep, detach, otherItem *netextv1.Listener) {
	t.Helper()
	item.LoadBalancerIDs = []string{"region:nlb-a"}
	waiting, retry := h.ensurePortPoolItem(item, added)
	if !retry || waiting.Status != constant.PortPoolItemStatusNotReady ||
		len(waiting.PoolItemLoadBalancers) != 2 || len(waiting.LoadBalancerIDs) != 2 {
		t.Fatalf("cleanup retry lost the previous targets: %+v, retry %t", waiting, retry)
	}
	after, retry := h.ensurePortPoolItem(item, waiting)
	if retry || len(after.PoolItemLoadBalancers) != 1 || after.PoolItemLoadBalancers[0].LoadbalancerID != "nlb-a" {
		t.Fatalf("status after cleanup %+v, retry %t", after, retry)
	}
	assertAliyunPoolDetach(t, h, keep, detach, otherItem)
}

func assertAliyunPoolDetach(t *testing.T, h *PortPoolItemHandler, keep, detach, otherItem *netextv1.Listener) {
	t.Helper()
	for _, l := range []*netextv1.Listener{keep, otherItem} {
		actual := &netextv1.Listener{}
		if err := h.K8sClient.Get(context.Background(), client.ObjectKey{Name: l.Name, Namespace: l.Namespace}, actual); err != nil {
			t.Fatalf("listener %s should be retained: %v", l.Name, err)
		}
		if !reflect.DeepEqual(l.Spec.TargetGroup, actual.Spec.TargetGroup) {
			t.Errorf("listener %s backend changed: %v", l.Name, actual.Spec.TargetGroup)
		}
	}
	if err := h.K8sClient.Get(context.Background(), client.ObjectKey{Name: detach.Name, Namespace: detach.Namespace},
		&netextv1.Listener{}); !k8serrors.IsNotFound(err) {
		t.Fatalf("removed listener lookup error = %v, want not found", err)
	}
}

// TestPoolMessageInvalidUTF8 checks truncation even if no leading byte starts a rune.
func TestPoolMessageInvalidUTF8(t *testing.T) {
	require.Equal(t, "...", poolItemMessage(strings.Repeat("\x80", 1100)))
}
