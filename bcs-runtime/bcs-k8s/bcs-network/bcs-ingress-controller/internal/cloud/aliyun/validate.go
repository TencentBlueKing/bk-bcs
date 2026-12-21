/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// aliyunValidater enforces Aliyun admission constraints for Ingress, PortPool, and Pod ports.
type aliyunValidater struct {
	// isTCPUDPPortReuse allows TCP and UDP listeners to share the same frontend port.
	isTCPUDPPortReuse bool
}

var _ cloud.Validater = (*aliyunValidater)(nil)

var aliyunRegion = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// NewAliyunValidater creates the minimal admission validator with the listener reuse setting.
func NewAliyunValidater(isTCPUDPPortReuse bool) *aliyunValidater {
	return &aliyunValidater{isTCPUDPPortReuse: isTCPUDPPortReuse}
}

// CloudName identifies the provider used by this validator.
func (*aliyunValidater) CloudName() string {
	return constant.CloudAliyun
}

// MatchLBID reports whether a single target is an Aliyun NLB or ALB ID.
func (*aliyunValidater) MatchLBID(lbID string) bool {
	_, ok := parseAliyunID(lbID)
	return ok
}

// parseAliyunID recognizes a single product ID with an optional region qualifier.
func parseAliyunID(target string) (string, bool) {
	id, ok := parseAliyunTarget(target)
	return id, ok && !strings.ContainsAny(target, ", \n\t\r") &&
		(isNLBID(id) || isALBID(id))
}

// parseAliyunTarget accepts a bare target or one target qualified by a valid region.
// Qualifiers are checked here so callers can apply product checks to the unqualified name or ID.
func parseAliyunTarget(target string) (string, bool) {
	region, name, qualified := strings.Cut(target, constant.DelimiterForLbID)
	if !qualified {
		return target, strings.TrimSpace(target) != ""
	}
	return name, strings.TrimSpace(name) != "" && !strings.Contains(name, constant.DelimiterForLbID) && aliyunRegion.MatchString(region)
}

// IngressProtocolLayer selects the product from both rules and workload mappings.
func (*aliyunValidater) IngressProtocolLayer(ingress *networkextensionv1.Ingress) string {
	for _, rule := range ingress.Spec.Rules {
		if common.InLayer7Protocol(rule.Protocol) {
			return constant.ProtocolLayerApplication
		}
	}
	for _, mapping := range ingress.Spec.PortMappings {
		if common.InLayer7Protocol(mapping.Protocol) {
			return constant.ProtocolLayerApplication
		}
	}
	return constant.ProtocolLayerTransport
}

// ValidateIngressLoadBalancers checks cached and freshly resolved LB objects against the selected product.
func (v *aliyunValidater) ValidateIngressLoadBalancers(ingress *networkextensionv1.Ingress, lbs []*cloud.LoadBalanceObject) error {
	application := v.IngressProtocolLayer(ingress) == constant.ProtocolLayerApplication
	for _, lb := range lbs {
		if application != isALBID(lb.LbID) {
			return fmt.Errorf("resolved Aliyun load balancer %s in %s does not support the Ingress protocol, use a load balancer ID", lb.LbID, lb.Region)
		}
	}
	return nil
}

// AllowUpdateWithMissingLB permits updates that keep the original LB annotations after an LB is deleted.
func (*aliyunValidater) AllowUpdateWithMissingLB(oldIngress, newIngress *networkextensionv1.Ingress, lookupErr error) bool {
	return oldIngress != nil && errors.Is(lookupErr, cloud.ErrLoadbalancerNotFound) &&
		oldIngress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs] ==
			newIngress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs] &&
		oldIngress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceNames] ==
			newIngress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceNames]
}

// IsPortPoolItemValid validates an Aliyun PortPoolItem against NLB-only constraints.
func (v *aliyunValidater) IsPortPoolItemValid(pool *networkextensionv1.PortPool,
	item *networkextensionv1.PortPoolItem, lbID string) (bool, string) {
	var attr *networkextensionv1.IngressListenerAttribute
	if pool != nil {
		attr = pool.Spec.ListenerAttribute
	}
	// Validate pool-level scheduler policy even before inspecting individual items.
	if _, err := nlbWantScheduler(attr); err != nil {
		return false, err.Error()
	}
	if item == nil {
		if err := validateNLBOptions(attr, nil); err != nil {
			return false, err.Error()
		}
		return true, ""
	}
	id, ok := parseAliyunID(lbID)
	if !ok || !isNLBID(id) {
		return false, fmt.Sprintf("lbID of item %s is unsupported for Aliyun PortPool, only NLB (nlb-) is supported", item.ItemName)
	}
	if err := validateNLBOptions(attr, item.Certificate); err != nil {
		return false, err.Error()
	}
	if ok, msg := validatePoolSegment(item); !ok {
		return false, msg
	}
	return validatePoolProtocols(item)
}

// validatePoolSegment ensures the PortPool item port range is valid and aligned to segmentLength.
func validatePoolSegment(item *networkextensionv1.PortPoolItem) (bool, string) {
	// PortPool uses half-open intervals [StartPort, EndPort) within [1, 65536).
	if item.StartPort == 0 || item.EndPort == 0 || item.EndPort > nlbMaxPort+1 {
		return false, fmt.Sprintf("port range [%d,%d) of item %s is out of range [1,%d)",
			item.StartPort, item.EndPort, item.ItemName, nlbMaxPort+1)
	}
	// Ensure segmentLength evenly divides the allocated port range when > 1.
	if item.SegmentLength > 1 && item.EndPort > item.StartPort &&
		(item.EndPort-item.StartPort)%item.SegmentLength != 0 {
		return false, fmt.Sprintf(
			"port range [%d,%d) of item %s is not aligned to segment length %d",
			item.StartPort, item.EndPort, item.ItemName, item.SegmentLength)
	}
	return true, ""
}

// validatePoolProtocols restricts PortPool protocols to TCP/UDP and checks total expanded listener count.
func validatePoolProtocols(item *networkextensionv1.PortPoolItem) (bool, string) {
	// Expand combined protocols (e.g. TCP_UDP) to validate each protocol and total listener count.
	protocols := common.GetPortPoolItemProtocols(item.Protocol)
	for _, protocol := range protocols {
		if protocol != constant.ProtocolTCP && protocol != constant.ProtocolUDP {
			return false, fmt.Sprintf("protocol %s of item %s invalid, want TCP or UDP", protocol, item.ItemName)
		}
	}
	// Guard against exceeding the per-LB listener limit when expanding port ranges across protocols.
	if item.EndPort > item.StartPort &&
		uint64(item.EndPort-item.StartPort)*uint64(len(protocols)) > constant.MaxPortQuantityForEachLoadbalancer {
		return false, fmt.Sprintf("too many port for item %s", item.ItemName)
	}
	return true, ""
}

// IsIngressValid checks the Aliyun Ingress admission contract.
func (v *aliyunValidater) IsIngressValid(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return false, "ingress cannot be empty"
	}
	layer := v.IngressProtocolLayer(ingress)
	if err := v.validateIngressTargets(ingress, layer); err != nil {
		return false, err.Error()
	}
	return validateAliyunIngress(ingress, layer)
}

// validateIngressTargets checks explicit IDs against the protocol layer before any cloud lookup.
// Names have no product prefix, so their product can only be verified after resolution.
// When the IDs annotation is present, it takes precedence over the names annotation.
func (v *aliyunValidater) validateIngressTargets(ingress *networkextensionv1.Ingress, layer string) error {
	targets, haveIDs := ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs]
	if !haveIDs {
		names := ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceNames]
		if names == "" {
			return errors.New("Aliyun Ingress requires lbids or lbnames")
		}
		for _, target := range strings.Split(names, ",") {
			if _, ok := parseAliyunTarget(target); !ok {
				return fmt.Errorf("invalid Aliyun regional load balancer name %q", target)
			}
		}
		return nil
	}
	for _, target := range strings.Split(targets, ",") {
		id, ok := parseAliyunID(target)
		if !ok {
			return fmt.Errorf("invalid Aliyun load balancer ID %q", target)
		}
		if (layer == constant.ProtocolLayerApplication) != isALBID(id) {
			return fmt.Errorf("Aliyun load balancer ID %q does not match the Ingress protocol layer %s", target, layer)
		}
	}
	return nil
}

// validateAliyunIngress uses the selected product's contract for every rule and port mapping.
func validateAliyunIngress(ingress *networkextensionv1.Ingress, layer string) (bool, string) {
	validateRule, validateMapping := validateNLBIngressRule, validateNLBIngressPortMapping
	if layer == constant.ProtocolLayerApplication {
		validateRule, validateMapping = validateALBIngressRule, validateALBMapping
	}
	for i := range ingress.Spec.Rules {
		if err := validateRule(&ingress.Spec.Rules[i]); err != nil {
			return false, fmt.Sprintf("spec.rules[%d]: %v", i, err)
		}
	}
	for i := range ingress.Spec.PortMappings {
		if err := validateMapping(&ingress.Spec.PortMappings[i]); err != nil {
			return false, fmt.Sprintf("spec.portMappings[%d]: %v", i, err)
		}
	}
	return true, ""
}

// validateALBMapping accepts one frontend port per workload ordinal.
// Each route describes a condition for the mapped workload and shares the listener certificate.
func validateALBMapping(mapping *networkextensionv1.IngressPortMapping) error {
	if err := validateALBListener(mapping.Protocol, mapping.ListenerAttribute, mapping.Certificate); err != nil {
		return err
	}
	if mapping.SegmentLength > 1 {
		return errors.New("an ALB workload mapping requires one port per ordinal")
	}
	if len(mapping.Routes) == 0 {
		return errors.New("an ALB workload mapping requires routes")
	}
	if err := validateMappingPorts(mapping); err != nil {
		return err
	}
	seen := make(map[albRouteKey]bool, len(mapping.Routes))
	for i, route := range mapping.Routes {
		if err := validateALBRouteKey(route.Domain, route.Path, seen); err != nil {
			return fmt.Errorf("routes[%d]: %w", i, err)
		}
		if err := validateALBAttrs(route.ListenerAttribute); err != nil {
			return fmt.Errorf("routes[%d]: %w", i, err)
		}
	}
	return nil
}

// validateALBIngressRule checks static listener settings before validating individual routes.
// Backends for a static rule must appear under its layer-seven routes.
func validateALBIngressRule(rule *networkextensionv1.IngressRule) error {
	if rule.Port < 1 || rule.Port > nlbMaxPort {
		return fmt.Errorf("port %d is out of range 1-%d", rule.Port, nlbMaxPort)
	}
	if err := validateALBListener(rule.Protocol, rule.ListenerAttribute, rule.Certificate); err != nil {
		return err
	}
	if len(rule.Services) != 0 {
		return errors.New("ALB services must be specified in layer7Routes")
	}
	seen := make(map[albRouteKey]bool, len(rule.Routes))
	for i, route := range rule.Routes {
		if err := validateALBRoute(route, seen); err != nil {
			return fmt.Errorf("layer7Routes[%d]: %w", i, err)
		}
	}
	return nil
}

// validateALBListener restricts ALB certificates to one server certificate on HTTPS listeners.
// Listener attributes are checked here before conversion constructs the SDK request.
func validateALBListener(protocol string, attr *networkextensionv1.IngressListenerAttribute,
	cert *networkextensionv1.IngressListenerCertificate) error {
	if !common.InLayer7Protocol(protocol) {
		return fmt.Errorf("protocol %q is unsupported by Aliyun ALB, want HTTP or HTTPS", protocol)
	}
	if err := validateALBAttrs(attr); err != nil {
		return err
	}
	if strings.EqualFold(protocol, constant.ProtocolHTTPS) {
		if cert == nil || cert.Mode != "UNIDIRECTIONAL" || strings.TrimSpace(cert.CertID) == "" ||
			strings.ContainsAny(cert.CertID, ", \t\n\r") || cert.CertCaID != "" {
			return errors.New("ALB HTTPS requires one certificate with mode UNIDIRECTIONAL and certID")
		}
	} else if cert != nil {
		return errors.New("certificate is only supported on ALB HTTPS")
	}
	return nil
}

// validateAliyunAttrs rejects settings the Aliyun adapters cannot apply.
func validateAliyunAttrs(attr *networkextensionv1.IngressListenerAttribute, product string) error {
	if attr == nil {
		return nil
	}
	switch {
	case attr.SniSwitch != 0:
		return fmt.Errorf("listenerAttribute.sniSwitch is unsupported for %s", product)
	case attr.HealthCheck != nil:
		return fmt.Errorf("custom health checks are unsupported by Aliyun %s", product)
	case attr.Priority != 0:
		return fmt.Errorf("non-zero listenerAttribute.priority is unsupported by Aliyun %s", product)
	case attr.SessionTime != 0 || (attr.SessionType != "" && attr.SessionType != "NORMAL"):
		return fmt.Errorf("custom listener sessions are unsupported by Aliyun %s", product)
	case attr.KeepAliveEnable != 0:
		return fmt.Errorf("non-zero listenerAttribute.keepAliveEnable is unsupported by Aliyun %s", product)
	}
	return nil
}

// validateALBAttrs disallows a scheduler policy before applying the shared attribute checks.
func validateALBAttrs(attr *networkextensionv1.IngressListenerAttribute) error {
	if attr != nil && attr.LbPolicy != "" {
		return errors.New("listenerAttribute.lbPolicy is unsupported by Aliyun ALB")
	}
	return validateAliyunAttrs(attr, "ALB")
}

var albHost = regexp.MustCompile(`^[a-z0-9*?]+([a-z0-9*?-]*[a-z0-9*?])?(\.[a-z0-9*?]+([a-z0-9*?-]*[a-z0-9*?])?)*\.[a-z*?]+$`)
var albPath = regexp.MustCompile(`^/[A-Za-z0-9$_.+*/?&~@:'\-]*$`)

// validateALBRouteKey compares hosts case-insensitively while keeping path case significant.
// Duplicate conditions would compete for the same rule during reconciliation.
func validateALBRouteKey(domain, path string, seen map[albRouteKey]bool) error {
	key := albRouteKey{Host: strings.ToLower(domain), Path: path}
	switch {
	case key.Host == "" && key.Path == "":
		return errors.New("an ALB route requires a domain or path")
	case key.Host != "" && (len(key.Host) > 256 || !albHost.MatchString(key.Host)):
		return fmt.Errorf("invalid ALB route domain %q", domain)
	case key.Path != "" && (len(key.Path) > 256 || !albPath.MatchString(key.Path)):
		return fmt.Errorf("invalid ALB route path %q", path)
	case seen[key]:
		return fmt.Errorf("duplicate ALB route for domain %q and path %q", domain, path)
	}
	seen[key] = true
	return nil
}

// validateALBRoute checks options for static ALB routes before validating backend weights.
// TLS terminates at the listener, so these routes accept only HTTP forwarding.
func validateALBRoute(route networkextensionv1.Layer7Route, seen map[albRouteKey]bool) error {
	if err := validateALBRouteKey(route.Domain, route.Path, seen); err != nil {
		return err
	}
	if route.Certificate != nil {
		return errors.New("route certificates are unsupported by Aliyun ALB")
	}
	if route.ForwardType != "" && !strings.EqualFold(route.ForwardType, constant.ProtocolHTTP) {
		return errors.New("Aliyun ALB only supports HTTP forwardType")
	}
	if err := validateALBAttrs(route.ListenerAttribute); err != nil {
		return err
	}
	return validateNLBServiceWeights(route.Services)
}

// DefaultIngress emits only the defaults needed by the Aliyun L7 converters.
func (*aliyunValidater) DefaultIngress(ingress *networkextensionv1.Ingress, add func(string, interface{})) {
	// Static HTTPS rules carry the backend protocol in each route's forwardType.
	for i, rule := range ingress.Spec.Rules {
		if !strings.EqualFold(rule.Protocol, constant.ProtocolHTTPS) {
			continue
		}
		for j, route := range rule.Routes {
			if route.ForwardType == "" {
				add(fmt.Sprintf("/spec/rules/%d/layer7Routes/%d/forwardType", i, j), constant.ProtocolHTTP)
			}
		}
	}
	// HTTPS workload mappings signal cleartext backends through the route's listener attribute.
	for i, mapping := range ingress.Spec.PortMappings {
		if !strings.EqualFold(mapping.Protocol, constant.ProtocolHTTPS) {
			continue
		}
		for j, route := range mapping.Routes {
			path := fmt.Sprintf("/spec/portMappings/%d/routes/%d/listenerAttribute", i, j)
			// Patch an existing attribute field in place to preserve its other settings.
			if route.ListenerAttribute == nil {
				add(path, &networkextensionv1.IngressListenerAttribute{BackendInsecure: true})
			} else if !route.ListenerAttribute.BackendInsecure {
				add(path+"/backendInsecure", true)
			}
		}
	}
}

// validateNLBIngressRule enforces L4-only rules and valid backend weights for NLB.
func validateNLBIngressRule(rule *networkextensionv1.IngressRule) error {
	if rule.Port < 1 || rule.Port > nlbMaxPort {
		return fmt.Errorf("port %d is out of range 1-%d", rule.Port, nlbMaxPort)
	}
	if err := validateNLBIngressListener(rule.Protocol, rule.ListenerAttribute, rule.Certificate); err != nil {
		return err
	}
	// NLB operates at L4 only and cannot host HTTP/HTTPS layer-7 routes.
	if len(rule.Routes) != 0 {
		return errors.New("layer7Routes are unsupported by Aliyun NLB")
	}
	return validateNLBServiceWeights(rule.Services)
}

// validateNLBIngressPortMapping checks frontend and backend port bounds for Workload port mappings.
func validateNLBIngressPortMapping(mapping *networkextensionv1.IngressPortMapping) error {
	if err := validateNLBIngressListener(mapping.Protocol, mapping.ListenerAttribute, mapping.Certificate); err != nil {
		return err
	}
	if len(mapping.Routes) != 0 {
		return errors.New("layer7Routes are unsupported by Aliyun NLB")
	}
	return validateMappingPorts(mapping)
}

// validateMappingPorts checks the same frontend and backend bounds for both products.
func validateMappingPorts(mapping *networkextensionv1.IngressPortMapping) error {
	// Verify StartPort and index ordering before computing maximum allocated port.
	if mapping.StartPort < 1 || mapping.StartPort > nlbMaxPort {
		return fmt.Errorf("startPort %d is out of range 1-%d", mapping.StartPort, nlbMaxPort)
	}
	if mapping.EndIndex < mapping.StartIndex {
		return fmt.Errorf("endIndex %d is less than startIndex %d", mapping.EndIndex, mapping.StartIndex)
	}
	if mapping.StartIndex < 0 || mapping.SegmentLength < 0 {
		return errors.New("startIndex and segmentLength must be non-negative")
	}
	segmentLength := mapping.SegmentLength
	if segmentLength == 0 {
		segmentLength = 1
	}
	// Ensure the highest mapped port stays within the frontend port ceiling.
	if mapping.EndIndex > (nlbMaxPort-mapping.StartPort+1)/segmentLength {
		return fmt.Errorf("frontend port range exceeds %d", nlbMaxPort)
	}
	return validateMappingBackendPorts(mapping, segmentLength)
}

func validateMappingBackendPorts(mapping *networkextensionv1.IngressPortMapping, segmentLength int) error {
	rsStartPort := mapping.RsStartPort
	if rsStartPort == 0 {
		rsStartPort = mapping.StartPort
	}
	if rsStartPort < 1 || rsStartPort > nlbMaxPort {
		return fmt.Errorf("rsStartPort %d is out of range 1-%d", rsStartPort, nlbMaxPort)
	}
	// Fixed backend ports only consume one segment starting at rsStartPort regardless of EndIndex.
	backendEndIndex := mapping.EndIndex
	if mapping.IsRsPortFixed {
		backendEndIndex = 1
	}
	if backendEndIndex > (nlbMaxPort-rsStartPort+1)/segmentLength {
		return fmt.Errorf("backend port range exceeds %d", nlbMaxPort)
	}
	return nil
}

// validateNLBIngressListener checks protocol, unsupported NLB options, and scheduler validity.
func validateNLBIngressListener(protocol string, attr *networkextensionv1.IngressListenerAttribute,
	cert *networkextensionv1.IngressListenerCertificate) error {
	if !isNLBProtocol(protocol) {
		return fmt.Errorf("protocol %q is unsupported by Aliyun NLB, want TCP or UDP", protocol)
	}
	if err := validateNLBOptions(attr, cert); err != nil {
		return err
	}
	_, err := nlbWantScheduler(attr)
	return err
}

func isNLBProtocol(protocol string) bool {
	return strings.EqualFold(protocol, constant.ProtocolTCP) || strings.EqualFold(protocol, constant.ProtocolUDP)
}

// validateNLBServiceWeights ensures service and subset weights fall within Aliyun NLB's 0-100 range.
func validateNLBServiceWeights(services []networkextensionv1.ServiceRoute) error {
	for i, service := range services {
		if service.Weight != nil && (service.Weight.Value < 0 || service.Weight.Value > nlbMaxWeight) {
			return fmt.Errorf("services[%d].weight %d is out of range 0-%d", i, service.Weight.Value, nlbMaxWeight)
		}
		for j, subset := range service.Subsets {
			if subset.Weight != nil && (subset.Weight.Value < 0 || subset.Weight.Value > nlbMaxWeight) {
				return fmt.Errorf("services[%d].subsets[%d].weight %d is out of range 0-%d",
					i, j, subset.Weight.Value, nlbMaxWeight)
			}
		}
	}
	return nil
}

// CheckNoConflictsInIngress rejects duplicate Listener names and overlapping mappings.
func (v *aliyunValidater) CheckNoConflictsInIngress(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return false, "ingress cannot be empty"
	}
	seenNames := make(map[string]int, len(ingress.Spec.Rules))
	for index, rule := range ingress.Spec.Rules {
		name := v.ruleListenerName(rule)
		if previous, ok := seenNames[name]; ok {
			return false, fmt.Sprintf(
				"spec.rules[%d] conflicts with spec.rules[%d] because they "+
					"generate the same Listener name",
				index, previous)
		}
		seenNames[name] = index
	}

	return v.checkIngressMappingConflicts(ingress.Spec.Rules, ingress.Spec.PortMappings)
}

func (v *aliyunValidater) ruleListenerName(rule networkextensionv1.IngressRule) string {
	if v.isTCPUDPPortReuse && common.InLayer4Protocol(rule.Protocol) {
		return common.GetListenerNameWithProtocol("", rule.Protocol, rule.Port, 0)
	}
	return common.GetListenerName("", rule.Port)
}

// checkIngressMappingConflicts detects port overlaps between rules and portMappings or among portMappings.
func (v *aliyunValidater) checkIngressMappingConflicts(rules []networkextensionv1.IngressRule,
	mappings []networkextensionv1.IngressPortMapping) (bool, string) {
	for index, mapping := range mappings {
		start, end := getIngressPortMappingRange(mapping)
		for ruleIndex, rule := range rules {
			if rule.Port >= start && rule.Port < end && v.listenerProtocolsConflict(mapping.Protocol, rule.Protocol) {
				return false, fmt.Sprintf(
					"spec.portMappings[%d] conflicts with spec.rules[%d] at port %d",
					index, ruleIndex, rule.Port)
			}
		}
		for otherIndex := index + 1; otherIndex < len(mappings); otherIndex++ {
			other := mappings[otherIndex]
			otherStart, otherEnd := getIngressPortMappingRange(other)
			if start < otherEnd && otherStart < end && v.listenerProtocolsConflict(mapping.Protocol, other.Protocol) {
				return false, fmt.Sprintf(
					"spec.portMappings[%d] overlaps spec.portMappings[%d]", index, otherIndex)
			}
		}
	}
	return true, ""
}

// listenerProtocolsConflict allows port sharing only for the TCP and UDP pair on NLB.
func (v *aliyunValidater) listenerProtocolsConflict(first, second string) bool {
	return !v.isTCPUDPPortReuse || !isNLBProtocol(first) || !isNLBProtocol(second) || strings.EqualFold(first, second)
}

// getIngressPortMappingRange returns the half-open [start, end) port range claimed by mapping.
func getIngressPortMappingRange(mapping networkextensionv1.IngressPortMapping) (int, int) {
	segmentLength := mapping.SegmentLength
	if segmentLength == 0 {
		segmentLength = 1
	}
	return mapping.StartPort + mapping.StartIndex*segmentLength,
		mapping.StartPort + mapping.EndIndex*segmentLength
}

// ValidatePodPort checks that an allocated port segment has a continuous backend mapping.
func (*aliyunValidater) ValidatePodPort(pod *corev1.Pod, port int, hostPort bool, start, end int) error {
	width := 1
	if end > 0 {
		width = end - start + 1
	}
	if port < 1 || port > nlbMaxPort || width > nlbMaxPort-port+1 {
		return fmt.Errorf("backend port range starting at %d with length %d is out of range 1-%d",
			port, width, nlbMaxPort)
	}
	if !hostPort || width == 1 {
		return nil
	}
	for _, container := range pod.Spec.Containers {
		for _, base := range container.Ports {
			if int(base.ContainerPort) == port {
				return validateHostPortSegment(container.Ports, base, width)
			}
		}
	}
	return fmt.Errorf("container port %d is missing from the Pod", port)
}

// validateHostPortSegment verifies consecutive HostPorts exist for each offset in a Pod port segment.
func validateHostPortSegment(ports []corev1.ContainerPort, base corev1.ContainerPort, width int) error {
	if base.HostPort == 0 || width > nlbMaxPort-int(base.HostPort)+1 {
		return fmt.Errorf("container port %d requires a valid HostPort for a segment of length %d",
			base.ContainerPort, width)
	}
	// Normalize empty K8s containerPort.Protocol to TCP before matching segment offsets.
	baseProtocol := base.Protocol
	if baseProtocol == "" {
		baseProtocol = corev1.ProtocolTCP
	}
	offsets := make(map[int32]bool, width)
	for _, port := range ports {
		protocol := port.Protocol
		if protocol == "" {
			protocol = corev1.ProtocolTCP
		}
		offset := port.ContainerPort - base.ContainerPort
		if offset >= 0 && offset < int32(width) && protocol == baseProtocol &&
			port.HostPort == base.HostPort+offset {
			offsets[offset] = true
		}
	}
	if len(offsets) != width {
		return fmt.Errorf("container ports %d-%d require consecutive HostPorts starting at %d",
			base.ContainerPort, int(base.ContainerPort)+width-1, base.HostPort)
	}
	return nil
}
