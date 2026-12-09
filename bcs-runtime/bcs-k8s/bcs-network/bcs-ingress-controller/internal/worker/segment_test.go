package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestSegmentStatusProjection(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, netextv1.AddToScheme(scheme))
	ln := &netextv1.Listener{
		ObjectMeta: metav1.ObjectMeta{Name: "segment", Namespace: "default"},
		Spec:       netextv1.ListenerSpec{LoadbalancerID: "lb", Port: 38080, EndPort: 38081, Protocol: "TCP"},
		Status:     netextv1.ListenerStatus{ListenerID: "old-id", Status: netextv1.ListenerStatusSynced},
	}
	k8s := fake.NewFakeClientWithScheme(scheme, ln)
	for _, step := range []struct {
		name, id string
		err      error
	}{
		{name: "missing child invalidates ready", err: errors.New("lb port 38081 pool pending")},
		{name: "all children confirmed", id: "segment-id"},
		{name: "lost child after recovery", err: errors.New("lb port 38080 listener missing")},
	} {
		t.Run(step.name, func(t *testing.T) {
			current := &netextv1.Listener{}
			key := types.NamespacedName{Name: ln.Name, Namespace: ln.Namespace}
			require.NoError(t, k8s.Get(context.Background(), key, current))
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			lb := mock.NewMockLoadBalance(ctrl)
			lb.EXPECT().EnsureSegmentListener("region", current).Return(step.id, step.err)
			h := NewEventHandler(EventHandlerOption{Region: "region", LbID: "lb", LbClient: lb, K8sCli: k8s})
			defer h.eventQueue.ShutDown()
			err := h.ensureListener(current)
			stored := &netextv1.Listener{}
			require.NoError(t, k8s.Get(context.Background(), key, stored))
			if step.err != nil {
				require.Error(t, err)
				require.Equal(t, netextv1.ListenerStatusNotSynced, stored.Status.Status)
				require.Equal(t, current.Status.ListenerID, stored.Status.ListenerID)
				require.Contains(t, stored.Status.Msg, step.err.Error())
			} else {
				require.NoError(t, err)
				require.Equal(t, netextv1.ListenerStatusSynced, stored.Status.Status)
				require.Equal(t, step.id, stored.Status.ListenerID)
			}
		})
	}
}
