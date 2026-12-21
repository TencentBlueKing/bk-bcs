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
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"
	k8scorev1 "k8s.io/api/core/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// Validater validates IBM ingress, port pool, and pod port declarations.
// It checks protocol, certificate CRNs, listener attributes, portMapping segments,
// HostPort enforcement, deployment region consistency, and non-overlapping port ranges.
type Validater struct {
	defaultRegion string
}

// NewValidater creates a Validater without a pinned deployment region.
// Returned instance satisfies cloud.Validater and IBM optional validation interfaces.
func NewValidater() *Validater {
	return &Validater{}
}

// NewValidaterWithRegion creates a Validater pinned to defaultRegion for cross-region checks.
func NewValidaterWithRegion(defaultRegion string) *Validater {
	return &Validater{defaultRegion: strings.TrimSpace(defaultRegion)}
}

// PodVIPs projects stable ALB hostnames instead of dynamic IP addresses.
func (v *Validater) PodVIPs(lbs []*networkextensionv1.IngressLoadBalancer) []string {
	var vips []string
	for _, lb := range lbs {
		if lb.DNSName != "" {
			vips = append(vips, lb.DNSName)
		}
	}
	return vips
}

// Compile-time checks ensuring Validater implements cloud.Validater and optional interfaces.
var (
	_ cloud.Validater            = (*Validater)(nil)
	_ cloud.PortPoolValidater    = (*Validater)(nil)
	_ cloud.IngressPortProjector = (*Validater)(nil)
	_ cloud.PodPortValidater     = (*Validater)(nil)
)

// IsIngressValid validates IBM ingress declarations statically.
// Returns (true, "") when region, rules, portMappings, and HostPort constraints pass.
func (v *Validater) IsIngressValid(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return false, "ingress cannot be empty"
	}
	if ok, msg := v.validateIngressRegions(ingress); !ok {
		return false, msg
	}
	for i, rule := range ingress.Spec.Rules {
		if err := validateIngressRule(i, rule); err != nil {
			return false, err.Error()
		}
	}
	for i, mapping := range ingress.Spec.PortMappings {
		if err := validateIngressMapping(i, mapping); err != nil {
			return false, err.Error()
		}
	}
	return checkIngressHostPorts(ingress)
}

// validateIngressRegions ensures explicit region:id or region:name targets are valid and match defaultRegion.
func (v *Validater) validateIngressRegions(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return false, "ingress cannot be empty"
	}
	for _, key := range []string{
		networkextensionv1.AnnotationKeyForLoadbalanceIDs,
		networkextensionv1.AnnotationKeyForLoadbalanceNames,
	} {
		val := strings.TrimSpace(ingress.Annotations[key])
		if val == "" {
			continue
		}
		for _, raw := range strings.Split(val, ",") {
			entry := strings.TrimSpace(raw)
			if entry == "" {
				continue
			}
			if err := validateTargetRegion(entry, v.defaultRegion); err != nil {
				return false, err.Error()
			}
		}
	}
	return true, ""
}

// ValidatePortPool validates IBM-specific constraints on a PortPool declaration.
func (v *Validater) ValidatePortPool(pool *networkextensionv1.PortPool) error {
	if pool == nil {
		return nil
	}
	if err := ValidatePortPoolAttr(pool.Spec.ListenerAttribute); err != nil {
		return err
	}
	for _, item := range pool.Spec.PoolItems {
		if item == nil {
			continue
		}
		if item.Certificate != nil {
			return fmt.Errorf("certificate of item %s is unsupported for IBM PortPool", item.ItemName)
		}
		if item.Protocol != "" && item.Protocol != constant.ProtocolTCP {
			return fmt.Errorf("protocol %s of item %s invalid for IBM", item.Protocol, item.ItemName)
		}
		if err := v.validateItemRegions(item.LoadBalancerIDs); err != nil {
			return err
		}
	}
	return nil
}

// validateItemRegions verifies every load balancer entry in a PortPool item is non-empty, valid, and matches defaultRegion.
func (v *Validater) validateItemRegions(lbIDs []string) error {
	for _, raw := range lbIDs {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return fmt.Errorf("IBM load balancer target cannot be empty")
		}
		if err := validateTargetRegion(entry, v.defaultRegion); err != nil {
			return err
		}
	}
	return nil
}

// validateTargetRegion rejects malformed multi-colon or empty-part targets and region mismatches.
func validateTargetRegion(entry, defaultRegion string) error {
	splits := strings.Split(entry, constant.DelimiterForLbID)
	if len(splits) > 2 || (len(splits) == 2 && (strings.TrimSpace(splits[0]) == "" || strings.TrimSpace(splits[1]) == "")) {
		return fmt.Errorf("IBM load balancer target %q is invalid", entry)
	}
	if defaultRegion != "" && len(splits) == 2 && strings.TrimSpace(splits[0]) != defaultRegion {
		return fmt.Errorf("IBM load balancer target %q does not match deployment region %q",
			entry, defaultRegion)
	}
	return nil
}

// ProjectIngressPorts projects active half-open [StartPort, EndPort) port ranges declared by ingress.
func (v *Validater) ProjectIngressPorts(ingress *networkextensionv1.Ingress) ([]cloud.PortRange, error) {
	rules, err := ProjectIngressRules(ingress)
	if err != nil {
		return nil, err
	}
	out := make([]cloud.PortRange, 0, len(rules))
	for _, r := range rules {
		if r.End > r.Port {
			out = append(out, cloud.PortRange{
				StartPort: r.Port,
				EndPort:   r.End,
				Protocol:  r.Protocol,
			})
		}
	}
	return out, nil
}

// ValidatePodPortEntry validates IBM TCP + /hostport + positive hostPort constraints for a Pod port.
func (v *Validater) ValidatePodPortEntry(pod *k8scorev1.Pod, protocol string, containerPort int,
	hostPort bool, portLabel string) error {
	if protocol != constant.ProtocolTCP {
		return fmt.Errorf("IBM only supports TCP in port pool annotations, got %s", protocol)
	}
	if !hostPort {
		return fmt.Errorf("port %s requires /hostport in annotation %s",
			portLabel, constant.AnnotationForPortPoolPorts)
	}
	if podHostPort(pod, int32(containerPort), protocol) <= 0 {
		return fmt.Errorf("port %s requires positive spec.containers[].ports[].hostPort", portLabel)
	}
	return nil
}

// ValidatePodHostPortRange verifies that pod exposes a positive contiguous hostPort range starting at startPort.
func (v *Validater) ValidatePodHostPortRange(pod *k8scorev1.Pod, startPort, segmentLen int, protocol string, _ bool) error {
	if pod == nil {
		return nil
	}
	if !strings.EqualFold(protocol, constant.ProtocolTCP) {
		return fmt.Errorf("IBM only supports TCP in port pool bindings, got %s", protocol)
	}
	if segmentLen <= 0 {
		segmentLen = 1
	}
	hostPort := podHostPort(pod, int32(startPort), protocol)
	if hostPort <= 0 {
		return fmt.Errorf("port %d requires positive continuous hostPort range", startPort)
	}
	for offset := 1; offset < segmentLen; offset++ {
		if podHostPort(pod, int32(startPort+offset), protocol) != hostPort+int32(offset) {
			return fmt.Errorf("port %d requires positive continuous hostPort range", startPort+offset)
		}
	}
	return nil
}

// validateIngressRule validates static rule fields, listener attributes, TLS, and child routes.
// Layer-4 TCP services require weight validation upfront, while L7 routes are delegated to validateRuleRoutes.
func validateIngressRule(idx int, rule networkextensionv1.IngressRule) error {
	if rule.Port < 1 || rule.Port > 65535 {
		return rejectedField("port", "must be within 1-65535")
	}
	proto := strings.ToLower(rule.Protocol)
	if proto != protoTCP && proto != protoHTTP && proto != protoHTTPS {
		return rejectedField("protocol", "must be TCP, HTTP, or HTTPS")
	}
	httpsSNI := proto == protoHTTPS && rule.ListenerAttribute != nil && rule.ListenerAttribute.SniSwitch == 1
	if !httpsSNI {
		if err := validateCertConfig(rule.Certificate, fmt.Sprintf("spec.rules[%d].certificate", idx), proto == protoHTTPS); err != nil {
			return err
		}
	}
	if _, err := parseListenerAttr(rule.ListenerAttribute, proto, proto); err != nil {
		return err
	}
	if common.InLayer4Protocol(rule.Protocol) {
		if err := validateServiceWeights(rule.Services, fmt.Sprintf("spec.rules[%d]", idx)); err != nil {
			return err
		}
	}
	return validateRuleRoutes(idx, rule, proto, httpsSNI)
}

// validateRuleRoutes checks TCP/SNI route eligibility, per-route validity, and priority uniqueness.
// Under TCP+SNI, priorities are scoped per helper listener port instead of the parent TCP port.
func validateRuleRoutes(idx int, rule networkextensionv1.IngressRule, proto string, httpsSNI bool) error {
	sni := proto == protoTCP && rule.ListenerAttribute != nil && rule.ListenerAttribute.SniSwitch == 1
	if len(rule.Routes) > 0 && proto == protoTCP && !sni {
		return rejectedField("rules", "is not supported for TCP without sniSwitch")
	}
	cert := rule.Certificate
	if httpsSNI {
		if len(rule.Routes) == 0 || rule.Routes[0].Certificate == nil {
			return rejectedField("routes.certificate", "requires a common server certificate for HTTPS SNI")
		}
		cert = rule.Routes[0].Certificate
	}
	usedPrio := map[[2]int]bool{}
	for j, rt := range rule.Routes {
		if err := validateIngressRoute(idx, j, rule.Port, proto, sni, cert, rt); err != nil {
			return err
		}
		if err := checkRoutePriority(rt, sni, usedPrio); err != nil {
			return err
		}
	}
	return nil
}

// checkRoutePriority enforces per-listener priority uniqueness within [1, IBMMaxPoliciesPerListener].
func checkRoutePriority(rt networkextensionv1.Layer7Route, sni bool, used map[[2]int]bool) error {
	if rt.ListenerAttribute == nil || rt.ListenerAttribute.Priority == 0 {
		return nil
	}
	portKey := 0
	if sni {
		portKey = rt.ListenerAttribute.IBMSNIListenerPort
	}
	k := [2]int{portKey, rt.ListenerAttribute.Priority}
	if used[k] {
		return rejectedField("routes.listenerAttribute.priority",
			fmt.Sprintf("must be unique within 1-%d per listener", constant.IBMMaxPoliciesPerListener))
	}
	used[k] = true
	return nil
}

// validateIngressRoute validates path syntax, service weights, forwardType, TLS, and route attributes.
// Invalid paths, out-of-range weights, or unsupported forwardType values are rejected before reconciliation.
func validateIngressRoute(ruleIdx, routeIdx, parentPort int, proto string, sni bool,
	ruleCert *networkextensionv1.IngressListenerCertificate, rt networkextensionv1.Layer7Route) error {
	if !validIngressPath(rt.Path) {
		return fmt.Errorf("spec.rules[%d].layer7Routes[%d].path: invalid path %q, must be a literal path or end with a single trailing '*'", ruleIdx, routeIdx, rt.Path)
	}
	if err := validateServiceWeights(rt.Services, fmt.Sprintf("spec.rules[%d].layer7Routes[%d]", ruleIdx, routeIdx)); err != nil {
		return err
	}
	if rt.ForwardType != "" && !strings.EqualFold(rt.ForwardType, protoHTTP) && !strings.EqualFold(rt.ForwardType, protoHTTPS) {
		return rejectedField("forwardType", "must be HTTP or HTTPS")
	}
	certPath := fmt.Sprintf("spec.rules[%d].layer7Routes[%d].certificate", ruleIdx, routeIdx)
	if !sni {
		if err := validateNonSNIRouteCert(proto, certPath, ruleCert, rt.Certificate); err != nil {
			return err
		}
	} else if err := validateSNIRouteCert(parentPort, certPath, rt); err != nil {
		return err
	}
	return validateRouteAttr(rt.ListenerAttribute, sni)
}

// validateNonSNIRouteCert validates optional route-level certificates for HTTP/HTTPS rules.
func validateNonSNIRouteCert(proto, certPath string,
	ruleCert, rtCert *networkextensionv1.IngressListenerCertificate) error {
	if rtCert == nil {
		return nil
	}
	if proto != protoHTTPS {
		return rejectedField("routes.certificate", "is only supported on TCP+SNI or HTTPS routes")
	}
	if err := validateCertConfig(rtCert, certPath, true); err != nil {
		return err
	}
	if ruleCert != nil && *rtCert != *ruleCert {
		return rejectedField("routes.certificate", "must match rule certificate for HTTPS")
	}
	return nil
}

// validateSNIRouteCert validates required route certificate and helper port for TCP+SNI routes.
func validateSNIRouteCert(parentPort int, certPath string, rt networkextensionv1.Layer7Route) error {
	if rt.Certificate == nil {
		return rejectedField("routes.certificate", "is required for TCP+SNI")
	}
	if err := validateCertConfig(rt.Certificate, certPath, true); err != nil {
		return err
	}
	if rt.ListenerAttribute == nil || rt.ListenerAttribute.IBMSNIListenerPort < 1 ||
		rt.ListenerAttribute.IBMSNIListenerPort > 65535 || rt.ListenerAttribute.IBMSNIListenerPort == parentPort {
		return rejectedField("routes.listenerAttribute.ibmSniListenerPort", "must be a distinct port within 1-65535")
	}
	return nil
}

// validateRouteAttr normalizes route-only fields (priority, backendInsecure, SNI port) and validates pool attributes.
// Copying the struct avoids mutating the caller's Ingress spec object during admission validation.
func validateRouteAttr(attr *networkextensionv1.IngressListenerAttribute, sni bool) error {
	if attr != nil {
		cp := *attr
		if cp.Priority < 0 || cp.Priority > constant.IBMMaxPoliciesPerListener {
			return rejectedField("routes.listenerAttribute.priority",
				fmt.Sprintf("must be 0 or within 1-%d", constant.IBMMaxPoliciesPerListener))
		}
		cp.Priority = 0
		cp.BackendInsecure = false
		if sni {
			cp.IBMSNIListenerPort = 0
		}
		attr = &cp
	}
	_, err := parseListenerAttr(attr, protoHTTP, protoHTTP)
	return err
}

// validateIngressMapping validates a single portMapping entry including protocol and segment rules.
// Note that routes under a portMapping inherit path validation without requiring per-route weights.
func validateIngressMapping(idx int, m networkextensionv1.IngressPortMapping) error {
	if _, err := projectMappingRange(m); err != nil {
		return err
	}
	proto, err := validateMappingProto(m)
	if err != nil {
		return err
	}
	if err := validateCertConfig(m.Certificate, fmt.Sprintf("spec.portMappings[%d].certificate", idx), proto == protoHTTPS); err != nil {
		return err
	}
	if m.ListenerAttribute != nil && m.ListenerAttribute.SniSwitch != 0 {
		return rejectedField("portMappings.listenerAttribute.sniSwitch", "requires route certificates, which portMappings cannot declare")
	}
	if proto == protoTCP && len(m.Routes) > 0 {
		return rejectedField("portMappings.routes", "requires HTTP or HTTPS")
	}
	if _, err := parseListenerAttr(m.ListenerAttribute, proto, proto); err != nil {
		return err
	}
	for j, rt := range m.Routes {
		if !validIngressPath(rt.Path) {
			return fmt.Errorf("spec.portMappings[%d].routes[%d].path: invalid path %q, must be a literal path or end with a single trailing '*'", idx, j, rt.Path)
		}
	}
	return nil
}

// validateMappingProto checks supported protocols and rejects segmented HTTP/HTTPS mappings on IBM ALB.
// Segmented HTTP/HTTPS listeners are disallowed unless ignoreSegment flattens each pod into single ports.
func validateMappingProto(m networkextensionv1.IngressPortMapping) (string, error) {
	proto := strings.ToLower(m.Protocol)
	if proto != protoTCP && proto != protoHTTP && proto != protoHTTPS {
		return "", rejectedField("portMappings.protocol", "must be TCP, HTTP, or HTTPS")
	}
	if !m.IgnoreSegment && m.SegmentLength > 1 && proto != protoTCP {
		return "", rejectedField("portMappings.ignoreSegment", "must be true when segmentLength > 1 for HTTP or HTTPS")
	}
	return proto, nil
}

// validateCertConfig checks TLS certificate mode, server cert CRN, and optional mutual CA CRN.
// When allow is false (TCP/HTTP rules), any non-nil certificate configuration is rejected.
func validateCertConfig(c *networkextensionv1.IngressListenerCertificate, path string, allow bool) error {
	if c == nil {
		if allow {
			return rejectedField(path, "requires a certificate")
		}
		return nil
	}
	if !allow {
		return rejectedField(path, "is not supported for non-HTTPS")
	}
	if c.Mode != tlsModeUnidirectional && c.Mode != tlsModeMutual {
		return fmt.Errorf("%s.mode: invalid tls mod %s, available [UNIDIRECTIONAL, MUTUAL]", path, c.Mode)
	}
	if err := validateCertCRN(c.CertID, path+".certID"); err != nil {
		return err
	}
	if c.Mode == tlsModeMutual {
		return validateCertCRN(c.CertCaID, path+".certCaID")
	}
	if c.CertCaID != "" {
		return rejectedField(path+".certCaID", "requires MUTUAL mode")
	}
	return nil
}

// validIngressPath reports whether path is a literal path or ends with a single trailing '*'.
// Wildcard characters in the middle of a path or '?' characters are rejected for IBM ALB rules.
func validIngressPath(path string) bool {
	at := strings.IndexAny(path, "*?")
	return at == -1 || at > 0 && at == len(path)-1 && path[at] == '*'
}

// validateServiceWeights checks that configured service and subset weights are within [0, 100].
// Weights outside IBM pool member weight bounds are rejected during admission rather than reconciliation.
func validateServiceWeights(services []networkextensionv1.ServiceRoute, path string) error {
	for i, svc := range services {
		svcPath := fmt.Sprintf("%s.services[%d]", path, i)
		if svc.Weight != nil && (svc.Weight.Value < 0 || svc.Weight.Value > 100) {
			return fmt.Errorf("%s.weight.value: invalid weight %d, available [0-100]", svcPath, svc.Weight.Value)
		}
		for j, sub := range svc.Subsets {
			if sub.Weight != nil && (sub.Weight.Value < 0 || sub.Weight.Value > 100) {
				return fmt.Errorf("%s.subsets[%d].weight.value: invalid weight %d, available [0-100]", svcPath, j, sub.Weight.Value)
			}
		}
	}
	return nil
}

// checkIngressHostPorts verifies that IBM ingress services and portMappings require HostPort mode where needed.
// IBM VPC ALB targets node IP + hostPort rather than cluster-private Pod IPs.
// Standard ClusterIP services resolve via NodePort or Pod hostPort depending on ServiceRoute.HostPort.
func checkIngressHostPorts(ingress *networkextensionv1.Ingress) (bool, string) {
	for i, rule := range ingress.Spec.Rules {
		if ok, msg := checkRuleHostPorts(ingress, i, rule); !ok {
			return false, msg
		}
	}
	for i, mapping := range ingress.Spec.PortMappings {
		if !mapping.HostPort {
			return false, fmt.Sprintf("ingress %s/%s mapping %d: IBM Pod address mode is unsupported; HostPort is required",
				ingress.Namespace, ingress.Name, i)
		}
	}
	return true, ""
}

// checkRuleHostPorts verifies a single rule's L4 and route services do not use Pod IP direct-connect without HostPort.
func checkRuleHostPorts(ingress *networkextensionv1.Ingress, idx int, rule networkextensionv1.IngressRule) (bool, string) {
	var services []networkextensionv1.ServiceRoute
	if common.InLayer4Protocol(rule.Protocol) {
		services = append(services, rule.Services...)
	}
	for _, route := range rule.Routes {
		services = append(services, route.Services...)
	}
	for _, svc := range services {
		if !svc.HostPort && (svc.IsDirectConnect || svc.GetServiceKind() == networkextensionv1.ServiceKindMultiClusterService) {
			return false, fmt.Sprintf("ingress %s/%s rule %d: IBM Pod address mode is unsupported; HostPort is required",
				ingress.Namespace, ingress.Name, idx)
		}
	}
	return true, ""
}

// IngressPortRange represents a parent declaration or an SNI helper as a half-open port range.
// Half-open [Port, End) intervals simplify exact overlap detection between rules and portMappings.
type IngressPortRange struct {
	networkextensionv1.IngressRule
	// End is the exclusive upper bound of the allocated port range.
	End int
	// Helper marks synthetic HTTPS helper listeners created for TCP+SNI termination.
	Helper bool
	// parentPort links Helper entries back to their owning TCP listener port.
	parentPort int
}

// ProjectIngressRules projects compact ranges without resolving backends or modifying the ingress.
// Used by both conflict checking and mutating admission to inspect effective port allocations.
func ProjectIngressRules(ingress *networkextensionv1.Ingress) ([]IngressPortRange, error) {
	if ingress == nil {
		return nil, fmt.Errorf("ingress cannot be empty")
	}
	var rules []IngressPortRange
	for _, rule := range ingress.Spec.Rules {
		if rule.Port < 1 || rule.Port > 65535 {
			return nil, rejectedField("port", "must be within 1-65535")
		}
		rules = append(rules, IngressPortRange{IngressRule: rule, End: rule.Port + 1})
	}
	for _, mapping := range ingress.Spec.PortMappings {
		rule, err := projectMappingRange(mapping)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return appendIngressHelpers(rules), nil
}

// appendIngressHelpers appends synthetic HTTPS helper listener ranges declared by TCP+SNI routes.
// Each SNI route with a certificate and helper port reserves an additional single-port HTTPS range.
func appendIngressHelpers(rules []IngressPortRange) []IngressPortRange {
	for _, rule := range rules {
		if rule.Port == rule.End || !strings.EqualFold(rule.Protocol, "TCP") ||
			rule.ListenerAttribute == nil || rule.ListenerAttribute.SniSwitch != 1 {
			continue
		}
		for _, route := range rule.Routes {
			if route.Certificate != nil && route.ListenerAttribute != nil {
				port := route.ListenerAttribute.IBMSNIListenerPort
				rules = append(rules, IngressPortRange{
					IngressRule: networkextensionv1.IngressRule{
						Port: port, Protocol: "HTTPS", Certificate: route.Certificate,
					},
					End: port + 1, Helper: true, parentPort: rule.Port,
				})
			}
		}
	}
	return rules
}

// projectMappingRange converts an IngressPortMapping into a half-open IngressPortRange [Port, End).
// Validates that computed port bounds fit strictly within [1, 65535].
func projectMappingRange(mapping networkextensionv1.IngressPortMapping) (IngressPortRange, error) {
	if mapping.StartPort < 1 || mapping.StartPort > 65535 ||
		mapping.StartIndex < 0 || mapping.EndIndex < 0 || mapping.SegmentLength < 0 {
		return IngressPortRange{}, rejectedField(
			"portMappings", "requires startPort within 1-65535 and nonnegative indices and segmentLength")
	}
	if mapping.SegmentLength == 0 {
		mapping.SegmentLength = 1
	}
	rule := IngressPortRange{
		IngressRule: networkextensionv1.IngressRule{
			Port: mapping.StartPort, Protocol: mapping.Protocol,
			Certificate: mapping.Certificate, ListenerAttribute: mapping.ListenerAttribute,
		},
		End: mapping.StartPort,
	}
	if mapping.EndIndex > mapping.StartIndex {
		if mapping.EndIndex > (65536-mapping.StartPort)/mapping.SegmentLength {
			return IngressPortRange{}, rejectedField("portMappings", "actual ports must be within 1-65535")
		}
		rule.Port = int(int64(mapping.StartPort) + int64(mapping.StartIndex)*int64(mapping.SegmentLength))
		rule.End = int(int64(mapping.StartPort) + int64(mapping.EndIndex)*int64(mapping.SegmentLength))
	}
	return rule, nil
}

// CheckNoConflictsInIngress rejects overlapping declarations on the same ingress.
func (v *Validater) CheckNoConflictsInIngress(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return false, "ingress cannot be empty"
	}
	rules, err := ProjectIngressRules(ingress)
	if err != nil {
		return false, err.Error()
	}
	for i, rule := range rules {
		if msg := firstConflict(rule, rules[:i]); msg != "" {
			return false, msg
		}
	}
	return true, ""
}

// firstConflict returns an overlap message if rule intersects any prior declaration in prior.
func firstConflict(rule IngressPortRange, prior []IngressPortRange) string {
	for _, other := range prior {
		if rule.overlaps(other) && !sameSNIHelper(rule, other) {
			return fmt.Sprintf("ingress port %d overlaps another declaration", rule.Port)
		}
	}
	return ""
}

// sameSNIHelper reports whether two helper ranges belong to the same TCP+SNI parent with identical cert.
func sameSNIHelper(a, b IngressPortRange) bool {
	return a.Helper && b.Helper && a.parentPort == b.parentPort &&
		a.Certificate != nil && b.Certificate != nil && *a.Certificate == *b.Certificate
}

// overlaps reports whether two half-open port ranges intersect.
func (r IngressPortRange) overlaps(other IngressPortRange) bool {
	return r.Port < r.End && other.Port < other.End && r.Port < other.End && other.Port < r.End
}

// ValidatePortPoolAttr validates attributes supported by TCP-only PortPool listeners.
// SNI is disallowed on PortPool because PortPool only allocates single Layer-4 ports.
func ValidatePortPoolAttr(attr *networkextensionv1.IngressListenerAttribute) error {
	if attr != nil && attr.SniSwitch != 0 {
		return rejectedField("listenerAttribute.sniSwitch", "is unsupported for IBM PortPool")
	}
	_, err := parseListenerAttr(attr, protoTCP, protoTCP)
	return err
}

// validateInput validates ListenerSpec protocol, attributes, backends, and TLS into a normalized poolWant.
// For HTTPS listeners, targetGroup.targetGroupProtocol selects between HTTP and HTTPS backend pools.
func validateInput(ln *networkextensionv1.Listener) (poolWant, error) {
	s := &ln.Spec
	protocol := strings.ToLower(s.Protocol)
	sni := isSNI(ln)
	if err := validateListenerFields(s, protocol, sni); err != nil {
		return poolWant{}, err
	}
	poolProtocol := protocol
	if protocol == protoHTTPS && s.TargetGroup != nil && s.TargetGroup.TargetGroupProtocol != "" {
		poolProtocol = strings.ToLower(s.TargetGroup.TargetGroupProtocol)
	}
	want, err := parseListenerAttr(s.ListenerAttribute, protocol, poolProtocol)
	if err != nil {
		return poolWant{}, err
	}
	want.protocol, want.sni = poolProtocol, sni
	if protocol == protoHTTPS {
		want.frontend = protocol
		return parseHTTPS(s, want)
	}
	return want, nil
}

// validateListenerFields verifies top-level protocol, certificate allowance, port bounds, and backends.
// Non-SNI TCP and HTTP listeners cannot declare certificates; standard TCP cannot declare L7 rules.
func validateListenerFields(s *networkextensionv1.ListenerSpec, protocol string, sni bool) error {
	switch protocol {
	case protoTCP, protoHTTP:
		if s.Certificate != nil {
			return rejectedField("certificate", "is not supported")
		}
	case protoHTTPS:
	default:
		return rejectedField("protocol", "is not supported")
	}
	if err := firstSet("", []badField{
		{"port", s.Port < 1 || s.Port > 65535},
		{"endPort", s.EndPort > 0},
		{"rules", len(s.Rules) > 0 && protocol == protoTCP && !sni},
	}); err != nil {
		return err
	}
	return validateBackends(s.TargetGroup, 65535)
}

// parseListenerAttr validates listener attributes and optional IBM session persistence settings.
// For HTTPS or TCP+SNI listeners, sniSwitch is stripped from a shallow copy before generic attribute checks.
func parseListenerAttr(attr *networkextensionv1.IngressListenerAttribute, protocol, poolProtocol string) (poolWant, error) {
	if attr != nil && (protocol == protoHTTPS || protocol == protoTCP && attr.SniSwitch == 1) {
		cp := *attr
		if cp.SniSwitch != 0 && cp.SniSwitch != 1 {
			return poolWant{}, rejectedField("listenerAttribute.sniSwitch", "must be 0 or 1")
		}
		cp.SniSwitch = 0
		attr = &cp
	}
	want, err := parseAttr(attr, poolProtocol)
	// Empty pointer signals no persistence while preserving distinction from untouched nil fields.
	want.persistence = core.StringPtr("")
	if err == nil && attr != nil && attr.IBMSessionPersistence != nil {
		return parsePersistence(want, attr.IBMSessionPersistence, protocol)
	}
	return want, err
}

// parsePersistence validates IBM session persistence type and optional app_cookie name.
// IBM VPC reserves cookie names prefixed with "IBM" and restricts cookie persistence to HTTP/HTTPS.
// source_ip is allowed across TCP, HTTP, and HTTPS listeners if supported by the ALB instance.
func parsePersistence(want poolWant, p *networkextensionv1.IBMSessionPersistence, protocol string) (poolWant, error) {
	switch p.Type {
	case vpcv1.LoadBalancerPoolSessionPersistenceTypeSourceIPConst:
	case vpcv1.LoadBalancerPoolSessionPersistenceTypeHTTPCookieConst,
		vpcv1.LoadBalancerPoolSessionPersistenceTypeAppCookieConst:
		if protocol != protoHTTP && protocol != protoHTTPS {
			return poolWant{}, rejectedField("listenerAttribute.ibmSessionPersistence.type", "cookie requires HTTP or HTTPS")
		}
	default:
		return poolWant{}, rejectedField("listenerAttribute.ibmSessionPersistence.type",
			"must be source_ip, http_cookie or app_cookie")
	}
	// Guard cookieName restrictions before writing persistence fields into want.
	if p.CookieName != nil && p.Type != vpcv1.LoadBalancerPoolSessionPersistenceTypeAppCookieConst {
		return poolWant{}, rejectedField("listenerAttribute.ibmSessionPersistence.cookieName", "requires app_cookie")
	}
	if p.CookieName != nil && strings.HasPrefix(*p.CookieName, "IBM") {
		return poolWant{}, rejectedField("listenerAttribute.ibmSessionPersistence.cookieName", "must not start with IBM")
	}
	want.persistence, want.cookieName = core.StringPtr(p.Type), p.CookieName
	return want, nil
}

// parseHTTPS extracts and validates server and optional mTLS CA certificate CRNs for HTTPS listeners.
// For HTTPS listeners with routes, IBM VPC ALB allows only a single server certificate per listener.
func parseHTTPS(s *networkextensionv1.ListenerSpec, want poolWant) (poolWant, error) {
	c, err := selectHTTPSCert(s)
	if err != nil {
		return want, err
	}
	if err := validateHTTPSCert(c); err != nil {
		return want, err
	}
	want.certificate, want.mode, want.ca = c.CertID, c.Mode, c.CertCaID
	if want.protocol != protoHTTP && want.protocol != protoHTTPS {
		return want, rejectedField("targetGroup.protocol", "must be HTTP or HTTPS for HTTPS listener")
	}
	return want, nil
}

// selectHTTPSCert picks the shared server certificate for HTTPS or SNI listeners and rejects mismatched rule certs.
func selectHTTPSCert(s *networkextensionv1.ListenerSpec) (*networkextensionv1.IngressListenerCertificate, error) {
	c := s.Certificate
	if s.ListenerAttribute != nil && s.ListenerAttribute.SniSwitch == 1 {
		if len(s.Rules) == 0 {
			return nil, rejectedField("rules.certificate", "requires a common server certificate")
		}
		c = s.Rules[0].Certificate
	}
	if c == nil {
		return nil, rejectedField("certificate", "requires one server certificate")
	}
	for _, rule := range s.Rules {
		if rule.Certificate != nil && *rule.Certificate != *c {
			return nil, rejectedField("rules.certificate", "IBM Listener accepts one server certificate")
		}
	}
	return c, nil
}

// validateHTTPSCert validates TLS mode and server/CA certificate CRNs on a Listener.
func validateHTTPSCert(c *networkextensionv1.IngressListenerCertificate) error {
	switch c.Mode {
	case tlsModeMutual:
		if err := validateCertCRN(c.CertCaID, "certificate.certCaID"); err != nil {
			return err
		}
	case "", tlsModeUnidirectional:
		if c.CertCaID != "" {
			return rejectedField("certificate.certCaID", "requires MUTUAL mode")
		}
	default:
		return rejectedField("certificate.mode", "must be empty, MUTUAL or UNIDIRECTIONAL")
	}
	return validateCertCRN(c.CertID, "certificate.certID")
}

// validateCertCRN enforces IBM Cloud 10-segment CRN format without whitespace or empty required components.
// IBM Secrets Manager / Cloud Certificate CRNs follow crn:v1:cname:ctype:service:region:scope:inst:rtype:rid.
func validateCertCRN(crn, field string) error {
	parts := strings.Split(crn, ":")
	if len(parts) != 10 || parts[0] != "crn" || parts[1] != "v1" || strings.IndexFunc(crn, unicode.IsSpace) >= 0 {
		return rejectedField(field, "must be a complete certificate CRN")
	}
	for _, part := range parts[2:] {
		if part == "" {
			return rejectedField(field, "must contain all certificate CRN fields")
		}
	}
	return nil
}

// validateBackends checks that all targetGroup backends specify valid IPv4 addresses, ports, and weights.
// Note that weight 0 is permitted here and handled by desiredBackends depending on pool algorithm.
func validateBackends(tg *networkextensionv1.ListenerTargetGroup, maxPort int) error {
	if tg == nil {
		return nil
	}
	for _, be := range tg.Backends {
		if be.Port < 1 || be.Port > maxPort {
			return rejectedField("targetGroup.backends.port", "must be within 1-65535")
		}
		if ip := net.ParseIP(be.IP); ip == nil || ip.To4() == nil || ip.String() != be.IP {
			return rejectedField("targetGroup.backends.ip", "must be an IPv4 address")
		}
		if be.Weight < 0 || be.Weight > 100 {
			return rejectedField("targetGroup.backends.weight", "must be within 0-100")
		}
	}
	return nil
}

// parseAttr maps load-balancing algorithm and rejects unsupported Tencent/AWS attributes before health parsing.
// Supported policies are WRR (default) mapped to round_robin, and LEAST_CONN mapped to least_connections.
func parseAttr(a *networkextensionv1.IngressListenerAttribute, protocol string) (poolWant, error) {
	want := poolWant{
		healthProtocol: protocol,
		alg:            vpcv1.LoadBalancerPoolAlgorithmWeightedRoundRobinConst,
		delay:          hcDelay, retries: hcRetries, timeout: hcTimeout,
	}
	if a == nil {
		return parseHealthTarget(&networkextensionv1.ListenerHealthCheck{}, want)
	}
	switch a.LbPolicy {
	case "", lbPolicyWRR:
	case lbPolicyLeastConn:
		want.alg = vpcv1.LoadBalancerPoolAlgorithmLeastConnectionsConst
	default:
		return poolWant{}, rejectedField("listenerAttribute.lbPolicy", "must be empty, WRR or LEAST_CONN")
	}
	if err := firstSet("listenerAttribute.", []badField{
		{"ibmSniListenerPort", a.IBMSNIListenerPort != 0}, {"sessionTime", a.SessionTime != 0},
		{"sessionType", a.SessionType != ""}, {"sniSwitch", a.SniSwitch != 0},
		{"keepAliveEnable", a.KeepAliveEnable != 0}, {"backendInsecure", a.BackendInsecure},
		{"maxRate", a.MaxRate != 0}, {"awsAttributes", len(a.AWSAttributes) > 0},
		{"priority", a.Priority != 0},
	}); err != nil {
		return poolWant{}, err
	}
	return parseHealth(a.HealthCheck, want)
}

// parseHealth validates health check intervals, retries, timeout, port, and protocol-specific probe fields.
// Enforces IBM VPC constraints: intervalTime [2..60], unHealthNum [1..10], timeout [1..59], and timeout < delay.
func parseHealth(h *networkextensionv1.ListenerHealthCheck, want poolWant) (poolWant, error) {
	if h == nil {
		return parseHealthTarget(&networkextensionv1.ListenerHealthCheck{}, want)
	}
	if err := validateHealthBounds(h); err != nil {
		return poolWant{}, err
	}
	var err error
	want, err = parseHealthTarget(h, want)
	if err != nil {
		return poolWant{}, err
	}
	if h.IntervalTime > 0 {
		want.delay = int64(h.IntervalTime)
	}
	if h.UnHealthNum > 0 {
		want.retries = int64(h.UnHealthNum)
	}
	if h.Timeout > 0 {
		want.timeout = int64(h.Timeout)
	}
	want.port = int64(h.HealthCheckPort)
	// IBM VPC rejects pools whose health monitor timeout equals or exceeds delay.
	if want.timeout >= want.delay {
		return poolWant{}, rejectedField("listenerAttribute.healthCheck.timeout", "must be less than intervalTime")
	}
	return want, nil
}

// validateHealthBounds checks numeric ranges and allowed protocol/threshold enums on healthCheck.
func validateHealthBounds(h *networkextensionv1.ListenerHealthCheck) error {
	return firstSet("listenerAttribute.healthCheck.", []badField{
		{"enabled", !h.Enabled},
		{"healthCheckProtocol", !map[string]bool{
			"": true, constant.ProtocolTCP: true, constant.ProtocolHTTP: true, constant.ProtocolHTTPS: true,
		}[h.HealthCheckProtocol]},
		{"healthNum", !map[int]bool{0: true, 2: true}[h.HealthNum]},
		{"healthCheckPort", h.HealthCheckPort < 0 || h.HealthCheckPort > 65535},
		{"intervalTime", h.IntervalTime != 0 && (h.IntervalTime < 2 || h.IntervalTime > 60)},
		{"unHealthNum", h.UnHealthNum != 0 && (h.UnHealthNum < 1 || h.UnHealthNum > 10)},
		{"timeout", h.Timeout != 0 && (h.Timeout < 1 || h.Timeout > 59)},
	})
}

// parseHealthTarget validates TCP probe restrictions or HTTP/HTTPS origin-form check path.
// RFC 3986 path character allowlist and PathUnescape verify the probe target is well-formed.
func parseHealthTarget(h *networkextensionv1.ListenerHealthCheck, want poolWant) (poolWant, error) {
	if h.HealthCheckProtocol != "" {
		want.healthProtocol = strings.ToLower(h.HealthCheckProtocol)
	}
	if want.healthProtocol == protoTCP {
		if err := firstSet("listenerAttribute.healthCheck.", []badField{
			{"httpCheckPath", h.HTTPCheckPath != ""}, {"httpCheckMethod", h.HTTPCheckMethod != ""},
			{"httpCode", h.HTTPCode != 0}, {"httpCodeValues", h.HTTPCodeValues != ""},
		}); err != nil {
			return poolWant{}, err
		}
		return want, nil
	}
	want.healthPath = h.HTTPCheckPath
	if want.healthPath == "" {
		want.healthPath = "/"
	}
	invalid := strings.IndexFunc(want.healthPath, func(c rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~!$&'()*+,;=:@/%?", c)
	})
	_, escapeErr := url.PathUnescape(want.healthPath)
	if !strings.HasPrefix(want.healthPath, "/") || invalid >= 0 || escapeErr != nil {
		return poolWant{}, rejectedField("listenerAttribute.healthCheck.httpCheckPath",
			"must be an origin-form request target")
	}
	return parseHTTPHealth(h, want)
}

// parseHTTPHealth validates HTTP health check method and converts httpCode/httpCodeValues to canonical codes.
// Supports either Tencent-style bitmask httpCode (1..31 for 1xx..5xx) or explicit IBM httpCodeValues.
func parseHTTPHealth(h *networkextensionv1.ListenerHealthCheck, want poolWant) (poolWant, error) {
	if h.HTTPCode != 0 && h.HTTPCodeValues != "" {
		return poolWant{}, rejectedField("listenerAttribute.healthCheck.httpCode", "conflicts with httpCodeValues")
	}
	want.healthMethod = map[string]string{"": "get", "GET": "get", "POST": "post"}[h.HTTPCheckMethod]
	if err := firstSet("listenerAttribute.healthCheck.", []badField{
		{"httpCode", h.HTTPCode < 0 || h.HTTPCode > 31},
		{"httpCheckMethod", want.healthMethod == ""},
	}); err != nil {
		return poolWant{}, err
	}
	codes := h.HTTPCodeValues
	// Expand bitmask bits 0..4 into 1xx..5xx class strings for normalization.
	for class := 1; class <= 5; class++ {
		if h.HTTPCode&(1<<(class-1)) != 0 {
			codes += fmt.Sprintf(",%dxx", class)
		}
	}
	if h.HTTPCode != 0 {
		codes = strings.TrimPrefix(codes, ",")
	}
	var err error
	want.healthCodes, err = normalizeHealthCodes(codes)
	return want, err
}

// normalizeHealthCodes expands status codes/ranges/Nxx shorthands and collapses full classes into NXX form.
// Canonicalization guarantees idempotent matches against IBM API responses that return 2XX instead of 200-299.
func normalizeHealthCodes(values string) ([]string, error) {
	if values == "" {
		values = defaultHealthCode
	}
	var seen [600]bool
	for _, value := range strings.Split(values, ",") {
		start, end, err := parseHealthCodeToken(value)
		if err != nil {
			return nil, err
		}
		for code := start; code <= end; code++ {
			seen[code] = true
		}
	}
	var codes []string
	for class := 1; class <= 5; class++ {
		var partial []string
		for code := class * 100; code < (class+1)*100; code++ {
			if seen[code] {
				partial = append(partial, strconv.Itoa(code))
			}
		}
		if len(partial) == 100 {
			codes = append(codes, fmt.Sprintf("%dXX", class))
		} else {
			codes = append(codes, partial...)
		}
	}
	return codes, nil
}

// parseHealthCodeToken parses a single status code, start-end range, or Nxx shorthand within [100, 599].
func parseHealthCodeToken(value string) (int, int, error) {
	parts := strings.Split(value, "-")
	if len(value) == 3 && strings.EqualFold(value[1:], "xx") {
		parts = []string{value[:1] + "00", value[:1] + "99"}
	}
	if len(parts) > 2 {
		return 0, 0, rejectedField("listenerAttribute.healthCheck.httpCodeValues", "requires codes within 100-599")
	}
	var bounds [2]int
	for i, raw := range []string{parts[0], parts[len(parts)-1]} {
		if len(raw) != 3 {
			return 0, 0, rejectedField("listenerAttribute.healthCheck.httpCodeValues", "requires codes within 100-599")
		}
		code, err := strconv.Atoi(raw)
		if err != nil || code < 100 || code > 599 {
			return 0, 0, rejectedField("listenerAttribute.healthCheck.httpCodeValues", "requires codes within 100-599")
		}
		bounds[i] = code
	}
	if bounds[0] > bounds[1] {
		return 0, 0, rejectedField("listenerAttribute.healthCheck.httpCodeValues", "requires codes within 100-599")
	}
	return bounds[0], bounds[1], nil
}
