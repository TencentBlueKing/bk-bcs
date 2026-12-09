package portbindingcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	bcscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/pkg/common"
	netext "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type unbindUpdateClient struct {
	client.Client
	updates int
	fail    bool
}

// Update injects a Listener write failure without changing persisted state.
func (c *unbindUpdateClient) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	c.updates++
	if c.fail {
		return errors.New("listener update failed")
	}
	return c.Client.Update(ctx, obj, opts...)
}

type unbindStatusClient struct {
	client.Client
	failListener, failBinding bool
}

type unbindStatusWriter struct {
	client.StatusWriter
	owner *unbindStatusClient
}

// Status wraps status writes without changing the persisted fake objects.
func (c *unbindStatusClient) Status() client.StatusWriter {
	return &unbindStatusWriter{StatusWriter: c.Client.Status(), owner: c}
}

// Update injects persistence errors at Listener or Binding status boundaries.
func (w *unbindStatusWriter) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	switch obj.(type) {
	case *netext.Listener:
		if w.owner.failListener {
			return errors.New("injected listener status failure")
		}
	case *netext.PortBinding:
		if w.owner.failBinding {
			return errors.New("injected binding status failure")
		}
	}
	return w.StatusWriter.Update(ctx, obj, opts...)
}

type unbindFixture struct {
	ctx      context.Context
	cli      client.Client
	binding  *netext.PortBinding
	listener *netext.Listener
}

func newUnbindFixture(t *testing.T) *unbindFixture {
	t.Helper()
	item := &netext.PortBindingItem{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 39000, PoolItemLoadBalancers: []*netext.IngressLoadBalancer{{LoadbalancerID: "lb"}}}
	binding := &netext.PortBinding{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"}, Spec: netext.PortBindingSpec{PortBindingList: []*netext.PortBindingItem{item}}}
	binding.Status.Status = constant.PortBindingStatusCleaning
	binding.Status.PortBindingStatusList = []*netext.PortBindingStatusItem{{PoolName: item.PoolName, PoolNamespace: item.PoolNamespace, PoolItemName: item.PoolItemName, StartPort: item.StartPort, Status: constant.PortBindingItemStatusDeleting}}
	ln := &netext.Listener{ObjectMeta: metav1.ObjectMeta{Name: common.GetListenerNameWithProtocol("lb", item.Protocol, item.StartPort, 0), Namespace: "default"}}
	ln.Spec.LoadbalancerID = "lb"
	ln.Spec.Port = item.StartPort
	ln.Spec.Protocol = item.Protocol
	ln.Spec.TargetGroup = &netext.ListenerTargetGroup{Backends: []netext.ListenerBackend{{IP: "198.18.10.1", Port: 38080}}}
	ln.Status.Status = netext.ListenerStatusSynced
	scheme := runtime.NewScheme()
	require.NoError(t, netext.AddToScheme(scheme))
	return &unbindFixture{ctx: context.Background(), cli: fake.NewFakeClientWithScheme(scheme, binding, ln), binding: binding, listener: ln}
}

func (f *unbindFixture) reload(t *testing.T) {
	t.Helper()
	binding, ln := &netext.PortBinding{}, &netext.Listener{}
	require.NoError(t, f.cli.Get(f.ctx, client.ObjectKey{Name: f.binding.Name, Namespace: f.binding.Namespace}, binding))
	require.NoError(t, f.cli.Get(f.ctx, client.ObjectKey{Name: f.listener.Name, Namespace: f.listener.Namespace}, ln))
	f.binding, f.listener = binding, ln
}

func (f *unbindFixture) clean(cli client.Client) (bool, error) {
	// A fresh handler models process restart; only persisted objects are reused.
	return newPodPortBindingHandler(f.ctx, cli, nil, nil, constant.CloudIBM).cleanPortBinding(f.binding)
}

func (f *unbindFixture) checkIdentity(t *testing.T, original *netext.PortBinding, annotations map[string]string) {
	t.Helper()
	require.Equal(t, original.Spec, f.binding.Spec)
	require.Equal(t, annotations, f.listener.Annotations)
	require.Equal(t, original.Spec.PortBindingList[0].PoolItemLoadBalancers[0].LoadbalancerID, f.listener.Spec.LoadbalancerID)
	require.Equal(t, original.Spec.PortBindingList[0].StartPort, f.listener.Spec.Port)
	require.Equal(t, original.Spec.PortBindingList[0].StartPort, f.binding.Status.PortBindingStatusList[0].StartPort)
}

// TestUnbindPersistRestart checks injected write failures against persisted CRs.
func TestUnbindPersistRestart(t *testing.T) {
	for _, boundary := range []string{"listener declaration", "listener status", "binding status"} {
		t.Run(boundary, func(t *testing.T) {
			f := newUnbindFixture(t)
			original := f.binding.DeepCopy()
			annotations := f.listener.DeepCopy().Annotations
			statusClient := &unbindStatusClient{Client: f.cli}
			if boundary == "listener declaration" {
				retry, err := f.clean(&unbindUpdateClient{Client: f.cli, fail: true})
				require.NoError(t, err)
				require.True(t, retry)
				f.reload(t)
				require.NotNil(t, f.listener.Spec.TargetGroup)
				require.Equal(t, "198.18.10.1", f.listener.Spec.TargetGroup.Backends[0].IP)
				require.Equal(t, 38080, f.listener.Spec.TargetGroup.Backends[0].Port)
				require.Equal(t, constant.PortBindingStatusCleaning, f.binding.Status.Status)
				f.checkIdentity(t, original, annotations)
			}

			retry, err := f.clean(f.cli)
			require.NoError(t, err)
			require.True(t, retry)
			f.reload(t)
			require.Nil(t, f.listener.Spec.TargetGroup)
			require.Equal(t, netext.ListenerStatusNotSynced, f.listener.Status.Status)
			require.Equal(t, constant.PortBindingStatusCleaning, f.binding.Status.Status)
			f.checkIdentity(t, original, annotations)

			if boundary == "listener status" {
				statusClient.failListener = true
				f.listener.Status.Status = netext.ListenerStatusSynced
				err = statusClient.Status().Update(f.ctx, f.listener)
				require.EqualError(t, err, "injected listener status failure")
				f.reload(t)
				require.Equal(t, netext.ListenerStatusNotSynced, f.listener.Status.Status)
				retry, err = f.clean(f.cli)
				require.NoError(t, err)
				require.True(t, retry)
				f.reload(t)
				require.Equal(t, constant.PortBindingStatusCleaning, f.binding.Status.Status)
			}

			// Cloud completion is projected here; SDK failures belong to IBM tests.
			f.listener.Status.Status = netext.ListenerStatusSynced
			require.NoError(t, f.cli.Status().Update(f.ctx, f.listener))
			f.reload(t)
			if boundary == "binding status" {
				statusClient.failBinding = true
				retry, err = f.clean(statusClient)
				require.Error(t, err)
				require.Contains(t, err.Error(), "injected binding status failure")
				require.True(t, retry)
				require.Equal(t, constant.PortBindingStatusCleaned, f.binding.Status.Status)
				f.reload(t)
				require.Equal(t, constant.PortBindingStatusCleaning, f.binding.Status.Status)
				require.Equal(t, constant.PortBindingItemStatusDeleting, f.binding.Status.PortBindingStatusList[0].Status)
				f.checkIdentity(t, original, annotations)
			}
			retry, err = f.clean(f.cli)
			require.NoError(t, err)
			require.False(t, retry)
			f.reload(t)
			require.Equal(t, constant.PortBindingStatusCleaned, f.binding.Status.Status)
			require.Equal(t, constant.PortBindingItemStatusCleaned, f.binding.Status.PortBindingStatusList[0].Status)
			f.checkIdentity(t, original, annotations)
		})
	}
}

// unbindLifecycleClient supplies finalizer semantics missing from this fake client.
type unbindLifecycleClient struct {
	client.Client
	failDelete, failFinalizer bool
	writes                    []string
	beforeWrite               func()
}

// Delete models an apiserver deletion timestamp while the finalizer remains.
func (c *unbindLifecycleClient) Delete(ctx context.Context, obj runtime.Object, opts ...client.DeleteOption) error {
	c.writes = append(c.writes, "delete")
	c.beforeWrite()
	if c.failDelete {
		return errors.New("injected binding delete failure")
	}
	binding := obj.(*netext.PortBinding).DeepCopy()
	now := metav1.Now()
	binding.DeletionTimestamp = &now
	return c.Client.Update(ctx, binding)
}

// Update removes a deleting object only after a successful finalizer write.
func (c *unbindLifecycleClient) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	c.writes = append(c.writes, "finalizer")
	c.beforeWrite()
	if c.failFinalizer {
		return errors.New("injected finalizer write failure")
	}
	binding := obj.(*netext.PortBinding)
	if err := c.Client.Update(ctx, binding, opts...); err != nil {
		return err
	}
	if binding.DeletionTimestamp != nil && len(binding.Finalizers) == 0 {
		return c.Client.Delete(ctx, binding)
	}
	return nil
}

// TestUnbindRetainRelease checks retention and failed writes before cache release.
func TestUnbindRetainRelease(t *testing.T) {
	for _, boundary := range []string{"normal", "delete failure", "finalizer failure"} {
		t.Run(boundary, func(t *testing.T) {
			f := newUnbindFixture(t)
			f.binding.Finalizers = []string{constant.FinalizerNameBcsIngressController}
			f.binding.Annotations = map[string]string{netext.PortPoolBindingAnnotationKeyKeepDuration: "1h"}
			f.binding.Status.Status = constant.PortBindingStatusCleaned
			f.binding.Status.PortBindingStatusList[0].Status = constant.PortBindingItemStatusCleaned
			f.binding.Status.UpdateTime = bcscommon.FormatTime(time.Now())
			require.NoError(t, f.cli.Update(f.ctx, f.binding))
			cache := portpoolcache.NewCache(constant.CloudIBM)
			poolKey := common.GetNamespacedNameKey("pool", "default")
			require.NoError(t, cache.AddPortPoolItem(poolKey, netext.PortPoolAllocatePolicyDefault, &netext.PortPoolItemStatus{ItemName: "item", StartPort: 39000, EndPort: 39001, Protocol: []string{constant.ProtocolTCP}, Status: constant.PortPoolItemStatusReady}))
			cache.SetPortBindingUsed(f.binding.Spec.PortBindingList[0], netext.PortBindingTypePod, "default", "backend")
			occupied := func() {
				_, _, err := cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, "item")
				require.Error(t, err, "another applicant cannot obtain the unreleased port")
			}
			cli := &unbindLifecycleClient{Client: f.cli, beforeWrite: occupied}
			reconciler := NewPortBindingReconciler(f.ctx, cli, cache, nil, nil, &option.ControllerOption{Cloud: constant.CloudIBM, PortBindingCheckInterval: time.Second})
			result, err := reconciler.cleanPortBinding(f.binding)
			require.NoError(t, err)
			require.True(t, result.Requeue)
			require.Empty(t, cli.writes)
			occupied()
			f.reload(t)
			require.Nil(t, f.binding.DeletionTimestamp)
			require.Equal(t, []string{constant.FinalizerNameBcsIngressController}, f.binding.Finalizers)

			f.binding.Status.UpdateTime = bcscommon.FormatTime(time.Now().Add(-2 * time.Hour))
			require.NoError(t, f.cli.Status().Update(f.ctx, f.binding))
			if boundary == "delete failure" {
				cli.failDelete = true
				result, err = reconciler.cleanPortBinding(f.binding)
				require.NoError(t, err)
				require.True(t, result.Requeue)
				f.reload(t)
				require.Nil(t, f.binding.DeletionTimestamp)
				require.Equal(t, []string{constant.FinalizerNameBcsIngressController}, f.binding.Finalizers)
				occupied()
				cli.failDelete = false
			}
			_, err = reconciler.cleanPortBinding(f.binding)
			require.NoError(t, err)
			f.reload(t)
			require.NotNil(t, f.binding.DeletionTimestamp)
			require.Equal(t, []string{constant.FinalizerNameBcsIngressController}, f.binding.Finalizers)
			occupied()
			if boundary == "finalizer failure" {
				cli.failFinalizer = true
				result, err = reconciler.cleanPortBinding(f.binding)
				require.NoError(t, err)
				require.True(t, result.Requeue)
				f.reload(t)
				require.Equal(t, []string{constant.FinalizerNameBcsIngressController}, f.binding.Finalizers)
				require.NotNil(t, f.binding.DeletionTimestamp)
				occupied()
				cli.failFinalizer = false
			}
			_, err = reconciler.cleanPortBinding(f.binding)
			require.NoError(t, err)
			err = f.cli.Get(f.ctx, client.ObjectKey{Name: f.binding.Name, Namespace: f.binding.Namespace}, &netext.PortBinding{})
			require.True(t, apierrors.IsNotFound(err))
			want := []string{"delete", "finalizer"}
			if boundary == "delete failure" {
				want = []string{"delete", "delete", "finalizer"}
			}
			if boundary == "finalizer failure" {
				want = []string{"delete", "finalizer", "finalizer"}
			}
			require.Equal(t, want, cli.writes)
			_, allocated, err := cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, "item")
			require.NoError(t, err)
			require.Equal(t, 39000, allocated.StartPort)
			cache.SetPortBindingUsed(f.binding.Spec.PortBindingList[0], netext.PortBindingTypePod, "default", "next-backend")
			occupied()
		})
	}
}

// TestUnbindPodRecreate checks reuse through the public Pod reconcile entry.
func TestUnbindPodRecreate(t *testing.T) {
	for _, tc := range []struct {
		name, currentIP string
		valid           bool
	}{
		{name: "current backend", currentIP: "198.18.10.2", valid: true},
		{name: "invalid current backend", currentIP: "", valid: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnbindFixture(t)
			f.binding.UID = "retained-binding"
			f.binding.Finalizers = []string{constant.FinalizerNameBcsIngressController}
			f.binding.Annotations = map[string]string{netext.PortPoolBindingAnnotationKeyKeepDuration: "1h"}
			f.binding.Status.Status = constant.PortBindingStatusCleaned
			f.binding.Status.UpdateTime = bcscommon.FormatTime(time.Now())
			f.binding.Status.PortBindingStatusList[0].Status = constant.PortBindingItemStatusCleaned
			item := f.binding.Spec.PortBindingList[0]
			item.HostPort, item.RsStartPort = true, 8080
			original := f.binding.DeepCopy()
			f.listener.Spec.TargetGroup = nil
			encoded, err := json.Marshal(f.binding.Spec.PortBindingList)
			require.NoError(t, err)
			oldPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", UID: "old-pod"}, Status: corev1.PodStatus{HostIP: "198.18.10.1"}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", UID: "new-pod", Annotations: map[string]string{
				constant.AnnotationForPortPool:                  "true",
				constant.AnnotationForPortPoolBindings:          string(encoded),
				netext.PortPoolBindingAnnotationKeyKeepDuration: "1h",
			}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Ports: []corev1.ContainerPort{{ContainerPort: 8080, HostPort: 38080, Protocol: corev1.ProtocolTCP}}}}}, Status: corev1.PodStatus{HostIP: tc.currentIP}}
			pool := &netext.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}}
			scheme := runtime.NewScheme()
			require.NoError(t, netext.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))
			f.cli = fake.NewFakeClientWithScheme(scheme, f.binding, f.listener, pool, oldPod)
			require.NoError(t, f.cli.Delete(f.ctx, oldPod))
			require.NoError(t, f.cli.Create(f.ctx, pod))
			cache := portpoolcache.NewCache(constant.CloudIBM)
			poolKey := common.GetNamespacedNameKey("pool", "default")
			require.NoError(t, cache.AddPortPoolItem(poolKey, netext.PortPoolAllocatePolicyDefault, &netext.PortPoolItemStatus{ItemName: "item", StartPort: 39000, EndPort: 39001, Protocol: []string{constant.ProtocolTCP}, Status: constant.PortPoolItemStatusReady}))
			cache.SetPortBindingUsed(item, netext.PortBindingTypePod, "default", "backend")
			reconciler := NewPortBindingReconciler(f.ctx, f.cli, cache, nil, NewNodePortBindingCache(f.cli), &option.ControllerOption{Cloud: constant.CloudIBM, NodePortBindingNs: "default"})
			key := client.ObjectKey{Name: "backend", Namespace: "default"}
			_, err = reconciler.Reconcile(ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			f.reload(t)
			require.Equal(t, original.UID, f.binding.UID)
			require.Equal(t, original.Spec, f.binding.Spec)
			require.Equal(t, original.Finalizers, f.binding.Finalizers)
			require.Nil(t, f.binding.DeletionTimestamp)
			require.Equal(t, constant.PortBindingStatusNotReady, f.binding.Status.Status)
			_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, "item")
			require.Error(t, err, "retained port must stay unavailable to another applicant")
			if !tc.valid {
				require.Nil(t, f.listener.Spec.TargetGroup)
				require.Equal(t, netext.ListenerStatusSynced, f.listener.Status.Status)
				return
			}
			require.Equal(t, []netext.ListenerBackend{{IP: tc.currentIP, Port: 38080, Weight: netext.DefaultWeight}}, f.listener.Spec.TargetGroup.Backends)
			require.Equal(t, netext.ListenerStatusNotSynced, f.listener.Status.Status)
			require.Equal(t, "backend", f.listener.Labels[netext.LabelKeyForSourceName])
			_, err = reconciler.Reconcile(ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			f.reload(t)
			require.Equal(t, constant.PortBindingStatusNotReady, f.binding.Status.Status)
			// Only a successful current Listener sync can make the reused Binding Ready.
			f.listener.Status.Status = netext.ListenerStatusSynced
			require.NoError(t, f.cli.Status().Update(f.ctx, f.listener))
			_, err = reconciler.Reconcile(ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			f.reload(t)
			require.Equal(t, original.UID, f.binding.UID)
			require.Equal(t, original.Spec, f.binding.Spec)
			require.Equal(t, constant.PortBindingStatusReady, f.binding.Status.Status)
			require.Equal(t, constant.PortBindingItemStatusReady, f.binding.Status.PortBindingStatusList[0].Status)
			require.NoError(t, f.cli.Get(f.ctx, key, pod))
			require.Equal(t, constant.PortBindingStatusReady, pod.Annotations[constant.AnnotationForPortPoolBindingStatus])
			_, _, err = cache.AllocatePortBinding(poolKey, constant.ProtocolTCP, "item")
			require.Error(t, err)
		})
	}
}

func TestUnbindDeleteItemClouds(t *testing.T) {
	for _, tc := range []struct {
		name, cloud         string
		empty, synced, fail bool
		want                string
		updates             int
	}{
		{"ibm first clear", constant.CloudIBM, false, true, false, constant.PortBindingItemStatusDeleting, 1},
		{"ibm pending", constant.CloudIBM, true, false, false, constant.PortBindingItemStatusDeleting, 0},
		{"ibm synced", constant.CloudIBM, true, true, false, constant.PortBindingItemStatusCleaned, 0},
		{"ibm update failure", constant.CloudIBM, false, true, true, constant.PortBindingItemStatusDeleting, 1},
		{"aws first clear", constant.CloudAWS, false, true, false, constant.PortBindingItemStatusCleaned, 1},
		{"tencent first clear", constant.CloudTencent, false, true, false, constant.PortBindingItemStatusCleaned, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnbindFixture(t)
			f.listener.Labels = map[string]string{netext.LabelKeyForSourceName: "backend", netext.LabelKeyForSourceNamespace: "default"}
			if tc.empty {
				f.listener.Spec.TargetGroup = nil
			}
			if !tc.synced {
				f.listener.Status.Status = ""
			}
			require.NoError(t, f.cli.Update(f.ctx, f.listener))
			require.NoError(t, f.cli.Status().Update(f.ctx, f.listener))
			cli := &unbindUpdateClient{Client: f.cli, fail: tc.fail}
			got := newPortBindingItemHandler(f.ctx, cli).deleteItem(tc.cloud, f.binding.Spec.PortBindingList[0], nil)
			require.Equal(t, tc.want, got.Status)
			require.Equal(t, tc.updates, cli.updates)
			stored := &netext.Listener{}
			require.NoError(t, cli.Get(f.ctx, types.NamespacedName{Name: f.listener.Name, Namespace: f.listener.Namespace}, stored))
			if tc.updates == 1 && !tc.fail {
				require.Nil(t, stored.Spec.TargetGroup)
				require.NotContains(t, stored.Labels, netext.LabelKeyForSourceName)
				require.NotContains(t, stored.Labels, netext.LabelKeyForSourceNamespace)
			}
		})
	}
}
