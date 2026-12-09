package ingresscontroller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	netv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type ingressConflictClient struct {
	client.Client
	updates int
}

// Update simulates an optimistic lock conflict on the first write.
func (c *ingressConflictClient) Update(ctx context.Context, obj runtime.Object, opts ...client.UpdateOption) error {
	c.updates++
	if c.updates == 1 {
		ingress := obj.(*netv1.Ingress)
		return apierrors.NewConflict(netv1.Resource("ingresses"), ingress.Name, errors.New("object was modified"))
	}
	return c.Client.Update(ctx, obj, opts...)
}

type ingressFinalizerCloud struct {
	cloud.LoadBalance
}

// IsNamespaced reports that the fixture does not require namespace credentials.
func (ingressFinalizerCloud) IsNamespaced() bool { return false }

// DescribeLoadBalancer returns the load balancer declared in the fixture.
func (ingressFinalizerCloud) DescribeLoadBalancer(region, _, name, _ string) (*cloud.LoadBalanceObject, error) {
	return &cloud.LoadBalanceObject{LbID: "lb-id", Region: region, Name: name}, nil
}

// DescribeTargetWithNs returns the same fixture for the IBM ownership check.
func (c ingressFinalizerCloud) DescribeTargetWithNs(_, region, id, name, _ string) (*cloud.LoadBalanceObject, error) {
	return c.DescribeLoadBalancer(region, id, name, "")
}

func TestIngressFinalizerRetry(t *testing.T) {
	for _, provider := range []string{constant.CloudTencent, constant.CloudIBM} {
		t.Run(provider, func(t *testing.T) {
			const region, lbName = "test-region", "test-balancer"
			const otherFinalizer = "example.com/other"
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, netv1.AddToScheme(scheme))
			require.NoError(t, corev1.AddToScheme(scheme))
			ingress := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{
				Name: "test-ingress", Namespace: "default", Finalizers: []string{otherFinalizer},
				Annotations: map[string]string{netv1.AnnotationKeyForLoadbalanceNames: lbName},
			}}
			ownership := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "ibm-cloud-provider-data"},
				Data:       map[string]string{"vpc_id": "test-vpc"},
			}
			k8s := &ingressConflictClient{Client: fake.NewFakeClientWithScheme(scheme, ingress, ownership)}
			events := record.NewFakeRecorder(1)
			lb := ingressFinalizerCloud{}
			converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{
				Cloud: provider, DefaultRegion: region,
			}, k8s, nil, lb, nil, gocache.New(gocache.NoExpiration, 0), gocache.New(gocache.NoExpiration, 0), events)
			require.NoError(t, err)
			r := &IngressReconciler{Ctx: ctx, Client: k8s, IngressConverter: converter, IngressEventer: events,
				Option: &option.ControllerOption{Cloud: provider}}
			req := ctrl.Request{NamespacedName: client.ObjectKey{Name: ingress.Name, Namespace: ingress.Namespace}}
			stored := &netv1.Ingress{}

			result, err := r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, 1, k8s.updates)
			require.NoError(t, k8s.Get(ctx, req.NamespacedName, stored))
			require.Equal(t, []string{otherFinalizer}, stored.Finalizers)
			require.Empty(t, stored.Status.Loadbalancers)
			if provider == constant.CloudIBM {
				require.Equal(t, ctrl.Result{Requeue: true, RequeueAfter: 5 * time.Second}, result)
			} else {
				require.Equal(t, ctrl.Result{}, result)
			}

			result, err = r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, ctrl.Result{}, result)
			require.Equal(t, 2, k8s.updates)
			require.NoError(t, k8s.Get(ctx, req.NamespacedName, stored))
			finalizers := []string{otherFinalizer, constant.FinalizerNameBcsIngressController}
			require.Equal(t, finalizers, stored.Finalizers)
			require.Empty(t, stored.Status.Loadbalancers)

			result, err = r.Reconcile(req)
			require.NoError(t, err)
			require.Equal(t, ctrl.Result{}, result)
			require.Equal(t, 2, k8s.updates)
			require.NoError(t, k8s.Get(ctx, req.NamespacedName, stored))
			require.Equal(t, finalizers, stored.Finalizers)
			require.Len(t, stored.Status.Loadbalancers, 1)
			require.Equal(t, lbName, stored.Status.Loadbalancers[0].LoadbalancerName)
		})
	}
}
