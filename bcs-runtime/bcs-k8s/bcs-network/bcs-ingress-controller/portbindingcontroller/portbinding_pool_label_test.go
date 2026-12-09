package portbindingcontroller

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	netext "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestCreatePortBindingLabels checks each declared pool gets its label key.
func TestCreatePortBindingLabels(t *testing.T) {
	for _, tc := range []struct {
		name, namespace string
		items           []*netext.PortBindingItem
		want            map[string]string
	}{
		{
			name:      "each pool key",
			namespace: "app",
			items: []*netext.PortBindingItem{
				{PoolName: "shared", PoolNamespace: "pools", PoolItemName: "first"},
				{PoolName: "shared", PoolNamespace: "pools", PoolItemName: "second"},
				{PoolName: "other", PoolNamespace: "svc", PoolItemName: "solo"},
			},
			want: map[string]string{
				utils.GenPortBindingLabel("shared", "pools"): "second",
				utils.GenPortBindingLabel("other", "svc"):    "solo",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.items)
			require.NoError(t, err)
			scheme := runtime.NewScheme()
			require.NoError(t, netext.AddToScheme(scheme))
			cli := fake.NewFakeClientWithScheme(scheme)
			pbr := &PortBindingReconciler{k8sClient: cli}
			result, err := pbr.createPortBinding(netext.PortBindingTypePod, tc.namespace, "backend", map[string]string{
				constant.AnnotationForPortPoolBindings: string(raw),
			})
			require.NoError(t, err)
			require.False(t, result.Requeue)
			got := &netext.PortBinding{}
			require.NoError(t, cli.Get(context.Background(), client.ObjectKey{Name: "backend", Namespace: tc.namespace}, got))
			for key, itemName := range tc.want {
				require.Equal(t, itemName, got.Labels[key])
			}
		})
	}
}
