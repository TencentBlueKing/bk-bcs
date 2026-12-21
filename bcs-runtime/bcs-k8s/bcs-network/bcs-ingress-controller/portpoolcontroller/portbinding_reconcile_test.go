/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" basis, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

package portpoolcontroller

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type blockedPoolList struct {
	client.Client
	target  string
	calls   []string
	started chan context.Context
	release chan struct{}
}

// List blocks the selected startup request until its context is canceled or the test releases it.
func (c *blockedPoolList) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	kind := fmt.Sprintf("%T", list)
	c.calls = append(c.calls, kind)
	if kind == c.target {
		c.started <- ctx
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.release:
			return fmt.Errorf("released without cancellation")
		}
	}
	return c.Client.List(ctx, list, opts...)
}

func TestPoolRecoveryListCancel(t *testing.T) {
	kinds := []string{"*v1.PortPoolList", "*v1.PortBindingList", "*v1.PodList", "*v1.NodeList"}
	for i, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			k8s := &blockedPoolList{Client: newPoolFake(t), target: kind,
				started: make(chan context.Context, 1), release: make(chan struct{})}
			defer close(k8s.release)
			r := NewPortPoolReconciler(ctx, &option.ControllerOption{}, nil, k8s, nil,
				portpoolcache.NewCache(constant.CloudIBM), nil, nil)
			type outcome struct {
				result ctrl.Result
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				res, err := r.Reconcile(ctrl.Request{NamespacedName: client.ObjectKey{Name: "missing", Namespace: "pools"}})
				done <- outcome{res, err}
			}()

			select {
			case requestCtx := <-k8s.started:
				cancel()
				require.ErrorIs(t, requestCtx.Err(), context.Canceled)
			case <-time.After(2 * time.Second):
				t.Fatal("startup List did not start")
			}
			select {
			case got := <-done:
				require.ErrorIs(t, got.err, context.Canceled)
				require.Equal(t, ctrl.Result{}, got.result)
			case <-time.After(2 * time.Second):
				t.Fatal("startup List did not stop on cancellation")
			}
			require.Equal(t, kinds[:i+1], k8s.calls)
			require.False(t, r.isCacheSync)

			r.ctx, r.k8sClient = context.Background(), k8s.Client
			got, err := r.Reconcile(ctrl.Request{NamespacedName: client.ObjectKey{Name: "missing", Namespace: "pools"}})
			require.NoError(t, err)
			require.Equal(t, ctrl.Result{}, got)
			require.True(t, r.isCacheSync)
		})
	}
}

type countedPoolBindings struct {
	client.Client
	lists     int
	updates   []string
	listErr   error
	updateErr error
}

// List counts the binding queries and can fail the read.
func (c *countedPoolBindings) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	if _, ok := list.(*netextv1.PortBindingList); ok {
		c.lists++
		if c.listErr != nil {
			return c.listErr
		}
	}
	return c.Client.List(ctx, list, opts...)
}

// Update records the binding update order and can fail the write.
func (c *countedPoolBindings) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	c.updates = append(c.updates, obj.(*netextv1.PortBinding).Name)
	if c.updateErr != nil {
		return c.updateErr
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestPoolBindingListByPool(t *testing.T) {
	ctx := context.Background()
	pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "pools"}}
	key := utils.GenPortBindingLabel(pool.Name, pool.Namespace)
	pool.Spec.PoolItems = []*netextv1.PortPoolItem{
		{ItemName: "first", External: "first value"},
		{ItemName: "second", External: "second value"},
		{ItemName: "first", External: "last value"},
	}
	pool.Status.PoolItemStatuses = []*netextv1.PortPoolItemStatus{{ItemName: "second"}, {ItemName: "first"}}
	newBinding := func(name, label, item, poolNS string) *netextv1.PortBinding {
		b := &netextv1.PortBinding{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "workloads"},
			Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{{
				PoolName: "pool", PoolNamespace: poolNS, PoolItemName: item,
			}}},
		}
		if label != "" {
			b.Labels = map[string]string{key: label}
		}
		return b
	}
	first := newBinding("first", "first", "first", pool.Namespace)
	first.Spec.PortBindingList = append(first.Spec.PortBindingList, &netextv1.PortBindingItem{
		PoolName: pool.Name, PoolNamespace: pool.Namespace, PoolItemName: "second",
	})
	second := newBinding("second", "second", "second", pool.Namespace)
	wrongPool := newBinding("wrong-pool", "first", "first", "other-pools")
	wrongLabel := newBinding("wrong-label", "obsolete", "first", pool.Namespace)
	noLabel := newBinding("no-label", "", "first", pool.Namespace)
	k8s := &countedPoolBindings{Client: newPoolFake(t, first, second, wrongPool, wrongLabel, noLabel)}
	h := &PortPoolHandler{k8sClient: k8s}
	require.NoError(t, h.ensurePortBinding(context.Background(), pool))
	require.ElementsMatch(t, []string{"first", "second", "wrong-label"}, k8s.updates)

	want := map[string][]string{
		first.Name: {"last value", "second value"}, second.Name: {"second value"},
		wrongPool.Name: {""}, wrongLabel.Name: {"last value"}, noLabel.Name: {""},
	}
	for name, external := range want {
		stored := &netextv1.PortBinding{}
		require.NoError(t, k8s.Get(ctx, client.ObjectKey{Name: name, Namespace: "workloads"}, stored))
		require.Len(t, stored.Spec.PortBindingList, len(external))
		for i := range external {
			require.Equal(t, external[i], stored.Spec.PortBindingList[i].External)
		}
	}
	require.Equal(t, 1, k8s.lists)
}

// TestBindingUpdatesBothItems verifies that settings reach both items in a shared binding.
func TestBindingUpdatesBothItems(t *testing.T) {
	ctx := context.Background()
	pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "pools"}}
	pool.Spec.PoolItems = []*netextv1.PortPoolItem{
		{ItemName: "first", LoadBalancerIDs: []string{"region:lb-one", "region:lb-two"}},
		{ItemName: "second", LoadBalancerIDs: []string{"region:lb-one"}},
	}
	firstTargets := []*netextv1.IngressLoadBalancer{{LoadbalancerID: "lb-one"}, {LoadbalancerID: "lb-two"}}
	secondTargets := firstTargets[:1]
	pool.Status.PoolItemStatuses = []*netextv1.PortPoolItemStatus{
		{ItemName: "first", PoolItemLoadBalancers: firstTargets},
		{ItemName: "second", PoolItemLoadBalancers: secondTargets},
	}
	labelKey := utils.GenPortBindingLabel(pool.Name, pool.Namespace)
	binding := &netextv1.PortBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: "workloads", Labels: map[string]string{labelKey: "second"}},
		Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{
			{PoolName: pool.Name, PoolNamespace: pool.Namespace, PoolItemName: "first",
				LoadBalancerIDs: []string{"region:lb-one"}, PoolItemLoadBalancers: secondTargets},
			{PoolName: pool.Name, PoolNamespace: pool.Namespace, PoolItemName: "second",
				LoadBalancerIDs: []string{"region:lb-one", "region:lb-two"}, PoolItemLoadBalancers: firstTargets},
			{PoolName: pool.Name, PoolNamespace: "other-pools", PoolItemName: "first", External: "keep"},
			{PoolName: "other-pool", PoolNamespace: pool.Namespace, PoolItemName: "first", External: "keep"},
			{PoolName: pool.Name, PoolNamespace: pool.Namespace, PoolItemName: "other-item", External: "keep"},
		}},
	}
	want := binding.DeepCopy().Spec.PortBindingList
	want[0].LoadBalancerIDs, want[0].PoolItemLoadBalancers = pool.Spec.PoolItems[0].LoadBalancerIDs, firstTargets
	want[1].LoadBalancerIDs, want[1].PoolItemLoadBalancers = pool.Spec.PoolItems[1].LoadBalancerIDs, secondTargets
	k8s := &countedPoolBindings{Client: newPoolFake(t, binding)}
	h := &PortPoolHandler{cloud: constant.CloudAliyun, k8sClient: k8s}

	require.NoError(t, h.ensurePortBinding(ctx, pool))
	stored := &netextv1.PortBinding{}
	require.NoError(t, k8s.Get(ctx, client.ObjectKey{Namespace: binding.Namespace, Name: binding.Name}, stored))
	require.Equal(t, want, stored.Spec.PortBindingList)
	require.Equal(t, 1, k8s.lists)
	require.NoError(t, h.ensurePortBinding(ctx, pool))
	require.Equal(t, []string{binding.Name}, k8s.updates)
}

func TestPoolBindingErrors(t *testing.T) {
	pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "pools"}}
	pool.Spec.PoolItems = []*netextv1.PortPoolItem{{ItemName: "item", External: "new"}}
	pool.Status.PoolItemStatuses = []*netextv1.PortPoolItemStatus{{ItemName: "item"}}
	labelKey := utils.GenPortBindingLabel(pool.Name, pool.Namespace)
	binding := &netextv1.PortBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: "workloads", Labels: map[string]string{labelKey: "item"}},
		Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{{
			PoolName: pool.Name, PoolNamespace: pool.Namespace, PoolItemName: "item",
		}}},
	}
	temporary := fmt.Errorf("temporary client error")
	notFound := apierrors.NewNotFound(schema.GroupResource{Resource: "portbindings"}, binding.Name)
	for _, tc := range []struct {
		name               string
		listErr, updateErr error
		wantUpdates        int
	}{
		{name: "List error", listErr: temporary},
		{name: "Update not found", updateErr: notFound, wantUpdates: 1},
		{name: "Update error", updateErr: temporary, wantUpdates: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k8s := &countedPoolBindings{Client: newPoolFake(t, binding), listErr: tc.listErr, updateErr: tc.updateErr}
			h := &PortPoolHandler{k8sClient: k8s}
			wantErr := tc.listErr
			if wantErr == nil {
				wantErr = tc.updateErr
			}
			require.ErrorIs(t, h.ensurePortBinding(context.Background(), pool), wantErr)
			require.Equal(t, 1, k8s.lists)
			require.Len(t, k8s.updates, tc.wantUpdates)
			k8s.listErr, k8s.updateErr = nil, nil
			require.NoError(t, h.ensurePortBinding(context.Background(), pool))
			require.Len(t, k8s.updates, tc.wantUpdates+1)
		})
	}
}

func TestPoolReconcileBindingListByPool(t *testing.T) {
	const region, lbID = "region", "lb-id"
	ctx := context.Background()
	pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "pools",
		Finalizers: []string{constant.FinalizerNameBcsIngressController}}}
	objects := []runtime.Object{pool}
	listenerHandler := &PortPoolItemHandler{PortPoolName: pool.Name, Namespace: pool.Namespace}
	labelKey := utils.GenPortBindingLabel(pool.Name, pool.Namespace)
	for i, name := range []string{"first", "second"} {
		port := uint32(38080 + i)
		pool.Spec.PoolItems = append(pool.Spec.PoolItems, &netextv1.PortPoolItem{
			ItemName: name, LoadBalancerIDs: []string{region + ":" + lbID}, Protocol: constant.ProtocolTCP,
			StartPort: port, EndPort: port + 1, External: name,
		})
		listener := listenerHandler.generateListener(region, lbID, constant.ProtocolTCP, name, port, 0, nil)
		listener.Status.ListenerID = name
		listener.Status.Status = netextv1.ListenerStatusSynced
		binding := &netextv1.PortBinding{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "workloads", Labels: map[string]string{labelKey: name}},
			Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{{
				PoolName: pool.Name, PoolNamespace: pool.Namespace, PoolItemName: name, Protocol: constant.ProtocolTCP, StartPort: int(port),
			}}},
		}
		objects = append(objects, listener, binding)
	}
	k8s := &countedPoolBindings{Client: newPoolFake(t, objects...)}
	lbCache := gocache.New(gocache.NoExpiration, 0)
	lbCache.SetDefault(region+":"+lbID, &cloud.LoadBalanceObject{LbID: lbID, Region: region})
	options := &option.ControllerOption{Cloud: constant.CloudTencent, Region: region}
	r := NewPortPoolReconciler(ctx, options, nil, k8s, nil, portpoolcache.NewCache(options.Cloud), lbCache, nil)
	req := ctrl.Request{NamespacedName: client.ObjectKey{Namespace: pool.Namespace, Name: pool.Name}}

	for pass := 1; pass <= 2; pass++ {
		got, err := r.Reconcile(req)
		require.NoError(t, err)
		require.Equal(t, ctrl.Result{Requeue: true, RequeueAfter: 20 * time.Minute}, got)
		require.ElementsMatch(t, []string{"first", "second"}, k8s.updates)
		// The first pass also reads all bindings once to rebuild allocation state.
		require.Equal(t, 1+pass, k8s.lists)
	}
}
