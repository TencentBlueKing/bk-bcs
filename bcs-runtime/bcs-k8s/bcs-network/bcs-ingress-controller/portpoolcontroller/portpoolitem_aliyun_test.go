/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed
 * under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
 * CONDITIONS OF ANY KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 */

package portpoolcontroller

import (
	"context"
	"errors"
	"testing"

	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	_ "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	slotNS   = "ns"
	slotPool = "pool"
	slotItem = "item"
)

func slotHandler(lb cloud.LoadBalance, cli client.Client) *PortPoolItemHandler {
	return &PortPoolItemHandler{
		Cloud:         constant.CloudAliyun,
		PortPoolName:  slotPool,
		Namespace:     slotNS,
		DefaultRegion: "region",
		LbClient:      lb,
		K8sClient:     cli,
		lbIDCache:     gocache.New(gocache.NoExpiration, 0),
		lbNameCache:   gocache.New(gocache.NoExpiration, 0),
	}
}

func slotItemSpec(ids []string, end uint32) *netextv1.PortPoolItem {
	return &netextv1.PortPoolItem{
		ItemName:        slotItem,
		LoadBalancerIDs: ids,
		StartPort:       100,
		EndPort:         end,
		Protocol:        constant.ProtocolTCP,
	}
}

func TestAliyunPortPoolSegments(t *testing.T) {
	item := slotItemSpec([]string{"nlb-a"}, 103)
	item.SegmentLength = 3
	item.Protocol = ""
	h := slotHandler(slotLB(t), newPoolFake(t))
	status, retry := h.ensurePortPoolItem(item, nil)
	require.True(t, retry)
	require.Equal(t, constant.PortPoolItemStatusNotReady, status.Status)
	listeners, err := h.getLBListenerList("nlb-a")
	require.NoError(t, err)
	require.Len(t, listeners.Items, 2)
	for i := range listeners.Items {
		listener := &listeners.Items[i]
		require.Equal(t, 100, listener.Spec.Port)
		require.Equal(t, 102, listener.Spec.EndPort)
		require.Equal(t, netextv1.LabelValueForPortPoolItemName,
			listener.Labels[common.GetPortPoolListenerLabelKey(slotPool, slotItem)])
		if listener.Spec.Protocol == constant.ProtocolTCP {
			listener.Status.ListenerID = "tcp-100,tcp-101,tcp-102"
			require.NoError(t, h.K8sClient.Update(context.Background(), listener))
		}
	}
	status, retry = h.ensurePortPoolItem(item, status)
	require.True(t, retry)
	require.Equal(t, constant.PortPoolItemStatusNotReady, status.Status)

	for i := range listeners.Items {
		listener := &listeners.Items[i]
		if listener.Spec.Protocol == constant.ProtocolUDP {
			listener.Status.ListenerID = "udp-100,udp-101,udp-102"
			listener.Status.Status = netextv1.ListenerStatusNotSynced
			require.NoError(t, h.K8sClient.Update(context.Background(), listener))
		}
	}
	status, retry = h.ensurePortPoolItem(item, status)
	require.False(t, retry)
	require.Equal(t, constant.PortPoolItemStatusReady, status.Status)
}

type unavailablePoolTarget struct {
	client.Client
}

// List simulates a failed Listener lookup for the second NLB.
func (c unavailablePoolTarget) List(ctx context.Context, result runtime.Object, opts ...client.ListOption) error {
	var options client.ListOptions
	options.ApplyOptions(opts)
	if options.LabelSelector.Matches(labels.Set{
		netextv1.LabelKeyForLoadbalanceID: "nlb-b", netextv1.LabelKeyForPortPoolListener: netextv1.LabelValueTrue,
	}) {
		return errors.New("listener list unavailable")
	}
	return c.Client.List(ctx, result, opts...)
}

// TestAliyunPoolTargetLookupFailure checks that one unreadable NLB keeps the item unready.
func TestAliyunPoolTargetLookupFailure(t *testing.T) {
	item := slotItemSpec([]string{"nlb-a", "nlb-b"}, 102)
	h := slotHandler(nil, unavailablePoolTarget{Client: newPoolFake(t)})
	for p := item.StartPort; p < item.EndPort; p++ {
		li := h.generateListener("region", "nlb-a", constant.ProtocolTCP, item.ItemName, p, 0, nil)
		li.Status.ListenerID = "listener"
		li.Status.Status = netextv1.ListenerStatusSynced
		require.NoError(t, h.K8sClient.Create(context.Background(), li))
	}

	status, retry := h.reconcileAllSlots(item, &netextv1.PortPoolItemStatus{}, []*netextv1.IngressLoadBalancer{
		{Region: "region", LoadbalancerID: "nlb-a"},
		{Region: "region", LoadbalancerID: "nlb-b"},
	})
	require.True(t, retry)
	require.Equal(t, constant.PortPoolItemStatusNotReady, status.Status)
	require.Contains(t, status.Message, "lb nlb-b:")
	require.Contains(t, status.Message, "listener list unavailable")
}

// TestAliyunPoolCacheOnBindingError checks cache publication when binding synchronization fails.
func TestAliyunPoolCacheOnBindingError(t *testing.T) {
	pool := &netextv1.PortPool{
		ObjectMeta: metav1.ObjectMeta{Name: slotPool, Namespace: slotNS},
		Spec: netextv1.PortPoolSpec{
			PoolItems: []*netextv1.PortPoolItem{slotItemSpec([]string{"nlb-a"}, 103)},
		},
	}
	pool.Spec.PoolItems[0].Protocol = ""
	newItem := slotItemSpec([]string{"nlb-a"}, 201)
	newItem.ItemName = "new-item"
	newItem.StartPort = 200
	pool.Spec.PoolItems = append(pool.Spec.PoolItems, newItem)
	cache := portpoolcache.NewCache(constant.CloudAliyun)
	poolKey := common.GetNamespacedNameKey(slotPool, slotNS)
	item := &netextv1.PortPoolItemStatus{
		ItemName: slotItem, StartPort: 100, EndPort: 102, Protocol: []string{constant.ProtocolTCP, constant.ProtocolUDP},
		Status: constant.PortPoolItemStatusReady,
	}
	pending := &netextv1.PortPoolItemStatus{
		ItemName: "pending", StartPort: 300, EndPort: 302, Protocol: []string{constant.ProtocolTCP},
		Status: constant.PortPoolItemStatusReady,
	}
	removed := &netextv1.PortPoolItemStatus{
		ItemName: "removed", StartPort: 400, EndPort: 401, Protocol: []string{constant.ProtocolTCP},
		Status: constant.PortPoolItemStatusDeleting,
	}
	pool.Status.PoolItemStatuses = []*netextv1.PortPoolItemStatus{item, pending, removed}
	binding := &netextv1.PortBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: slotNS, Labels: map[string]string{
			utils.GenPortBindingLabel(slotPool, slotNS): pending.ItemName,
		}},
		Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{
			{PoolName: slotPool, PoolNamespace: slotNS, PoolItemName: slotItem},
			{PoolName: slotPool, PoolNamespace: slotNS, PoolItemName: pending.ItemName},
		}},
	}
	cli := &countedPoolBindings{Client: newPoolFake(t, pool, binding), updateErr: errors.New("binding update unavailable")}
	for _, status := range pool.Status.PoolItemStatuses {
		require.NoError(t, cache.AddPortPoolItem(poolKey, pool.GetAllocatePolicy(), status))
	}
	_, udp, err := cache.AllocatePortBinding(poolKey, constant.ProtocolUDP, slotItem)
	require.NoError(t, err)
	_, tcp, err := cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, pending.ItemName)
	require.NoError(t, err)
	h := newPortPoolHandler(slotNS, "region", constant.CloudAliyun, slotLB(t), cli, cache, nil, nil)

	retry, err := h.ensurePortPool(context.Background(), pool)
	require.True(t, retry)
	require.ErrorContains(t, err, "binding update unavailable")
	cachedItem := cache.GetPortPoolMap()[poolKey].ItemList[0]
	require.Equal(t, constant.PortPoolItemStatusNotReady, cachedItem.Status)
	require.Equal(t, uint32(103), cachedItem.ItemStatus.EndPort)
	_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, newItem.ItemName)
	require.NoError(t, err)
	udpPorts := cachedItem.PortListMap[constant.ProtocolUDP]
	require.Equal(t, 1, udpPorts.AllocatedPortNum)
	require.Equal(t, udp.StartPort, udpPorts.Ports[0].StartPort)
	require.True(t, udpPorts.Ports[0].Used)

	require.False(t, cache.IsItemExisted(poolKey, removed.ItemName))
	cachedPending := cache.GetPortPoolMap()[poolKey].ItemList[1]
	require.Equal(t, constant.PortPoolItemStatusDeleting, cachedPending.Status)
	_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, pending.ItemName)
	require.Error(t, err)
	tcpPorts := cachedPending.PortListMap[constant.ProtocolTCP]
	require.Equal(t, 1, tcpPorts.AllocatedPortNum)
	require.Equal(t, tcp.StartPort, tcpPorts.Ports[0].StartPort)
	require.True(t, tcpPorts.Ports[0].Used)
}

// TestAliyunPoolListenerSpecChange checks that a spec update keeps the existing Listener ID.
func TestAliyunPoolListenerSpecChange(t *testing.T) {
	ctx := context.Background()
	item := slotItemSpec([]string{"nlb-a"}, 101)
	h := slotHandler(nil, newPoolFake(t))
	li := h.generateListener("region", "nlb-a", constant.ProtocolTCP, item.ItemName, item.StartPort, 0, nil)
	li.Status.ListenerID = "listener"
	li.Status.Status = netextv1.ListenerStatusSynced
	li.Status.Msg = "old status message"
	require.NoError(t, h.K8sClient.Create(ctx, li))
	h.ListenerAttr = &netextv1.IngressListenerAttribute{LbPolicy: "LEAST_CONN"}

	require.NoError(t, h.ensureListeners("region", "nlb-a", item))
	var updated netextv1.Listener
	require.NoError(t, h.K8sClient.Get(ctx, types.NamespacedName{Namespace: li.Namespace, Name: li.Name}, &updated))
	require.Equal(t, h.ListenerAttr, updated.Spec.ListenerAttribute)
	require.Equal(t, "listener", updated.Status.ListenerID)
	require.Equal(t, netextv1.ListenerStatusNotSynced, updated.Status.Status)
	require.Empty(t, updated.Status.Msg)
}

// TestAliyunPoolListenerOwnership covers conflicting, deleting, and repairable Listeners.
func TestAliyunPoolListenerOwnership(t *testing.T) {
	item := slotItemSpec([]string{"nlb-a"}, 101)
	itemLabel := common.GetPortPoolListenerLabelKey(slotPool, item.ItemName)
	otherLabel := common.GetPortPoolListenerLabelKey(slotPool, "old-item")
	for _, tc := range []struct {
		name   string
		change func(*netextv1.Listener)
		msg    string
		ready  bool
	}{
		{name: "other item", change: func(li *netextv1.Listener) {
			delete(li.Labels, itemLabel)
			li.Labels[otherLabel] = netextv1.LabelValueForPortPoolItemName
		}, msg: "owned by another item"},
		{name: "both items", change: func(li *netextv1.Listener) {
			li.Labels[otherLabel] = netextv1.LabelValueForPortPoolItemName
		}, msg: "owned by another item"},
		{name: "deleting", change: func(li *netextv1.Listener) {
			now := metav1.Now()
			li.DeletionTimestamp = &now
		}, msg: "is being deleted"},
		{name: "foreign owner name", change: func(li *netextv1.Listener) {
			li.Labels[netextv1.LabelKeyForOwnerName] = "another-pool"
		}, msg: "owned by another resource"},
		{name: "foreign owner kind", change: func(li *netextv1.Listener) {
			li.Labels[netextv1.LabelKeyForOwnerKind] = constant.KindIngress
		}, msg: "owned by another resource"},
		{name: "missing owner name", change: func(li *netextv1.Listener) {
			delete(li.Labels, netextv1.LabelKeyForOwnerName)
		}, msg: "owned by another resource"},
		{name: "missing item label", change: func(li *netextv1.Listener) {
			delete(li.Labels, itemLabel)
		}, ready: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := slotHandler(nil, nil)
			li := h.generateListener("region", "nlb-a", item.Protocol, item.ItemName, item.StartPort, 0, nil)
			li.Status.ListenerID = "listener"
			li.Status.Status = netextv1.ListenerStatusSynced
			tc.change(li)
			h.K8sClient = newPoolFake(t, li.DeepCopy())
			h.ListenerAttr = &netextv1.IngressListenerAttribute{LbPolicy: "LEAST_CONN"}

			err := h.ensureListeners("region", "nlb-a", item)
			if tc.ready {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.msg)
			}

			var found netextv1.Listener
			key := types.NamespacedName{Namespace: li.Namespace, Name: li.Name}
			require.NoError(t, h.K8sClient.Get(context.Background(), key, &found))
			if tc.ready {
				li.Labels[itemLabel] = netextv1.LabelValueForPortPoolItemName
				li.Spec.ListenerAttribute = h.ListenerAttr
				li.Status.Status = netextv1.ListenerStatusNotSynced
			}
			require.Equal(t, li.Labels, found.Labels)
			require.Equal(t, li.Status, found.Status)
			require.Equal(t, li.Spec, found.Spec)
		})
	}
}

func slotLB(t *testing.T) cloud.LoadBalance {
	t.Helper()
	lb := mock.NewMockLoadBalance(gomock.NewController(t))
	lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
	lb.EXPECT().DescribeLoadBalancer("region", "nlb-a", "", constant.ProtocolLayerTransport).
		Return(&cloud.LoadBalanceObject{LbID: "nlb-a", Region: "region", Name: "nlb-a"}, nil).AnyTimes()
	return lb
}
