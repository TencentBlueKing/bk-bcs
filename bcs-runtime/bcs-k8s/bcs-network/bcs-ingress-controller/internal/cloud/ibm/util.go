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

package ibm

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	k8scorev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// badField pairs an API field name with a predicate marking it unsupported.
type badField struct {
	name string
	set  bool
}

// firstSet returns a rejectedField error for the first entry whose set flag is true.
func firstSet(prefix string, fields []badField) error {
	for _, f := range fields {
		if f.set {
			return rejectedField(prefix+f.name, "is not supported")
		}
	}
	return nil
}

// scopePrefix returns the deterministic 17-char prefix scoping policies and pools to one Listener CR.
func scopePrefix(ln *networkextensionv1.Listener, clusterID string) string {
	sum := sha256.Sum256([]byte(clusterID + "/" + ln.Namespace + "/" + ln.Name))
	return "bcs-" + hex.EncodeToString(sum[:])[:12] + "-"
}

// defaultPoolName returns a deterministic 36-char IBM pool name for the listener's default backend pool.
func defaultPoolName(ln *networkextensionv1.Listener, clusterID string) string {
	sum := sha256.Sum256([]byte(clusterID + "/" + ln.Namespace + "/" + ln.Name))
	return "bcs-" + hex.EncodeToString(sum[:])[:32]
}

// scopedName returns a bounded deterministic resource name prefixed by scopePrefix.
func scopedName(prefix, key string) string {
	sum := sha256.Sum256([]byte(key))
	return prefix + hex.EncodeToString(sum[:])[:16]
}

// isSNI reports whether a Listener uses TCP+SNI termination via an HTTPS helper listener.
func isSNI(ln *networkextensionv1.Listener) bool {
	return strings.EqualFold(ln.Spec.Protocol, protoTCP) && ln.Spec.ListenerAttribute != nil &&
		ln.Spec.ListenerAttribute.SniSwitch == 1
}

// i64 safely dereferences an *int64 pointer, returning 0 when nil.
func i64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// podHostPort returns the hostPort matching a container port and TCP/UDP protocol, or 0 if not found.
func podHostPort(pod *k8scorev1.Pod, port int32, protocol string) int32 {
	return FindPodHostPort(pod, intstr.FromInt(int(port)), protocol)
}

// FindPodHostPort returns a positive host port matching the target port and transport protocol.
func FindPodHostPort(pod *k8scorev1.Pod, target intstr.IntOrString, protocol string) int32 {
	if pod == nil {
		return 0
	}
	transport := constant.ProtocolTCP
	if strings.EqualFold(protocol, constant.ProtocolUDP) {
		transport = constant.ProtocolUDP
	}
	for _, container := range pod.Spec.Containers {
		for _, cp := range container.Ports {
			matchesTarget := cp.ContainerPort == int32(target.IntValue())
			if target.Type == intstr.String {
				matchesTarget = cp.Name == target.StrVal
			}
			cpProto := string(cp.Protocol)
			if cpProto == "" {
				cpProto = constant.ProtocolTCP
			}
			if matchesTarget && cp.HostPort > 0 && strings.EqualFold(cpProto, transport) {
				return cp.HostPort
			}
		}
	}
	return 0
}
