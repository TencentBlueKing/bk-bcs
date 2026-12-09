package ingresscontroller

import (
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/ingresscache"
	netv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestHTTPRouteEndpointEvents(t *testing.T) {
	for _, action := range []string{"create", "update", "delete"} {
		t.Run(action, func(t *testing.T) {
			cache := ingresscache.NewDefaultCache("")
			ingress := &netv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "default-http", Namespace: "default"},
				Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{
					Protocol: "HTTP", Services: []netv1.ServiceRoute{{ServiceName: "backend"}},
					Routes: []netv1.Layer7Route{{Services: []netv1.ServiceRoute{{ServiceName: "route"}}}},
				}}},
			}
			cache.Add(ingress)
			filter := NewEndpointsFilter(nil, cache)
			queue := workqueue.NewRateLimitingQueue(workqueue.DefaultControllerRateLimiter())
			defer queue.ShutDown()
			for _, removed := range []bool{false, true} {
				if removed {
					cache.Remove(ingress)
				}
				for _, serviceName := range []string{"backend", "route"} {
					eps := &corev1.Endpoints{ObjectMeta: metav1.ObjectMeta{Name: serviceName, Namespace: "default"}}
					switch action {
					case "create":
						filter.Create(event.CreateEvent{Object: eps}, queue)
					case "update":
						filter.Update(event.UpdateEvent{ObjectOld: eps.DeepCopy(), ObjectNew: eps}, queue)
					case "delete":
						filter.Delete(event.DeleteEvent{Object: eps}, queue)
					}
					if removed || serviceName == "backend" {
						if queue.Len() != 0 {
							t.Fatalf("unrelated service %q queued ingress (removed=%v)", serviceName, removed)
						}
						continue
					}
					if queue.Len() != 1 {
						t.Fatalf("route backend event queue length = %d", queue.Len())
					}
					item, _ := queue.Get()
					request := item.(reconcile.Request)
					queue.Done(item)
					if request.Name != ingress.Name || request.Namespace != ingress.Namespace {
						t.Fatalf("wrong ingress queued: %+v", request)
					}
				}
			}
		})
	}
}
