/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under the
 * License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Package routeprotocol projects IBM ALB routes and resolves their backend pool protocols.
package routeprotocol

import (
	"strings"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// Resolve returns the explicit protocol, HTTP for an insecure backend, or the frontend protocol.
func Resolve(frontend, explicit string, attr *networkextensionv1.IngressListenerAttribute) string {
	if explicit != "" {
		return explicit
	}
	if attr != nil && attr.BackendInsecure {
		return constant.ProtocolHTTP
	}
	return frontend
}

// TCPSNI reports whether a TCP listener uses HTTPS helpers for its routes.
func TCPSNI(protocol string, attr *networkextensionv1.IngressListenerAttribute) bool {
	return strings.EqualFold(protocol, constant.ProtocolTCP) && attr != nil && attr.SniSwitch == 1
}

// FlattenMapping expands IBM TCP port ranges into single-port listeners.
func FlattenMapping(mapping networkextensionv1.IngressPortMapping) networkextensionv1.IngressPortMapping {
	if strings.EqualFold(mapping.Protocol, constant.ProtocolTCP) && mapping.SegmentLength > 1 {
		mapping.IgnoreSegment = true
	}
	return mapping
}

// ProjectListeners sets route pool protocols on generated listeners. Each listener
// keeps the source rule's route order. Port mappings pass nil because they have no forwardType.
func ProjectListeners(listeners []networkextensionv1.Listener, sourceRoutes []networkextensionv1.Layer7Route) {
	for i := range listeners {
		spec := &listeners[i].Spec
		frontend := spec.Protocol
		if TCPSNI(frontend, spec.ListenerAttribute) {
			frontend = constant.ProtocolHTTPS
		}
		for j := range spec.Rules {
			rule := &spec.Rules[j]
			var explicit string
			if sourceRoutes != nil {
				explicit = sourceRoutes[j].ForwardType
			}
			rule.TargetGroup.TargetGroupProtocol = Resolve(frontend, explicit, rule.ListenerAttribute)
		}
	}
}
