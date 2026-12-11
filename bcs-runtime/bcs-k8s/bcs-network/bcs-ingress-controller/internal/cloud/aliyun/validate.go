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

	corev1 "k8s.io/api/core/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// aliyunValidater enforces Aliyun NLB admission constraints for Ingress, PortPool, and Pod ports.
type aliyunValidater struct {
	// isTCPUDPPortReuse allows TCP and UDP listeners to share the same frontend port.
	isTCPUDPPortReuse bool
}

var _ cloud.Validater = (*aliyunValidater)(nil)

// NewAliyunValidater creates the minimal admission validator with the listener reuse setting.
func NewAliyunValidater(isTCPUDPPortReuse bool) *aliyunValidater {
	return &aliyunValidater{isTCPUDPPortReuse: isTCPUDPPortReuse}
}

// stripRegionPrefix removes an optional "region:" prefix from a load balancer identifier.
func stripRegionPrefix(lbID string) (string, bool) {
	// At most one region delimiter is allowed in "<region>:<lbID>", and region must be non-empty.
	if strings.Count(lbID, constant.DelimiterForLbID) > 1 {
		return "", false
	}
	if idx := strings.LastIndex(lbID, constant.DelimiterForLbID); idx >= 0 {
		if idx == 0 {
			return "", false
		}
		return lbID[idx+1:], true
	}
	return lbID, true
}

// MatchLBID reports whether lbID matches the Aliyun NLB load balancer ID format.
func (*aliyunValidater) MatchLBID(lbID string) bool {
	// Reject multiple IDs or whitespace; MR1 validates a single NLB ID.
	id, ok := stripRegionPrefix(lbID)
	if !ok || strings.ContainsAny(lbID, ", \n\t\r") {
		return false
	}
	return isNLBID(id)
}

// IngressProtocolLayer selects NLB transport for admission and unbinding.
func (*aliyunValidater) IngressProtocolLayer(*networkextensionv1.Ingress) string {
	return constant.ProtocolLayerTransport
}

// AllowUpdateWithMissingLB permits updates that keep the original LB annotations after an NLB is deleted.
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
	// MR1 supports a single NLB instance per PortPool item.
	if len(item.LoadBalancerIDs) > 1 {
		return false, "exactly one Aliyun NLB ID is supported per PortPool item"
	}
	if !v.MatchLBID(lbID) {
		return false, fmt.Sprintf("lbID of item %s is unsupported for Aliyun PortPool, only NLB (nlb-) is supported", item.ItemName)
	}
	if err := validateNLBOptions(attr, item.Certificate); err != nil {
		return false, err.Error()
	}
	if item.UptimeCheck.IsEnabled() {
		return false, nlbUptimeCheckUnsupported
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

// IsIngressValid checks the single-NLB TCP/UDP admission contract.
func (v *aliyunValidater) IsIngressValid(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return false, "ingress cannot be empty"
	}
	// Aliyun NLB requires explicit LB ID annotation; name-based lookup is not supported.
	lbID := ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs]
	if lbID == "" && ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceNames] != "" {
		return false, "Aliyun NLB lookup by name is unsupported"
	}
	if !v.MatchLBID(lbID) {
		return false, "exactly one Aliyun NLB ID is required"
	}
	return validateNLBIngress(ingress)
}

// validateNLBIngress validates all rules and portMappings on an NLB Ingress.
func validateNLBIngress(ingress *networkextensionv1.Ingress) (bool, string) {
	// Validate explicit static port rules first, then workload portMappings.
	for i := range ingress.Spec.Rules {
		if err := validateNLBIngressRule(&ingress.Spec.Rules[i]); err != nil {
			return false, fmt.Sprintf("spec.rules[%d]: %v", i, err)
		}
	}
	for i := range ingress.Spec.PortMappings {
		if err := validateNLBIngressPortMapping(&ingress.Spec.PortMappings[i]); err != nil {
			return false, fmt.Sprintf("spec.portMappings[%d]: %v", i, err)
		}
	}
	return true, ""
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
	// Ensure the highest mapped port does not overflow the 65535 TCP/UDP port ceiling.
	if mapping.EndIndex > (nlbMaxPort-mapping.StartPort+1)/segmentLength {
		return fmt.Errorf("frontend port range exceeds %d", nlbMaxPort)
	}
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

// listenerProtocolsConflict reports whether two protocols cannot share the same NLB port.
func (v *aliyunValidater) listenerProtocolsConflict(first, second string) bool {
	return !v.isTCPUDPPortReuse || strings.EqualFold(first, second)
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
