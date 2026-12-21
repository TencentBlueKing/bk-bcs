package portpoolcontroller

import (
	"context"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestSegmentItemProjection(t *testing.T) {
	for _, state := range []struct {
		name, id, status string
		missing, ready   bool
	}{
		{name: "missing segment", missing: true},
		{name: "partial supply", status: netextv1.ListenerStatusNotSynced},
		{name: "lost child after ready", id: "previous-id", status: netextv1.ListenerStatusNotSynced},
		{name: "unconfirmed ID", id: "previous-id"},
		{name: "all confirmed", id: "segment-id", status: netextv1.ListenerStatusSynced, ready: true},
	} {
		t.Run(state.name, func(t *testing.T) {
			h := &PortPoolItemHandler{
				PortPoolName: "pool", Namespace: "default", DefaultRegion: "region", Cloud: constant.CloudIBM,
				lbIDCache:   gocache.New(gocache.NoExpiration, 0),
				lbNameCache: gocache.New(gocache.NoExpiration, 0),
			}
			h.lbIDCache.SetDefault("region:lb", &cloud.LoadBalanceObject{LbID: "lb", Region: "region"})
			item := &netextv1.PortPoolItem{ItemName: "item", LoadBalancerIDs: []string{"lb"}, StartPort: 38080, EndPort: 38084, SegmentLength: 2, Protocol: constant.ProtocolTCP}
			first := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38080, 38081, nil)
			first.Status.ListenerID, first.Status.Status = "first-id", netextv1.ListenerStatusSynced
			last := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38082, 38083, nil)
			last.Status.ListenerID, last.Status.Status = state.id, state.status
			h.K8sClient = newPoolFake(t, first)
			if !state.missing {
				require.NoError(t, h.K8sClient.Create(context.Background(), last))
			}
			previous := &netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: 38084, SegmentLength: 2, Status: constant.PortPoolItemStatusReady}
			got, retry := h.ensurePortPoolItem(item, previous)
			require.Equal(t, !state.ready, retry)
			want := constant.PortPoolItemStatusNotReady
			if state.ready {
				want = constant.PortPoolItemStatusReady
			}
			require.Equal(t, want, got.Status)
			pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}, Status: netextv1.PortPoolStatus{PoolItemStatuses: []*netextv1.PortPoolItemStatus{got}}}
			for _, named := range []string{"", "item"} {
				r := &PortPoolReconciler{ctx: context.Background(), opts: &option.ControllerOption{},
					k8sClient: newPoolFake(t, pool),
					poolCache: portpoolcache.NewCache(constant.CloudIBM),
				}
				require.NoError(t, r.initPortPoolCache())
				_, port, err := r.poolCache.AllocatePortBinding(common.GetNamespacedNameKey("pool", "default"), constant.ProtocolTCP, named)
				if state.ready {
					require.NoError(t, err)
					require.Equal(t, 38080, port.StartPort)
					require.Equal(t, 38081, port.EndPort)
				} else {
					require.Error(t, err)
				}
			}
		})
	}
}

func TestSegmentReferencedDeletion(t *testing.T) {
	h := &PortPoolItemHandler{PortPoolName: "pool", Namespace: "default"}
	ln := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38080, 38081, nil)
	binding := &netextv1.PortBinding{ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: "default", Labels: map[string]string{utils.GenPortBindingLabel("pool", "default"): "item"}}}
	h.K8sClient = newPoolFake(t, ln, binding)
	status := &netextv1.PortPoolItemStatus{ItemName: "item", Status: constant.PortPoolItemStatusDeleting, PoolItemLoadBalancers: []*netextv1.IngressLoadBalancer{{LoadbalancerID: "lb", Region: "region"}}}
	require.ErrorContains(t, h.checkPortPoolItemDeletion(status), "port binding object found")
	stored := &netextv1.Listener{}
	key := types.NamespacedName{Name: ln.Name, Namespace: ln.Namespace}
	require.NoError(t, h.K8sClient.Get(context.Background(), key, stored))
	require.Nil(t, stored.DeletionTimestamp)
	require.NoError(t, h.K8sClient.Delete(context.Background(), binding))
	require.ErrorContains(t, h.checkPortPoolItemDeletion(status), "wait listener")
	require.True(t, apierrors.IsNotFound(h.K8sClient.Get(context.Background(), key, stored)))
	// The old fake deletes immediately; seed a separate in-progress restart snapshot.
	deleting := ln.DeepCopy()
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	require.NoError(t, h.K8sClient.Create(context.Background(), deleting))
	restarted := &PortPoolItemHandler{PortPoolName: "pool", Namespace: "default", K8sClient: h.K8sClient}
	require.ErrorContains(t, restarted.checkPortPoolItemDeletion(status), "wait listener")
	require.NoError(t, h.K8sClient.Get(context.Background(), key, stored))
	require.NotEmpty(t, stored.Finalizers)
	require.NotNil(t, stored.DeletionTimestamp)
	require.NoError(t, h.K8sClient.Delete(context.Background(), stored))
	require.NoError(t, restarted.checkPortPoolItemDeletion(status))
}

// TestAliyunSharedBindingItemDelete protects each allocated item in a shared binding.
func TestAliyunSharedBindingItemDelete(t *testing.T) {
	h := &PortPoolItemHandler{PortPoolName: "pool", Namespace: "default", Cloud: constant.CloudAliyun}
	listener := h.generateListener("region", "lb", constant.ProtocolTCP, "a", 38080, 0, nil)
	binding := &netextv1.PortBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: "app",
			Labels: map[string]string{utils.GenPortBindingLabel("pool", "default"): "b"}},
		Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{
			{PoolName: "pool", PoolNamespace: "default", PoolItemName: "a"},
			{PoolName: "pool", PoolNamespace: "default", PoolItemName: "b"},
		}},
	}
	h.K8sClient = newPoolFake(t, listener, binding)
	status := &netextv1.PortPoolItemStatus{ItemName: "a", Status: constant.PortPoolItemStatusDeleting,
		PoolItemLoadBalancers: []*netextv1.IngressLoadBalancer{{LoadbalancerID: "lb", Region: "region"}}}
	ctx := context.Background()
	require.ErrorContains(t, h.checkPortPoolItemDeletion(status), "port binding object found")
	key := types.NamespacedName{Name: listener.Name, Namespace: listener.Namespace}
	require.NoError(t, h.K8sClient.Get(ctx, key, &netextv1.Listener{}))

	binding.Spec.PortBindingList = binding.Spec.PortBindingList[1:]
	require.NoError(t, h.K8sClient.Update(ctx, binding))
	require.ErrorContains(t, h.checkPortPoolItemDeletion(status), "wait listener")
	require.True(t, apierrors.IsNotFound(h.K8sClient.Get(ctx, key, &netextv1.Listener{})))
	require.NoError(t, h.checkPortPoolItemDeletion(status))
}
