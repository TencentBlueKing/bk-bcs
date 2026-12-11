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
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	_ "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	slotNS   = "ns"
	slotPool = "pool"
	slotItem = "item"
)

func slotClient(t *testing.T, objs ...runtime.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := netextv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return k8sfake.NewFakeClientWithScheme(scheme, objs...)
}

func slotHandler(lb cloud.LoadBalance, cli client.Client) *PortPoolItemHandler {
	return &PortPoolItemHandler{
		PortPoolName:     slotPool,
		Namespace:        slotNS,
		DefaultRegion:    "region",
		requireSlotReady: true,
		LbClient:         lb,
		K8sClient:        cli,
		lbIDCache:        gocache.New(gocache.NoExpiration, 0),
		lbNameCache:      gocache.New(gocache.NoExpiration, 0),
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
	h := slotHandler(slotLB(t), slotClient(t))
	slots, err := h.ensureTrackedListeners("region", "nlb-a", item)
	if err != nil || len(slots) != 2 {
		t.Fatalf("new slots = %+v, err %v", slots, err)
	}
	listeners, err := h.getLBListenerList("nlb-a")
	if err != nil || len(listeners.Items) != 2 {
		t.Fatalf("listeners = %d, err %v", len(listeners.Items), err)
	}
	for _, slot := range slots {
		if slot.ready || slot.startPort != 100 || slot.endPort != 102 {
			t.Fatalf("new slot = %+v", slot)
		}
	}
	for i := range listeners.Items {
		listener := &listeners.Items[i]
		if listener.Spec.Port != 100 || listener.Spec.EndPort != 102 ||
			listener.Labels[common.GetPortPoolListenerLabelKey(slotPool, slotItem)] != netextv1.LabelValueForPortPoolItemName {
			t.Fatalf("listener has wrong port range or owner: %+v", listener)
		}
		if listener.Spec.Protocol == constant.ProtocolTCP {
			listener.Status.ListenerID = "tcp-100,tcp-101,tcp-102"
			listener.Status.Status = netextv1.ListenerStatusSynced
			if err := h.K8sClient.Update(context.Background(), listener); err != nil {
				t.Fatal(err)
			}
		}
	}
	slots, err = h.ensureTrackedListeners("region", "nlb-a", item)
	if err != nil || len(slots) != 2 {
		t.Fatalf("updated slots = %+v, err %v", slots, err)
	}
	for _, slot := range slots {
		if slot.ready != (slot.protocol == constant.ProtocolTCP) {
			t.Errorf("unexpected readiness: %+v", slot)
		}
	}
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

// TestAliyunPoolTargetLookupFailure checks that an unreadable NLB closes every slot.
func TestAliyunPoolTargetLookupFailure(t *testing.T) {
	item := slotItemSpec([]string{"nlb-a", "nlb-b"}, 102)
	h := slotHandler(nil, unavailablePoolTarget{Client: slotClient(t)})
	for p := item.StartPort; p < item.EndPort; p++ {
		li := h.generateListener("region", "nlb-a", constant.ProtocolTCP, item.ItemName, p, 0, nil)
		li.Status.ListenerID = "listener"
		li.Status.Status = netextv1.ListenerStatusSynced
		require.NoError(t, h.K8sClient.Create(context.Background(), li))
	}

	status, retry := h.reconcileTrackedItem(item, &netextv1.PortPoolItemStatus{}, []*netextv1.IngressLoadBalancer{
		{Region: "region", LoadbalancerID: "nlb-a"},
		{Region: "region", LoadbalancerID: "nlb-b"},
	})
	require.True(t, retry)
	require.Equal(t, constant.PortPoolItemStatusNotReady, status.Status)
	require.Contains(t, status.Message, "lb nlb-b:")
	require.Contains(t, status.Message, "listener list unavailable")
	require.Equal(t, newUnreadySlots(item), h.slotNotes[item.ItemName])
}

// TestAliyunPoolCacheOnBindingError checks that stale readiness is withdrawn when binding synchronization fails.
func TestAliyunPoolCacheOnBindingError(t *testing.T) {
	pool := &netextv1.PortPool{
		ObjectMeta: metav1.ObjectMeta{Name: slotPool, Namespace: slotNS},
		Spec: netextv1.PortPoolSpec{
			PoolItems: []*netextv1.PortPoolItem{slotItemSpec([]string{"nlb-a"}, 102)},
		},
	}
	cache := portpoolcache.NewCache(constant.CloudAliyun)
	cache.RequireExplicitSlotReady()
	poolKey := common.GetNamespacedNameKey(slotPool, slotNS)
	item := &netextv1.PortPoolItemStatus{
		ItemName: slotItem, StartPort: 100, EndPort: 102, Protocol: []string{constant.ProtocolTCP, constant.ProtocolUDP},
		Status: constant.PortPoolItemStatusReady,
	}
	pool.Status.PoolItemStatuses = []*netextv1.PortPoolItemStatus{item}
	cli := &countedPoolBindings{Client: slotClient(t, pool), listErr: errors.New("binding list unavailable")}
	require.NoError(t, cache.AddPortPoolItem(poolKey, pool.GetAllocatePolicy(), item))
	cache.SetSlotReady(poolKey, slotItem, constant.ProtocolTCP, 100, 0, true)
	cache.SetSlotReady(poolKey, slotItem, constant.ProtocolUDP, 100, 0, true)
	cache.SetSlotReady(poolKey, slotItem, constant.ProtocolUDP, 101, 0, true)
	_, udp, err := cache.AllocatePortBinding(poolKey, constant.ProtocolUDP, slotItem)
	require.NoError(t, err)
	h := newPortPoolHandler(slotNS, "region", constant.CloudAliyun, slotLB(t), cli, cache, nil, nil)

	retry, err := h.ensurePortPool(context.Background(), pool)
	require.True(t, retry)
	require.ErrorContains(t, err, "binding list unavailable")
	_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, slotItem)
	require.Error(t, err)
	_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolUDP, slotItem)
	require.Error(t, err)
	udpPorts := cache.GetPortPoolMap()[poolKey].ItemList[0].PortListMap[constant.ProtocolUDP]
	require.Equal(t, 1, udpPorts.AllocatedPortNum)
	require.Equal(t, udp.StartPort, udpPorts.Ports[0].StartPort)
	require.True(t, udpPorts.Ports[0].Used)
	require.False(t, udpPorts.Ports[0].Ready)
}

// TestAliyunPoolSlotSpecChange checks readiness before and after a Listener is synced again.
func TestAliyunPoolSlotSpecChange(t *testing.T) {
	ctx := context.Background()
	item := slotItemSpec([]string{"nlb-a"}, 101)
	h := slotHandler(nil, slotClient(t))
	li := h.generateListener("region", "nlb-a", constant.ProtocolTCP, item.ItemName, item.StartPort, 0, nil)
	li.Status.ListenerID = "listener"
	li.Status.Status = netextv1.ListenerStatusSynced
	require.NoError(t, h.K8sClient.Create(ctx, li))
	h.ListenerAttr = &netextv1.IngressListenerAttribute{LbPolicy: "LEAST_CONN"}

	slots, err := h.ensureTrackedListeners("region", "nlb-a", item)
	require.NoError(t, err)
	require.Equal(t, newUnreadySlots(item), slots)
	require.NoError(t, h.K8sClient.Get(ctx, types.NamespacedName{Namespace: li.Namespace, Name: li.Name}, li))
	require.Equal(t, h.ListenerAttr, li.Spec.ListenerAttribute)
	require.Equal(t, netextv1.ListenerStatusNotSynced, li.Status.Status)

	li.Status.Status = netextv1.ListenerStatusSynced
	require.NoError(t, h.K8sClient.Update(ctx, li))
	slots, err = h.ensureTrackedListeners("region", "nlb-a", item)
	require.NoError(t, err)
	require.True(t, slots[0].ready)
}

func slotLB(t *testing.T) cloud.LoadBalance {
	t.Helper()
	lb := mock.NewMockLoadBalance(gomock.NewController(t))
	lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
	lb.EXPECT().DescribeLoadBalancer("region", "nlb-a", "", constant.ProtocolLayerTransport).
		Return(&cloud.LoadBalanceObject{LbID: "nlb-a", Region: "region", Name: "nlb-a"}, nil).AnyTimes()
	return lb
}
