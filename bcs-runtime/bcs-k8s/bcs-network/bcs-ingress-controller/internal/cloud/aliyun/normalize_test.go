/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"slices"

	"github.com/alibabacloud-go/tea/dara"
	"github.com/stretchr/testify/require"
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

// TestALBNormalizeTLS covers one server/CA pair and deterministic SNI fallback.
func TestALBNormalizeTLS(t *testing.T) {
	l := testBaseListener("alb-test", "HTTPS", 443)
	l.Spec.Certificate = &networkextensionv1.IngressListenerCertificate{Mode: certMutual, CertID: "server-id", CertCaID: "ca-id"}
	tls := normalizeALBEnsure(l)
	require.Equal(t, "server-id", tls.CertID)
	require.Equal(t, "ca-id", tls.CAID)
	l.Spec.Certificate = nil
	l.Spec.ListenerAttribute = &networkextensionv1.IngressListenerAttribute{SniSwitch: 1}
	l.Spec.Rules = []networkextensionv1.ListenerRule{
		{Domain: "one.example.invalid", Certificate: &networkextensionv1.IngressListenerCertificate{CertID: "cert-b"}},
		{Domain: "two.example.invalid", Certificate: &networkextensionv1.IngressListenerCertificate{CertID: "cert-a"}},
		{Domain: "three.example.invalid", Certificate: &networkextensionv1.IngressListenerCertificate{CertID: "cert-b"}},
	}
	for range 2 {
		got := normalizeALBEnsure(l)
		require.Equal(t, "cert-a", got.CertID)
		require.Equal(t, []string{"cert-b"}, got.AdditionalCerts)
		require.Empty(t, got.CAID)
		slices.Reverse(l.Spec.Rules)
	}
}

// TestAliyunGroupNormalization distinguishes downstream protocols from group protocols.
func TestAliyunGroupNormalization(t *testing.T) {
	for _, tc := range []struct {
		name, frontend, declared, backend string
		http2, insecure                   bool
	}{
		{name: "HTTPS default", frontend: "HTTPS", backend: "HTTP"},
		{name: "HTTPS upstream", frontend: "HTTPS", declared: "HTTPS", backend: "HTTPS"},
		{name: "RPC upstream", frontend: "HTTPS", declared: "GRPC", backend: "gRPC", http2: true},
		{name: "mapped HTTPS remains HTTP", frontend: "HTTPS", declared: "HTTPS", backend: "HTTP", insecure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := testBaseListener("alb-test", tc.frontend, 443)
			l.Spec.Rules = []networkextensionv1.ListenerRule{{Path: "/app",
				TargetGroup:       &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: tc.declared},
				ListenerAttribute: &networkextensionv1.IngressListenerAttribute{BackendInsecure: tc.insecure, Priority: 19},
			}}
			got := normalizeALBEnsure(l)
			require.Equal(t, tc.http2, got.HTTP2)
			require.Equal(t, tc.backend, got.Groups[1].Protocol)
			require.Equal(t, int32(19), got.Rules[0].Priority)
		})
	}

	quic := testBaseListener("alb-test", "QUIC", 443)
	quic.Spec.TargetGroup.TargetGroupProtocol = "QUIC"
	got := normalizeALBEnsure(quic)
	require.Equal(t, "HTTP", got.Groups[0].Protocol)
	require.Equal(t, quic.Spec.TargetGroup.Backends, got.Groups[0].Backends)
	require.Empty(t, got.Rules)
	require.False(t, got.HTTP2)

	nlb := testBaseListener("nlb-test", "TCP_SSL", 443)
	nlb.Spec.Certificate = &networkextensionv1.IngressListenerCertificate{Mode: certMutual, CertID: "server-id", CertCaID: "ca-id"}
	tcp := normalizeNLBEnsure(nlb)
	require.Equal(t, "TCPSSL", tcp.ListenerProtocol)
	require.Equal(t, "TCP", tcp.ServerGroupProtocol)
	require.Equal(t, "ca-id", tcp.Certificate.CA)
}

// TestAliyunNormalizeProbes checks protocol-derived defaults, status classes and readback equality.
func TestAliyunNormalizeProbes(t *testing.T) {
	for _, group := range []string{"TCP", "UDP", "HTTP", "HTTPS", "gRPC"} {
		t.Run(group, func(t *testing.T) {
			require.Nil(t, normalizeProbe(nil, group))
			cfg := normalizeProbe(&networkextensionv1.ListenerHealthCheck{Enabled: true}, group)
			require.Equal(t, group, dara.StringValue(cfg.Protocol))
			require.Nil(t, cfg.Timeout)
			require.False(t, probeChanged(cfg, cfg))
		})
	}
	cfg := normalizeProbe(&networkextensionv1.ListenerHealthCheck{
		Enabled: true, Timeout: 5, IntervalTime: 7, HealthNum: 3, UnHealthNum: 5, HealthCheckPort: 8090,
		HTTPCheckPath: "/ready", HTTPCheckMethod: "head", HTTPCode: 10,
	}, "HTTPS")
	require.Equal(t, int32(5), dara.Int32Value(cfg.Timeout))
	require.Equal(t, int32(7), dara.Int32Value(cfg.Interval))
	require.Equal(t, int32(3), dara.Int32Value(cfg.Healthy))
	require.Equal(t, int32(5), dara.Int32Value(cfg.Unhealthy))
	require.Equal(t, int32(8090), dara.Int32Value(cfg.Port))
	require.Equal(t, "/ready", dara.StringValue(cfg.HTTPPath))
	require.Equal(t, "HEAD", dara.StringValue(cfg.HTTPMethod))
	require.Equal(t, []*string{dara.String("http_2xx"), dara.String("http_4xx")}, cfg.HTTPCodes)

	reordered := *cfg
	reordered.HTTPCodes = []*string{dara.String("http_4xx"), dara.String("http_2xx")}
	require.False(t, probeChanged(cfg, &reordered))
	reordered.HTTPMethod = dara.String("GET")
	require.True(t, probeChanged(cfg, &reordered))
	disabled := normalizeProbe(&networkextensionv1.ListenerHealthCheck{HTTPCheckMethod: "HEAD"}, "HTTP")
	require.Equal(t, &probeConfig{}, disabled)
	require.True(t, probeChanged(disabled, cfg))
	require.False(t, probeChanged(disabled, disabled))
}

// TestAliyunSchedulerMappings keeps the product-dependent spelling of source IP hash.
func TestAliyunSchedulerMappings(t *testing.T) {
	for _, tc := range []struct{ policy, nlb, alb string }{
		{"WRR", "Wrr", "Wrr"}, {"LEAST_CONN", "Wlc", "Wlc"}, {"IP_HASH", "sch", "Sch"},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			attr := &networkextensionv1.IngressListenerAttribute{LbPolicy: tc.policy, SessionTime: 60, KeepAliveEnable: 1}
			nlb := nlbWantScheduler(attr)
			require.Equal(t, tc.nlb, nlb)
			alb := normalizeALBGroup(networkextensionv1.ListenerRule{ListenerAttribute: attr}, albRouteKey{Path: "/"})
			require.Equal(t, tc.alb, alb.Scheduler)
			require.Equal(t, int32(60), dara.Int32Value(alb.SessionTime))
			require.True(t, dara.BoolValue(alb.KeepAlive))
		})
	}
}

// TestALBMappingKeepAlive restores the disabled default on a mapped route.
func TestALBMappingKeepAlive(t *testing.T) {
	rule := networkextensionv1.ListenerRule{
		ListenerAttribute: &networkextensionv1.IngressListenerAttribute{BackendInsecure: true},
		TargetGroup:       &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: "HTTPS"},
	}
	want := normalizeALBGroup(rule, albRouteKey{Path: "/"})
	require.Equal(t, "HTTP", want.Protocol)
	require.NotNil(t, want.KeepAlive)
	require.False(t, *want.KeepAlive)
	require.True(t, albKeepAliveChanged(dara.Bool(true), nil))
	require.False(t, albKeepAliveChanged(dara.Bool(false), nil))
}

// TestALBProbeDefaults exercises protocol changes and removal of route settings.
func TestALBProbeDefaults(t *testing.T) {
	rule := networkextensionv1.ListenerRule{ListenerAttribute: &networkextensionv1.IngressListenerAttribute{
		HealthCheck: &networkextensionv1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTP"},
	}}
	want := normalizeALBGroup(rule, albRouteKey{Path: "/"})
	require.Equal(t, "HEAD", dara.StringValue(want.Health.HTTPMethod))
	require.NotEmpty(t, want.Health.HTTPCodes)
	rule.ListenerAttribute = nil
	want = normalizeALBGroup(rule, albRouteKey{Path: "/"})
	require.Equal(t, "Wrr", want.Scheduler)
	require.NotNil(t, want.Health)
	require.False(t, want.Health.Enabled)
}

// TestALBQUICDefaultGroup translates listener attributes into the QUIC default group.
func TestALBQUICDefaultGroup(t *testing.T) {
	l := testBaseListener("alb-test", "QUIC", 443)
	l.Spec.ListenerAttribute = &networkextensionv1.IngressListenerAttribute{
		LbPolicy: "IP_HASH", SessionTime: 60, KeepAliveEnable: 1,
		HealthCheck: &networkextensionv1.ListenerHealthCheck{Enabled: true},
	}
	got := normalizeALBEnsure(l).Groups[0]
	require.Equal(t, "HTTP", got.Protocol)
	require.Equal(t, "Sch", got.Scheduler)
	require.Equal(t, int32(60), dara.Int32Value(got.SessionTime))
	require.True(t, dara.BoolValue(got.KeepAlive))
	require.True(t, got.Health.Enabled)
}
