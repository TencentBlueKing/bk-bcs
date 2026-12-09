package portbindingcontroller

import (
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	bcscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/pkg/common"
	netext "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// TestSegmentRetainRelease checks the parent sync gate and complete range release.
func TestSegmentRetainRelease(t *testing.T) {
	for _, boundary := range []string{"normal", "delete failure", "finalizer failure"} {
		t.Run(boundary, func(t *testing.T) {
			f := newUnbindFixture(t)
			item := f.binding.Spec.PortBindingList[0]
			item.EndPort = item.StartPort + 1
			f.binding.Status.PortBindingStatusList[0].EndPort = item.EndPort
			f.binding.Finalizers = []string{constant.FinalizerNameBcsIngressController}
			f.binding.Annotations = map[string]string{netext.PortPoolBindingAnnotationKeyKeepDuration: "1h"}
			require.NoError(t, f.cli.Update(f.ctx, f.binding))
			require.NoError(t, f.cli.Delete(f.ctx, f.listener))
			f.listener.Name = common.GetListenerNameWithProtocol("lb", item.Protocol, item.StartPort, item.EndPort)
			f.listener.Spec.EndPort = item.EndPort
			f.listener.ResourceVersion = ""
			require.NoError(t, f.cli.Create(f.ctx, f.listener))
			f.reload(t)
			require.Equal(t, item.EndPort, f.binding.Spec.PortBindingList[0].EndPort)
			require.Equal(t, item.EndPort, f.binding.Status.PortBindingStatusList[0].EndPort)
			require.Equal(t, item.EndPort, f.listener.Spec.EndPort)

			cache := portpoolcache.NewCache(constant.CloudIBM)
			poolKey := common.GetNamespacedNameKey(item.PoolName, item.PoolNamespace)
			require.NoError(t, cache.AddPortPoolItem(poolKey, netext.PortPoolAllocatePolicyDefault, &netext.PortPoolItemStatus{
				ItemName: item.PoolItemName, StartPort: uint32(item.StartPort), EndPort: uint32(item.EndPort + 1),
				SegmentLength: 2, Protocol: []string{item.Protocol}, Status: constant.PortPoolItemStatusReady,
			}))
			cache.SetPortBindingUsed(item, netext.PortBindingTypePod, "default", "backend")
			ports := cache.GetPortPoolMap()[poolKey].ItemList[0].PortListMap[item.Protocol].Ports
			require.Len(t, ports, 1)
			require.Equal(t, item.StartPort, ports[0].StartPort)
			require.Equal(t, item.EndPort, ports[0].EndPort)
			occupied := func() {
				require.True(t, ports[0].IsUsed(), "the complete segment remains one occupied cache entry")
				_, _, err := cache.AllocatePortBinding(poolKey, item.Protocol, item.PoolItemName)
				require.Error(t, err)
			}
			cli := &unbindLifecycleClient{Client: f.cli, beforeWrite: occupied}
			reconciler := NewPortBindingReconciler(f.ctx, f.cli, cache, nil, nil, &option.ControllerOption{
				Cloud: constant.CloudIBM, PortBindingCheckInterval: time.Second,
			})
			// IBM child completion is aggregated into the parent Listener sync status.
			for attempt := 0; attempt < 2; attempt++ {
				result, err := reconciler.cleanPortBinding(f.binding)
				require.NoError(t, err)
				require.True(t, result.Requeue)
				f.reload(t)
				require.Nil(t, f.listener.Spec.TargetGroup)
				require.Equal(t, netext.ListenerStatusNotSynced, f.listener.Status.Status)
				require.Equal(t, constant.PortBindingStatusCleaning, f.binding.Status.Status)
				require.Equal(t, constant.PortBindingItemStatusDeleting, f.binding.Status.PortBindingStatusList[0].Status)
				require.Equal(t, item.EndPort, f.binding.Status.PortBindingStatusList[0].EndPort)
				occupied()
			}
			require.Empty(t, cli.writes)
			f.listener.Status.Status = netext.ListenerStatusSynced
			require.NoError(t, f.cli.Status().Update(f.ctx, f.listener))
			_, err := reconciler.cleanPortBinding(f.binding)
			require.NoError(t, err)
			f.reload(t)
			require.Equal(t, constant.PortBindingStatusCleaned, f.binding.Status.Status)
			require.Equal(t, constant.PortBindingItemStatusCleaned, f.binding.Status.PortBindingStatusList[0].Status)
			reconciler.k8sClient = cli
			occupied()
			result, err := reconciler.cleanPortBinding(f.binding)
			require.NoError(t, err)
			require.True(t, result.Requeue)
			require.Empty(t, cli.writes)
			occupied()

			f.binding.Status.UpdateTime = bcscommon.FormatTime(time.Now().Add(-2 * time.Hour))
			require.NoError(t, f.cli.Status().Update(f.ctx, f.binding))
			if boundary == "delete failure" {
				cli.failDelete = true
				result, err = reconciler.cleanPortBinding(f.binding)
				require.NoError(t, err)
				require.True(t, result.Requeue)
				f.reload(t)
				require.Nil(t, f.binding.DeletionTimestamp)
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
				occupied()
				cli.failFinalizer = false
			}
			_, err = reconciler.cleanPortBinding(f.binding)
			require.NoError(t, err)
			require.True(t, apierrors.IsNotFound(f.cli.Get(f.ctx, client.ObjectKey{Name: f.binding.Name, Namespace: f.binding.Namespace}, &netext.PortBinding{})))
			require.False(t, ports[0].IsUsed())
			want := []string{"delete", "finalizer"}
			if boundary == "delete failure" {
				want = []string{"delete", "delete", "finalizer"}
			}
			if boundary == "finalizer failure" {
				want = []string{"delete", "finalizer", "finalizer"}
			}
			require.Equal(t, want, cli.writes)
			_, allocated, err := cache.AllocatePortBinding(poolKey, item.Protocol, item.PoolItemName)
			require.NoError(t, err)
			require.Equal(t, item.StartPort, allocated.StartPort)
			require.Equal(t, item.EndPort, allocated.EndPort)
			cache.SetPortBindingUsed(item, netext.PortBindingTypePod, "default", "next-backend")
			occupied()
		})
	}
}
