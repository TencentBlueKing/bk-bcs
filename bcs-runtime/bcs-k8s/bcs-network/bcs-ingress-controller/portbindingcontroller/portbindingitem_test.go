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

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	netext "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestItemKeepsOtherItemBackend verifies that reusing a port cannot change its existing Listener backend.
func TestItemKeepsOtherItemBackend(t *testing.T) {
	owner := testItem()
	owner.PoolItemName = "old-item"
	listener := listenerFor(owner, owner.PoolItemLoadBalancers[0].LoadbalancerID, true, true, "")
	listener.Labels[netext.LabelKeyForOwnerKind] = constant.KindPortPool
	listener.Labels[netext.LabelKeyForOwnerName] = owner.PoolName
	listener.Labels[common.GetPortPoolListenerLabelKey(owner.PoolName, owner.PoolItemName)] = netext.LabelValueForPortPoolItemName
	listener.Labels[netext.LabelKeyForSourceName] = "old-binding"
	pool := &netext.PortPool{ObjectMeta: metav1.ObjectMeta{Name: owner.PoolName, Namespace: owner.PoolNamespace}}
	ctx := context.Background()
	cli := testClient(t, pool, listener)
	handler := newPortBindingItemHandler(ctx, cli)
	key := client.ObjectKey{Namespace: listener.Namespace, Name: listener.Name}
	stored := &netext.Listener{}
	item := testItem()
	target := listener.Spec.TargetGroup.DeepCopy()
	target.Backends[0].IP = "198.18.10.1"

	status := handler.ensureItem(testBinding(item, nil), target, item, &netext.PortBindingStatusItem{}, true)
	require.Equal(t, constant.PortBindingItemStatusInitializing, status.Status)
	require.NoError(t, cli.Get(ctx, key, stored))
	require.Equal(t, listener.Spec.TargetGroup, stored.Spec.TargetGroup)
	require.Equal(t, listener.Labels, stored.Labels)

	status = handler.deleteItem(constant.CloudAliyun, item, status)
	require.Equal(t, constant.PortBindingItemStatusCleaned, status.Status)
	require.NoError(t, cli.Get(ctx, key, stored))
	require.Equal(t, listener.Spec.TargetGroup, stored.Spec.TargetGroup)
	require.Equal(t, listener.Labels, stored.Labels)
}

type cancelItemClient struct {
	client.Client
	cancel      context.CancelFunc
	cancelGet   int
	cancelWrite bool
	gets        int
	writes      int
	requestErr  error
}

// Get cancels the selected Listener read at the client boundary.
func (c *cancelItemClient) Get(ctx context.Context, key client.ObjectKey, obj runtime.Object) error {
	if _, ok := obj.(*netext.Listener); ok {
		c.gets++
		if c.gets == c.cancelGet {
			c.cancel()
			c.requestErr = ctx.Err()
			if c.requestErr != nil {
				return c.requestErr
			}
		}
	}
	return c.Client.Get(ctx, key, obj)
}

// Update cancels the selected Listener write before storing the object.
func (c *cancelItemClient) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*netext.Listener); ok {
		c.writes++
		if c.cancelWrite {
			c.cancel()
			c.requestErr = ctx.Err()
			if c.requestErr != nil {
				return c.requestErr
			}
		}
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestPortBindingItemCancellation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		detach      bool
		cancelGet   int
		cancelWrite bool
		wantGets    int
		wantWrites  int
	}{
		{name: "attach initial read", cancelGet: 1, wantGets: 1},
		{name: "attach update read", cancelGet: 2, wantGets: 2},
		{name: "attach write", cancelWrite: true, wantGets: 2, wantWrites: 1},
		{name: "detach read", detach: true, cancelGet: 1, wantGets: 1},
		{name: "detach write", detach: true, cancelWrite: true, wantGets: 1, wantWrites: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, cloud, wantStatus := newItemCancelFixture(t, tc.detach)
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			cli := &cancelItemClient{Client: f.cli, cancel: cancel, cancelGet: tc.cancelGet, cancelWrite: tc.cancelWrite}
			opts := &option.ControllerOption{Cloud: cloud}
			cache := portpoolcache.NewCache(cloud)
			req := ctrl.Request{NamespacedName: client.ObjectKey{Namespace: f.binding.Namespace, Name: f.binding.Name}}
			originalTarget := f.listener.Spec.TargetGroup

			reconciler := NewPortBindingReconciler(ctx, cli, cache, nil, nil, opts)
			result, err := reconciler.Reconcile(req)
			require.NoError(t, err)
			require.ErrorIs(t, cli.requestErr, context.Canceled)
			require.Equal(t, tc.wantGets, cli.gets)
			require.Equal(t, tc.wantWrites, cli.writes)
			require.True(t, result.Requeue)
			f.reload(t)
			require.Equal(t, wantStatus, f.binding.Status.PortBindingStatusList[0].Status)
			require.Equal(t, originalTarget, f.listener.Spec.TargetGroup)

			reconciler = NewPortBindingReconciler(f.ctx, f.cli, cache, nil, nil, opts)
			result, err = reconciler.Reconcile(req)
			require.NoError(t, err)
			require.True(t, result.Requeue)
			f.reload(t)
			if tc.detach {
				require.Nil(t, f.listener.Spec.TargetGroup)
				require.Equal(t, constant.PortBindingItemStatusDeleting, f.binding.Status.PortBindingStatusList[0].Status)
			} else {
				require.NotNil(t, f.listener.Spec.TargetGroup)
				require.Equal(t, constant.PortBindingItemStatusNotReady, f.binding.Status.PortBindingStatusList[0].Status)
			}
			require.Equal(t, netext.ListenerStatusNotSynced, f.listener.Status.Status)
		})
	}
}

func newItemCancelFixture(t *testing.T, detach bool) (*unbindFixture, string, string) {
	t.Helper()
	f := newUnbindFixture(t)
	scheme := runtime.NewScheme()
	require.NoError(t, netext.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	if detach {
		f.cli = fake.NewFakeClientWithScheme(scheme, f.binding, f.listener)
		return f, constant.CloudIBM, constant.PortBindingItemStatusDeleting
	}

	item := f.binding.Spec.PortBindingList[0]
	item.RsStartPort = 38080
	f.listener.Spec.TargetGroup = nil
	f.binding.Status.Status = constant.PortBindingStatusNotReady
	f.binding.Status.PortBindingStatusList[0].Status = constant.PortBindingItemStatusNotReady
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: f.binding.Name, Namespace: f.binding.Namespace,
			Annotations: map[string]string{constant.AnnotationForPortPool: item.PoolName},
		},
		Status: corev1.PodStatus{PodIP: "198.18.10.1"},
	}
	pool := &netext.PortPool{ObjectMeta: metav1.ObjectMeta{Name: item.PoolName, Namespace: item.PoolNamespace}}
	f.cli = fake.NewFakeClientWithScheme(scheme, f.binding, f.listener, pod, pool)
	return f, constant.CloudAWS, constant.PortBindingItemStatusInitializing
}
