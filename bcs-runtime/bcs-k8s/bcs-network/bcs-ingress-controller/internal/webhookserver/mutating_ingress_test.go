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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	aliyuncloud "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aws"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/azure"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/gcp"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm"
	cloudmock "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/tencentcloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/conflicthandler"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"

	v1 "k8s.io/api/admission/v1"
	k8scorev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

type sniAdmissionCase struct {
	name        string
	validater   cloud.Validater
	operation   v1.Operation
	oldSNI      int
	newSNI      int
	missingLB   bool
	conflict    bool
	unsupported bool
	emptyTCP    bool
	emptyMode   bool
	newMapping  bool
	wantError   string
}

func TestIngressSNIAdmission(t *testing.T) {
	testCases := []sniAdmissionCase{
		{name: "ibm empty TLS mode create", validater: ibm.NewValidater(), operation: v1.Create, emptyMode: true, wantError: "spec.rules[0].certificate.mode: invalid tls mod , available [UNIDIRECTIONAL, MUTUAL]"},
		{name: "ibm empty TLS mode update", validater: ibm.NewValidater(), operation: v1.Update, emptyMode: true, wantError: "spec.rules[0].certificate.mode: invalid tls mod , available [UNIDIRECTIONAL, MUTUAL]"},
		{name: "ibm empty TLS mode delete", validater: ibm.NewValidater(), operation: v1.Delete, emptyMode: true},
		{name: "ibm SNI mapping create", validater: ibm.NewValidater(), operation: v1.Create, newSNI: 1, emptyTCP: true, newMapping: true, wantError: "portMappings.listenerAttribute.sniSwitch"},
		{name: "ibm empty SNI withdrawal", validater: ibm.NewValidater(), operation: v1.Update, oldSNI: 1, newSNI: 1, emptyTCP: true},
		{name: "ibm disable", validater: ibm.NewValidater(), operation: v1.Update, oldSNI: 1},
		{name: "ibm enable", validater: ibm.NewValidater(), operation: v1.Update, newSNI: 1},
		{name: "ibm create", validater: ibm.NewValidater(), operation: v1.Create, newSNI: 1},
		{name: "ibm unchanged", validater: ibm.NewValidater(), operation: v1.Update, oldSNI: 1, newSNI: 1},
		{name: "ibm unsupported create", validater: ibm.NewValidater(), operation: v1.Create, unsupported: true, wantError: "ibm listener rejected: field listenerAttribute.maxRate is not supported"},
		{name: "ibm unsupported update", validater: ibm.NewValidater(), operation: v1.Update, unsupported: true, wantError: "ibm listener rejected: field listenerAttribute.maxRate is not supported"},
		{name: "ibm disable validates lb", validater: ibm.NewValidater(), operation: v1.Update, oldSNI: 1, missingLB: true, wantError: "not associated with lb instance"},
		{name: "ibm enable validates lb", validater: ibm.NewValidater(), operation: v1.Update, newSNI: 1, missingLB: true, wantError: "not associated with lb instance"},
		{name: "ibm create validates lb", validater: ibm.NewValidater(), operation: v1.Create, newSNI: 1, missingLB: true, wantError: "not associated with lb instance"},
		{name: "ibm unchanged validates lb", validater: ibm.NewValidater(), operation: v1.Update, oldSNI: 1, newSNI: 1, missingLB: true, wantError: "not associated with lb instance"},
		{name: "ibm disable checks conflicts", validater: ibm.NewValidater(), operation: v1.Update, oldSNI: 1, conflict: true, wantError: "occupied-ports"},
		{name: "tencent disable", validater: tencentcloud.NewClbValidater(), operation: v1.Update, oldSNI: 1, wantError: "cannot disable SNI"},
		{name: "aws disable", validater: aws.NewELbValidater(), operation: v1.Update, oldSNI: 1, wantError: "cannot disable SNI"},
		{name: "gcp disable", validater: gcp.NewGclbValidater(), operation: v1.Update, oldSNI: 1, wantError: "cannot disable SNI"},
		{name: "azure disable", validater: azure.NewAlbValidater(), operation: v1.Update, oldSNI: 1, wantError: "cannot disable SNI"},
		{name: "unspecified converter cloud", validater: tencentcloud.NewClbValidater(), operation: v1.Update, oldSNI: 1, wantError: "cannot disable SNI"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			scheme.AddKnownTypes(networkextensionv1.GroupVersion, &networkextensionv1.Ingress{},
				&networkextensionv1.IngressList{}, &networkextensionv1.PortPool{}, &networkextensionv1.PortPoolList{})
			require.NoError(t, k8scorev1.AddToScheme(scheme))
			cli := k8sfake.NewFakeClientWithScheme(scheme, ibmAdmissionMetadata())
			mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
			mockCloud.EXPECT().IsNamespaced().Return(false).AnyTimes()
			layer := constant.ProtocolLayerApplication
			if tc.emptyTCP {
				layer = constant.ProtocolLayerTransport
			}
			mockCloud.EXPECT().DescribeLoadBalancer("test-region", "lb-test1", "", layer).
				Return(&cloud.LoadBalanceObject{Region: "test-region", LbID: "lb-test1"}, nil).AnyTimes()
			eventer := record.NewFakeRecorder(100)
			converter, err := generator.NewIngressConverter(
				&generator.IngressConverterOpt{DefaultRegion: "test-region", Cloud: constant.CloudIBM},
				cli, tc.validater, mockCloud, nil, gocache.New(time.Minute, 0), gocache.New(time.Minute, 0), eventer)
			require.NoError(t, err)
			server := &Server{ingressValidater: tc.validater, ingressConverter: converter,
				conflictHandler: conflicthandler.NewConflictHandler(true, false, "test-region", cli, converter, eventer)}
			ingress := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "sni-example", Namespace: "default",
					Annotations: map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceIDs: "lb-test1"}},
				Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{
					Port: 443, Protocol: "HTTPS",
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{SniSwitch: tc.newSNI},
				}}},
			}
			if _, isIBM := tc.validater.(*ibm.Validater); isIBM {
				cert := &networkextensionv1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "crn:v1:bluemix:public:secrets-manager:us-south:a/test:instance:secret:test"}
				if tc.emptyMode {
					cert.Mode = ""
				}
				ingress.Spec.Rules[0].Certificate = cert
				ingress.Spec.Rules[0].Routes = []networkextensionv1.Layer7Route{{Domain: "sni.example.invalid", Path: "/", Certificate: cert}}
			}
			if tc.unsupported {
				ingress.Spec.Rules[0].ListenerAttribute.MaxRate = 1
			}
			if tc.missingLB {
				ingress.Annotations = nil
			}
			if tc.conflict {
				occupied := ingress.DeepCopy()
				occupied.Name = "occupied-ports"
				require.NoError(t, cli.Create(context.Background(), occupied))
			}
			old := tc.prepareIngressUpdate(ingress)
			raw, err := json.Marshal(ingress)
			require.NoError(t, err)
			oldRaw, err := json.Marshal(old)
			require.NoError(t, err)
			response := server.mutatingIngress(v1.AdmissionReview{Request: &v1.AdmissionRequest{
				Operation: tc.operation, Kind: metav1.GroupVersionKind{Group: networkextensionv1.GroupVersion.Group, Kind: "Ingress"},
				Object: runtime.RawExtension{Raw: raw}, OldObject: runtime.RawExtension{Raw: oldRaw},
			}})
			if tc.wantError == "" {
				require.True(t, response.Allowed, "expected admission allowed, got %+v", response.Result)
				return
			}
			require.False(t, response.Allowed)
			require.NotNil(t, response.Result)
			require.Contains(t, response.Result.Message, tc.wantError)
		})
	}
}

func (tc sniAdmissionCase) prepareIngressUpdate(ingress *networkextensionv1.Ingress) *networkextensionv1.Ingress {
	old := ingress.DeepCopy()
	old.Spec.Rules[0].ListenerAttribute.SniSwitch = tc.oldSNI
	if tc.emptyTCP {
		ingress.Spec.Rules[0].Protocol, old.Spec.Rules[0].Protocol = "TCP", "TCP"
		ingress.Spec.Rules[0].Certificate, old.Spec.Rules[0].Certificate = nil, nil
		ingress.Spec.Rules[0].Routes = nil
	}
	if tc.newMapping {
		rule := ingress.Spec.Rules[0]
		ingress.Spec.PortMappings = []networkextensionv1.IngressPortMapping{{HostPort: true, Protocol: rule.Protocol, StartPort: rule.Port, StartIndex: 1, EndIndex: 3, SegmentLength: 2, ListenerAttribute: rule.ListenerAttribute}}
		ingress.Spec.Rules = nil
	}
	return old
}

// TestIBMIngressPathAdmission exercises CREATE and UPDATE before cloud lookup.
func TestIBMIngressPathAdmission(t *testing.T) {
	const badPath = "/bad*tail"
	for _, tc := range []struct {
		name, field  string
		mapping, sni bool
	}{
		{name: "rule", field: "spec.rules[1].layer7Routes[1].path"},
		{name: "port mapping", field: "spec.portMappings[1].routes[1].path", mapping: true},
		{name: "TCP SNI helper", field: "spec.rules[1].layer7Routes[1].path", sni: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			scheme.AddKnownTypes(networkextensionv1.GroupVersion, &networkextensionv1.Ingress{},
				&networkextensionv1.IngressList{}, &networkextensionv1.PortPool{}, &networkextensionv1.PortPoolList{})
			require.NoError(t, k8scorev1.AddToScheme(scheme))
			cli := k8sfake.NewFakeClientWithScheme(scheme, ibmAdmissionMetadata())
			mockCloud := cloudmock.NewMockLoadBalance(gomock.NewController(t))
			mockCloud.EXPECT().IsNamespaced().Return(false).AnyTimes()
			cloudReads := 0
			mockCloud.EXPECT().DescribeLoadBalancer("test-region", "lb-test1", "", gomock.Any()).DoAndReturn(
				func(_, _, _, _ string) (*cloud.LoadBalanceObject, error) {
					cloudReads++
					return &cloud.LoadBalanceObject{Region: "test-region", LbID: "lb-test1"}, nil
				}).AnyTimes()
			lbIDCache := gocache.New(time.Minute, 0)
			eventer := record.NewFakeRecorder(100)
			validater := ibm.NewValidater()
			converter, err := generator.NewIngressConverter(
				&generator.IngressConverterOpt{DefaultRegion: "test-region", Cloud: constant.CloudIBM},
				cli, validater, mockCloud, nil, lbIDCache, gocache.New(time.Minute, 0), eventer)
			require.NoError(t, err)
			server := &Server{ingressValidater: validater, ingressConverter: converter,
				conflictHandler: conflicthandler.NewConflictHandler(true, false, "test-region", cli, converter, eventer)}

			published := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "path-example", Namespace: "default",
					Annotations: map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceIDs: "lb-test1"}},
				Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{
					{Port: 80, Protocol: "HTTP"},
					{Port: 8080, Protocol: "HTTP", Routes: []networkextensionv1.Layer7Route{
						{Domain: "orders.example.invalid", Path: "/health"},
						{Domain: "orders.example.invalid", Path: "/orders", Services: []networkextensionv1.ServiceRoute{
							{ServiceName: "orders-example", ServicePort: 38080, HostPort: true},
						}},
					}},
				}},
			}
			if tc.mapping {
				published.Spec.Rules = published.Spec.Rules[:1]
				published.Spec.PortMappings = []networkextensionv1.IngressPortMapping{
					{Protocol: "TCP", HostPort: true, StartPort: 9000, EndIndex: 1},
					{Protocol: "HTTP", HostPort: true, StartPort: 9100, EndIndex: 1, RsStartPort: 38080,
						WorkloadKind: "Deployment", WorkloadName: "orders-example", WorkloadNamespace: "default",
						Routes: []networkextensionv1.IngressPortMappingLayer7Route{
							{Domain: "orders.example.invalid", Path: "/health"},
							{Domain: "orders.example.invalid", Path: "/orders"},
						}},
				}
			}
			if tc.sni {
				rule := &published.Spec.Rules[1]
				rule.Protocol, rule.ListenerAttribute = "TCP", &networkextensionv1.IngressListenerAttribute{SniSwitch: 1}
				for i := range rule.Routes {
					rule.Routes[i].Certificate = &networkextensionv1.IngressListenerCertificate{
						Mode: "UNIDIRECTIONAL", CertID: "crn:v1:bluemix:public:secrets-manager:us-south:a/test:instance:secret:test",
					}
					rule.Routes[i].ListenerAttribute = &networkextensionv1.IngressListenerAttribute{IBMSNIListenerPort: 8443}
				}
			}

			request := func(operation v1.Operation, proposed *networkextensionv1.Ingress) v1.AdmissionReview {
				raw, err := json.Marshal(proposed)
				require.NoError(t, err)
				req := &v1.AdmissionRequest{
					Operation: operation, Kind: metav1.GroupVersionKind{Group: networkextensionv1.GroupVersion.Group, Kind: "Ingress"},
					Object: runtime.RawExtension{Raw: raw},
				}
				if operation == v1.Update {
					req.OldObject.Raw, err = json.Marshal(published)
					require.NoError(t, err)
				}
				return v1.AdmissionReview{Request: req}
			}
			submit := func(label string, review v1.AdmissionReview, allowed bool) {
				t.Helper()
				lbIDCache.Flush()
				before := cloudReads
				res := server.mutatingIngress(review)
				delta := cloudReads - before
				t.Logf("%s: allowed=%t cloud reads=%d status=%+v", label, res.Allowed, delta, res.Result)
				assert.Equal(t, allowed, res.Allowed, "%s admission", label)
				if allowed {
					assert.Equal(t, 1, delta, "%s cloud discovery", label)
				} else {
					assert.Zero(t, delta, "%s cloud discovery", label)
					if assert.NotNil(t, res.Result, "%s rejection status", label) {
						assert.Contains(t, res.Result.Message, tc.field)
						assert.Contains(t, res.Result.Message, `"`+badPath+`"`)
						assert.Contains(t, res.Result.Message, "literal")
						assert.Contains(t, res.Result.Message, "trailing")
					}
				}
			}

			prefix := published.DeepCopy()
			bad := published.DeepCopy()
			if tc.mapping {
				prefix.Spec.PortMappings[1].Routes[1].Path = "/orders/*"
				bad.Spec.PortMappings[1].Routes[1].Path = badPath
			} else {
				prefix.Spec.Rules[1].Routes[1].Path = "/orders/*"
				bad.Spec.Rules[1].Routes[1].Path = badPath
			}
			projected, err := ibm.ProjectIngressRules(prefix)
			require.NoError(t, err)
			if tc.mapping {
				require.Equal(t, 9100, projected[2].Port)
				require.Equal(t, 9101, projected[2].End)
			} else {
				require.Equal(t, "/orders/*", projected[1].Routes[1].Path)
			}
			if tc.sni {
				require.True(t, projected[3].Helper)
				require.Equal(t, "HTTPS", projected[3].Protocol)
				require.Equal(t, 8443, projected[3].Port)
			}

			submit("literal CREATE", request(v1.Create, published), true)
			submit("invalid CREATE", request(v1.Create, bad), false)
			require.NoError(t, cli.Create(ctx, published))
			submit("prefix UPDATE", request(v1.Update, prefix), true)
			update := request(v1.Update, bad)
			for _, label := range []string{"first invalid UPDATE", "second invalid UPDATE"} {
				submit(label, update, false)
				var stored networkextensionv1.Ingress
				require.NoError(t, cli.Get(ctx, types.NamespacedName{Namespace: published.Namespace, Name: published.Name}, &stored))
				assert.Equal(t, published.Spec, stored.Spec, "%s stored route and backend", label)
			}
		})
	}
}

func TestCheckIngressNameLength(t *testing.T) {
	// synthetic 67-char name (no real user/ingress identifier)
	longName := "abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz01234"
	testCases := []struct {
		name   string
		ing    *networkextensionv1.Ingress
		wantOK bool
	}{
		{
			name:   "nil ingress",
			ing:    nil,
			wantOK: true,
		},
		{
			name: "short name ok",
			ing: &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "short-ingress"},
			},
			wantOK: true,
		},
		{
			name: "67-char name rejected",
			ing: &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: longName},
			},
			wantOK: false,
		},
	}
	for _, tc := range testCases {
		ok, msg := checkIngressNameLength(tc.ing)
		if ok != tc.wantOK {
			t.Errorf("%s: ok=%v, want %v (msg %q)", tc.name, ok, tc.wantOK, msg)
		}
		if !tc.wantOK && !strings.Contains(msg, "exceeds kubernetes label key limit") {
			t.Errorf("%s: unexpected msg %q", tc.name, msg)
		}
	}
}

func TestCheckSNINotDisabledOnUpdate(t *testing.T) {
	attrOn := func() *networkextensionv1.IngressListenerAttribute {
		return &networkextensionv1.IngressListenerAttribute{SniSwitch: 1}
	}
	attrOff := func() *networkextensionv1.IngressListenerAttribute {
		return &networkextensionv1.IngressListenerAttribute{SniSwitch: 0}
	}
	ruleHTTPS := func(port int, attr *networkextensionv1.IngressListenerAttribute) networkextensionv1.IngressRule {
		return networkextensionv1.IngressRule{
			Port:              port,
			Protocol:          "HTTPS",
			ListenerAttribute: attr,
		}
	}

	testCases := []struct {
		name    string
		old     *networkextensionv1.Ingress
		new     *networkextensionv1.Ingress
		wantOK  bool
		wantSub string
	}{
		{
			name:   "nil old ingress",
			old:    nil,
			new:    &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOff())}}},
			wantOK: true,
		},
		{
			name: "disable sni on existing port rejected",
			old: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOn())},
			}},
			new: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOff())},
			}},
			wantOK:  false,
			wantSub: "cannot disable SNI on port 443",
		},
		{
			name: "remove sniSwitch field treated as disable rejected",
			old: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOn())},
			}},
			new: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, nil)},
			}},
			wantOK:  false,
			wantSub: "cannot disable SNI on port 443",
		},
		{
			name: "keep sni on allowed",
			old: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOn())},
			}},
			new: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOn())},
			}},
			wantOK: true,
		},
		{
			name: "enable sni on new port allowed",
			old: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(443, attrOff())},
			}},
			new: &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
				Rules: []networkextensionv1.IngressRule{ruleHTTPS(8443, attrOn())},
			}},
			wantOK: true,
		},
	}

	for _, tc := range testCases {
		ok, msg := checkSNINotDisabledOnUpdate(tc.old, tc.new)
		if ok != tc.wantOK {
			t.Errorf("%s: ok = %v, want %v (msg %q)", tc.name, ok, tc.wantOK, msg)
		}
		if !tc.wantOK && tc.wantSub != "" && !strings.Contains(msg, tc.wantSub) {
			t.Errorf("%s: msg %q should contain %q", tc.name, msg, tc.wantSub)
		}
	}
}

func TestPortEnvAddresses(t *testing.T) {
	firstIP, secondIP, thirdIP := "198.18.32.1", "198.18.32.2", "198.18.32.3"
	wantWithIPs := strings.Join([]string{firstIP, secondIP, "alb.example.invalid", thirdIP, "other.example.invalid"}, ",")
	for _, tc := range []struct {
		name      string
		validater cloud.Validater
		want      string
	}{
		{"ibm", ibm.NewValidater(), "alb.example.invalid,other.example.invalid"},
		{"aws", aws.NewELbValidater(), wantWithIPs},
		{"tencent", tencentcloud.NewClbValidater(), wantWithIPs},
		{"azure", azure.NewAlbValidater(), wantWithIPs},
		{"gcp", gcp.NewGclbValidater(), wantWithIPs},
		{"unspecified", nil, wantWithIPs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ports := range []struct {
				end    int
				suffix string
			}{{38080, ":38080"}, {38082, ":38080-38082"}} {
				status := &networkextensionv1.PortPoolItemStatus{PoolItemLoadBalancers: []*networkextensionv1.IngressLoadBalancer{
					{IPs: []string{firstIP, secondIP}, DNSName: "alb.example.invalid"},
					{IPs: []string{thirdIP}, DNSName: "other.example.invalid"},
				}}
				binding := &networkextensionv1.PortBinding{Spec: networkextensionv1.PortBindingSpec{PortBindingList: []*networkextensionv1.PortBindingItem{{
					PoolItemLoadBalancers: status.PoolItemLoadBalancers, Protocol: "TCP", StartPort: 38080, EndPort: ports.end, RsStartPort: 8080,
				}}}}
				originalStatus, originalBinding := status.DeepCopy(), binding.DeepCopy()
				container := k8scorev1.Container{Env: []k8scorev1.EnvVar{{Name: "EXISTING", Value: "unchanged"}}}
				server := &Server{ingressValidater: tc.validater}
				patches := []PatchOperation{
					server.generateContainerEnvPatch(constant.PatchPathContainerEnv, 0, container,
						[]*networkextensionv1.PortPoolItemStatus{status}, [][]portpoolcache.AllocatedPortItem{{{Protocol: "TCP", StartPort: 38080, EndPort: ports.end}}}, []*portEntry{{Port: 8080}}),
					server.generateContainerEnvPatchByBinding(constant.PatchPathContainerEnv, 0, container, binding),
				}
				want := []k8scorev1.EnvVar{container.Env[0], {Name: constant.EnvVIPsPrefixForPortPoolPort + "TCP_8080", Value: tc.want + ports.suffix}}
				for path, patch := range patches {
					if !reflect.DeepEqual(patch.Value, want) {
						t.Errorf("path %d ports %s: env = %+v, want %+v", path, ports.suffix, patch.Value, want)
					}
				}
				if !reflect.DeepEqual(status, originalStatus) || !reflect.DeepEqual(binding, originalBinding) {
					t.Error("env generation changed source metadata")
				}
			}
		})
	}
}

// ibmAdmissionMetadata provides the trusted cluster metadata to admission tests.
func ibmAdmissionMetadata() *k8scorev1.ConfigMap {
	return &k8scorev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: "ibm-cloud-provider-data", Namespace: "kube-system",
	}, Data: map[string]string{"vpc_id": "fixture-vpc"}}
}

func TestIBMIngressOwnershipMismatch(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, k8scorev1.AddToScheme(scheme))
	require.NoError(t, networkextensionv1.AddToScheme(scheme))
	ctx := context.Background()
	old := &networkextensionv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default",
		Annotations: map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceIDs: "fixture-old"}},
		Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{Port: 8080, Protocol: "HTTP"}}},
	}
	// Any Kubernetes writes are detectable in the readback; the cloud mock expects reads only.
	cli := k8sfake.NewFakeClientWithScheme(scheme, ibmAdmissionMetadata(), old)
	published := &networkextensionv1.Ingress{}
	key := types.NamespacedName{Namespace: old.Namespace, Name: old.Name}
	require.NoError(t, cli.Get(ctx, key, published))

	base := cloudmock.NewMockLoadBalance(gomock.NewController(t))
	base.EXPECT().IsNamespaced().Return(false).AnyTimes()
	reads := 0
	base.EXPECT().DescribeLoadBalancer("us-south", "fixture-new", "", gomock.Any()).DoAndReturn(
		func(_, _, _, _ string) (*cloud.LoadBalanceObject, error) {
			reads++
			return nil, fmt.Errorf("ALB subnet is in a different VPC")
		})
	validater := ibm.NewValidater()
	converter, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM,
		DefaultRegion: "us-south"}, cli, validater, base, nil, nil, nil, nil)
	require.NoError(t, err)
	s := &Server{ingressConverter: converter, ingressValidater: validater,
		conflictHandler: conflicthandler.NewConflictHandler(false, false, "us-south", cli, converter, nil)}
	desired := old.DeepCopy()
	desired.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs] = "fixture-new"

	_, err = s.mutateIngress(desired, old, v1.Update)
	require.ErrorContains(t, err, "ALB subnet is in a different VPC")
	require.Equal(t, 1, reads)
	current := &networkextensionv1.Ingress{}
	require.NoError(t, cli.Get(ctx, key, current))
	require.Equal(t, published, current)
	listeners := &networkextensionv1.ListenerList{}
	require.NoError(t, cli.List(ctx, listeners))
	require.Empty(t, listeners.Items)
}

func submitIngressReview(t *testing.T, handler http.HandlerFunc, op v1.Operation, oldObj, newObj interface{}) *v1.AdmissionResponse {
	t.Helper()
	raw, err := json.Marshal(newObj)
	require.NoError(t, err)
	reqObj := &v1.AdmissionRequest{
		UID: "fixture-admission", Operation: op,
		Kind:   metav1.GroupVersionKind{Group: networkextensionv1.GroupVersion.Group, Kind: "Ingress"},
		Object: runtime.RawExtension{Raw: raw},
	}
	if oldObj != nil {
		reqObj.OldObject.Raw, err = json.Marshal(oldObj)
		require.NoError(t, err)
	}
	body, err := json.Marshal(v1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: v1.SchemeGroupVersion.String(), Kind: "AdmissionReview"},
		Request:  reqObj,
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp v1.AdmissionReview
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotNil(t, resp.Response)
	return resp.Response
}

func TestIBMIngressTargetAndCleanup(t *testing.T) {
	newIngress := func(ids string) *networkextensionv1.Ingress {
		return &networkextensionv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{
				Name: "fixture-ingress", Namespace: "default",
				Finalizers:  []string{constant.FinalizerNameBcsIngressController},
				Annotations: map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceIDs: ids},
			},
			Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{
				Port: 8080, Protocol: "TCP",
			}}},
		}
	}
	newServer := func(t *testing.T, setup func(*cloudmock.MockLoadBalance), objs ...runtime.Object) *Server {
		scheme := runtime.NewScheme()
		require.NoError(t, k8scorev1.AddToScheme(scheme))
		require.NoError(t, networkextensionv1.AddToScheme(scheme))
		cli := k8sfake.NewFakeClientWithScheme(scheme, append([]runtime.Object{ibmAdmissionMetadata()}, objs...)...)
		mockLB := cloudmock.NewMockLoadBalance(gomock.NewController(t))
		mockLB.EXPECT().IsNamespaced().Return(false).AnyTimes()
		setup(mockLB)
		v := ibm.NewValidater()
		ids, names := gocache.New(time.Minute, 0), gocache.New(time.Minute, 0)
		conv, err := generator.NewIngressConverter(&generator.IngressConverterOpt{Cloud: constant.CloudIBM, DefaultRegion: "us-south"},
			cli, v, mockLB, nil, ids, names, nil)
		require.NoError(t, err)
		return &Server{ingressConverter: conv, ingressValidater: v,
			conflictHandler: conflicthandler.NewConflictHandler(false, false, "us-south", cli, conv, nil)}
	}

	t.Run("create and update enforce missing LB", func(t *testing.T) {
		for _, op := range []v1.Operation{v1.Create, v1.Update} {
			s := newServer(t, func(m *cloudmock.MockLoadBalance) {
				m.EXPECT().DescribeLoadBalancer("us-south", "alb-missing", "", gomock.Any()).Return(nil, cloud.ErrLoadbalancerNotFound)
			})
			ing := newIngress("alb-missing")
			var old *networkextensionv1.Ingress
			if op == v1.Update {
				old = newIngress("alb-old")
			}
			resp := submitIngressReview(t, s.HandleValidatingIngress, op, old, ing)
			require.False(t, resp.Allowed)
			require.Contains(t, resp.Result.Message, "loadbalancer not found")
		}
	})

	t.Run("finalizer removal allows missing LB even with empty [] portMappings", func(t *testing.T) {
		now := metav1.Now()
		old := newIngress("alb-missing")
		old.DeletionTimestamp = &now
		old.Finalizers = append(old.Finalizers, "example.invalid/hold")
		cleanup := old.DeepCopy()
		cleanup.Finalizers = []string{"example.invalid/hold"}
		type mappingsJSON struct {
			networkextensionv1.IngressSpec
			PortMappings []networkextensionv1.IngressPortMapping `json:"portMappings"`
		}
		oldJSON := struct {
			*networkextensionv1.Ingress
			Spec mappingsJSON `json:"spec"`
		}{Ingress: old, Spec: mappingsJSON{IngressSpec: old.Spec, PortMappings: []networkextensionv1.IngressPortMapping{}}}
		s := newServer(t, func(m *cloudmock.MockLoadBalance) {
			m.EXPECT().DescribeLoadBalancer("us-south", "alb-missing", "", gomock.Any()).Return(nil, cloud.ErrLoadbalancerNotFound)
		})
		resp := submitIngressReview(t, s.HandleValidatingIngress, v1.Update, oldJSON, cleanup)
		require.True(t, resp.Allowed, "%+v", resp.Result)
	})

	t.Run("finalizer removal does not mask non-404 error", func(t *testing.T) {
		now := metav1.Now()
		old := newIngress("alb-missing,alb-auth")
		old.DeletionTimestamp = &now
		cleanup := old.DeepCopy()
		cleanup.Finalizers = nil
		s := newServer(t, func(m *cloudmock.MockLoadBalance) {
			m.EXPECT().DescribeLoadBalancer("us-south", "alb-missing", "", gomock.Any()).Return(nil, cloud.ErrLoadbalancerNotFound)
			m.EXPECT().DescribeLoadBalancer("us-south", "alb-auth", "", gomock.Any()).Return(nil, errors.New("ibm auth failed"))
		})
		resp := submitIngressReview(t, s.HandleValidatingIngress, v1.Update, old, cleanup)
		require.False(t, resp.Allowed)
		require.Contains(t, resp.Result.Message, "ibm auth failed")
	})
}

// TestAliyunHTTPSDefaults verifies patches on admission, including a previously defaulted object.
func TestAliyunHTTPSDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, lbID, forward string
		op                  v1.Operation
		wantPatch, wantErr  bool
	}{
		{name: "create", lbID: "alb-test", op: v1.Create, wantPatch: true},
		{name: "update", lbID: "alb-test", op: v1.Update, wantPatch: true},
		{name: "already defaulted", lbID: "alb-test", op: v1.Create, forward: constant.ProtocolHTTP},
		{name: "name resolved to NLB", lbID: "nlb-test", op: v1.Create, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lb := cloudmock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
			lb.EXPECT().DescribeLoadBalancer(webhookLBRegion, "", "shared-name", constant.ProtocolLayerApplication).
				Return(&cloud.LoadBalanceObject{LbID: tc.lbID, Region: webhookLBRegion, Name: "shared-name"}, nil).Times(1)
			s := newWebhookLBServer(t, lb, true)
			ingress := webhookLBIngress("example", webhookLBNamespace)
			ingress.Annotations = map[string]string{networkextensionv1.AnnotationKeyForLoadbalanceNames: "shared-name"}
			ingress.Spec.Rules[0] = networkextensionv1.IngressRule{
				Port: 443, Protocol: constant.ProtocolHTTPS,
				Certificate: &networkextensionv1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "cert-test"},
				Routes:      []networkextensionv1.Layer7Route{{Domain: "web.example.invalid", ForwardType: tc.forward}},
			}
			for n := 0; n < 2; n++ {
				patches, err := s.mutateIngress(ingress, ingress.DeepCopy(), tc.op)
				assertAliyunHTTPSPatch(t, patches, err, tc.wantPatch, tc.wantErr)
			}
		})
	}
}

func assertAliyunHTTPSPatch(t *testing.T, patches []PatchOperation, err error, wantPatch, wantErr bool) {
	t.Helper()
	if (err != nil) != wantErr || (len(patches) == 1) != wantPatch {
		t.Fatalf("patches = %v, err = %v", patches, err)
	}
	if wantPatch && (patches[0].Path != "/spec/rules/0/layer7Routes/0/forwardType" ||
		patches[0].Value != constant.ProtocolHTTP || patches[0].Op != "add") {
		t.Fatalf("unexpected patch %+v", patches[0])
	}
}

// TestAliyunMappedHTTPSDefault verifies patch paths and preservation of existing route attributes.
func TestAliyunMappedHTTPSDefault(t *testing.T) {
	ingress := &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{
		PortMappings: []networkextensionv1.IngressPortMapping{{Protocol: constant.ProtocolHTTPS, Routes: []networkextensionv1.IngressPortMappingLayer7Route{
			{Domain: "a.example.invalid"},
			{Domain: "b.example.invalid", ListenerAttribute: &networkextensionv1.IngressListenerAttribute{KeepAliveEnable: 1}},
			{Domain: "c.example.invalid", ListenerAttribute: &networkextensionv1.IngressListenerAttribute{BackendInsecure: true}},
		}}},
	}}
	s := &Server{ingressValidater: aliyuncloud.NewAliyunValidater(false)}
	patches := s.ingressDefaults(ingress)
	if len(patches) != 2 || patches[0].Path != "/spec/portMappings/0/routes/0/listenerAttribute" ||
		patches[1].Path != "/spec/portMappings/0/routes/1/listenerAttribute/backendInsecure" ||
		patches[1].Value != true {
		t.Fatalf("unexpected defaults %+v", patches)
	}
	if !patches[0].Value.(*networkextensionv1.IngressListenerAttribute).BackendInsecure {
		t.Fatal("new route attributes must opt into HTTP upstream")
	}
	s.ingressValidater = tencentcloud.NewClbValidater()
	if got := s.ingressDefaults(ingress); len(got) != 0 {
		t.Fatalf("Tencent Cloud produced Aliyun defaults %+v", got)
	}
}

// TestAliyunSNIOffUpdate contrasts the same certificate change on Aliyun and Tencent Cloud.
func TestAliyunSNIOffUpdate(t *testing.T) {
	old := webhookLBIngress("example", webhookLBNamespace, "alb-test")
	cert := &networkextensionv1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "cert-test"}
	old.Spec.Rules[0] = networkextensionv1.IngressRule{
		Port: 443, Protocol: constant.ProtocolHTTPS,
		ListenerAttribute: &networkextensionv1.IngressListenerAttribute{SniSwitch: 1},
		Routes:            []networkextensionv1.Layer7Route{{Domain: "web.example.invalid", Certificate: cert}},
	}
	next := old.DeepCopy()
	next.Spec.Rules[0].ListenerAttribute.SniSwitch = 0
	next.Spec.Rules[0].Certificate = cert
	next.Spec.Rules[0].Routes[0].Certificate = nil
	for _, provider := range []string{constant.CloudAliyun, constant.CloudTencent} {
		t.Run(provider, func(t *testing.T) {
			lb := cloudmock.NewMockLoadBalance(gomock.NewController(t))
			lb.EXPECT().IsNamespaced().Return(false).AnyTimes()
			if provider == constant.CloudAliyun {
				lb.EXPECT().DescribeLoadBalancer(webhookLBRegion, "alb-test", "", constant.ProtocolLayerApplication).
					Return(&cloud.LoadBalanceObject{LbID: "alb-test", Region: webhookLBRegion}, nil)
				s := newWebhookLBServer(t, lb, true)
				_, err := s.mutateIngress(next, old, v1.Update)
				require.NoError(t, err)
				return
			}
			validator := tencentcloud.NewClbValidater()
			conv, err := generator.NewIngressConverter(&generator.IngressConverterOpt{
				Cloud: provider, DefaultRegion: webhookLBRegion,
			}, nil, validator, lb, nil, nil, nil, nil)
			require.NoError(t, err)
			s := &Server{ingressValidater: validator, ingressConverter: conv}
			_, err = s.mutateIngress(next, old, v1.Update)
			require.ErrorContains(t, err, "sniSwitch")
		})
	}
}
