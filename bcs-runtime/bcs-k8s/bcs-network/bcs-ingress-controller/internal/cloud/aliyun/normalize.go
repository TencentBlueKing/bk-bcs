/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// Aliyun NLB port and backend weight bounds.
const (
	nlbMaxPort   = 65535
	nlbMaxWeight = 100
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
	Backends            []networkextensionv1.ListenerBackend
}

// normalizeNLBEnsure validates a Listener CR targeting Aliyun NLB and returns normalized desired state.
func normalizeNLBEnsure(l *networkextensionv1.Listener) (nlbEnsureWant, error) {
	if l.UID == "" {
		return nlbEnsureWant{}, errors.New("a listener UID is required for NLB")
	}
	protocol := strings.ToUpper(l.Spec.Protocol)
	if !isNLBProtocol(protocol) {
		return nlbEnsureWant{}, fmt.Errorf("protocol %q is unsupported by Aliyun NLB", protocol)
	}
	if l.Spec.EndPort != 0 && (l.Spec.EndPort < l.Spec.Port || l.Spec.EndPort > nlbMaxPort) {
		return nlbEnsureWant{}, fmt.Errorf("invalid NLB segment %d-%d", l.Spec.Port, l.Spec.EndPort)
	}
	scheduler, err := nlbWantScheduler(l.Spec.ListenerAttribute)
	if err != nil {
		return nlbEnsureWant{}, err
	}
	want := nlbEnsureWant{ListenerProtocol: protocol, ServerGroupProtocol: protocol, Scheduler: scheduler}
	if l.Spec.TargetGroup != nil {
		want.Backends = l.Spec.TargetGroup.Backends
	}
	return want, nil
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
func nlbWantScheduler(attr *networkextensionv1.IngressListenerAttribute) (string, error) {
	policy := ""
	if attr != nil {
		policy = attr.LbPolicy
	}
	switch policy {
	case "", "WRR", "Wrr":
		return "Wrr", nil
	case "LEAST_CONN", "Wlc":
		return "Wlc", nil
	case "IP_HASH", "sch":
		return "sch", nil
	default:
		return "", fmt.Errorf("lbPolicy %q is unsupported, want WRR, LEAST_CONN, or IP_HASH", policy)
	}
}

// validateNLBOptions rejects listener attributes and certificates not supported by Aliyun NLB.
func validateNLBOptions(attr *networkextensionv1.IngressListenerAttribute,
	cert *networkextensionv1.IngressListenerCertificate) error {
	if cert != nil {
		return errors.New("certificate is unsupported by Aliyun NLB")
	}
	return validateAliyunAttrs(attr, "NLB")
}

type albRouteKey struct {
	Host string
	Path string
}

type albGroupWant struct {
	Scope    string
	Protocol string
	Backends []networkextensionv1.ListenerBackend
}

type albRouteWant struct {
	Key   albRouteKey
	Group int
}

type albEnsureWant struct {
	Protocol string
	CertID   string
	Groups   []albGroupWant
	Rules    []albRouteWant
}

// normalizeALBEnsure derives group identities from the listener role or route conditions.
func normalizeALBEnsure(l *networkextensionv1.Listener) albEnsureWant {
	spec := l.Spec
	want := albEnsureWant{Protocol: strings.ToUpper(spec.Protocol)}
	if spec.Certificate != nil {
		want.CertID = spec.Certificate.CertID
	}
	// ALB needs a default forward action even when the Ingress only has conditional routes.
	def := albGroupWant{Scope: "default", Protocol: constant.ProtocolHTTP}
	if spec.TargetGroup != nil {
		def.Backends = spec.TargetGroup.Backends
	}
	want.Groups = append(want.Groups, def)
	for _, rule := range spec.Rules {
		key := albRouteKey{Host: strings.ToLower(rule.Domain), Path: rule.Path}
		group := albGroupWant{Scope: "route|" + key.Host + "|" + key.Path, Protocol: constant.ProtocolHTTP}
		if rule.TargetGroup != nil {
			group.Protocol = strings.ToUpper(rule.TargetGroup.TargetGroupProtocol)
			group.Backends = rule.TargetGroup.Backends
		}
		// HTTPS workload mappings carry the frontend protocol and set BackendInsecure for HTTP upstreams.
		if rule.ListenerAttribute != nil && rule.ListenerAttribute.BackendInsecure {
			group.Protocol = constant.ProtocolHTTP
		}
		want.Rules = append(want.Rules, albRouteWant{Key: key, Group: len(want.Groups)})
		want.Groups = append(want.Groups, group)
	}
	return want
}
