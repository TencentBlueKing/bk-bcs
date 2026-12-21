/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"cmp"
	"slices"
	"strings"

	"github.com/alibabacloud-go/tea/dara"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// Aliyun NLB port and backend weight bounds.
const (
	nlbMaxPort        = 65535
	nlbMaxWeight      = 100
	nlbProtocolTCPSSL = "TCPSSL"
	albProtocolGRPC   = "gRPC"
	certSingle        = "UNIDIRECTIONAL"
	certMutual        = "MUTUAL"
)

// nlbListenerName formats a Listener CR's namespaced identifier for log and error messages.
func nlbListenerName(l *networkextensionv1.Listener) string {
	return l.Namespace + "/" + l.Name
}

// nlbEnsureWant holds the normalized desired protocol, scheduler, and backend list for NLB reconciliation.
type nlbEnsureWant struct {
	ListenerProtocol    string
	ServerGroupProtocol string
	Scheduler           string
	Certificate         tlsWant
	Health              *probeConfig
	Backends            []networkextensionv1.ListenerBackend
}

// normalizeNLBEnsure returns desired state from the validated Listener spec.
func normalizeNLBEnsure(l *networkextensionv1.Listener) nlbEnsureWant {
	protocol := strings.ToUpper(l.Spec.Protocol)
	scheduler := nlbWantScheduler(l.Spec.ListenerAttribute)
	want := nlbEnsureWant{ListenerProtocol: protocol, ServerGroupProtocol: nlbGroupProtocol(protocol), Scheduler: scheduler}
	if protocol == constant.ProtocolTCPSSL {
		want.ListenerProtocol = nlbProtocolTCPSSL
		want.Certificate = normalizeTLS(l.Spec.Certificate)
	}
	if l.Spec.ListenerAttribute != nil {
		want.Health = normalizeProbe(l.Spec.ListenerAttribute.HealthCheck, want.ServerGroupProtocol)
	}
	if l.Spec.TargetGroup != nil {
		want.Backends = l.Spec.TargetGroup.Backends
	}
	return want
}

const nlbIDPrefix = "nlb-"

// isNLBID reports whether id carries the Aliyun NLB prefix with a non-empty suffix.
func isNLBID(id string) bool {
	return strings.HasPrefix(id, nlbIDPrefix) && len(id) > len(nlbIDPrefix)
}

func isALBID(id string) bool {
	const prefix = "alb-"
	return strings.HasPrefix(id, prefix) && len(id) > len(prefix)
}

// nlbWantScheduler maps BCS lbPolicy values to Aliyun NLB scheduler names.
func nlbWantScheduler(attr *networkextensionv1.IngressListenerAttribute) string {
	policy := ""
	if attr != nil {
		policy = attr.LbPolicy
	}
	scheduler := aliyunSchedulers[policy]
	if scheduler == "Sch" {
		return "sch"
	}
	return scheduler
}

// nlbGroupProtocol maps TLS termination at the listener to TCP on the backend.
func nlbGroupProtocol(protocol string) string {
	protocol = strings.ToUpper(protocol)
	if protocol == constant.ProtocolTCPSSL {
		return constant.ProtocolTCP
	}
	return protocol
}

type tlsWant struct {
	Server string
	CA     string
}

func normalizeTLS(cert *networkextensionv1.IngressListenerCertificate) tlsWant {
	want := tlsWant{Server: cert.CertID}
	if cert.Mode == certMutual {
		want.CA = cert.CertCaID
	}
	return want
}

func sniEnabled(attr *networkextensionv1.IngressListenerAttribute) bool {
	return attr != nil && attr.SniSwitch == 1
}

// probeConfig holds probe settings. Nil desired fields leave the cloud values in place.
type probeConfig struct {
	Enabled                                     bool
	Protocol                                    *string
	Timeout, Interval, Healthy, Unhealthy, Port *int32
	HTTPMethod, HTTPPath                        *string
	HTTPCodes                                   []*string
}

func probeProtocol(raw, group string) string {
	switch strings.ToUpper(raw) {
	case "":
		return group
	case "GRPC":
		return albProtocolGRPC
	default:
		return strings.ToUpper(raw)
	}
}

func normalizeProbe(h *networkextensionv1.ListenerHealthCheck, group string) *probeConfig {
	if h == nil {
		return nil
	}
	cfg := &probeConfig{Enabled: h.Enabled}
	if !h.Enabled {
		return cfg
	}
	cfg.Protocol = dara.String(probeProtocol(h.HealthCheckProtocol, group))
	cfg.Timeout, cfg.Interval = optionalInt(h.Timeout), optionalInt(h.IntervalTime)
	cfg.Healthy, cfg.Unhealthy = optionalInt(h.HealthNum), optionalInt(h.UnHealthNum)
	cfg.Port = optionalInt(h.HealthCheckPort)
	cfg.HTTPMethod = optionalString(strings.ToUpper(h.HTTPCheckMethod))
	cfg.HTTPPath = optionalString(h.HTTPCheckPath)
	for i, code := range []string{"http_2xx", "http_3xx", "http_4xx", "http_5xx"} {
		if h.HTTPCode&(2<<i) != 0 {
			cfg.HTTPCodes = append(cfg.HTTPCodes, dara.String(code))
		}
	}
	return cfg
}

func optionalInt(n int) *int32 {
	if n == 0 {
		return nil
	}
	// Webhook validation bounds health-check values to the SDK field ranges.
	return dara.Int32(int32(n))
}

// probeChanged compares the enabled state and any specified desired fields when enabled.
func probeChanged(want, got *probeConfig) bool {
	if want == nil {
		return false
	}
	if got == nil || want.Enabled != got.Enabled {
		return true
	}
	if !want.Enabled {
		return false
	}
	return probeTransportChanged(want, got) || fieldChanged(want.HTTPMethod, got.HTTPMethod) ||
		fieldChanged(want.HTTPPath, got.HTTPPath) ||
		len(want.HTTPCodes) != 0 && !sameCodes(want.HTTPCodes, got.HTTPCodes)
}

func probeTransportChanged(want, got *probeConfig) bool {
	return fieldChanged(want.Protocol, got.Protocol) ||
		fieldChanged(want.Timeout, got.Timeout) || fieldChanged(want.Interval, got.Interval) ||
		fieldChanged(want.Healthy, got.Healthy) || fieldChanged(want.Unhealthy, got.Unhealthy) ||
		fieldChanged(want.Port, got.Port)
}

func fieldChanged[T comparable](want, got *T) bool {
	return want != nil && (got == nil || *want != *got)
}

func sameCodes(want, got []*string) bool {
	if len(want) != len(got) {
		return false
	}
	for _, item := range want {
		if !slices.ContainsFunc(got, func(other *string) bool { return dara.StringValue(item) == dara.StringValue(other) }) {
			return false
		}
	}
	return true
}

var aliyunSchedulers = map[string]string{
	"": "Wrr", "WRR": "Wrr", "Wrr": "Wrr", "LEAST_CONN": "Wlc", "Wlc": "Wlc",
	"IP_HASH": "Sch", "Sch": "Sch", "sch": "Sch",
}

type albRouteKey struct {
	Host string
	Path string
}

type albGroupWant struct {
	Scope       string
	Protocol    string
	Backends    []networkextensionv1.ListenerBackend
	Scheduler   string
	SessionTime *int32
	KeepAlive   *bool
	Health      *probeConfig
}

type albRouteWant struct {
	Key      albRouteKey
	Group    int
	Priority int32
}

type albEnsureWant struct {
	Protocol        string
	CertID          string
	CAID            string
	AdditionalCerts []string
	HTTP2           bool
	Groups          []albGroupWant
	Rules           []albRouteWant
}

// normalizeALBEnsure gives each route a stable identity and a group keyed by backend protocol.
func normalizeALBEnsure(l *networkextensionv1.Listener) albEnsureWant {
	spec := l.Spec
	want := albEnsureWant{Protocol: strings.ToUpper(spec.Protocol)}
	if spec.Certificate != nil {
		tls := normalizeTLS(spec.Certificate)
		want.CertID, want.CAID = tls.Server, tls.CA
	}
	if sniEnabled(spec.ListenerAttribute) {
		certs := albSNICertificates(spec.Rules)
		want.CertID, want.AdditionalCerts = certs[0], certs[1:]
	}
	// ALB needs a default forward action even when the Ingress only has conditional routes.
	def := albGroupWant{Scope: "default", Protocol: constant.ProtocolHTTP}
	if spec.TargetGroup != nil {
		def.Backends = spec.TargetGroup.Backends
	}
	if want.Protocol == constant.ProtocolQUIC {
		def.setAttributes(spec.ListenerAttribute)
	}
	want.Groups = append(want.Groups, def)
	for _, rule := range spec.Rules {
		key := albRouteKey{Host: strings.ToLower(rule.Domain), Path: rule.Path}
		group := normalizeALBGroup(rule, key)
		want.HTTP2 = want.HTTP2 || group.Protocol == albProtocolGRPC
		route := albRouteWant{Key: key, Group: len(want.Groups)}
		if rule.ListenerAttribute != nil {
			route.Priority = int32(rule.ListenerAttribute.Priority)
		}
		want.Rules = append(want.Rules, route)
		want.Groups = append(want.Groups, group)
	}
	return want
}

func albSNICertificates(rules []networkextensionv1.ListenerRule) []string {
	seen := make(map[string]bool, len(rules))
	var ids []string
	for _, rule := range rules {
		id := rule.Certificate.CertID
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	// Sorted IDs make the default independent of route declaration order.
	slices.Sort(ids)
	return ids
}

func normalizeALBGroup(rule networkextensionv1.ListenerRule, key albRouteKey) albGroupWant {
	group := albGroupWant{Scope: "route|" + key.Host + "|" + key.Path, Protocol: constant.ProtocolHTTP}
	if rule.TargetGroup != nil {
		group.Protocol = albUpstreamProtocol(rule.TargetGroup.TargetGroupProtocol)
		group.Backends = rule.TargetGroup.Backends
	}
	if rule.ListenerAttribute != nil && rule.ListenerAttribute.BackendInsecure {
		group.Protocol = constant.ProtocolHTTP
	}
	group.setAttributes(rule.ListenerAttribute)
	return group
}

func (g *albGroupWant) setAttributes(attr *networkextensionv1.IngressListenerAttribute) {
	if attr == nil {
		attr = &networkextensionv1.IngressListenerAttribute{}
	}
	g.KeepAlive = dara.Bool(attr.KeepAliveEnable == 1)
	g.Scheduler = aliyunSchedulers[attr.LbPolicy]
	g.SessionTime = dara.Int32(int32(attr.SessionTime))
	g.Health = normalizeProbe(attr.HealthCheck, g.Protocol)
	if g.Health == nil {
		g.Health = &probeConfig{}
	}
	if g.Health.Enabled {
		setALBProbeDefaults(g.Health)
	}
}

func setALBProbeDefaults(probe *probeConfig) {
	// ALB retains omitted settings when updating an existing group.
	probe.Port = cmp.Or(probe.Port, dara.Int32(0))
	probe.Interval = cmp.Or(probe.Interval, dara.Int32(2))
	probe.Timeout = cmp.Or(probe.Timeout, dara.Int32(5))
	probe.Healthy = cmp.Or(probe.Healthy, dara.Int32(3))
	probe.Unhealthy = cmp.Or(probe.Unhealthy, dara.Int32(3))
	switch dara.StringValue(probe.Protocol) {
	case constant.ProtocolHTTP, constant.ProtocolHTTPS:
		probe.HTTPPath = cmp.Or(probe.HTTPPath, dara.String("/"))
		if probe.HTTPMethod == nil {
			probe.HTTPMethod = dara.String("HEAD")
		}
		if len(probe.HTTPCodes) == 0 {
			probe.HTTPCodes = []*string{dara.String("http_2xx")}
		}
	case albProtocolGRPC:
		probe.HTTPMethod = dara.String("POST")
		probe.HTTPCodes = []*string{dara.String("0")}
	}
}

func albUpstreamProtocol(raw string) string {
	switch strings.ToUpper(raw) {
	case "":
		return constant.ProtocolHTTP
	case "GRPC":
		return albProtocolGRPC
	default:
		return strings.ToUpper(raw)
	}
}
