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

package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/workqueue"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestEventHandler test event handler function
func TestEventHandler(t *testing.T) {
	listener1 := networkextensionv1.Listener{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Listener",
			APIVersion: "networkextension.bkbcs.tencent.com/v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "lis-1",
			Namespace: "ns-1",
		},
		Spec: networkextensionv1.ListenerSpec{
			LoadbalancerID: "lb-id",
			Port:           8000,
			EndPort:        0,
			Protocol:       "tcp",
		},
	}

	listener2 := networkextensionv1.Listener{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Listener",
			APIVersion: "networkextension.bkbcs.tencent.com/v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "lis-2",
			Namespace: "ns-2",
		},
		Spec: networkextensionv1.ListenerSpec{
			LoadbalancerID: "lb-id",
			Port:           8000,
			EndPort:        8001,
			Protocol:       "tcp",
		},
	}

	testCases := []struct {
		name      string
		eventType EventType
		lis       networkextensionv1.Listener
		segLis    networkextensionv1.Listener
		region    string
		lisID     string
		lisErr    error
		segLisID  string
		segLisErr error
		hasErr    bool
	}{
		{
			name:      "test event add",
			eventType: EventAdd,
			lis:       listener1,
			segLis:    listener2,
			region:    "testregion",
			lisID:     "lb-xxxxx",
			lisErr:    nil,
			segLisID:  "lb-xxxxx",
			segLisErr: nil,
			hasErr:    false,
		},
		{
			name:      "empty listener id",
			eventType: EventAdd,
			lis:       listener1,
			segLis:    listener2,
			region:    "testregion",
			lisID:     "",
			lisErr:    errors.New("error"),
			segLisID:  "lb-xxxxx",
			segLisErr: nil,
			hasErr:    true,
		},
		{
			name:      "test event add with seg error",
			eventType: EventAdd,
			lis:       listener1,
			segLis:    listener2,
			region:    "testregion",
			lisID:     "lb-xxxxx",
			lisErr:    nil,
			segLisID:  "",
			segLisErr: errors.New("error"),
			hasErr:    true,
		},
		{
			name:      "test event delete",
			eventType: EventDelete,
			lis:       listener1,
			segLis:    listener2,
			region:    "testregion",
			lisID:     "lb-xxxxx",
			lisErr:    nil,
			segLisID:  "lb-xxxxx",
			segLisErr: nil,
			hasErr:    false,
		},
		{
			name:      "test event delete with error",
			eventType: EventDelete,
			lis:       listener1,
			segLis:    listener2,
			region:    "testregion",
			lisID:     "",
			lisErr:    errors.New("error"),
			segLisID:  "lb-xxxxx",
			segLisErr: nil,
			hasErr:    true,
		},
		{
			name:      "test event delete with seg error",
			eventType: EventDelete,
			lis:       listener1,
			segLis:    listener2,
			region:    "testregion",
			lisID:     "lb-xxxxx",
			lisErr:    nil,
			segLisID:  "",
			segLisErr: errors.New("error"),
			hasErr:    true,
		},
	}

	for index := range testCases {
		t.Run(testCases[index].name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockCloud := mock.NewMockLoadBalance(ctrl)
			mockCloud.
				EXPECT().
				EnsureListener(testCases[index].region, &testCases[index].lis).
				Return(testCases[index].lisID, testCases[index].lisErr).
				AnyTimes()
			mockCloud.
				EXPECT().
				DeleteListener(testCases[index].region, &testCases[index].lis).
				Return(testCases[index].lisErr).
				AnyTimes()
			mockCloud.
				EXPECT().
				EnsureSegmentListener(testCases[index].region, &testCases[index].segLis).
				Return(testCases[index].segLisID, testCases[index].segLisErr).
				AnyTimes()
			mockCloud.
				EXPECT().
				DeleteSegmentListener(testCases[index].region, &testCases[index].segLis).
				Return(testCases[index].segLisErr).
				AnyTimes()

			newScheme := runtime.NewScheme()
			newScheme.AddKnownTypes(networkextensionv1.GroupVersion, &listener1)
			opt := EventHandlerOption{
				Region:   testCases[index].region,
				LbID:     "lbID",
				LbClient: mockCloud,
				K8sCli: k8sfake.NewFakeClientWithScheme(
					newScheme, &testCases[index].lis, &testCases[index].segLis),
			}
			eventHandler := NewEventHandler(opt)
			eventHandler.eventQueue = workqueue.NewRateLimitingQueue(
				workqueue.NewItemExponentialFailureRateLimiter(
					100*time.Millisecond,
					2*time.Second))
			eventHandler.PushQueue(k8stypes.NamespacedName{
				Namespace: testCases[index].lis.GetNamespace(),
				Name:      testCases[index].lis.GetName(),
			})
			eventHandler.PushQueue(k8stypes.NamespacedName{
				Name:      testCases[index].segLis.GetName(),
				Namespace: testCases[index].segLis.GetNamespace(),
			})
			go eventHandler.RunQueueRecving()
			time.Sleep(100 * time.Millisecond)
			err := eventHandler.doHandleMulti()
			time.Sleep(200 * time.Millisecond)
			if !testCases[index].hasErr && err != nil {
				t.Errorf("test failed, err %s", err.Error())
			}
			if !testCases[index].hasErr && err != nil {
				t.Errorf("test failed, err %s", err.Error())
			}
			if testCases[index].hasErr && len(eventHandler.eventRecvCache.List()) == 0 {
				t.Errorf("expected requeue, but no item requeued")
			}
			if !testCases[index].hasErr && len(eventHandler.eventRecvCache.List()) != 0 {
				t.Errorf("expected no requeue, but get item requeued")
			}
			ctrl.Finish()
		})
	}
}

// TestPendingWorkerPaths checks the Listener status while IBM waits and after it succeeds.
func TestPendingWorkerPaths(t *testing.T) {
	li := &networkextensionv1.Listener{
		ObjectMeta: metav1.ObjectMeta{Name: "pending", Namespace: "default", Finalizers: []string{constant.FinalizerNameBcsIngressController}},
		Spec:       networkextensionv1.ListenerSpec{LoadbalancerID: "lb", Port: 8080, Protocol: constant.ProtocolTCP},
		Status:     networkextensionv1.ListenerStatus{Status: networkextensionv1.ListenerStatusSynced, ListenerID: "previous-id"},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	cli := k8sfake.NewFakeClientWithScheme(scheme, li)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	lb := mock.NewMockLoadBalance(ctrl)
	recorder := record.NewFakeRecorder(2)
	h := NewEventHandler(EventHandlerOption{Cloud: constant.CloudIBM, Region: "region", LbID: "lb",
		LbClient: lb, K8sCli: cli, ListenerEventer: recorder})
	t.Cleanup(h.Stop)

	key := k8stypes.NamespacedName{Name: li.Name, Namespace: li.Namespace}
	pending := &cloud.PendingError{Message: "ibm resource pending"}
	lb.EXPECT().EnsureListener("region", li).Return("", pending)
	require.ErrorIs(t, h.ensureListener(li), pending)
	got := &networkextensionv1.Listener{}
	require.NoError(t, cli.Get(context.Background(), key, got))
	require.Equal(t, networkextensionv1.ListenerStatusNotSynced, got.Status.Status)
	require.Equal(t, pending.Error(), got.Status.Msg)
	require.Contains(t, got.Finalizers, constant.FinalizerNameBcsIngressController)
	require.Empty(t, recorder.Events)

	lb.EXPECT().EnsureListener("region", got).Return("returned-id", nil)
	require.NoError(t, h.ensureListener(got))
	require.NoError(t, cli.Get(context.Background(), key, got))
	require.Equal(t, networkextensionv1.ListenerStatusSynced, got.Status.Status)
	require.Equal(t, "returned-id", got.Status.ListenerID)
}

type ownedDeleteLB struct{ cloud.LoadBalance }

func (ownedDeleteLB) HandlesListenerDeletion() bool { return true }

// TestEnsureBatchesByNamespace checks result IDs for both bulk ensure methods.
func TestEnsureBatchesByNamespace(t *testing.T) {
	for _, tc := range []struct {
		name       string
		namespaced bool
	}{
		{"namespaced", true},
		{"global", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(tc.namespaced).AnyTimes()
			ordinary := []*networkextensionv1.Listener{
				{ObjectMeta: metav1.ObjectMeta{Namespace: "first", Name: "listener"}},
				{ObjectMeta: metav1.ObjectMeta{Namespace: "second", Name: "listener"}},
			}
			if !tc.namespaced {
				ordinary[1].Name = "other-listener"
			}
			segments := []*networkextensionv1.Listener{ordinary[0].DeepCopy(), ordinary[1].DeepCopy()}
			for _, li := range segments {
				li.Name += "-segment"
				li.Spec.EndPort = 100
			}
			scheme := runtime.NewScheme()
			require.NoError(t, networkextensionv1.AddToScheme(scheme))
			cli := k8sfake.NewFakeClientWithScheme(scheme, ordinary[0], ordinary[1], segments[0], segments[1])
			h := NewEventHandler(EventHandlerOption{Cloud: constant.CloudAliyun, IsBulkMode: true,
				LbClient: lb, Region: "region", LbID: "nlb-example", K8sCli: cli})
			t.Cleanup(h.Stop)

			if tc.namespaced {
				expectScopedEnsures(lb, ordinary, segments)
			} else {
				lb.EXPECT().EnsureMultiListeners("region", "nlb-example", ordinary).
					Return(map[string]cloud.Result{ordinary[0].Name: {Res: "first"}, ordinary[1].Name: {Res: "second"}}, nil)
				lb.EXPECT().EnsureMultiSegmentListeners("region", "nlb-example", segments).
					Return(map[string]cloud.Result{segments[0].Name: {Res: "first"}, segments[1].Name: {Res: "second"}}, nil)
			}
			h.handleBulkListeners(nil, segments, ordinary)
			for _, li := range append(ordinary, segments...) {
				var stored networkextensionv1.Listener
				key := k8stypes.NamespacedName{Namespace: li.Namespace, Name: li.Name}
				require.NoError(t, cli.Get(context.Background(), key, &stored))
				require.Equal(t, networkextensionv1.ListenerStatusSynced, stored.Status.Status)
				require.Equal(t, li.Namespace, stored.Status.ListenerID)
			}
		})
	}
}

func expectScopedEnsures(lb *mock.MockLoadBalance, ordinary, segments []*networkextensionv1.Listener) {
	for i, li := range ordinary {
		lb.EXPECT().EnsureMultiListeners("region", "nlb-example", ordinary[i:i+1]).
			Return(map[string]cloud.Result{li.Name: {Res: li.Namespace}}, nil)
		segment := segments[i]
		lb.EXPECT().EnsureMultiSegmentListeners("region", "nlb-example", segments[i:i+1]).
			Return(map[string]cloud.Result{segment.Name: {Res: segment.Namespace}}, nil)
	}
}

// TestOwnedBatchDeletion exercises direct bulk deletion and namespace-scoped single deletion.
func TestOwnedBatchDeletion(t *testing.T) {
	for _, namespaced := range []bool{false, true} {
		lb := mock.NewMockLoadBalance(gomock.NewController(t))
		lb.EXPECT().IsNamespaced().Return(namespaced)
		scheme := runtime.NewScheme()
		require.NoError(t, networkextensionv1.AddToScheme(scheme))
		first := &networkextensionv1.Listener{ObjectMeta: metav1.ObjectMeta{
			Namespace: "first", Name: "listener", Finalizers: []string{constant.FinalizerNameBcsIngressController},
		}}
		second := first.DeepCopy()
		second.Namespace = "second"
		second.Spec.EndPort = 100
		listeners := []*networkextensionv1.Listener{first, second}
		if namespaced {
			lb.EXPECT().DeleteListener("region", first).Return(nil)
			lb.EXPECT().DeleteSegmentListener("region", second).Return(nil)
		} else {
			lb.EXPECT().DeleteMultiListeners("region", "nlb-example", listeners).Return(nil)
		}
		cli := k8sfake.NewFakeClientWithScheme(scheme, first, second)
		h := NewEventHandler(EventHandlerOption{
			LbClient: ownedDeleteLB{lb}, Region: "region", LbID: "nlb-example", K8sCli: cli,
		})
		require.NoError(t, h.deleteMultiListeners(listeners))
		for _, li := range listeners {
			var stored networkextensionv1.Listener
			require.NoError(t, cli.Get(context.Background(), k8stypes.NamespacedName{Namespace: li.Namespace, Name: li.Name}, &stored))
			require.Empty(t, stored.Finalizers)
		}
		h.Stop()
	}
}

// TestScopedDeleteFailure checks that a failed Listener keeps only its own finalizer.
func TestScopedDeleteFailure(t *testing.T) {
	lb := mock.NewMockLoadBalance(gomock.NewController(t))
	lb.EXPECT().IsNamespaced().Return(true)
	finalizer := constant.FinalizerNameBcsIngressController
	first := &networkextensionv1.Listener{ObjectMeta: metav1.ObjectMeta{
		Namespace: "default", Name: "first", Finalizers: []string{finalizer},
	}}
	second := first.DeepCopy()
	second.Name = "second"
	gomock.InOrder(
		lb.EXPECT().DeleteListener("region", first).Return(errors.New("cloud delete failed")),
		lb.EXPECT().DeleteListener("region", second).Return(nil),
	)
	scheme := runtime.NewScheme()
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	cli := k8sfake.NewFakeClientWithScheme(scheme, first, second)
	h := NewEventHandler(EventHandlerOption{Cloud: constant.CloudAliyun, IsBulkMode: true,
		LbClient: ownedDeleteLB{lb}, Region: "region", LbID: "lb", K8sCli: cli})
	t.Cleanup(h.Stop)
	require.NoError(t, h.deleteMultiListeners([]*networkextensionv1.Listener{first, second}))
	var failed, succeeded networkextensionv1.Listener
	firstKey := k8stypes.NamespacedName{Namespace: first.Namespace, Name: first.Name}
	require.NoError(t, cli.Get(context.Background(), firstKey, &failed))
	require.Equal(t, []string{finalizer}, failed.Finalizers)
	require.Equal(t, 1, h.eventQueue.NumRequeues(firstKey))
	secondKey := k8stypes.NamespacedName{Namespace: second.Namespace, Name: second.Name}
	require.NoError(t, cli.Get(context.Background(), secondKey, &succeeded))
	require.Empty(t, succeeded.Finalizers)
	require.Zero(t, h.eventQueue.NumRequeues(secondKey))
}

type ensureRetryQueue struct {
	workqueue.RateLimitingInterface
	delayed []interface{}
}

// AddAfter records a delayed retry without waiting for its timer.
func (q *ensureRetryQueue) AddAfter(item interface{}, _ time.Duration) {
	q.delayed = append(q.delayed, item)
}

// TestAliyunStaleEnsure checks an unbind while the cloud call is in flight.
func TestAliyunStaleEnsure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		bulk    bool
		endPort int
	}{
		{name: "single"},
		{name: "bulk", bulk: true},
		{name: "single segment", endPort: 8081},
		{name: "bulk segment", bulk: true, endPort: 8081},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			li := &networkextensionv1.Listener{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "listener", UID: "uid"},
				Spec: networkextensionv1.ListenerSpec{Port: 8080, EndPort: tc.endPort,
					TargetGroup: &networkextensionv1.ListenerTargetGroup{TargetGroupID: "old-target"}},
				Status: networkextensionv1.ListenerStatus{Status: networkextensionv1.ListenerStatusSynced, ListenerID: "old-id"},
			}
			scheme := runtime.NewScheme()
			require.NoError(t, networkextensionv1.AddToScheme(scheme))
			cli := k8sfake.NewFakeClientWithScheme(scheme, li)
			key := k8stypes.NamespacedName{Namespace: li.Namespace, Name: li.Name}
			var current networkextensionv1.Listener
			require.NoError(t, cli.Get(ctx, key, &current))
			unbind := func(input *networkextensionv1.Listener) {
				unbound := current.DeepCopy()
				unbound.Spec.TargetGroup = nil
				unbound.Status.Status = networkextensionv1.ListenerStatusNotSynced
				require.NoError(t, cli.Update(ctx, unbound))
				input.Spec.TargetGroup = nil
			}
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			h := NewEventHandler(EventHandlerOption{Cloud: constant.CloudAliyun, IsBulkMode: tc.bulk,
				LbClient: lb, Region: "region", LbID: "lb", K8sCli: cli})
			queue := &ensureRetryQueue{RateLimitingInterface: h.eventQueue}
			h.eventQueue = queue
			t.Cleanup(h.Stop)
			listeners := []*networkextensionv1.Listener{&current}
			if tc.bulk {
				expect := lb.EXPECT().EnsureMultiListeners
				if tc.endPort > 0 {
					expect = lb.EXPECT().EnsureMultiSegmentListeners
				}
				expect("region", "lb", listeners).DoAndReturn(func(_, _ string, input []*networkextensionv1.Listener) (map[string]cloud.Result, error) {
					unbind(input[0])
					return map[string]cloud.Result{li.Name: {Res: "stale-id"}}, nil
				})
				require.NoError(t, h.ensureMultiListeners(listeners))
			} else {
				expect := lb.EXPECT().EnsureListener
				if tc.endPort > 0 {
					expect = lb.EXPECT().EnsureSegmentListener
				}
				expect("region", &current).DoAndReturn(func(_ string, input *networkextensionv1.Listener) (string, error) {
					unbind(input)
					return "stale-id", nil
				})
				h.handleListeners(listeners, "ensure listener", h.ensureListener)
			}
			var stored networkextensionv1.Listener
			require.NoError(t, cli.Get(ctx, key, &stored))
			require.Nil(t, stored.Spec.TargetGroup)
			require.Equal(t, networkextensionv1.ListenerStatusNotSynced, stored.Status.Status)
			require.Equal(t, "old-id", stored.Status.ListenerID)
			require.Equal(t, []interface{}{key}, queue.delayed)
			require.Zero(t, queue.NumRequeues(key))
		})
	}
}

// TestNamespaceBatchDelete checks that a failed batch leaves later namespaces eligible.
func TestNamespaceBatchDelete(t *testing.T) {
	lb := mock.NewMockLoadBalance(gomock.NewController(t))
	lb.EXPECT().IsNamespaced().Return(true).AnyTimes()
	finalizers := []string{constant.FinalizerNameBcsIngressController}
	first := &networkextensionv1.Listener{ObjectMeta: metav1.ObjectMeta{Namespace: "first", Name: "a", Finalizers: finalizers}}
	second := &networkextensionv1.Listener{ObjectMeta: metav1.ObjectMeta{Namespace: "second", Name: "b", Finalizers: finalizers}}
	third := second.DeepCopy()
	third.Name = "c"
	batchErr := errors.New("first namespace failed")
	gomock.InOrder(
		lb.EXPECT().DescribeLoadBalancerWithNs("first", "region", "lb", "", "").Return(nil, nil),
		lb.EXPECT().DeleteMultiListeners("region", "lb", []*networkextensionv1.Listener{first}).Return(batchErr),
		lb.EXPECT().DescribeLoadBalancerWithNs("second", "region", "lb", "", "").Return(nil, nil),
		lb.EXPECT().DeleteMultiListeners("region", "lb", []*networkextensionv1.Listener{second, third}).Return(nil),
	)
	scheme := runtime.NewScheme()
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	cli := k8sfake.NewFakeClientWithScheme(scheme, first, second, third)
	h := NewEventHandler(EventHandlerOption{Cloud: constant.CloudTencent, IsBulkMode: true,
		LbClient: lb, Region: "region", LbID: "lb", K8sCli: cli})
	t.Cleanup(h.Stop)
	listeners := []*networkextensionv1.Listener{first, second, third}
	require.ErrorIs(t, h.deleteMultiListeners(listeners), batchErr)
	for i, li := range listeners {
		var stored networkextensionv1.Listener
		key := k8stypes.NamespacedName{Namespace: li.Namespace, Name: li.Name}
		require.NoError(t, cli.Get(context.Background(), key, &stored))
		require.Equal(t, i == 0, len(stored.Finalizers) > 0)
	}
}
