package portpoolcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newPoolFake(t *testing.T, objs ...runtime.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, netextv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	return fake.NewFakeClientWithScheme(scheme, objs...)
}

func rebuildPool(t *testing.T, state string, occupied bool, end uint32) (*PortPoolReconciler, *netextv1.PortPoolItemStatus) {
	t.Helper()
	status := &netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: end, SegmentLength: 1, Protocol: []string{constant.ProtocolTCP}, Status: state}
	pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}, Status: netextv1.PortPoolStatus{PoolItemStatuses: []*netextv1.PortPoolItemStatus{status}}}
	objs := []runtime.Object{pool}
	if occupied {
		objs = append(objs, &netextv1.PortBinding{ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: "default"}, Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 38080}}}})
	}
	r := &PortPoolReconciler{ctx: context.Background(), opts: &option.ControllerOption{},
		k8sClient: newPoolFake(t, objs...),
		poolCache: portpoolcache.NewCache(constant.CloudIBM),
	}
	require.NoError(t, r.initPortPoolCache())
	return r, status
}

func TestRebuiltAllocationMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, state       string
		occupied, allowed bool
	}{
		{"unconfirmed", constant.PortPoolItemStatusNotReady, false, false},
		{"confirmed free", constant.PortPoolItemStatusReady, false, true},
		{"persistently occupied", constant.PortPoolItemStatusReady, true, false},
	} {
		for _, mode := range []struct {
			name, item string
			cold       bool
		}{
			{name: "running automatic"}, {name: "running specified", item: "item"},
			{name: "cold automatic", cold: true}, {name: "cold specified", item: "item", cold: true},
		} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				initial := tc.state
				if !mode.cold {
					initial = constant.PortPoolItemStatusInitialize
				}
				r, status := rebuildPool(t, initial, tc.occupied, 38081)
				key := common.GetNamespacedNameKey("pool", "default")
				if !mode.cold {
					status.Status = tc.state
					require.NoError(t, r.poolCache.SetPortPoolItemStatus(key, status.DeepCopy()))
				}
				_, port, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, mode.item)
				if tc.allowed {
					require.NoError(t, err)
					require.Equal(t, 38080, port.StartPort)
				} else {
					require.Error(t, err)
				}
			})
		}
	}
}

func TestRebuiltOccupancyTransitions(t *testing.T) {
	for _, named := range []bool{false, true} {
		name := "automatic"
		if named {
			name = "specified"
		}
		t.Run(name, func(t *testing.T) {
			r, status := rebuildPool(t, constant.PortPoolItemStatusNotReady, true, 38083)
			key := common.GetNamespacedNameKey("pool", "default")
			item := ""
			if named {
				item = "item"
			}
			require.True(t, r.poolCache.IsItemExisted(key, "item"))
			_, _, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, item)
			require.Error(t, err)
			status.Status = constant.PortPoolItemStatusReady
			require.NoError(t, r.poolCache.SetPortPoolItemStatus(key, status.DeepCopy()))
			_, port, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, item)
			require.NoError(t, err)
			require.Equal(t, 38081, port.StartPort)
			status.Status = constant.PortPoolItemStatusNotReady
			require.NoError(t, r.poolCache.SetPortPoolItemStatus(key, status.DeepCopy()))
			_, _, err = r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, item)
			require.Error(t, err)
			status.Status = constant.PortPoolItemStatusReady
			require.NoError(t, r.poolCache.SetPortPoolItemStatus(key, status.DeepCopy()))
			_, port, err = r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, item)
			require.NoError(t, err)
			require.Equal(t, 38082, port.StartPort)
			_, _, err = r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, item)
			require.Error(t, err)
		})
	}
}

type failingPoolReader struct {
	client.Client
	fail string
}

// List injects the selected resource read failure for cache recovery tests.
func (c *failingPoolReader) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	if fmt.Sprintf("%T", list) == c.fail {
		return fmt.Errorf("injected list failure: %s", c.fail)
	}
	return c.Client.List(ctx, list, opts...)
}

func TestCacheRecoveryFailures(t *testing.T) {
	for _, source := range []string{"binding", "pod", "node"} {
		for _, failure := range []string{"pool list", "binding list", "pod list", "node list", "pod parse", "node parse", "none"} {
			t.Run(source+"/"+failure, func(t *testing.T) {
				item := &netextv1.PortBindingItem{PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", Protocol: constant.ProtocolTCP, StartPort: 38080}
				encoded, err := json.Marshal([]*netextv1.PortBindingItem{item})
				require.NoError(t, err)
				pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}, Status: netextv1.PortPoolStatus{PoolItemStatuses: []*netextv1.PortPoolItemStatus{{ItemName: "item", StartPort: 38080, EndPort: 38082, SegmentLength: 1, Protocol: []string{constant.ProtocolTCP}, Status: constant.PortPoolItemStatusReady}}}}
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default", Annotations: map[string]string{}}}
				node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Annotations: map[string]string{}}}
				objects := []runtime.Object{pool, pod, node}
				switch source {
				case "binding":
					objects = append(objects, &netextv1.PortBinding{ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: "default"}, Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{item}}})
				case "pod":
					pod.Annotations[constant.AnnotationForPortPoolBindings] = string(encoded)
				case "node":
					node.Annotations[constant.AnnotationForPortPoolBindings] = string(encoded)
				}
				goodClient := newPoolFake(t, objects...)
				reader := &failingPoolReader{Client: goodClient}
				switch failure {
				case "pool list":
					reader.fail = "*v1.PortPoolList"
				case "binding list":
					reader.fail = "*v1.PortBindingList"
				case "pod list":
					reader.fail = "*v1.PodList"
				case "node list":
					reader.fail = "*v1.NodeList"
				case "pod parse":
					pod.Annotations[constant.AnnotationForPortPoolBindings] = "invalid-json"
				case "node parse":
					node.Annotations[constant.AnnotationForPortPoolBindings] = "invalid-json"
				}
				if failure == "pod parse" || failure == "node parse" {
					reader.Client = newPoolFake(t, objects...)
				}
				r := &PortPoolReconciler{ctx: context.Background(), opts: &option.ControllerOption{NodePortBindingNs: "default"},
					k8sClient: reader,
					poolCache: portpoolcache.NewCache(constant.CloudIBM),
				}
				key := common.GetNamespacedNameKey("pool", "default")
				if failure != "none" {
					for retry := 0; retry < 2; retry++ {
						err = r.initPortPoolCache()
						require.Error(t, err)
						_, _, allocErr := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, "")
						require.Error(t, allocErr, "failed recovery must not expose a persistently occupied port")
					}
				}
				r.k8sClient = goodClient
				for restart := 0; restart < 2; restart++ {
					require.NoError(t, r.initPortPoolCache())
					_, port, allocErr := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, "")
					require.NoError(t, allocErr)
					require.Equal(t, 38081, port.StartPort, "persistent occupancy must survive recovery and restart")
					r.poolCache = portpoolcache.NewCache(constant.CloudIBM)
				}
			})
		}
	}
}

func TestIBMCacheTCPOnly(t *testing.T) {
	status := &netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: 38081, SegmentLength: 1, Protocol: []string{constant.ProtocolTCP}, Status: constant.PortPoolItemStatusReady}
	pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}, Spec: netextv1.PortPoolSpec{PoolItems: []*netextv1.PortPoolItem{{ItemName: "item"}}}, Status: netextv1.PortPoolStatus{PoolItemStatuses: []*netextv1.PortPoolItemStatus{status}}}
	r := &PortPoolReconciler{ctx: context.Background(), opts: &option.ControllerOption{Cloud: constant.CloudIBM}, k8sClient: newPoolFake(t, pool)}
	for restart := 0; restart < 2; restart++ {
		r.poolCache = portpoolcache.NewCache(constant.CloudIBM)
		require.NoError(t, r.initPortPoolCache())
		key := common.GetNamespacedNameKey("pool", "default")
		require.Equal(t, []string{constant.ProtocolTCP}, r.poolCache.GetPortPoolMap()[key].ItemList[0].ProtocolList)
		_, _, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolUDP, "item")
		require.Error(t, err)
		_, _, err = r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, "item")
		require.NoError(t, err)
	}
}

func TestPoolStatusItemAssociation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order []string
	}{
		{"ordered", []string{"first", "second"}},
		{"reversed", []string{"second", "first"}},
		{"deleting inserted", []string{"deleted", "second", "first"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := &netextv1.PortPool{ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"}}
			objects := []runtime.Object{}
			for _, name := range []string{"first", "second"} {
				pool.Spec.PoolItems = append(pool.Spec.PoolItems, &netextv1.PortPoolItem{ItemName: name})
				objects = append(objects, &netextv1.PortBinding{
					ObjectMeta: metav1.ObjectMeta{
						Name: name, Namespace: "default",
						Labels: map[string]string{utils.GenPortBindingLabel("pool", "default"): name},
					},
					Spec: netextv1.PortBindingSpec{PortBindingList: []*netextv1.PortBindingItem{{
						PoolName: "pool", PoolNamespace: "default", PoolItemName: name,
					}}},
				})
			}
			for _, name := range tc.order {
				status := &netextv1.PortPoolItemStatus{
					ItemName: name, PoolItemLoadBalancers: []*netextv1.IngressLoadBalancer{{LoadbalancerID: name}},
				}
				if name == "deleted" {
					status.Status = constant.PortPoolItemStatusDeleting
				}
				pool.Status.PoolItemStatuses = append(pool.Status.PoolItemStatuses, status)
			}
			h := &PortPoolHandler{k8sClient: newPoolFake(t, objects...)}
			require.NoError(t, h.ensurePortBinding(context.Background(), pool))
			for _, item := range pool.Spec.PoolItems {
				binding := &netextv1.PortBinding{}
				require.NoError(t, h.k8sClient.Get(context.Background(),
					types.NamespacedName{Namespace: "default", Name: item.ItemName}, binding))
				require.Equal(t, item.ItemName, binding.Spec.PortBindingList[0].PoolItemLoadBalancers[0].LoadbalancerID)
			}
		})
	}
}

func TestPoolMissingStatusRetry(t *testing.T) {
	pool := &netextv1.PortPool{
		ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
		Spec:       netextv1.PortPoolSpec{PoolItems: []*netextv1.PortPoolItem{{ItemName: "item"}}},
	}
	h := &PortPoolHandler{k8sClient: newPoolFake(t)}
	for retry := 0; retry < 2; retry++ {
		require.ErrorContains(t, h.ensurePortBinding(context.Background(), pool), "pool default/pool item item has no status")
	}
	pool.Status.PoolItemStatuses = []*netextv1.PortPoolItemStatus{{ItemName: "item"}}
	require.NoError(t, h.ensurePortBinding(context.Background(), pool))
}

type finalizerRetryClient struct {
	client.Client
	updates int
}

// Update fails the first write and delegates subsequent writes to the fake client.
func (c *finalizerRetryClient) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	c.updates++
	if c.updates == 1 {
		return fmt.Errorf("temporary finalizer update failure")
	}
	return c.Client.Update(ctx, obj, opts...)
}

type finalizerRetryCloud struct {
	cloud.LoadBalance
	describes int
}

// IsNamespaced returns false for the test stub.
func (c *finalizerRetryCloud) IsNamespaced() bool {
	return false
}

// DescribeLoadBalancer records the target lookup and returns a local fixture.
func (c *finalizerRetryCloud) DescribeLoadBalancer(region, id, _, _ string) (*cloud.LoadBalanceObject, error) {
	c.describes++
	return &cloud.LoadBalanceObject{LbID: id, Region: region}, nil
}

func TestPortPoolFinalizerRetry(t *testing.T) {
	retry := ctrl.Result{Requeue: true, RequeueAfter: 5 * time.Second}
	for _, tc := range []struct {
		provider string
		want     ctrl.Result
	}{
		{provider: constant.CloudIBM, want: retry},
		{provider: constant.CloudTencent, want: retry},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			const region = "us-south"
			ctx := context.Background()
			pool := &netextv1.PortPool{
				ObjectMeta: metav1.ObjectMeta{Name: "pool", Namespace: "default"},
				Spec: netextv1.PortPoolSpec{PoolItems: []*netextv1.PortPoolItem{{
					ItemName: "item", LoadBalancerIDs: []string{"lb-test"},
					StartPort: 38080, EndPort: 38081, Protocol: constant.ProtocolTCP,
				}}},
			}
			metadata := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: "ibm-cloud-provider-data", Namespace: "kube-system"},
				Data:       map[string]string{"vpc_id": "fixture-vpc"},
			}
			k8s := &finalizerRetryClient{Client: newPoolFake(t, pool, metadata)}
			lb := &finalizerRetryCloud{}
			r := &PortPoolReconciler{
				ctx: ctx, opts: &option.ControllerOption{Cloud: tc.provider, Region: region},
				k8sClient: k8s, lbClient: lb, poolCache: portpoolcache.NewCache(tc.provider),
				lbIDCache: gocache.New(gocache.NoExpiration, 0),
			}
			req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: pool.Namespace, Name: pool.Name}}
			stored := &netextv1.PortPool{}
			listeners := &netextv1.ListenerList{}

			got, err := r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, 1, k8s.updates)
			require.NoError(t, k8s.Get(ctx, req.NamespacedName, stored))
			require.Empty(t, stored.Finalizers)
			require.Equal(t, pool.Status, stored.Status)
			require.NoError(t, k8s.List(ctx, listeners))
			require.Empty(t, listeners.Items)
			require.Zero(t, lb.describes)
			require.Equal(t, tc.want, got)
			if tc.provider != constant.CloudIBM {
				return
			}

			got, err = r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, ctrl.Result{}, got)
			require.Equal(t, 2, k8s.updates)
			require.NoError(t, k8s.Get(ctx, req.NamespacedName, stored))
			require.Equal(t, []string{constant.FinalizerNameBcsIngressController}, stored.Finalizers)
			require.Equal(t, pool.Status, stored.Status)
			require.NoError(t, k8s.List(ctx, listeners))
			require.Empty(t, listeners.Items)
			require.Zero(t, lb.describes)

			got, err = r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, retry, got)
			require.Equal(t, 1, lb.describes)
			require.NoError(t, k8s.List(ctx, listeners))
			require.Len(t, listeners.Items, 1)
			listener := &listeners.Items[0]
			listener.Status.ListenerID = "listener-id"
			listener.Status.Status = netextv1.ListenerStatusSynced
			require.NoError(t, k8s.Status().Update(ctx, listener))

			got, err = r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, ctrl.Result{Requeue: true, RequeueAfter: 20 * time.Minute}, got)
			require.Equal(t, 1, lb.describes)
			require.NoError(t, k8s.Get(ctx, req.NamespacedName, stored))
			require.Equal(t, []string{constant.FinalizerNameBcsIngressController}, stored.Finalizers)
			require.Len(t, stored.Status.PoolItemStatuses, 1)
			require.Equal(t, constant.PortPoolItemStatusReady, stored.Status.PoolItemStatuses[0].Status)
		})
	}
}
