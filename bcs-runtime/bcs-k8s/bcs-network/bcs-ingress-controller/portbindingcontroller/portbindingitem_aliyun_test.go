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

package portbindingcontroller

import (
	"context"
	"testing"
	"time"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	k8scorev1 "k8s.io/api/core/v1"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	_ "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	ingresscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
)

const (
	testPoolName = "pool"
	testPoolNS   = "ns"
	testItemName = "item"
	testProto    = "TCP"
	heldPort     = 8000
)

func testItem() *networkextensionv1.PortBindingItem {
	return &networkextensionv1.PortBindingItem{
		PoolName:      testPoolName,
		PoolNamespace: testPoolNS,
		PoolItemName:  testItemName,
		Protocol:      testProto,
		StartPort:     heldPort,
		EndPort:       0,
		PoolItemLoadBalancers: []*networkextensionv1.IngressLoadBalancer{{
			LoadbalancerID: "lb-1",
		}},
	}
}

func segmentItem() *networkextensionv1.PortBindingItem {
	item := testItem()
	item.EndPort = item.StartPort + 2
	item.RsStartPort = 9000
	return item
}

func listenerFor(item *networkextensionv1.PortBindingItem, lbID string, synced, withBackend bool,
	msg string) *networkextensionv1.Listener {
	name := ingresscommon.GetListenerNameWithProtocol(lbID, item.Protocol, item.StartPort, item.EndPort)
	status := networkextensionv1.ListenerStatusNotSynced
	if synced {
		status = networkextensionv1.ListenerStatusSynced
	}
	var targetGroup *networkextensionv1.ListenerTargetGroup
	if withBackend {
		targetGroup = &networkextensionv1.ListenerTargetGroup{
			TargetGroupProtocol: item.Protocol,
			Backends: []networkextensionv1.ListenerBackend{{
				IP:     "10.0.0.8",
				Port:   8080,
				Weight: 10,
			}},
		}
	}
	return &networkextensionv1.Listener{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name:      name,
			Namespace: item.PoolNamespace,
			Labels: map[string]string{
				networkextensionv1.LabelKeyForSourceNamespace: "ns",
				networkextensionv1.LabelKeyForSourceName:      "pb",
			},
		},
		Spec: networkextensionv1.ListenerSpec{
			LoadbalancerID: lbID,
			Protocol:       item.Protocol,
			Port:           item.StartPort,
			TargetGroup:    targetGroup,
		},
		Status: networkextensionv1.ListenerStatus{Status: status, Msg: msg},
	}
}

func testClient(t *testing.T, objs ...runtime.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := networkextensionv1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	if err := k8scorev1.AddToScheme(scheme); err != nil {
		t.Fatalf("core scheme: %v", err)
	}
	return k8sfake.NewFakeClientWithScheme(scheme, objs...)
}

func testBinding(item *networkextensionv1.PortBindingItem, annotations map[string]string) *networkextensionv1.PortBinding {
	deletedAt := k8smetav1.NewTime(time.Now())
	return &networkextensionv1.PortBinding{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name:              "pb",
			Namespace:         "ns",
			Annotations:       annotations,
			Finalizers:        []string{constant.FinalizerNameBcsIngressController},
			DeletionTimestamp: &deletedAt,
		},
		Spec: networkextensionv1.PortBindingSpec{
			PortBindingList: []*networkextensionv1.PortBindingItem{item},
		},
		Status: networkextensionv1.PortBindingStatus{
			Status:          constant.PortBindingStatusNotReady,
			UpdateTime:      time.Now().Add(-time.Hour).Format(time.RFC3339Nano),
			PortBindingType: networkextensionv1.PortBindingTypePod,
		},
	}
}

func testCache(t *testing.T, item *networkextensionv1.PortBindingItem) *portpoolcache.Cache {
	t.Helper()
	cache := portpoolcache.NewCache(constant.CloudAliyun)
	poolKey := ingresscommon.GetNamespacedNameKey(item.PoolName, item.PoolNamespace)
	endPort, segmentLength := item.StartPort+2, 1
	if item.EndPort > 0 {
		segmentLength = item.EndPort - item.StartPort + 1
		endPort = item.EndPort + segmentLength + 1
	}
	err := cache.AddPortPoolItem(poolKey, "", &networkextensionv1.PortPoolItemStatus{
		ItemName:      item.PoolItemName,
		StartPort:     uint32(item.StartPort),
		EndPort:       uint32(endPort),
		SegmentLength: uint32(segmentLength),
		Protocol:      []string{item.Protocol},
	})
	if err != nil {
		t.Fatalf("add pool item: %v", err)
	}
	cache.SetPortBindingUsed(item, networkextensionv1.PortBindingTypePod, "ns", "pb")
	return cache
}

func tcpAllocated(cache *portpoolcache.Cache, item *networkextensionv1.PortBindingItem) int {
	poolKey := ingresscommon.GetNamespacedNameKey(item.PoolName, item.PoolNamespace)
	pool := cache.GetPortPoolMap()[poolKey]
	if pool == nil {
		return -1
	}
	for _, poolItem := range pool.ItemList {
		if poolItem.GetKey() != item.GetKey() {
			continue
		}
		list := poolItem.PortListMap[item.Protocol]
		if list == nil {
			return -1
		}
		return list.GetAllocatedPortNum()
	}
	return -1
}

func testReconciler(cli client.Client, cache *portpoolcache.Cache) *PortBindingReconciler {
	return NewPortBindingReconciler(context.Background(), cli, cache, nil, nil,
		&option.ControllerOption{Cloud: constant.CloudAliyun, PortBindingCheckInterval: time.Second})
}

func mustClean(t *testing.T, reconciler *PortBindingReconciler, pb *networkextensionv1.PortBinding) {
	t.Helper()
	if _, err := reconciler.cleanPortBinding(pb); err != nil {
		t.Fatalf("clean: %v", err)
	}
}

func assertNextPort(t *testing.T, cache *portpoolcache.Cache, item *networkextensionv1.PortBindingItem, wantHeld bool) {
	t.Helper()
	poolKey := ingresscommon.GetNamespacedNameKey(item.PoolName, item.PoolNamespace)
	_, got, err := cache.AllocatePortBinding(poolKey, item.Protocol, item.PoolItemName)
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if wantHeld && got.StartPort != item.StartPort {
		t.Fatalf("allocated port %d, want held port %d", got.StartPort, item.StartPort)
	}
	if !wantHeld && got.StartPort == item.StartPort {
		t.Fatalf("new allocation obtained held port %d", item.StartPort)
	}
}

func TestNoReleaseBeforeConfirmed(t *testing.T) {
	item := segmentItem()
	li := listenerFor(item, "lb-1", true, true, "")
	pb := testBinding(item, nil)
	cli := testClient(t, pb, li)
	cache := testCache(t, item)
	reconciler := testReconciler(cli, cache)
	before := tcpAllocated(cache, item)
	mustClean(t, reconciler, pb)
	mustClean(t, reconciler, pb)
	if pb.Status.Status == constant.PortBindingStatusCleaned {
		t.Fatal("binding cleaned before listener sync")
	}
	if got := tcpAllocated(cache, item); before-got != 0 {
		t.Fatalf("release count %d", before-got)
	}
	assertNextPort(t, cache, item, false)
}

// TestBindAfterListenerReplacement verifies an existing binding keeps retrying through Listener replacement.
func TestBindAfterListenerReplacement(t *testing.T) {
	ctx := context.Background()
	item := testItem()
	item.RsStartPort = 8080
	item.PoolItemLoadBalancers = append(item.PoolItemLoadBalancers,
		&networkextensionv1.IngressLoadBalancer{LoadbalancerID: "lb-2"})
	binding := testBinding(item, nil)
	binding.DeletionTimestamp = nil
	binding.Status.Status = constant.PortBindingStatusReady
	binding.Status.PortBindingStatusList = []*networkextensionv1.PortBindingStatusItem{{
		PoolName: item.PoolName, PoolNamespace: item.PoolNamespace, PoolItemName: item.PoolItemName,
		StartPort: item.StartPort, Status: constant.PortBindingItemStatusReady,
	}}
	first := listenerFor(item, "lb-1", true, true, "")
	deleting := listenerFor(item, "lb-2", true, true, "")
	now := k8smetav1.Now()
	deleting.DeletionTimestamp = &now
	deleting.Finalizers = []string{constant.FinalizerNameBcsIngressController}
	pod := &k8scorev1.Pod{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name: binding.Name, Namespace: binding.Namespace,
			Annotations: map[string]string{constant.AnnotationForPortPool: item.PoolName},
		},
		Status: k8scorev1.PodStatus{PodIP: first.Spec.TargetGroup.Backends[0].IP},
	}
	pool := &networkextensionv1.PortPool{ObjectMeta: k8smetav1.ObjectMeta{Name: item.PoolName, Namespace: item.PoolNamespace}}
	cli := testClient(t, pool, binding, pod, first, deleting)
	reconciler := testReconciler(cli, testCache(t, item))
	req := ctrl.Request{NamespacedName: client.ObjectKey{Namespace: binding.Namespace, Name: binding.Name}}
	listenerKey := client.ObjectKey{Namespace: deleting.Namespace, Name: deleting.Name}

	result, err := reconciler.Reconcile(req)
	require.NoError(t, err)
	require.True(t, result.Requeue)
	require.NoError(t, cli.Get(ctx, req.NamespacedName, binding))
	require.Equal(t, constant.PortBindingItemStatusNotReady, binding.Status.PortBindingStatusList[0].Status)
	stored := &networkextensionv1.Listener{}
	require.NoError(t, cli.Get(ctx, listenerKey, stored))
	require.Equal(t, deleting.Spec, stored.Spec)
	require.Equal(t, deleting.Status, stored.Status)

	// The replacement can sync its empty target before the binding reattaches its backend.
	require.NoError(t, cli.Delete(ctx, stored))
	replacement := listenerFor(item, "lb-2", true, false, "")
	replacement.Labels = nil
	require.NoError(t, cli.Create(ctx, replacement))
	result, err = reconciler.Reconcile(req)
	require.NoError(t, err)
	require.True(t, result.Requeue)
	require.NoError(t, cli.Get(ctx, listenerKey, replacement))
	require.Equal(t, first.Spec.TargetGroup, replacement.Spec.TargetGroup)
	require.Equal(t, networkextensionv1.ListenerStatusNotSynced, replacement.Status.Status)
	require.Equal(t, binding.Name, replacement.Labels[networkextensionv1.LabelKeyForSourceName])

	replacement.Status.Status = networkextensionv1.ListenerStatusSynced
	require.NoError(t, cli.Update(ctx, replacement))
	result, err = reconciler.Reconcile(req)
	require.NoError(t, err)
	require.False(t, result.Requeue)
	require.NoError(t, cli.Get(ctx, req.NamespacedName, binding))
	require.Equal(t, constant.PortBindingItemStatusReady, binding.Status.PortBindingStatusList[0].Status)
}
