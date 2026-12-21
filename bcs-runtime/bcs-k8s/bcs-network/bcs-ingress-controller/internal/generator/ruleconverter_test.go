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

package generator

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	federationv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/federation/v1"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	k8scorev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func protocolPtr(p k8scorev1.Protocol) *k8scorev1.Protocol { return &p }

func requireBackendMapping(t *testing.T, group *networkextensionv1.ListenerTargetGroup, protocol, ip string) {
	t.Helper()
	require.NotNil(t, group)
	require.Equal(t, protocol, group.TargetGroupProtocol)
	require.Len(t, group.Backends, 1)
	require.Equal(t, ip, group.Backends[0].IP)
}

func TestGenerateBackendsIPPortDedup(t *testing.T) {
	portName := "http"
	targetPort := int32(8080)
	hostPort := int32(30080)
	collisionPortA, collisionPortB := int32(23456), int32(3456)
	svcPort := &k8scorev1.ServicePort{
		Name:       portName,
		Protocol:   k8scorev1.ProtocolTCP,
		Port:       80,
		TargetPort: intstr.FromInt(int(targetPort)),
	}
	rc := &RuleConverter{}

	tests := []struct {
		name       string
		namedPort  bool
		matchedEps []federationv1.MultiClusterEndpointSlice
		svcRoute   *networkextensionv1.ServiceRoute
		want       []networkextensionv1.ListenerBackend
	}{
		{
			name:      "distinct IP and port tuples with identical concatenations",
			namedPort: true,
			matchedEps: []federationv1.MultiClusterEndpointSlice{{
				Spec: federationv1.MultiClusterEndpointSliceSpec{
					Endpoints: []federationv1.MultiClusterEndpointSliceEd{
						{Addresses: []string{"192.0.2.1"}, Ports: []federationv1.EndpointPort{
							{Name: &portName, Protocol: protocolPtr(k8scorev1.ProtocolTCP), Port: &collisionPortA},
						}},
						{Addresses: []string{"192.0.2.12"}, Ports: []federationv1.EndpointPort{
							{Name: &portName, Protocol: protocolPtr(k8scorev1.ProtocolTCP), Port: &collisionPortB},
							{Name: &portName, Protocol: protocolPtr(k8scorev1.ProtocolTCP), Port: &collisionPortB},
						}},
					},
				},
			}},
			svcRoute: &networkextensionv1.ServiceRoute{},
			want: []networkextensionv1.ListenerBackend{
				{IP: "192.0.2.1", Port: 23456, Weight: 10},
				{IP: "192.0.2.12", Port: 3456, Weight: 10},
			},
		},
		{
			name: "dedup same IP+Port across sub-clusters",
			matchedEps: []federationv1.MultiClusterEndpointSlice{
				{
					Spec: federationv1.MultiClusterEndpointSliceSpec{
						Endpoints: []federationv1.MultiClusterEndpointSliceEd{
							{
								Addresses: []string{"198.18.10.1"},
								Ports: []federationv1.EndpointPort{
									{
										Name:     &portName,
										Protocol: protocolPtr(k8scorev1.ProtocolTCP),
										Port:     &targetPort,
									},
								},
							},
						},
					},
				},
				{
					Spec: federationv1.MultiClusterEndpointSliceSpec{
						Endpoints: []federationv1.MultiClusterEndpointSliceEd{
							{
								Addresses: []string{"198.18.10.1"},
								Ports: []federationv1.EndpointPort{
									{
										Name:     &portName,
										Protocol: protocolPtr(k8scorev1.ProtocolTCP),
										Port:     &targetPort,
									},
								},
							},
							{
								Addresses: []string{"198.18.10.2"},
								Ports: []federationv1.EndpointPort{
									{
										Name:     &portName,
										Protocol: protocolPtr(k8scorev1.ProtocolTCP),
										Port:     &targetPort,
									},
								},
							},
						},
					},
				},
			},
			svcRoute: &networkextensionv1.ServiceRoute{},
			want: []networkextensionv1.ListenerBackend{
				{IP: "198.18.10.1", Port: 8080, Weight: 10},
				{IP: "198.18.10.2", Port: 8080, Weight: 10},
			},
		},
		{
			name: "dedup hostPort same NodeIP+HostPort",
			matchedEps: []federationv1.MultiClusterEndpointSlice{
				{
					Spec: federationv1.MultiClusterEndpointSliceSpec{
						Endpoints: []federationv1.MultiClusterEndpointSliceEd{
							{
								Addresses:     []string{"198.18.10.1"},
								NodeAddresses: []string{"198.18.41.1"},
								Ports: []federationv1.EndpointPort{
									{
										Name:     &portName,
										Protocol: protocolPtr(k8scorev1.ProtocolTCP),
										Port:     &targetPort,
										HostPort: &hostPort,
									},
								},
							},
						},
					},
				},
				{
					Spec: federationv1.MultiClusterEndpointSliceSpec{
						Endpoints: []federationv1.MultiClusterEndpointSliceEd{
							{
								Addresses:     []string{"198.18.10.2"},
								NodeAddresses: []string{"198.18.41.1"},
								Ports: []federationv1.EndpointPort{
									{
										Name:     &portName,
										Protocol: protocolPtr(k8scorev1.ProtocolTCP),
										Port:     &targetPort,
										HostPort: &hostPort,
									},
								},
							},
						},
					},
				},
			},
			svcRoute: &networkextensionv1.ServiceRoute{HostPort: true},
			want: []networkextensionv1.ListenerBackend{
				{IP: "198.18.41.1", Port: 30080, Weight: 10},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port := *svcPort
			if tt.namedPort {
				port.TargetPort = intstr.FromString(portName)
			}
			got := rc.generateBackends(tt.matchedEps, &port, tt.svcRoute)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("generateBackends() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestTCPSNIConversion checks IBM-only route forwarding and optional TCP fallback.
func TestTCPSNIConversion(t *testing.T) {
	for _, tc := range []struct {
		name, provider, protocol, forward string
		sni, fallback, routes             bool
	}{
		{"default backend", "ibm", "TCP", "", true, false, true},
		{"http backend", "ibm", "TCP", "HTTP", true, true, true},
		{"mixed case", "ibm", "tCp", "", true, false, true},
		{"https backend", "ibm", "TCP", "HTTPS", true, false, true},
		{"route withdrawn", "ibm", "TCP", "", true, false, false},
		{"ordinary tcp", "ibm", "TCP", "", false, true, false},
		{"other cloud", "aws", "TCP", "", true, true, false},
		{"udp", "ibm", "UDP", "", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, k8scorev1.AddToScheme(scheme))
			svc := &k8scorev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"}, Spec: k8scorev1.ServiceSpec{Selector: map[string]string{"app": "backend"}, Ports: []k8scorev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(38080)}}}}
			pod := &k8scorev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", Labels: map[string]string{"app": "backend"}}, Status: k8scorev1.PodStatus{PodIP: "198.18.10.1", Phase: k8scorev1.PodRunning, ContainerStatuses: []k8scorev1.ContainerStatus{{Name: "backend"}}}}
			wantIP := pod.Status.PodIP
			if tc.provider == constant.CloudIBM {
				pod.Status.HostIP = "198.18.10.2"
				wantIP = pod.Status.HostIP
				pod.Spec.Containers = []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
					{ContainerPort: 38080, HostPort: 38080}, {ContainerPort: 38081, HostPort: 38081},
				}}}
			}
			fallback := svc.DeepCopy()
			fallback.Name = "fallback"
			fallback.Spec.Ports[0].TargetPort = intstr.FromInt(38081)
			services := []networkextensionv1.ServiceRoute{{ServiceName: "backend", ServicePort: 80, IsDirectConnect: true, HostPort: tc.provider == constant.CloudIBM}}
			attr := &networkextensionv1.IngressListenerAttribute{}
			require.NoError(t, json.Unmarshal([]byte(`{"ibmSniListenerPort":8443}`), attr))
			route := networkextensionv1.Layer7Route{Domain: "tls.example.invalid", ForwardType: tc.forward, Services: services, ListenerAttribute: attr, Certificate: &networkextensionv1.IngressListenerCertificate{CertID: "certificate-placeholder"}}
			rule := &networkextensionv1.IngressRule{Protocol: tc.protocol, Port: 443, Routes: []networkextensionv1.Layer7Route{route}, ListenerAttribute: &networkextensionv1.IngressListenerAttribute{}}
			if tc.sni {
				rule.ListenerAttribute.SniSwitch = 1
			}
			if tc.fallback {
				rule.Services = []networkextensionv1.ServiceRoute{{ServiceName: "fallback", ServicePort: 80, IsDirectConnect: true, HostPort: tc.provider == constant.CloudIBM}}
			}
			if tc.name == "route withdrawn" {
				rule.Routes = nil
			}
			ing := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "ingress", Namespace: "default"},
				Spec:       networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{*rule}},
			}
			converter := &IngressListenerConverter{Cli: fake.NewFakeClientWithScheme(scheme, svc, fallback, pod), Cloud: tc.provider}
			listeners, _, err := converter.GenerateListeners(ing, []*cloud.LoadBalanceObject{{LbID: "lb"}})
			require.NoError(t, err)
			require.Len(t, listeners, 1)
			got := listeners[0].Spec
			require.Equal(t, tc.fallback, got.TargetGroup != nil)
			if tc.fallback {
				require.Equal(t, tc.protocol, got.TargetGroup.TargetGroupProtocol)
				require.Len(t, got.TargetGroup.Backends, 1)
				require.Equal(t, 38081, got.TargetGroup.Backends[0].Port)
			}
			if !tc.routes {
				require.Empty(t, got.Rules)
				return
			}
			require.Len(t, got.Rules, 1)
			require.Same(t, route.Certificate, got.Rules[0].Certificate)
			require.Equal(t, route.Domain, got.Rules[0].Domain)
			wantProtocol := tc.forward
			if wantProtocol == "" {
				wantProtocol = "HTTPS"
			}
			group := got.Rules[0].TargetGroup
			requireBackendMapping(t, group, wantProtocol, wantIP)
			require.Equal(t, 38080, group.Backends[0].Port)
			encoded, err := json.Marshal(got.Rules[0].ListenerAttribute)
			require.NoError(t, err)
			require.Equal(t, `{"ibmSniListenerPort":8443}`, string(encoded))
		})
	}
}

// TestIBMPodHostPort preserves Pod selection while requiring IBM node targets.
func TestIBMPodHostPort(t *testing.T) {
	for _, tc := range []struct {
		name, cloud, hostIP             string
		hostPort, containerPort         int32
		phase                           k8scorev1.PodPhase
		unready, wantWarning            bool
		wantCount, wantPort, wantWeight int
	}{
		{"node target", "ibm", "198.18.10.2", 38080, 8080, k8scorev1.PodRunning, false, false, 1, 38080, 10},
		{"zero host port", "ibm", "198.18.10.2", 0, 8080, k8scorev1.PodRunning, false, true, 0, 0, 0},
		{"negative host port", "ibm", "198.18.10.2", -1, 8080, k8scorev1.PodRunning, false, true, 0, 0, 0},
		{"missing container port", "ibm", "198.18.10.2", 38080, 8081, k8scorev1.PodRunning, false, true, 0, 0, 0},
		{"protocol mismatch", "ibm", "198.18.10.2", 38080, 8080, k8scorev1.PodRunning, false, true, 0, 0, 0},
		{"host IP pending", "ibm", "", 0, 8080, k8scorev1.PodRunning, false, false, 0, 0, 0},
		{"pod pending", "ibm", "198.18.10.2", 0, 8080, k8scorev1.PodPending, false, false, 0, 0, 0},
		{"unready weight", "ibm", "198.18.10.2", 38080, 8080, k8scorev1.PodRunning, true, false, 1, 38080, 0},
		{"other cloud missing port", "aws", "198.18.10.2", 38080, 8081, k8scorev1.PodRunning, false, true, 0, 0, 0},
		{"other cloud zero host port", "aws", "198.18.10.2", 0, 8080, k8scorev1.PodRunning, false, false, 1, 0, 10},
		{"other cloud negative host port", "aws", "198.18.10.2", -1, 8080, k8scorev1.PodRunning, false, false, 1, -1, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := k8scorev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			pod := &k8scorev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", Labels: map[string]string{"app": "backend"}},
				Spec:       k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Name: "backend", Ports: []k8scorev1.ContainerPort{{ContainerPort: tc.containerPort, HostPort: tc.hostPort, Protocol: k8scorev1.ProtocolTCP}}}}},
				Status:     k8scorev1.PodStatus{PodIP: "198.18.10.1", HostIP: tc.hostIP, Phase: tc.phase, ContainerStatuses: []k8scorev1.ContainerStatus{{Name: "backend"}}},
			}
			if tc.name == "protocol mismatch" {
				pod.Spec.Containers[0].Ports[0].Protocol = k8scorev1.ProtocolUDP
			}
			if tc.unready {
				pod.Status.Conditions = []k8scorev1.PodCondition{{Type: k8scorev1.ContainersReady, Status: k8scorev1.ConditionFalse}}
			}
			ingress := &networkextensionv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "node-ingress", Namespace: "default"}}
			recorder := record.NewFakeRecorder(1)
			rc := NewRuleConverter(fake.NewFakeClientWithScheme(scheme, pod), nil, ingress, ingress.Name, ingress.Namespace,
				&networkextensionv1.IngressRule{Protocol: "TCP", Port: 80}, recorder)
			rc.SetCloud(tc.cloud)
			backends, err := rc.getServiceBackendsFromPods("default", map[string]string{"app": "backend"},
				&k8scorev1.ServicePort{TargetPort: intstr.FromInt(8080), Protocol: k8scorev1.ProtocolTCP}, 10,
				&networkextensionv1.ServiceRoute{HostPort: true})
			if err != nil {
				t.Fatalf("backends=%+v, error=%v", backends, err)
			}
			if tc.wantWarning {
				want := "Warning " + constant.EventIngressBindFailed + " port 8080 is not found in pod default/backend, please add port definition on pod(containerPort)"
				if tc.cloud == constant.CloudIBM {
					want = "Warning " + constant.EventIngressBindFailed + " pod default/backend has no matching positive hostPort for port 8080"
				}
				select {
				case got := <-recorder.Events:
					if got != want {
						t.Fatalf("event=%q, want %q", got, want)
					}
				default:
					t.Fatal("missing warning event")
				}
			} else if len(recorder.Events) != 0 {
				t.Fatal("unexpected warning event")
			}
			if len(backends) != tc.wantCount {
				t.Fatalf("backends=%+v", backends)
			}
			if tc.wantCount > 0 && (backends[0].IP != tc.hostIP || backends[0].Port != tc.wantPort || backends[0].Weight != tc.wantWeight) {
				t.Fatalf("node target=%+v", backends[0])
			}
		})
	}
}

// TestIBMPartialRuleBackends keeps valid Pods and rules when a peer lacks hostPort.
func TestIBMPartialRuleBackends(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := k8scorev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	svc := &k8scorev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"},
		Spec: k8scorev1.ServiceSpec{
			Selector: map[string]string{"app": "backend"},
			Ports:    []k8scorev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(8080), Protocol: k8scorev1.ProtocolTCP}},
		},
	}
	validSvc := svc.DeepCopy()
	validSvc.Name = "valid-backend"
	validSvc.Spec.Selector = map[string]string{"app": "backend", "valid": "true"}
	good := &k8scorev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "valid-backend", Namespace: "default", Labels: map[string]string{"app": "backend", "valid": "true"}},
		Spec: k8scorev1.PodSpec{Containers: []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
			{ContainerPort: 8080, HostPort: 38080, Protocol: k8scorev1.ProtocolTCP},
		}}}},
		Status: k8scorev1.PodStatus{PodIP: "198.18.10.1", HostIP: "198.18.10.2", Phase: k8scorev1.PodRunning,
			ContainerStatuses: []k8scorev1.ContainerStatus{{Name: "backend"}}},
	}
	bad := good.DeepCopy()
	bad.Name = "invalid-backend"
	delete(bad.Labels, "valid")
	bad.Spec.Containers[0].Ports[0].HostPort = 0
	ingress := &networkextensionv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "node-ingress", Namespace: "default"}}
	for i, service := range []string{svc.Name, validSvc.Name} {
		ingress.Spec.Rules = append(ingress.Spec.Rules, networkextensionv1.IngressRule{
			Protocol: "TCP", Port: 80 + i,
			Services: []networkextensionv1.ServiceRoute{{ServiceName: service, ServicePort: 80, IsDirectConnect: true, HostPort: true}},
		})
	}
	converter := &IngressListenerConverter{Cli: fake.NewFakeClientWithScheme(scheme, svc, validSvc, good, bad), Cloud: constant.CloudIBM}
	listeners, segments, err := converter.GenerateListeners(ingress, []*cloud.LoadBalanceObject{{LbID: "lb"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(listeners) != 2 || len(segments) != 0 {
		t.Fatalf("listeners=%+v, segments=%+v", listeners, segments)
	}
	for i, listener := range listeners {
		want := []networkextensionv1.ListenerBackend{{IP: good.Status.HostIP, Port: 38080, Weight: ingress.Spec.Rules[i].Services[0].GetWeight()}}
		if listener.Spec.Port != 80+i || listener.Spec.TargetGroup == nil || !reflect.DeepEqual(listener.Spec.TargetGroup.Backends, want) {
			t.Fatalf("listener=%+v, want backends=%+v", listener.Spec, want)
		}
	}
}

// TestRulePodHostPortPolicy verifies Pod backend resolution for cloud hostPort policies.
func TestRulePodHostPortPolicy(t *testing.T) {
	const hostIP = "192.0.2.10"
	const podIP = "192.0.2.20"
	for _, tc := range []struct {
		name, cloud, hostIP string
		hostPortMode        bool
		protocol, container k8scorev1.Protocol
		target              intstr.IntOrString
		hostPort            int32
		wantIP              string
		wantPort            int
	}{
		{"named default TCP", constant.CloudAliyun, hostIP, true, k8scorev1.ProtocolTCP, "", intstr.FromString("http"), 38080, hostIP, 38080},
		{"protocol mismatch", constant.CloudAliyun, hostIP, true, k8scorev1.ProtocolUDP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 38080, "", 0},
		{"SCTP service with TCP container", constant.CloudAliyun, hostIP, true, k8scorev1.ProtocolSCTP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 38080, "", 0},
		{"missing hostPort", constant.CloudAliyun, hostIP, true, k8scorev1.ProtocolTCP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 0, "", 0},
		{"host IP pending", constant.CloudAliyun, "", true, k8scorev1.ProtocolTCP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 38080, "", 0},
		{"Pod direct connect", constant.CloudAliyun, "", false, k8scorev1.ProtocolTCP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 0, podIP, 8080},
		{"IBM without hostPort", constant.CloudIBM, hostIP, false, k8scorev1.ProtocolTCP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 38080, "", 0},
		{"AWS zero hostPort", constant.CloudAWS, hostIP, true, k8scorev1.ProtocolTCP, k8scorev1.ProtocolTCP, intstr.FromInt(8080), 0, hostIP, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, pod, scheme := newRuleHTTPFixture(t, tc.cloud)
			pod.Status.PodIP = podIP
			pod.Status.HostIP = tc.hostIP
			pod.Spec.Containers = []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{
				{Name: "http", ContainerPort: 8080, HostPort: tc.hostPort, Protocol: tc.container},
			}}}
			ingress := &networkextensionv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "ingress", Namespace: "default"}}
			rc := NewRuleConverter(fake.NewFakeClientWithScheme(scheme, pod), nil, ingress, ingress.Name, ingress.Namespace,
				&networkextensionv1.IngressRule{Protocol: "TCP", Port: 80}, nil)
			rc.SetCloud(tc.cloud)
			rc.requiresHostPort = tc.cloud == constant.CloudAliyun
			backends, err := rc.getServiceBackendsFromPods(pod.Namespace, pod.Labels,
				&k8scorev1.ServicePort{TargetPort: tc.target, Protocol: tc.protocol}, 10,
				&networkextensionv1.ServiceRoute{HostPort: tc.hostPortMode})
			require.NoError(t, err)
			if tc.wantIP == "" {
				require.Empty(t, backends)
				return
			}
			require.Equal(t, []networkextensionv1.ListenerBackend{{IP: tc.wantIP, Port: tc.wantPort, Weight: 10}}, backends)
		})
	}
}

func newRuleHTTPFixture(t *testing.T, cloudName string) (*k8scorev1.Service, *k8scorev1.Pod, *runtime.Scheme) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, k8scorev1.AddToScheme(scheme))
	svc := &k8scorev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default"},
		Spec:       corev1SpecSelectorPort(),
	}
	pod := &k8scorev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "default", Labels: map[string]string{"app": "backend"}},
		Status: k8scorev1.PodStatus{
			PodIP: "198.18.32.1", Phase: k8scorev1.PodRunning,
			ContainerStatuses: []k8scorev1.ContainerStatus{{Name: "backend"}},
		},
	}
	if cloudName == constant.CloudIBM {
		pod.Status.HostIP = "198.18.32.2"
		pod.Spec.Containers = []k8scorev1.Container{{Ports: []k8scorev1.ContainerPort{{ContainerPort: 38080, HostPort: 38080}}}}
	}
	return svc, pod, scheme
}

func corev1SpecSelectorPort() k8scorev1.ServiceSpec {
	return k8scorev1.ServiceSpec{
		Selector: map[string]string{"app": "backend"},
		Ports:    []k8scorev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(38080)}},
	}
}

func TestHTTPDefaultServices(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, cloud string
		services, routes      bool
	}{
		{"default", "HTTP", constant.CloudIBM, true, false}, {"empty", "HTTP", "", false, false},
		{"default and routes", "HTTP", constant.CloudIBM, true, true}, {"route only", "HTTPS", "", false, true},
		{"tcp regression", "TCP", "", true, false}, {"ibm tcp regression", "TCP", constant.CloudIBM, true, false},
		{"ibm route only", "HTTP", constant.CloudIBM, false, true}, {"services and routes", "HTTP", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, pod, scheme := newRuleHTTPFixture(t, tc.cloud)
			wantIP, wantUpdatedIP := "198.18.32.1", "198.18.32.3"
			if tc.cloud == constant.CloudIBM {
				wantIP, wantUpdatedIP = "198.18.32.2", "198.18.32.4"
			}
			cli := fake.NewFakeClientWithScheme(scheme, svc, pod)
			rule := &networkextensionv1.IngressRule{
				Protocol: tc.protocol, Port: 80,
				ListenerAttribute: &networkextensionv1.IngressListenerAttribute{
					SessionTime: 30, IBMSessionPersistence: &networkextensionv1.IBMSessionPersistence{Type: "source_ip"},
					LbPolicy: "ROUND_ROBIN", HealthCheck: &networkextensionv1.ListenerHealthCheck{HealthCheckPort: 38080},
				},
			}
			svcRoute := networkextensionv1.ServiceRoute{ServiceName: "backend", ServicePort: 80, IsDirectConnect: true, HostPort: tc.cloud == constant.CloudIBM}
			if tc.services {
				rule.Services = []networkextensionv1.ServiceRoute{svcRoute}
			}
			if tc.routes {
				rule.Routes = []networkextensionv1.Layer7Route{{Domain: "example.invalid", Path: "/", Services: []networkextensionv1.ServiceRoute{svcRoute},
					ListenerAttribute: &networkextensionv1.IngressListenerAttribute{Priority: 2, LbPolicy: "LEAST_CONN", HealthCheck: &networkextensionv1.ListenerHealthCheck{HealthCheckPort: 38080}}}}
			}
			rc := NewRuleConverter(cli, []*cloud.LoadBalanceObject{{Region: "region", LbID: "lb"}},
				&networkextensionv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "default-http", Namespace: "default"}}, "default-http", "default", rule, nil)
			rc.SetCloud(tc.cloud)
			listeners, err := rc.DoConvert()
			require.NoError(t, err)
			require.Len(t, listeners, 1)
			wantDefault := tc.services && tc.protocol == "TCP"
			require.Equal(t, wantDefault, listeners[0].Spec.TargetGroup != nil)
			require.Len(t, listeners[0].Spec.Rules, len(rule.Routes))
			if tc.routes {
				route := listeners[0].Spec.Rules[0]
				require.Equal(t, rule.Routes[0].ListenerAttribute, route.ListenerAttribute)
				require.Equal(t, 2, route.ListenerAttribute.Priority)
				requireBackendMapping(t, route.TargetGroup, tc.protocol, wantIP)
			}
			attr := listeners[0].Spec.ListenerAttribute
			if !wantDefault {
				if attr != nil {
					require.Empty(t, attr.LbPolicy)
					require.Nil(t, attr.HealthCheck)
					require.Zero(t, attr.SessionTime)
					require.Nil(t, attr.IBMSessionPersistence)
				}
				return
			}
			require.NotNil(t, attr)
			require.Equal(t, rule.ListenerAttribute.SessionTime, attr.SessionTime)
			require.Equal(t, rule.ListenerAttribute.IBMSessionPersistence, attr.IBMSessionPersistence)
			copied := attr.DeepCopy()
			copied.IBMSessionPersistence.Type = "changed"
			require.Equal(t, "source_ip", attr.IBMSessionPersistence.Type)
			require.Equal(t, rule.ListenerAttribute.LbPolicy, attr.LbPolicy)
			require.Equal(t, rule.ListenerAttribute.HealthCheck, attr.HealthCheck)
			requireBackendMapping(t, listeners[0].Spec.TargetGroup, tc.protocol, wantIP)
			pod.Status.PodIP, pod.Status.HostIP = "198.18.32.3", "198.18.32.4"
			require.NoError(t, cli.Update(context.Background(), pod))
			refreshed, err := rc.DoConvert()
			require.NoError(t, err)
			requireBackendMapping(t, refreshed[0].Spec.TargetGroup, tc.protocol, wantUpdatedIP)
		})
	}
}

func TestHTTPSDefaultAndBackendProto(t *testing.T) {
	svc, pod, scheme := newRuleHTTPFixture(t, constant.CloudIBM)
	wantBackends := []networkextensionv1.ListenerBackend{{IP: pod.Status.HostIP, Port: 38080, Weight: 10}}
	for _, tc := range []struct {
		name, mode, ca string
		attr           *networkextensionv1.IngressListenerAttribute
	}{
		{"implicit one-way", "", "", nil},
		{"plain backend", "", "", &networkextensionv1.IngressListenerAttribute{BackendInsecure: true}},
		{"secure backend", "", "", &networkextensionv1.IngressListenerAttribute{BackendInsecure: false}},
		{"explicit one-way", "UNIDIRECTIONAL", "", nil},
		{"mutual", "MUTUAL", "crn:v1:bluemix:public:secrets-manager:us-south:a/example-account:example-instance:secret:example-ca", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := &networkextensionv1.IngressListenerCertificate{
				Mode: tc.mode, CertID: "crn:v1:bluemix:public:secrets-manager:us-south:a/example-account:example-instance:secret:example-certificate",
				CertCaID: tc.ca,
			}
			ing := &networkextensionv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "default-https", Namespace: "default"},
				Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{
					Protocol: "HTTPS", Port: 443, Certificate: cert, ListenerAttribute: tc.attr,
					Services: []networkextensionv1.ServiceRoute{{ServiceName: "backend", ServicePort: 80, IsDirectConnect: true, HostPort: true}},
				}}},
			}
			original := ing.DeepCopy()
			converter := &IngressListenerConverter{Cli: fake.NewFakeClientWithScheme(scheme, svc, pod), Cloud: constant.CloudIBM}
			lbs := []*cloud.LoadBalanceObject{{Region: "us-south", LbID: "lb-example"}}
			ls, _, err := converter.GenerateListeners(ing, lbs)
			require.NoError(t, err)
			require.Len(t, ls, 1)
			require.Equal(t, "HTTPS", ls[0].Spec.Protocol)
			require.Equal(t, cert, ls[0].Spec.Certificate)
			require.Equal(t, original, ing)
			if ls[0].Spec.ListenerAttribute != nil {
				require.False(t, ls[0].Spec.ListenerAttribute.BackendInsecure)
			}
			require.Nil(t, ls[0].Spec.TargetGroup)
			ing.Spec.Rules[0].Routes = []networkextensionv1.Layer7Route{{Domain: "example.invalid", Path: "/", Certificate: cert, Services: ing.Spec.Rules[0].Services, ListenerAttribute: tc.attr}}
			routed, _, err := converter.GenerateListeners(ing, lbs)
			require.NoError(t, err)
			require.Equal(t, cert, routed[0].Spec.Certificate)
			require.Equal(t, cert, routed[0].Spec.Rules[0].Certificate)
			require.Equal(t, tc.attr, routed[0].Spec.Rules[0].ListenerAttribute)
			wantProto := "HTTPS"
			if tc.attr != nil && tc.attr.BackendInsecure {
				wantProto = "HTTP"
			}
			require.Equal(t, wantProto, routed[0].Spec.Rules[0].TargetGroup.TargetGroupProtocol)
			require.Equal(t, wantBackends, routed[0].Spec.Rules[0].TargetGroup.Backends)
		})
	}
	for _, cloudName := range []string{constant.CloudIBM, constant.CloudAWS, constant.CloudGCP, constant.CloudAzure, constant.CloudTencent} {
		for _, frontend := range []string{"HTTP", "HTTPS", "TCP"} {
			for _, attr := range []*networkextensionv1.IngressListenerAttribute{nil, {}, {BackendInsecure: true}} {
				for _, forward := range []string{"", "HTTP", "HTTPS", "TCP"} {
					route := networkextensionv1.Layer7Route{ListenerAttribute: attr, ForwardType: forward}
					original := route.DeepCopy()
					ing := &networkextensionv1.Ingress{Spec: networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{
						Protocol: frontend, Routes: []networkextensionv1.Layer7Route{route},
						ListenerAttribute: &networkextensionv1.IngressListenerAttribute{SniSwitch: 1},
					}}}}
					converter := &IngressListenerConverter{Cloud: cloudName}
					listeners, _, err := converter.GenerateListeners(ing, []*cloud.LoadBalanceObject{{LbID: "lb-example"}})
					require.NoError(t, err)
					want := frontend
					if cloudName == constant.CloudIBM {
						if frontend == "TCP" {
							want = "HTTPS"
						}
						if attr != nil && attr.BackendInsecure {
							want = "HTTP"
						}
					}
					if forward != "" {
						want = forward
					}
					if frontend == "TCP" && cloudName != constant.CloudIBM {
						require.Empty(t, listeners[0].Spec.Rules)
					} else {
						require.Equal(t, want, listeners[0].Spec.Rules[0].TargetGroup.TargetGroupProtocol)
					}
					require.Equal(t, original, route.DeepCopy())
				}
			}
		}
	}
}

func TestNodePortBackendTuples(t *testing.T) {
	service := func(name string, port int32) *k8scorev1.Service {
		return &k8scorev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: name},
			Spec: k8scorev1.ServiceSpec{
				Type: k8scorev1.ServiceTypeNodePort, Selector: map[string]string{"app": name},
				Ports: []k8scorev1.ServicePort{{Port: 80, NodePort: port, Protocol: k8scorev1.ProtocolTCP}},
			},
		}
	}
	pod := func(name, app, hostIP string) *k8scorev1.Pod {
		return &k8scorev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: name, Labels: map[string]string{"app": app}},
			Status:     k8scorev1.PodStatus{HostIP: hostIP},
		}
	}
	rc := &RuleConverter{ingressNamespace: "test", cli: fake.NewFakeClient(
		service("a", 23456), service("b", 3456), pod("a-1", "a", "192.0.2.1"),
		pod("a-2", "a", "192.0.2.1"), pod("b-1", "b", "192.0.2.12"),
	)}
	got, err := rc.generateTargetGroup("TCP", []networkextensionv1.ServiceRoute{
		{ServiceName: "a", ServicePort: 80, Weight: &networkextensionv1.IngressWeight{Value: 10}},
		{ServiceName: "b", ServicePort: 80, Weight: &networkextensionv1.IngressWeight{Value: 20}},
		{ServiceName: "b", ServicePort: 80, Weight: &networkextensionv1.IngressWeight{Value: 30}},
	})
	want := &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: "TCP", Backends: []networkextensionv1.ListenerBackend{
		{IP: "192.0.2.1", Port: 23456, Weight: 10},
		{IP: "192.0.2.12", Port: 3456, Weight: 20},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("target group = %+v, err=%v, want %+v", got, err, want)
	}
	if got := mergeBackendList(nil, append(want.Backends, want.Backends[0])); !reflect.DeepEqual(got, want.Backends) {
		t.Errorf("dedup in one batch = %+v, want %+v", got, want.Backends)
	}
}
