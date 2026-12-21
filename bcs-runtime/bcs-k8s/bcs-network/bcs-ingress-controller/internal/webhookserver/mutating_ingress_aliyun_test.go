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

package webhookserver

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alibabacloud-go/tea/dara"
	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	aliyuncloud "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/conflicthandler"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	webhookLBRegion    = "cn-shanghai"
	webhookLBID        = "nlb-1"
	webhookLBNamespace = "test-ns"
)

// TestWebhookLBDiscovery covers admission target resolution and conflict checking.
func TestWebhookLBDiscovery(t *testing.T) {
	t.Run("conflict scan", testWebhookLBConflict)
	t.Run("lookup errors", testWebhookLBErrors)
	t.Run("candidate lookup without cache", testWebhookCandidateLookup)
}

func testWebhookCandidateLookup(t *testing.T) {
	lbClient := mock.NewMockLoadBalance(gomock.NewController(t))
	lbClient.EXPECT().IsNamespaced().Return(true).AnyTimes()
	expectWebhookDescribe(t, lbClient, webhookLBNamespace, webhookLBID, 1)
	ingress := webhookLBIngress("candidate", webhookLBNamespace, webhookLBID)
	server := newWebhookLBServer(t, lbClient, false)
	if _, err := server.mutateIngress(ingress, nil, admissionv1.Create); err != nil {
		t.Fatal(err)
	}
}

func testWebhookLBConflict(t *testing.T) {
	tests := []struct {
		name        string
		peerNS      string
		sharedCalls int32
		peerCalls   int32
	}{
		{name: "same namespace cold caches", peerNS: webhookLBNamespace, sharedCalls: 1},
		{name: "separate namespace isolated caches", peerNS: "peer-ns", sharedCalls: 1, peerCalls: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lbClient := mock.NewMockLoadBalance(gomock.NewController(t))
			lbClient.EXPECT().IsNamespaced().Return(true).AnyTimes()
			expectWebhookDescribe(t, lbClient, webhookLBNamespace, webhookLBID, tc.sharedCalls)
			if tc.peerNS != webhookLBNamespace {
				expectWebhookDescribe(t, lbClient, tc.peerNS, webhookLBID, tc.peerCalls)
			}

			ingress := webhookLBIngress("candidate", webhookLBNamespace, webhookLBID)
			oldIngress := ingress.DeepCopy()
			oldIngress.Spec.Rules[0].Port = 81
			peer := webhookLBIngress("existing", tc.peerNS, webhookLBID)
			server := newWebhookLBServer(t, lbClient, true, oldIngress, peer)

			_, err := server.mutateIngress(ingress, oldIngress, admissionv1.Update)
			want := fmt.Sprintf(constant.PortConflictMsg, constant.KindIngress, peer.Namespace, peer.Name,
				webhookLBRegion+":"+webhookLBID)
			if err == nil || err.Error() != want {
				t.Errorf("mutateIngress() error = %v, want %q", err, want)
			}
		})
	}
}

func expectWebhookDescribe(t *testing.T, lbClient *mock.MockLoadBalance, namespace, id string, want int32) {
	t.Helper()
	var describes atomic.Int32
	lb := &cloud.LoadBalanceObject{LbID: id, Region: webhookLBRegion, Type: "INTERNAL", VPCID: "vpc-example"}
	lbClient.EXPECT().DescribeLoadBalancerWithNs(namespace, webhookLBRegion, id, "", constant.ProtocolLayerTransport).
		DoAndReturn(func(_, _, _, _, _ string) (*cloud.LoadBalanceObject, error) {
			describes.Add(1)
			return lb, nil
		}).AnyTimes()
	t.Cleanup(func() {
		if got := describes.Load(); got != want {
			t.Errorf("DescribeLoadBalancerWithNs(%q, %q) calls = %d, want %d", namespace, id, got, want)
		}
	})
}

func testWebhookLBErrors(t *testing.T) {
	notFound := fmt.Errorf("load balancer unavailable: %w", cloud.ErrLoadbalancerNotFound)
	forbidden := &dara.SDKError{StatusCode: dara.Int(http.StatusForbidden), Code: dara.String("Forbidden.RAM")}
	tests := []struct {
		name       string
		op         admissionv1.Operation
		lookupErr  error
		admitCause error
	}{
		{name: "not found update allowed", op: admissionv1.Update, lookupErr: notFound},
		{name: "not found create rejected", op: admissionv1.Create, lookupErr: notFound, admitCause: notFound},
		{name: "forbidden update rejected", op: admissionv1.Update, lookupErr: forbidden, admitCause: forbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lbClient := mock.NewMockLoadBalance(gomock.NewController(t))
			lbClient.EXPECT().IsNamespaced().Return(true).AnyTimes()
			lbClient.EXPECT().DescribeLoadBalancerWithNs(webhookLBNamespace, webhookLBRegion, webhookLBID, "",
				constant.ProtocolLayerTransport).Return(nil, tc.lookupErr).Times(1)
			ingress := webhookLBIngress("candidate", webhookLBNamespace, webhookLBID)
			server := newWebhookLBServer(t, lbClient, true)

			var oldIngress *networkextensionv1.Ingress
			if tc.op == admissionv1.Update {
				oldIngress = ingress.DeepCopy()
			}
			_, err := server.mutateIngress(ingress, oldIngress, tc.op)
			if !errors.Is(err, tc.admitCause) {
				t.Fatalf("mutateIngress() error = %v, want cause %v", err, tc.admitCause)
			}
		})
	}
}

func webhookLBIngress(name, namespace string, ids ...string) *networkextensionv1.Ingress {
	addresses := make([]string, 0, len(ids))
	for _, id := range ids {
		addresses = append(addresses, webhookLBRegion+":"+id)
	}
	return &networkextensionv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Annotations: map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceIDs: strings.Join(addresses, ","),
			},
		},
		Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP}}},
	}
}

func newWebhookLBServer(t *testing.T, lbClient cloud.LoadBalance, withCache bool, objects ...runtime.Object) *Server {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := networkextensionv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cli := k8sfake.NewFakeClientWithScheme(scheme, objects...)
	var idCache, nameCache *gocache.Cache
	if withCache {
		idCache, nameCache = gocache.New(time.Minute, 0), gocache.New(time.Minute, 0)
	}
	validater := aliyuncloud.NewAliyunValidater(false)
	converter, err := generator.NewIngressConverter(
		&generator.IngressConverterOpt{DefaultRegion: webhookLBRegion, Cloud: constant.CloudAliyun}, cli, validater, webhookScopedLB{lbClient}, nil,
		idCache, nameCache, nil,
	)
	if err != nil {
		t.Fatalf("NewIngressConverter() error = %v", err)
	}
	return &Server{
		ingressValidater: validater,
		ingressConverter: converter,
		conflictHandler:  conflicthandler.NewConflictHandler(true, false, webhookLBRegion, cli, converter, nil),
	}
}

type webhookScopedLB struct{ cloud.LoadBalance }

func (lb webhookScopedLB) LBCacheNamespace(ns string) string {
	if lb.IsNamespaced() {
		return ns
	}
	return ""
}

// TestAliyunIngressProbeURL requires an explicit URL at admission for HTTP probes.
func TestAliyunIngressProbeURL(t *testing.T) {
	for _, tc := range []struct{ frontend, probe, target string }{
		{"HTTP", "", "alb-example"},
		{"HTTPS", "", "alb-example"},
		{"TCP", "http", "nlb-example"},
	} {
		t.Run(tc.frontend, func(t *testing.T) {
			lb := mock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
			server := newWebhookLBServer(t, lb, true)
			ing := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: "default",
					Annotations: map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceIDs: tc.target}},
				Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{
					Port: 443, Protocol: tc.frontend,
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{
						UptimeCheck: &networkextensionv1.UptimeCheckConfig{Enabled: true, Protocol: tc.probe},
					},
				}}},
			}
			if tc.frontend == "HTTPS" {
				ing.Spec.Rules[0].Certificate = &networkextensionv1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "example"}
			}
			_, err := server.mutateIngress(ing, nil, admissionv1.Create)
			require.ErrorContains(t, err, "url_list")
		})
	}
}

// TestAliyunPoolProbeURL covers the pool-wide Listener and per-binding probe declarations.
func TestAliyunPoolProbeURL(t *testing.T) {
	for _, level := range []string{"listener", "binding"} {
		t.Run(level, func(t *testing.T) {
			server := &Server{ingressValidater: aliyuncloud.NewAliyunValidater(false)}
			cfg := &networkextensionv1.UptimeCheckConfig{Enabled: true, Protocol: "http"}
			item := &networkextensionv1.PortPoolItem{
				ItemName: "item", Protocol: "TCP", LoadBalancerIDs: []string{"nlb-example"},
				StartPort: 30000, EndPort: 30001,
			}
			pool := &networkextensionv1.PortPool{Spec: networkextensionv1.PortPoolSpec{
				PoolItems: []*networkextensionv1.PortPoolItem{item},
			}}
			if level == "listener" {
				pool.Spec.ListenerAttribute = &networkextensionv1.IngressListenerAttribute{UptimeCheck: cfg}
			} else {
				item.UptimeCheck = cfg
			}
			require.ErrorContains(t, server.checkPortPool(pool), "url_list")
			cfg.URLList = []string{"https://example.invalid/health"}
			require.NoError(t, server.checkPortPool(pool))
		})
	}
}
