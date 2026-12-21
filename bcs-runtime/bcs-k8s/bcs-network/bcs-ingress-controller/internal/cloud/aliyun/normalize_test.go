/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func testBaseListener(lbID, proto string, port int) *networkextensionv1.Listener {
	return &networkextensionv1.Listener{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  "default",
			Name:       "test-lsn",
			UID:        "uid-123",
			Finalizers: []string{constant.FinalizerNameBcsIngressController},
		},
		Spec: networkextensionv1.ListenerSpec{
			LoadbalancerID: lbID,
			Protocol:       proto,
			Port:           port,
			TargetGroup: &networkextensionv1.ListenerTargetGroup{
				Backends: []networkextensionv1.ListenerBackend{{IP: "10.0.0.1", Port: 8080, Weight: 100}},
			},
		},
	}
}

// TestALBMappingUpstream checks that HTTPS at the edge maps to HTTP for workload routes.
func TestALBMappingUpstream(t *testing.T) {
	l := &networkextensionv1.Listener{Spec: networkextensionv1.ListenerSpec{
		Protocol:    constant.ProtocolHTTPS,
		Certificate: &networkextensionv1.IngressListenerCertificate{CertID: "cert-placeholder"},
		Rules: []networkextensionv1.ListenerRule{{
			Domain: "a.example.invalid", Path: "/one",
			ListenerAttribute: &networkextensionv1.IngressListenerAttribute{BackendInsecure: true},
			TargetGroup: &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: constant.ProtocolHTTPS, Backends: []networkextensionv1.ListenerBackend{
				{IP: "192.0.2.1", Port: 8000, Weight: 40}, {IP: "192.0.2.2", Port: 8001, Weight: 0},
			}},
		}},
	}}
	want := normalizeALBEnsure(l)
	if want.Protocol != constant.ProtocolHTTPS || want.CertID != "cert-placeholder" ||
		len(want.Groups) != 2 || len(want.Groups[0].Backends) != 0 || want.Groups[0].Protocol != constant.ProtocolHTTP {
		t.Fatalf("listener or default group = %+v", want)
	}
	if group := want.Groups[want.Rules[0].Group]; group.Protocol != constant.ProtocolHTTP ||
		len(group.Backends) != 2 || group.Backends[0].Weight != 40 || group.Backends[1].Weight != 0 {
		t.Fatalf("route group = %+v", group)
	}
}
