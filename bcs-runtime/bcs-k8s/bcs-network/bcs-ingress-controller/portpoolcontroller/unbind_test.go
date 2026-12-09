package portpoolcontroller

import (
	"context"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/portbindingcontroller"
	bcscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/pkg/common"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type inspectingPoolReader struct {
	client.Client
	onList func()
}

// List inspects the unpublished cache at each persistent recovery read.
func (c *inspectingPoolReader) List(ctx context.Context, list runtime.Object, opts ...client.ListOption) error {
	c.onList()
	return c.Client.List(ctx, list, opts...)
}

func TestUnbindRecoveryStates(t *testing.T) {
	for _, state := range []struct {
		name, binding, item string
	}{
		{"cleaning", constant.PortBindingStatusCleaning, constant.PortBindingItemStatusReady},
		{"deleting item", constant.PortBindingStatusCleaning, constant.PortBindingItemStatusDeleting},
		{"retained cleaned", constant.PortBindingStatusCleaned, constant.PortBindingItemStatusCleaned},
	} {
		for _, failure := range []string{"", "*v1.PortPoolList", "*v1.PortBindingList", "*v1.PodList", "*v1.NodeList"} {
			t.Run(state.name+"/"+failure, func(t *testing.T) {
				r, _ := rebuildPool(t, constant.PortPoolItemStatusReady, true, 38081)
				binding := &netextv1.PortBinding{}
				require.NoError(t, r.k8sClient.Get(context.Background(), types.NamespacedName{
					Name: "binding", Namespace: "default",
				}, binding))
				binding.Annotations = map[string]string{netextv1.PortPoolBindingAnnotationKeyKeepDuration: "1h"}
				binding.Finalizers = []string{constant.FinalizerNameBcsIngressController}
				binding.Status = netextv1.PortBindingStatus{
					Status: state.binding, UpdateTime: time.Now().Format(time.RFC3339Nano),
					PortBindingStatusList: []*netextv1.PortBindingStatusItem{{
						PoolName: "pool", PoolNamespace: "default", PoolItemName: "item",
						StartPort: 38080, Status: state.item,
					}},
				}
				require.NoError(t, r.k8sClient.Update(context.Background(), binding))
				persistentClient := r.k8sClient
				key := common.GetNamespacedNameKey("pool", "default")
				for restart := 0; restart < 2; restart++ {
					r.poolCache = portpoolcache.NewCache(constant.CloudIBM)
					r.k8sClient = &inspectingPoolReader{Client: persistentClient, onList: func() {
						require.False(t, r.poolCache.IsItemExisted(key, "item"), "incomplete recovery must not publish the pool")
						_, _, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, "")
						require.Error(t, err, "incomplete recovery must not allow a new allocation")
					}}
					if failure != "" {
						r.k8sClient = &failingPoolReader{Client: r.k8sClient, fail: failure}
						require.Error(t, r.initPortPoolCache())
						require.False(t, r.poolCache.IsItemExisted(key, "item"), "failed recovery must not publish the pool")
						_, _, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, "")
						require.Error(t, err)
						r.k8sClient = persistentClient
					}
					require.NoError(t, r.initPortPoolCache())
					require.True(t, r.poolCache.IsItemExisted(key, "item"))
					for _, item := range []string{"", "item"} {
						_, _, err := r.poolCache.AllocatePortBinding(key, constant.ProtocolTCP, item)
						require.Error(t, err, "another applicant must not obtain an unreleased port")
					}
				}
			})
		}
	}
}

func TestSegmentRecoveryAndDeletion(t *testing.T) {
	ctx := context.Background()
	initial, _ := rebuildPool(t, constant.PortPoolItemStatusReady, true, 38082)
	pool := &netextv1.PortPool{}
	require.NoError(t, initial.k8sClient.Get(ctx, types.NamespacedName{Name: "pool", Namespace: "default"}, pool))
	pool.Status.PoolItemStatuses[0].SegmentLength = 2
	binding := &netextv1.PortBinding{}
	key := types.NamespacedName{Name: "binding", Namespace: "default"}
	require.NoError(t, initial.k8sClient.Get(ctx, key, binding))
	binding.Spec.PortBindingList[0].EndPort = 38081
	binding.Spec.PortBindingList[0].PoolItemLoadBalancers = []*netextv1.IngressLoadBalancer{{LoadbalancerID: "lb", Region: "region"}}
	binding.Labels = map[string]string{utils.GenPortBindingLabel("pool", "default"): "item"}
	binding.Annotations = map[string]string{netextv1.PortPoolBindingAnnotationKeyKeepDuration: "1h"}
	binding.Finalizers = []string{constant.FinalizerNameBcsIngressController}
	now := metav1.Now()
	binding.DeletionTimestamp = &now
	binding.Status = netextv1.PortBindingStatus{Status: constant.PortBindingStatusCleaning, UpdateTime: bcscommon.FormatTime(time.Now()),
		PortBindingType: netextv1.PortBindingTypePod, PortBindingStatusList: []*netextv1.PortBindingStatusItem{{
			PoolName: "pool", PoolNamespace: "default", PoolItemName: "item", StartPort: 38080, EndPort: 38081, Status: constant.PortBindingItemStatusDeleting}}}
	h := &PortPoolItemHandler{PortPoolName: "pool", Namespace: "default"}
	ln := h.generateListener("region", "lb", constant.ProtocolTCP, "item", 38080, 38081, nil)
	ln.Status.Status = netextv1.ListenerStatusNotSynced

	cli := newPoolFake(t, pool, binding, ln)
	h.K8sClient = cli
	require.ErrorContains(t, h.checkPortPoolItemDeletion(&netextv1.PortPoolItemStatus{ItemName: "item", StartPort: 38080, EndPort: 38082,
		SegmentLength: 2, Status: constant.PortPoolItemStatusDeleting, PoolItemLoadBalancers: binding.Spec.PortBindingList[0].PoolItemLoadBalancers}),
		"port binding object found")

	r := &PortPoolReconciler{ctx: ctx, opts: &option.ControllerOption{}, k8sClient: cli, poolCache: portpoolcache.NewCache(constant.CloudIBM)}
	require.NoError(t, r.initPortPoolCache())
	poolKey := common.GetNamespacedNameKey("pool", "default")
	_, _, err := r.poolCache.AllocatePortBinding(poolKey, constant.ProtocolTCP, "")
	require.Error(t, err)

	pbr := portbindingcontroller.NewPortBindingReconciler(ctx, cli, r.poolCache, record.NewFakeRecorder(10), nil,
		&option.ControllerOption{Cloud: constant.CloudIBM, PortBindingCheckInterval: time.Second})
	ln.Status.Status = netextv1.ListenerStatusSynced
	require.NoError(t, cli.Status().Update(ctx, ln))
	_, err = pbr.Reconcile(ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	require.NoError(t, cli.Get(ctx, key, binding))
	require.Equal(t, constant.PortBindingStatusCleaned, binding.Status.Status)
	binding.Status.UpdateTime = bcscommon.FormatTime(time.Now().Add(-2 * time.Hour))
	require.NoError(t, cli.Status().Update(ctx, binding))
	_, err = pbr.Reconcile(ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	_, allocated, err := r.poolCache.AllocatePortBinding(poolKey, constant.ProtocolTCP, "item")
	require.NoError(t, err)
	require.Equal(t, [2]int{38080, 38081}, [2]int{allocated.StartPort, allocated.EndPort})
}
