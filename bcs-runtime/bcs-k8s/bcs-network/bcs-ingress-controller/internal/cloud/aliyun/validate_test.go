/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	v1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAliyunPortPoolItemValid(t *testing.T) {
	v := NewAliyunValidater(false)
	item := func(proto string, start, end, segment uint32) *v1.PortPoolItem {
		return &v1.PortPoolItem{ItemName: "i1", Protocol: proto, StartPort: start, EndPort: end, SegmentLength: segment}
	}
	for _, tc := range []struct {
		name, id string
		item     *v1.PortPoolItem
		sni      bool
		errors   []string
	}{
		{"unaligned segment rejected", "ap-shanghai:nlb-1", item(constant.ProtocolTCP, 30000, 30004, 3), false, []string{"not aligned to segment length"}},
		{"alb prefix rejected", "alb-1", item(constant.ProtocolTCP, 30000, 30001, 0), false, []string{"only NLB (nlb-) is supported"}},
		{"lb prefix rejected", "ap-shanghai:lb-1", item(constant.ProtocolTCP, 30000, 30001, 0), false, []string{"only NLB (nlb-) is supported"}},
		{"empty region prefix rejected", ":nlb-123", item(constant.ProtocolTCP, 30000, 30001, 0), false, []string{"only NLB (nlb-) is supported"}},
		{"bare nlb prefix rejected", "nlb-", item(constant.ProtocolTCP, 30000, 30001, 0), false, []string{"only NLB (nlb-) is supported"}},
		{"region bare nlb prefix rejected", "cn-beijing:nlb-", item(constant.ProtocolTCP, 30000, 30001, 0), false, []string{"only NLB (nlb-) is supported"}},
		{"extra colon lbID rejected", "region:nlb-1:extra", item(constant.ProtocolTCP, 30000, 30001, 0), false, []string{"only NLB (nlb-) is supported"}},
		{"nlb TCP_SSL missing certificate", "nlb-1", item(constant.ProtocolTCPSSL, 30000, 30010, 1), false, []string{"certificate"}},
		{"nlb TCP single port", "nlb-1", item(constant.ProtocolTCP, 30000, 30001, 1), false, nil},
		{"nlb UDP aligned segment", "nlb-1", item(constant.ProtocolUDP, 30000, 30006, 3), false, nil},
		{"nlb segment at last port", "nlb-1", item(constant.ProtocolTCP, 65533, 65536, 3), false, nil},
		{"nlb segment exceeds last port", "nlb-1", item(constant.ProtocolTCP, 65534, 65537, 3), false, []string{"out of range"}},
		{"nlb dual protocol aligned segment", "nlb-1", item("TCP,UDP", 30000, 30006, 3), false, nil},
		{"pool sniSwitch rejected", "nlb-1", item(constant.ProtocolTCP, 30000, 30010, 0), true, []string{"listenerAttribute.sniSwitch is unsupported for NLB"}},
		{"HTTP protocol rejected", "nlb-1", item(constant.ProtocolHTTP, 30000, 30010, 0), false, []string{"protocol HTTP of item i1 invalid"}},
		{"expanded port limit exceeded", "nlb-1", item("", 1000, 3500, 0), false, []string{"too many port for item i1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := &v1.PortPool{}
			if tc.sni {
				pool.Spec.ListenerAttribute = &v1.IngressListenerAttribute{SniSwitch: 1}
			}
			item := tc.item.DeepCopy()
			item.LoadBalancerIDs = []string{tc.id}
			pool.Spec.PoolItems = []*v1.PortPoolItem{item}
			err := v.ValidatePortPool(pool)
			checkValidation(t, err == nil, fmt.Sprint(err), tc.errors)
		})
	}
}

func checkValidation(t *testing.T, ok bool, msg string, want []string) {
	t.Helper()
	if ok != (len(want) == 0) {
		t.Fatalf("valid=%t msg=%q want errors %q", ok, msg, want)
	}
	for _, part := range want {
		if !strings.Contains(msg, part) {
			t.Errorf("expected %q in %q", part, msg)
		}
	}
}

// TestAliyunNLBIngress checks the transport-only Ingress admission contract.
func TestAliyunNLBIngress(t *testing.T) {
	validTLS := &v1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "cert-placeholder"}
	weight := func(value int) *v1.IngressWeight { return &v1.IngressWeight{Value: value} }
	cases := []struct {
		name, lbIDs, lbNames string
		mutate               func(*v1.Ingress)
		wantValid            bool
		want                 string
	}{
		{name: "NLB TCP", lbIDs: "nlb-test", wantValid: true},
		{name: "NLB UDP", lbIDs: "region:nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol = constant.ProtocolUDP
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{}
		}, wantValid: true},
		{name: "NLB TCP_SSL with certificate", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol, i.Spec.Rules[0].Certificate = constant.ProtocolTCPSSL, validTLS
		}, wantValid: true},
		{name: "NLB HTTP rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol = constant.ProtocolHTTP
		}, want: "does not match the Ingress protocol layer"},
		{name: "NLB certificate rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Certificate = validTLS
		}, want: "certificate"},
		{name: "NLB rule SNI rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{SniSwitch: 1}
		}, want: "sniSwitch is unsupported"},
		{name: "NLB port mapping SNI rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules = nil
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolUDP,
				ListenerAttribute: &v1.IngressListenerAttribute{SniSwitch: 1}}}
		}, want: "sniSwitch is unsupported"},
		{name: "NLB UDP port mapping without SNI", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules = nil
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolUDP,
				ListenerAttribute: &v1.IngressListenerAttribute{}}}
		}, wantValid: true},
		{name: "NLB priority rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{Priority: 1}
		}, want: "priority"},
		{name: "NLB custom health check accepted", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{HealthCheck: &v1.ListenerHealthCheck{Enabled: true}}
		}, wantValid: true},
		{name: "multiple regional NLB IDs", lbIDs: "cn-test:nlb-test,nlb-other", wantValid: true},
		{name: "empty NLB list element", lbIDs: "nlb-test,", want: "invalid Aliyun load balancer ID"},
		{name: "NLB port zero rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Port = 0
		}, want: "port"},
		{name: "NLB port over max rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Port = 65536
		}, want: "port"},
		{name: "NLB normal session type accepted", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{SessionType: "NORMAL"}
		}, wantValid: true},
		{name: "NLB session time rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{SessionTime: 10}
		}, want: "custom listener sessions"},
		{name: "NLB QUIC session rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{SessionType: "QUIC_CID"}
		}, want: "custom listener sessions"},
		{name: "NLB keep alive rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{KeepAliveEnable: 1}
		}, want: "keepAliveEnable"},
		{name: "ALB scheduler rejected", lbIDs: "alb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol = constant.ProtocolHTTP
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{LbPolicy: "WRR"}
		}, want: "lbPolicy"},
		{name: "NLB service weight max accepted", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Services = []v1.ServiceRoute{{Weight: weight(100)}}
		}, wantValid: true},
		{name: "NLB zero weight accepted", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Services = []v1.ServiceRoute{{Weight: weight(0)}}
		}, wantValid: true},
		{name: "NLB service weight over max rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Services = []v1.ServiceRoute{{Weight: weight(101)}}
		}, want: "weight"},
		{name: "NLB subset negative weight rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Services = []v1.ServiceRoute{{Subsets: []v1.IngressSubset{{Weight: weight(-1)}}}}
		}, want: "weight"},
		{name: "NLB L7 route rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Routes = []v1.Layer7Route{{Domain: "example.invalid"}}
		}, want: "layer7Routes"},
		{name: "NLB rule uptime check allowed", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{UptimeCheck: &v1.UptimeCheckConfig{Enabled: true, Nodes: []string{"local-node"}}}
		}, wantValid: true},
		{name: "NLB port mapping uptime check allowed", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules = nil
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolUDP,
				ListenerAttribute: &v1.IngressListenerAttribute{UptimeCheck: &v1.UptimeCheckConfig{Enabled: true, Nodes: []string{"local-node"}}}}}
		}, wantValid: true},
		{name: "NLB port mapping HTTP rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolHTTP}}
		}, want: "does not match the Ingress protocol layer"},
		{name: "NLB port mapping route rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolTCP,
				Routes: []v1.IngressPortMappingLayer7Route{{Domain: "a.example.com"}}}}
		}, want: "layer7Routes"},
		{name: "lookup by name", lbNames: "region:some-name,other-name", wantValid: true},
		{name: "empty regional name", lbNames: "region:", want: "invalid Aliyun"},
		{name: "regional name rejects URL delimiters", lbNames: "invalid/path:some-name", want: "invalid Aliyun"},
		{name: "empty name list element", lbNames: "some-name,", want: "invalid Aliyun"},
		{name: "ID overrides invalid name list", lbIDs: "nlb-test", lbNames: "region:", wantValid: true},
		{name: "ALB ID with TCP rejected", lbIDs: "alb-test", want: "does not match the Ingress protocol layer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ingress := &v1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
				Spec:       v1.IngressSpec{Rules: []v1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP}}},
			}
			if tc.lbIDs != "" {
				ingress.Annotations[v1.AnnotationKeyForLoadbalanceIDs] = tc.lbIDs
			}
			if tc.lbNames != "" {
				ingress.Annotations[v1.AnnotationKeyForLoadbalanceNames] = tc.lbNames
			}
			if tc.mutate != nil {
				tc.mutate(ingress)
			}
			valid, message := NewAliyunValidater(false).IsIngressValid(ingress)
			if valid != tc.wantValid {
				t.Fatalf("IsIngressValid() = %t, %q; want valid=%t", valid, message, tc.wantValid)
			}
			if tc.want != "" && !strings.Contains(message, tc.want) {
				t.Fatalf("error = %q, want substring %q", message, tc.want)
			}
		})
	}
}

func TestAliyunIngressConflicts(t *testing.T) {
	testCases := []struct {
		name      string
		reuse     bool
		rules     []v1.IngressRule
		mappings  []v1.IngressPortMapping
		wantValid bool
	}{
		{name: "TCP UDP reuse off", rules: []v1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP},
			{Port: 80, Protocol: constant.ProtocolUDP}}},
		{name: "TCP UDP reuse on", reuse: true,
			rules: []v1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP},
				{Port: 80, Protocol: constant.ProtocolUDP}}, wantValid: true},
		{name: "TCP TCP reuse off", rules: []v1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP},
			{Port: 80, Protocol: constant.ProtocolTCP}}},
		{name: "TCP TCP reuse on", reuse: true,
			rules: []v1.IngressRule{{Port: 80, Protocol: constant.ProtocolTCP},
				{Port: 80, Protocol: constant.ProtocolTCP}}},
		{name: "HTTP and QUIC on same port", rules: []v1.IngressRule{
			{Port: 443, Protocol: "HTTP"}, {Port: 443, Protocol: "QUIC"},
		}},
		{name: "QUIC and HTTP on same port", rules: []v1.IngressRule{
			{Port: 443, Protocol: "QUIC"}, {Port: 443, Protocol: "HTTP"},
		}},
		{name: "QUIC overlaps HTTP mapping", rules: []v1.IngressRule{{Port: 443, Protocol: "QUIC"}},
			mappings: []v1.IngressPortMapping{{StartPort: 443, EndIndex: 1, Protocol: "HTTP"}}},
		{name: "QUIC shares HTTPS mapping", rules: []v1.IngressRule{{Port: 443, Protocol: "QUIC"}},
			mappings: []v1.IngressPortMapping{{StartPort: 443, EndIndex: 1, Protocol: "HTTPS"}}, wantValid: true},
		{name: "rule in expanded mapping", rules: []v1.IngressRule{{Port: 88, Protocol: constant.ProtocolTCP}},
			mappings: []v1.IngressPortMapping{{
				StartPort: 80, StartIndex: 2, EndIndex: 4, SegmentLength: 3,
			}}},
		{name: "mapping overlap", mappings: []v1.IngressPortMapping{
			{StartPort: 80, StartIndex: 2, EndIndex: 4, SegmentLength: 3},
			{StartPort: 80, StartIndex: 3, EndIndex: 5, SegmentLength: 3},
		}},
		{name: "adjacent mappings", mappings: []v1.IngressPortMapping{
			{StartPort: 80, StartIndex: 2, EndIndex: 4, SegmentLength: 3},
			{StartPort: 80, StartIndex: 4, EndIndex: 6, SegmentLength: 3},
		}, wantValid: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			valid, message := NewAliyunValidater(tc.reuse).CheckNoConflictsInIngress(&v1.Ingress{
				Spec: v1.IngressSpec{Rules: tc.rules, PortMappings: tc.mappings},
			})
			if valid != tc.wantValid {
				t.Fatalf("CheckNoConflictsInIngress() = %t, %q; want valid=%t",
					valid, message, tc.wantValid)
			}
		})
	}
}

// TestAliyunPoolAllowsUptimeCheck covers pool and item-level declarations.
func TestAliyunPoolAllowsUptimeCheck(t *testing.T) {
	validator := NewAliyunValidater(false)
	attr := &v1.IngressListenerAttribute{UptimeCheck: &v1.UptimeCheckConfig{Enabled: true, Nodes: []string{"local-node"}}}
	pool := &v1.PortPool{Spec: v1.PortPoolSpec{ListenerAttribute: attr}}
	item := &v1.PortPoolItem{ItemName: "item-1", Protocol: constant.ProtocolTCP, StartPort: 30000, EndPort: 30001,
		LoadBalancerIDs: []string{"nlb-test"}}
	pool.Spec.PoolItems = []*v1.PortPoolItem{item}
	if err := validator.ValidatePortPool(pool); err != nil {
		t.Errorf("pool attribute: %v, want uptime check accepted", err)
	}
	pool.Spec.ListenerAttribute = nil
	item.UptimeCheck = attr.UptimeCheck
	if err := validator.ValidatePortPool(pool); err != nil {
		t.Errorf("pool item: %v, want uptime check accepted", err)
	}
}

// TestAliyunALBIngress exercises the admission contract for ordinary Web routes.
func TestAliyunALBIngress(t *testing.T) {
	tests := []struct {
		name   string
		change func(*v1.IngressRule)
		want   string
	}{
		{name: "default HTTP upstream"},
		{name: "explicit HTTP upstream", change: func(r *v1.IngressRule) { r.Routes[0].ForwardType = constant.ProtocolHTTP }},
		{name: "missing certificate", change: func(r *v1.IngressRule) { r.Certificate = nil }, want: "UNIDIRECTIONAL"},
		{name: "mutual TLS", change: func(r *v1.IngressRule) { r.Certificate.Mode = "MUTUAL" }, want: "UNIDIRECTIONAL"},
		{name: "multiple certificates", change: func(r *v1.IngressRule) { r.Certificate.CertID = "cert-one,cert-two" }, want: "one certificate"},
		{name: "per route certificate", change: func(r *v1.IngressRule) { r.Routes[0].Certificate = r.Certificate }, want: "route certificates"},
		{name: "explicit HTTPS upstream", change: func(r *v1.IngressRule) { r.Routes[0].ForwardType = constant.ProtocolHTTPS }},
		{name: "invalid path", change: func(r *v1.IngressRule) { r.Routes[0].Path = "games" }, want: "invalid ALB route path"},
		{name: "256-character path with apostrophe", change: func(r *v1.IngressRule) {
			r.Routes[0].Path = "/'" + strings.Repeat("a", 254)
		}},
		{name: "257-character path", change: func(r *v1.IngressRule) {
			r.Routes[0].Path = "/" + strings.Repeat("a", 256)
		}, want: "invalid ALB route path"},
		{name: "duplicate", change: func(r *v1.IngressRule) { r.Routes = append(r.Routes, r.Routes[0]) }, want: "duplicate ALB route"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ingress := &v1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
					v1.AnnotationKeyForLoadbalanceIDs: "alb-test,cn-test:alb-second",
				}},
				Spec: v1.IngressSpec{Rules: []v1.IngressRule{{
					Port: 443, Protocol: constant.ProtocolHTTPS,
					Certificate: &v1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "cert-test"},
					Routes:      []v1.Layer7Route{{Domain: "game.example.invalid", Path: "/games"}},
				}}},
			}
			if tc.change != nil {
				tc.change(&ingress.Spec.Rules[0])
			}
			ok, msg := NewAliyunValidater(false).IsIngressValid(ingress)
			if ok != (tc.want == "") || !strings.Contains(msg, tc.want) {
				t.Fatalf("IsIngressValid = %t, %q, want %q", ok, msg, tc.want)
			}
		})
	}
}

// TestAliyunALBMappingAdmission covers the workload mapping entry point for both ALB protocols.
func TestAliyunALBMappingAdmission(t *testing.T) {
	for _, protocol := range []string{constant.ProtocolHTTP, constant.ProtocolHTTPS} {
		t.Run(protocol, func(t *testing.T) {
			mapping := v1.IngressPortMapping{Protocol: protocol, StartPort: 30000, EndIndex: 2,
				WorkloadKind: "StatefulSet", WorkloadName: "orders", WorkloadNamespace: "default"}
			if protocol == constant.ProtocolHTTPS {
				mapping.Certificate = &v1.IngressListenerCertificate{Mode: "UNIDIRECTIONAL", CertID: "cert-test"}
			}
			ingress := &v1.Ingress{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				v1.AnnotationKeyForLoadbalanceIDs: "alb-test",
			}}, Spec: v1.IngressSpec{PortMappings: []v1.IngressPortMapping{mapping}}}
			validate := NewAliyunValidater(false)
			if ok, msg := validate.IsIngressValid(ingress); ok || !strings.Contains(msg, "spec.portMappings[0]: an ALB workload mapping requires routes") {
				t.Fatalf("without routes got %v, %q", ok, msg)
			}
			ingress.Spec.PortMappings[0].Routes = []v1.IngressPortMappingLayer7Route{{Path: "/orders"}}
			if ok, msg := validate.IsIngressValid(ingress); !ok {
				t.Fatalf("with routes got %v, %q", ok, msg)
			}
		})
	}
}

// TestAliyunTLSAdmission checks exact transport certificate modes and binding positions.
func TestAliyunTLSAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, mode, server, ca, want string
	}{
		{"NLB single", "TCP_SSL", "UNIDIRECTIONAL", "server-id", "", ""},
		{"NLB mutual", "TCP_SSL", "MUTUAL", "server-id", "ca-id", ""},
		{"NLB missing mode", "TCP_SSL", "", "server-id", "", "certificate mode"},
		{"NLB wrong case", "TCP_SSL", "mutual", "server-id", "ca-id", "certificate mode"},
		{"NLB missing server", "TCP_SSL", "MUTUAL", "", "ca-id", "certID"},
		{"NLB missing CA", "TCP_SSL", "MUTUAL", "server-id", "", "certCaID"},
		{"NLB multiple CAs", "TCP_SSL", "MUTUAL", "server-id", "ca-1,ca-2", "certCaID"},
		{"NLB CA in one-way", "TCP_SSL", "UNIDIRECTIONAL", "server-id", "ca-id", "certCaID"},
		{"NLB TCP certificate", "TCP", "UNIDIRECTIONAL", "server-id", "", "requires TCP_SSL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := &v1.IngressListenerCertificate{Mode: tc.mode, CertID: tc.server, CertCaID: tc.ca}
			err := validateNLBIngressRule(&v1.IngressRule{Port: 443, Protocol: tc.protocol, Certificate: cert})
			assertAliyunValidation(t, err, tc.want)
		})
	}
}

// TestAliyunALBRouteOptions validates the feature combinations exposed by the static rules.
func TestAliyunALBRouteOptions(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, forward, want string
		attr                          *v1.IngressListenerAttribute
	}{
		{name: "HTTPS default", protocol: "HTTPS"},
		{name: "HTTP to HTTPS", protocol: "HTTP", forward: "HTTPS"},
		{name: "HTTPS to gRPC", protocol: "HTTPS", forward: "GRPC"},
		{name: "HTTP to gRPC rejected", protocol: "HTTP", forward: "GRPC", want: "requires HTTPS"},
		{name: "unsupported backend", protocol: "HTTPS", forward: "TCP", want: "forwardType"},
		{name: "insecure HTTPS conflict", protocol: "HTTPS", forward: "HTTPS", want: "backendInsecure",
			attr: &v1.IngressListenerAttribute{BackendInsecure: true}},
		{name: "insecure gRPC conflict", protocol: "HTTPS", forward: "GRPC", want: "backendInsecure",
			attr: &v1.IngressListenerAttribute{BackendInsecure: true}},
		{name: "priority floor", protocol: "HTTP", attr: &v1.IngressListenerAttribute{Priority: 1}},
		{name: "priority ceiling", protocol: "HTTP", attr: &v1.IngressListenerAttribute{Priority: 10000}},
		{name: "negative priority", protocol: "HTTP", attr: &v1.IngressListenerAttribute{Priority: -1}, want: "priority"},
		{name: "priority overflow", protocol: "HTTPS", attr: &v1.IngressListenerAttribute{Priority: 10001}, want: "priority"},
		{name: "invalid keepalive", protocol: "HTTP", attr: &v1.IngressListenerAttribute{KeepAliveEnable: 2}, want: "keepAliveEnable"},
		{name: "invalid session", protocol: "HTTP", attr: &v1.IngressListenerAttribute{SessionTime: 86401}, want: "sessionTime"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := v1.Layer7Route{ForwardType: tc.forward, ListenerAttribute: tc.attr}
			err := validateALBRoute(route, tc.protocol, false, map[int]bool{}, nil)
			assertAliyunValidation(t, err, tc.want)
		})
	}
}

func assertAliyunValidation(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
		t.Fatalf("admission error = %v, want %q", err, want)
	}
}

// TestAliyunSNIValidation checks placement and consistency across routes sharing a domain.
func TestAliyunSNIValidation(t *testing.T) {
	cert := &v1.IngressListenerCertificate{Mode: certSingle, CertID: "server-id"}
	for _, tc := range []struct {
		name, want string
		change     func(*v1.IngressRule)
	}{
		{name: "one certificate per domain"},
		{name: "missing route certificate", want: "certID", change: func(r *v1.IngressRule) { r.Routes[0].Certificate = nil }},
		{name: "requires a host", want: "route domain", change: func(r *v1.IngressRule) { r.Routes[0].Domain = "" }},
		{name: "listener certificate", want: "without SNI", change: func(r *v1.IngressRule) { r.Certificate = cert }},
		{name: "plain HTTP SNI", want: "static HTTPS", change: func(r *v1.IngressRule) { r.Protocol = "HTTP" }},
		{name: "same domain different certificate", want: "same SNI domain", change: func(r *v1.IngressRule) {
			r.Routes[1].Certificate = &v1.IngressListenerCertificate{Mode: certSingle, CertID: "another-id"}
		}},
		{name: "duplicate priority", want: "duplicate listenerAttribute.priority", change: func(r *v1.IngressRule) {
			r.Routes[0].ListenerAttribute = &v1.IngressListenerAttribute{Priority: 1}
			r.Routes[1].ListenerAttribute = r.Routes[0].ListenerAttribute
		}},
		{name: "no SNI routes", want: "requires layer7Routes", change: func(r *v1.IngressRule) { r.Routes = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := &v1.IngressRule{Port: 443, Protocol: "HTTPS", ListenerAttribute: &v1.IngressListenerAttribute{SniSwitch: 1},
				Routes: []v1.Layer7Route{
					{Domain: "app.example.invalid", Path: "/one", Certificate: cert},
					{Domain: "APP.example.invalid", Path: "/two", Certificate: cert},
				}}
			if tc.change != nil {
				tc.change(rule)
			}
			assertAliyunValidation(t, validateALBIngressRule(rule), tc.want)
		})
	}
}

// TestAliyunQUICAdmission covers service-based ALB target selection and exclusions.
func TestAliyunQUICAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, id, want string
		change         func(*v1.IngressRule)
	}{
		{name: "ALB service", id: "alb-test"},
		{name: "NLB rejected", id: "nlb-test", want: "protocol layer"},
		{name: "route rejected", id: "alb-test", want: "requires services", change: func(r *v1.IngressRule) {
			r.Routes = []v1.Layer7Route{{Path: "/", ForwardType: "HTTPS"}}
		}},
		{name: "mutual rejected", id: "alb-test", want: "certificate mode", change: func(r *v1.IngressRule) {
			r.Certificate.Mode, r.Certificate.CertCaID = certMutual, "ca-id"
		}},
		{name: "SNI rejected", id: "alb-test", want: "static HTTPS", change: func(r *v1.IngressRule) {
			r.ListenerAttribute = &v1.IngressListenerAttribute{SniSwitch: 1}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := v1.IngressRule{Port: 443, Protocol: "QUIC",
				Certificate: &v1.IngressListenerCertificate{Mode: certSingle, CertID: "server-id"},
				Services:    []v1.ServiceRoute{{ServiceName: "app", ServicePort: 8080}}}
			if tc.change != nil {
				tc.change(&rule)
			}
			obj := &v1.Ingress{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				v1.AnnotationKeyForLoadbalanceIDs: tc.id,
			}}, Spec: v1.IngressSpec{Rules: []v1.IngressRule{rule}}}
			ok, msg := NewAliyunValidater(false).IsIngressValid(obj)
			if ok != (tc.want == "") || !strings.Contains(msg, tc.want) {
				t.Fatalf("valid=%t, msg=%q, want=%q", ok, msg, tc.want)
			}
		})
	}
}

// TestAliyunProbeAdmission covers supported defaults and restrictions for both products.
func TestAliyunProbeAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, group, want string
		alb               bool
		probe             v1.ListenerHealthCheck
	}{
		{"TCP default", "TCP", "", false, v1.ListenerHealthCheck{Enabled: true}},
		{"UDP default", "UDP", "", false, v1.ListenerHealthCheck{Enabled: true, Timeout: 250, IntervalTime: 300}},
		{"UDP on TCP", "TCP", "UDP group", false, v1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "UDP"}},
		{"UDP timing", "UDP", "intervalTime", false, v1.ListenerHealthCheck{Enabled: true, Timeout: 4, IntervalTime: 3}},
		{"UDP timing defaults", "UDP", "", false, v1.ListenerHealthCheck{Enabled: true}},
		{"UDP default timeout equal", "UDP", "", false, v1.ListenerHealthCheck{Enabled: true, IntervalTime: 5}},
		{"UDP default interval equal", "UDP", "", false, v1.ListenerHealthCheck{Enabled: true, Timeout: 5}},
		{"UDP default timeout conflict", "UDP", "intervalTime", false, v1.ListenerHealthCheck{Enabled: true, IntervalTime: 4}},
		{"UDP default interval conflict", "UDP", "intervalTime", false, v1.ListenerHealthCheck{Enabled: true, Timeout: 6}},
		{"HTTPS on NLB", "TCP", "require ALB", false, v1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTPS"}},
		{"probe timeout", "TCP", "timeout", false, v1.ListenerHealthCheck{Enabled: true, Timeout: 301}},
		{"probe interval", "HTTP", "intervalTime", true, v1.ListenerHealthCheck{Enabled: true, IntervalTime: 51}},
		{"threshold", "HTTP", "healthNum", true, v1.ListenerHealthCheck{Enabled: true, HealthNum: 11}},
		{"backend port", "HTTPS", "healthCheckPort", true, v1.ListenerHealthCheck{Enabled: true, HealthCheckPort: -1}},
		{"valid HTTP defaults", "HTTPS", "", true, v1.ListenerHealthCheck{Enabled: true, HTTPCode: 6, HTTPCheckPath: "/ok?ready=1", HTTPCheckMethod: "GET"}},
		{"valid NLB HTTP path", "TCP", "", false, v1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTP", HTTPCheckPath: "/A-1/.%?#&"}},
		{"NLB HTTP path equals", "TCP", "httpCheckPath", false, v1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTP", HTTPCheckPath: "/ok?ready=1"}},
		{"NLB HTTP path extension", "TCP", "httpCheckPath", false, v1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTP", HTTPCheckPath: "/not_ready"}},
		{"wrong path", "HTTP", "httpCheckPath", true, v1.ListenerHealthCheck{Enabled: true, HTTPCheckPath: "ok"}},
		{"wrong status classes", "HTTP", "httpCode", true, v1.ListenerHealthCheck{Enabled: true, HTTPCode: 32}},
		{"wrong method", "HTTP", "httpCheckMethod", true, v1.ListenerHealthCheck{Enabled: true, HTTPCheckMethod: "PUT"}},
		{"HTTP params on gRPC", "gRPC", "HTTP probe parameters", true, v1.ListenerHealthCheck{Enabled: true, HTTPCheckMethod: "GET"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertAliyunValidation(t, validateProbe(&tc.probe, tc.group, tc.alb), tc.want)
		})
	}
}

// TestAliyunTCPSSLPortSharing guards the transport conflict introduced by TLS-over-TCP.
func TestAliyunTCPSSLPortSharing(t *testing.T) {
	v := NewAliyunValidater(true)
	for _, tc := range []struct {
		protocol, want string
	}{
		{constant.ProtocolTCP, "cannot share port"},
		{constant.ProtocolUDP, ""},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			ingress := &v1.Ingress{Spec: v1.IngressSpec{Rules: []v1.IngressRule{
				{Port: 443, Protocol: constant.ProtocolTCPSSL}, {Port: 443, Protocol: tc.protocol},
			}}}
			ok, msg := v.CheckNoConflictsInIngress(ingress)
			if ok != (tc.want == "") || !strings.Contains(msg, tc.want) {
				t.Fatalf("conflict check = %t %q, want %q", ok, msg, tc.want)
			}
		})
	}
}

// TestAliyunHostPortSegmentProtocol checks that a segment uses the requested transport.
func TestAliyunHostPortSegmentProtocol(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{
		{ContainerPort: 8000, HostPort: 18000, Protocol: corev1.ProtocolUDP},
		{ContainerPort: 8001, HostPort: 18001, Protocol: corev1.ProtocolUDP},
		{ContainerPort: 8000, HostPort: 28000},
		{ContainerPort: 8001, HostPort: 28002, Protocol: corev1.ProtocolTCP},
	}}}}}
	v := &aliyunValidater{}
	if err := v.ValidatePodHostPortRange(pod, 8000, 2, constant.ProtocolUDP, true); err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{constant.ProtocolTCP, constant.ProtocolTCPSSL} {
		if err := v.ValidatePodHostPortRange(pod, 8000, 2, protocol, true); err == nil {
			t.Errorf("%s accepted the other protocol's continuous HostPorts", protocol)
		}
	}
}
