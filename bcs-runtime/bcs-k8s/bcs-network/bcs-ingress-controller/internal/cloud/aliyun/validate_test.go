/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	v1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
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
		{"nlb TCP_SSL single port rejected", "nlb-1", item(constant.ProtocolTCPSSL, 30000, 30010, 1), false, []string{"TCP_SSL"}},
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
			ok, msg := v.IsPortPoolItemValid(pool, tc.item, tc.id)
			checkValidation(t, ok, msg, tc.errors)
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
		}, want: "unsupported by Aliyun NLB"},
		{name: "NLB HTTP rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol = constant.ProtocolHTTP
		}, want: "unsupported by Aliyun NLB"},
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
		{name: "NLB custom health check rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{HealthCheck: &v1.ListenerHealthCheck{Enabled: true}}
		}, want: "custom health checks"},
		{name: "multiple NLB IDs rejected", lbIDs: "nlb-test,nlb-other", want: "one Aliyun NLB ID"},
		{name: "NLB port zero rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Port = 0
		}, want: "port"},
		{name: "NLB port over max rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Port = 65536
		}, want: "port"},
		{name: "NLB normal session type accepted", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{SessionType: "NORMAL"}
		}, wantValid: true},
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
		{name: "NLB rule uptime check rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].ListenerAttribute = &v1.IngressListenerAttribute{UptimeCheck: &v1.UptimeCheckConfig{Enabled: true}}
		}, want: nlbUptimeCheckUnsupported},
		{name: "NLB port mapping uptime check rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules = nil
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolUDP,
				ListenerAttribute: &v1.IngressListenerAttribute{UptimeCheck: &v1.UptimeCheckConfig{Enabled: true}}}}
		}, want: nlbUptimeCheckUnsupported},
		{name: "NLB port mapping HTTP rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolHTTP}}
		}, want: "unsupported by Aliyun NLB"},
		{name: "NLB port mapping route rejected", lbIDs: "nlb-test", mutate: func(i *v1.Ingress) {
			i.Spec.PortMappings = []v1.IngressPortMapping{{StartPort: 30000, EndIndex: 1, Protocol: constant.ProtocolTCP,
				Routes: []v1.IngressPortMappingLayer7Route{{Domain: "a.example.com"}}}}
		}, want: "layer7Routes"},
		{name: "lookup by name rejected", lbNames: "region:some-name", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol = constant.ProtocolHTTP
		}, want: "lookup by name is unsupported"},
		{name: "ALB ID rejected", lbIDs: "alb-test", mutate: func(i *v1.Ingress) {
			i.Spec.Rules[0].Protocol = constant.ProtocolHTTP
		}, want: "one Aliyun NLB ID"},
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

func TestAliyunPoolRejectsUptimeCheck(t *testing.T) {
	validator := NewAliyunValidater(false)
	attr := &v1.IngressListenerAttribute{UptimeCheck: &v1.UptimeCheckConfig{Enabled: true}}
	pool := &v1.PortPool{Spec: v1.PortPoolSpec{ListenerAttribute: attr}}
	item := &v1.PortPoolItem{ItemName: "item-1", Protocol: constant.ProtocolTCP, StartPort: 30000, EndPort: 30001}
	if ok, msg := validator.IsPortPoolItemValid(pool, item, "nlb-test"); ok || msg != nlbUptimeCheckUnsupported {
		t.Errorf("pool attribute: IsPortPoolItemValid() = (%t, %q), want uptime check rejection", ok, msg)
	}
	pool.Spec.ListenerAttribute = nil
	item.UptimeCheck = attr.UptimeCheck
	if ok, msg := validator.IsPortPoolItemValid(pool, item, "nlb-test"); ok || msg != nlbUptimeCheckUnsupported {
		t.Errorf("pool item: IsPortPoolItemValid() = (%t, %q), want uptime check rejection", ok, msg)
	}
}
