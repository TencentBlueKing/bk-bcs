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

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// Aliyun NLB port and backend weight bounds.
const (
	nlbMaxPort   = 65535
	nlbMaxWeight = 100
	nlbIDPrefix  = "nlb-"

	// This message refers to BlueKing probing configured through UptimeCheck.
	nlbUptimeCheckUnsupported = "BlueKing uptime check is unsupported by Aliyun NLB"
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

// isNLBID reports whether id carries the Aliyun NLB prefix with a non-empty suffix.
func isNLBID(id string) bool {
	return strings.HasPrefix(id, nlbIDPrefix) && len(id) > len(nlbIDPrefix)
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
	if attr == nil {
		return nil
	}
	if attr.SniSwitch != 0 {
		return errors.New("listenerAttribute.sniSwitch is unsupported for NLB")
	}
	if attr.HealthCheck != nil {
		return errors.New("custom health checks are unsupported by Aliyun NLB")
	}
	if attr.Priority != 0 {
		return errors.New("non-zero listenerAttribute.priority is unsupported by Aliyun NLB")
	}
	if attr.UptimeCheck.IsEnabled() {
		return errors.New(nlbUptimeCheckUnsupported)
	}
	return nil
}
