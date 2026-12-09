package ingresscache

import (
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	netv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestServiceCacheIndexes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protocol  string
		routes    bool
		ruleCount int
	}{
		{name: "HTTP", protocol: "HTTP", routes: true},
		{name: "HTTPS", protocol: "HTTPS", routes: true},
		{name: "TCP", protocol: "TCP", ruleCount: 1},
		{name: "UDP", protocol: "UDP", ruleCount: 1},
		{name: "TCP SNI", protocol: "TCP", routes: true, ruleCount: 1},
	} {
		for _, kind := range []string{netv1.ServiceKindNativeService, netv1.ServiceKindMultiClusterService} {
			for _, namespace := range []string{"", "other"} {
				t.Run(tc.name+kind+namespace, func(t *testing.T) {
					cloud := constant.CloudTencent
					if tc.name == "TCP SNI" {
						cloud = constant.CloudIBM
					}
					cache := NewDefaultCache(cloud)
					ingress := &netv1.Ingress{
						ObjectMeta: metav1.ObjectMeta{Name: "service-index", Namespace: "default"},
						Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{
							Protocol: tc.protocol, Services: []netv1.ServiceRoute{{
								ServiceKind: kind, ServiceName: "backend", ServiceNamespace: namespace,
							}},
						}}},
					}
					if tc.routes {
						ingress.Spec.Rules[0].Routes = []netv1.Layer7Route{{
							Domain:   "example.invalid",
							Services: []netv1.ServiceRoute{{ServiceKind: kind, ServiceName: "route", ServiceNamespace: namespace}},
						}}
						if tc.protocol == "TCP" {
							ingress.Spec.Rules[0].ListenerAttribute = &netv1.IngressListenerAttribute{SniSwitch: 1}
						}
					}
					ns := namespace
					if ns == "" {
						ns = ingress.Namespace
					}
					cache.Add(ingress)
					if got := cache.GetRelatedIngressOfService(kind, ns, "backend"); len(got) != tc.ruleCount {
						t.Fatalf("rule service associations: got %+v, want %d", got, tc.ruleCount)
					}
					if tc.routes {
						got := cache.GetRelatedIngressOfService(kind, ns, "route")
						if len(got) != 1 || got[0].Name != ingress.Name || got[0].Namespace != ingress.Namespace {
							t.Fatalf("route service association incorrect: %+v", got)
						}
					}
					cache.Remove(ingress)
					if len(cache.GetRelatedIngressOfService(kind, ns, "backend")) != 0 || len(cache.GetRelatedIngressOfService(kind, ns, "route")) != 0 {
						t.Fatal("removed ingress still associated")
					}
					updated := ingress.DeepCopy()
					updated.Spec.Rules[0].Services[0].ServiceName = "replacement"
					if tc.routes {
						updated.Spec.Rules[0].Routes[0].Services[0].ServiceName = "route-replacement"
					}
					cache.Add(updated)
					if len(cache.GetRelatedIngressOfService(kind, ns, "backend")) != 0 || len(cache.GetRelatedIngressOfService(kind, ns, "replacement")) != tc.ruleCount {
						t.Fatal("rule service replacement association incorrect")
					}
					if tc.routes && (len(cache.GetRelatedIngressOfService(kind, ns, "route")) != 0 || len(cache.GetRelatedIngressOfService(kind, ns, "route-replacement")) != 1) {
						t.Fatal("route service replacement association incorrect")
					}
					cache.Remove(updated)
					if len(cache.GetRelatedIngressOfService(kind, ns, "replacement")) != 0 || len(cache.GetRelatedIngressOfService(kind, ns, "route-replacement")) != 0 {
						t.Fatal("removed replacement ingress still associated")
					}
				})
			}
		}
	}
}
