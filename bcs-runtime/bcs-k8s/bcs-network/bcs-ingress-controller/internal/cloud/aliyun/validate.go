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
		if common.InLayer7Protocol(rule.Protocol) || strings.EqualFold(rule.Protocol, constant.ProtocolQUIC) {
			return constant.ProtocolLayerApplication
		}
	}
	for _, mapping := range ingress.Spec.PortMappings {
		if common.InLayer7Protocol(mapping.Protocol) || strings.EqualFold(mapping.Protocol, constant.ProtocolQUIC) {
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

// ValidatePortPool validates Aliyun's NLB-only PortPool constraints.
func (*aliyunValidater) ValidatePortPool(pool *networkextensionv1.PortPool) error {
	attr := pool.Spec.ListenerAttribute
	if len(pool.Spec.PoolItems) == 0 {
		if err := validateListenerUptime(attr, constant.ProtocolTCP); err != nil {
			return err
		}
		return validateNLBAttrs(attr, constant.ProtocolTCP)
	}
	for _, item := range pool.Spec.PoolItems {
		if err := validateNLBPoolItem(item, attr); err != nil {
			return err
		}
	}
	return nil
}

func validateNLBPoolItem(item *networkextensionv1.PortPoolItem, attr *networkextensionv1.IngressListenerAttribute) error {
	for _, target := range item.LoadBalancerIDs {
		id, ok := parseAliyunID(target)
		if !ok || !isNLBID(id) {
			return fmt.Errorf("lbID of item %s is unsupported for Aliyun PortPool, only NLB (nlb-) is supported", item.ItemName)
		}
	}
	if ok, msg := validatePoolSegment(item); !ok {
		return errors.New(msg)
	}
	if err := validatePoolTLS(item); err != nil {
		return err
	}
	if ok, msg := validatePoolItemAttrs(item, attr); !ok {
		return errors.New(msg)
	}
	return nil
}

func validatePoolItemAttrs(item *networkextensionv1.PortPoolItem, attr *networkextensionv1.IngressListenerAttribute) (bool, string) {
	if ok, msg := validatePoolProtocols(item); !ok {
		return false, msg
	}
	for _, protocol := range common.GetPortPoolItemProtocols(item.Protocol) {
		if err := validateListenerUptime(attr, protocol); err != nil {
			return false, err.Error()
		}
		if err := validateUptimeURL(item.UptimeCheck, protocol); err != nil {
			return false, err.Error()
		}
		if err := validateNLBAttrs(attr, protocol); err != nil {
			return false, err.Error()
		}
	}
	return true, ""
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

// validatePoolTLS reserves a certificate-bearing item for single-port TCP_SSL.
func validatePoolTLS(item *networkextensionv1.PortPoolItem) error {
	if item.Protocol == constant.ProtocolTCPSSL {
		if item.SegmentLength > 1 {
			return errors.New("TCP_SSL PortPool items require a single port per allocation")
		}
		return validateCertificate(item.Certificate, true)
	}
	if item.Certificate != nil {
		return errors.New("a PortPool certificate requires TCP_SSL")
	}
	return nil
}

// validatePoolProtocols restricts PortPool protocols to TCP/UDP and checks total expanded listener count.
func validatePoolProtocols(item *networkextensionv1.PortPoolItem) (bool, string) {
	// Expand combined protocols (e.g. TCP_UDP) to validate each protocol and total listener count.
	protocols := common.GetPortPoolItemProtocols(item.Protocol)
	for _, protocol := range protocols {
		if protocol != constant.ProtocolTCP && protocol != constant.ProtocolUDP &&
			item.Protocol != constant.ProtocolTCPSSL {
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
		rule := &ingress.Spec.Rules[i]
		if err := validateRule(rule); err != nil {
			return false, fmt.Sprintf("spec.rules[%d]: %v", i, err)
		}
		if err := validateListenerUptime(rule.ListenerAttribute, rule.Protocol); err != nil {
			return false, fmt.Sprintf("spec.rules[%d]: %v", i, err)
		}
	}
	for i := range ingress.Spec.PortMappings {
		mapping := &ingress.Spec.PortMappings[i]
		if err := validateMapping(mapping); err != nil {
			return false, fmt.Sprintf("spec.portMappings[%d]: %v", i, err)
		}
		if err := validateListenerUptime(mapping.ListenerAttribute, mapping.Protocol); err != nil {
			return false, fmt.Sprintf("spec.portMappings[%d]: %v", i, err)
		}
	}
	return true, ""
}

// validateALBMapping accepts one frontend port per workload ordinal.
// Each route describes a condition for the mapped workload and shares the listener certificate.
func validateALBMapping(mapping *networkextensionv1.IngressPortMapping) error {
	if sniEnabled(mapping.ListenerAttribute) {
		return errors.New("SNI requires static layer7Routes")
	}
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
	priorities := make(map[int]bool, len(mapping.Routes))
	for i, route := range mapping.Routes {
		if err := validateALBRouteKey(route.Domain, route.Path, seen); err != nil {
			return fmt.Errorf("routes[%d]: %w", i, err)
		}
		if err := validateALBRouteAttrs(route.ListenerAttribute, constant.ProtocolHTTP, priorities); err != nil {
			return fmt.Errorf("routes[%d]: %w", i, err)
		}
	}
	return nil
}

// validateALBIngressRule checks the position of certificates and backends for the chosen listener protocol.
func validateALBIngressRule(rule *networkextensionv1.IngressRule) error {
	if rule.Port < 1 || rule.Port > nlbMaxPort {
		return fmt.Errorf("port %d is out of range 1-%d", rule.Port, nlbMaxPort)
	}
	if strings.EqualFold(rule.Protocol, constant.ProtocolQUIC) {
		return validateQUIC(rule)
	}
	if err := validateALBListener(rule.Protocol, rule.ListenerAttribute, rule.Certificate); err != nil {
		return err
	}
	if len(rule.Services) != 0 {
		return errors.New("ALB services must be specified in layer7Routes")
	}
	sni := sniEnabled(rule.ListenerAttribute)
	if sni && len(rule.Routes) == 0 {
		return errors.New("SNI requires layer7Routes with certificates")
	}
	return validateALBRoutes(rule.Routes, strings.ToUpper(rule.Protocol), sni)
}

func validateQUIC(rule *networkextensionv1.IngressRule) error {
	if len(rule.Routes) != 0 || len(rule.Services) == 0 {
		return errors.New("ALB QUIC requires services with HTTP upstream")
	}
	if attr := rule.ListenerAttribute; attr != nil {
		if attr.SniSwitch != 0 {
			return errors.New("listenerAttribute.sniSwitch must be 0, or 1 on static HTTPS")
		}
		if attr.Priority != 0 {
			return errors.New("ALB QUIC does not support listener priority")
		}
		if err := validateALBGroupAttrs(attr, constant.ProtocolHTTP); err != nil {
			return err
		}
	}
	if err := validateCertificate(rule.Certificate, false); err != nil {
		return err
	}
	return validateNLBServiceWeights(rule.Services)
}

// validateALBListener limits SNI to static HTTPS and requires a listener certificate in single-certificate mode.
func validateALBListener(protocol string, attr *networkextensionv1.IngressListenerAttribute,
	cert *networkextensionv1.IngressListenerCertificate) error {
	if !common.InLayer7Protocol(protocol) {
		return fmt.Errorf("protocol %q is unsupported by Aliyun ALB, want HTTP or HTTPS", protocol)
	}
	https := strings.EqualFold(protocol, constant.ProtocolHTTPS)
	if err := validateALBListenerAttrs(attr, https); err != nil {
		return err
	}
	if https && !sniEnabled(attr) {
		return validateCertificate(cert, true)
	}
	if cert != nil {
		return errors.New("listener certificate requires HTTPS without SNI")
	}
	return nil
}

func validateCertificate(cert *networkextensionv1.IngressListenerCertificate, allowMutual bool) error {
	if cert == nil || cert.CertID == "" || strings.ContainsAny(cert.CertID, ", \t\r\n") {
		return errors.New("one certificate with mode UNIDIRECTIONAL or MUTUAL and certID is required")
	}
	switch cert.Mode {
	case certSingle:
		if cert.CertCaID == "" {
			return nil
		}
	case certMutual:
		if allowMutual && cert.CertCaID != "" && !strings.ContainsAny(cert.CertCaID, ", \t\r\n") {
			return nil
		}
	}
	return errors.New("certificate mode must be UNIDIRECTIONAL without certCaID or supported MUTUAL with one certCaID")
}

func validateALBListenerAttrs(attr *networkextensionv1.IngressListenerAttribute, sniAllowed bool) error {
	if attr == nil {
		return nil
	}
	if attr.SniSwitch != 0 && (attr.SniSwitch != 1 || !sniAllowed) {
		return errors.New("listenerAttribute.sniSwitch must be 0, or 1 on static HTTPS")
	}
	switch {
	case attr.LbPolicy != "":
		return errors.New("ALB listenerAttribute.lbPolicy requires a route")
	case attr.Priority != 0, attr.HealthCheck != nil, attr.SessionTime != 0, attr.KeepAliveEnable != 0:
		return errors.New("ALB priority and backend attributes require a route listenerAttribute")
	case attr.SessionType != "" && attr.SessionType != "NORMAL":
		return errors.New("ALB sessionType must be NORMAL")
	default:
		return nil
	}
}

func validateALBRouteAttrs(attr *networkextensionv1.IngressListenerAttribute, groupProtocol string,
	priorities map[int]bool) error {
	if attr == nil {
		return nil
	}
	switch {
	case attr.SniSwitch != 0:
		return errors.New("listenerAttribute.sniSwitch is only supported on the HTTPS listener")
	case attr.Priority < 0 || attr.Priority > albMaxRulePriority:
		return fmt.Errorf("listenerAttribute.priority must be 0 or 1-%d", albMaxRulePriority)
	case attr.Priority != 0 && priorities[attr.Priority]:
		return errors.New("duplicate listenerAttribute.priority on ALB listener")
	}
	priorities[attr.Priority] = true
	return validateALBGroupAttrs(attr, groupProtocol)
}

func validateALBGroupAttrs(attr *networkextensionv1.IngressListenerAttribute, groupProtocol string) error {
	switch {
	case attr.SessionTime < 0 || attr.SessionTime > 86400:
		return errors.New("listenerAttribute.sessionTime must be 0-86400")
	case attr.SessionType != "" && attr.SessionType != "NORMAL":
		return errors.New("ALB sessionType must be NORMAL")
	case attr.KeepAliveEnable != 0 && attr.KeepAliveEnable != 1:
		return errors.New("listenerAttribute.keepAliveEnable must be 0 or 1")
	case aliyunSchedulers[attr.LbPolicy] == "":
		return errors.New("ALB lbPolicy must be WRR, LEAST_CONN or IP_HASH")
	}
	return validateProbe(attr.HealthCheck, groupProtocol, true)
}

var albHost = regexp.MustCompile(`^[a-z0-9*?]+([a-z0-9*?-]*[a-z0-9*?])?(\.[a-z0-9*?]+([a-z0-9*?-]*[a-z0-9*?])?)*\.[a-z*?]+$`)
var albProbePath = regexp.MustCompile(`^/[-a-zA-Z0-9/.%?#&=_;~!()*\[\]@$^:',+]*$`)
var nlbProbePath = regexp.MustCompile(`^/[-a-zA-Z0-9/.%?#&]*$`)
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

func validateALBRoutes(routes []networkextensionv1.Layer7Route, protocol string, sni bool) error {
	seen := make(map[albRouteKey]bool, len(routes))
	priorities := make(map[int]bool, len(routes))
	domainCerts := make(map[string]string, len(routes))
	for i, route := range routes {
		if err := validateALBRoute(route, protocol, sni, priorities, domainCerts); err != nil {
			return fmt.Errorf("layer7Routes[%d]: %w", i, err)
		}
		if err := validateALBRouteKey(route.Domain, route.Path, seen); err != nil {
			return fmt.Errorf("layer7Routes[%d]: %w", i, err)
		}
	}
	return nil
}

func validateALBRoute(route networkextensionv1.Layer7Route, protocol string, sni bool,
	priorities map[int]bool, domainCerts map[string]string) error {
	if err := validateALBRouteCert(route, sni, domainCerts); err != nil {
		return err
	}
	group := albUpstreamProtocol(route.ForwardType)
	switch group {
	case constant.ProtocolHTTP, constant.ProtocolHTTPS:
	case albProtocolGRPC:
		if protocol != constant.ProtocolHTTPS {
			return errors.New("GRPC forwardType requires HTTPS")
		}
	default:
		return errors.New("ALB forwardType must be HTTP, HTTPS or GRPC")
	}
	if group != constant.ProtocolHTTP && route.ListenerAttribute != nil && route.ListenerAttribute.BackendInsecure {
		return errors.New("backendInsecure conflicts with HTTPS or GRPC forwardType")
	}
	if err := validateALBRouteAttrs(route.ListenerAttribute, group, priorities); err != nil {
		return err
	}
	return validateNLBServiceWeights(route.Services)
}

// validateALBRouteCert requires one server certificate per SNI host, including across distinct paths.
func validateALBRouteCert(route networkextensionv1.Layer7Route, sni bool, domainCerts map[string]string) error {
	if !sni {
		if route.Certificate != nil {
			return errors.New("route certificates require HTTPS with SNI")
		}
		return nil
	}
	if route.Domain == "" {
		return errors.New("SNI requires a route domain")
	}
	if err := validateCertificate(route.Certificate, false); err != nil {
		return err
	}
	domain := strings.ToLower(route.Domain)
	if id := domainCerts[domain]; id != "" && id != route.Certificate.CertID {
		return errors.New("the same SNI domain must use one certificate")
	}
	domainCerts[domain] = route.Certificate.CertID
	return nil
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
	if strings.EqualFold(mapping.Protocol, constant.ProtocolTCPSSL) {
		return errors.New("TCP_SSL requires a static Ingress rule or a single-port PortPool item")
	}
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

// validateNLBIngressListener checks the protocol and the TCP_SSL-only certificate.
func validateNLBIngressListener(protocol string, attr *networkextensionv1.IngressListenerAttribute,
	cert *networkextensionv1.IngressListenerCertificate) error {
	if !isNLBProtocol(protocol) {
		return fmt.Errorf("protocol %q is unsupported by Aliyun NLB, want TCP, UDP or TCP_SSL", protocol)
	}
	if err := validateNLBAttrs(attr, protocol); err != nil {
		return err
	}
	if strings.EqualFold(protocol, constant.ProtocolTCPSSL) {
		return validateCertificate(cert, true)
	}
	if cert != nil {
		return errors.New("an NLB certificate requires TCP_SSL")
	}
	return nil
}

func validateNLBAttrs(attr *networkextensionv1.IngressListenerAttribute, protocol string) error {
	if attr == nil {
		return nil
	}
	switch {
	case attr.SniSwitch != 0:
		return errors.New("listenerAttribute.sniSwitch is unsupported for NLB")
	case attr.Priority != 0:
		return errors.New("listenerAttribute.priority is unsupported for NLB")
	case attr.SessionTime != 0 || attr.SessionType != "" && attr.SessionType != "NORMAL":
		return errors.New("custom listener sessions are unsupported by Aliyun NLB")
	case attr.KeepAliveEnable != 0:
		return errors.New("listenerAttribute.keepAliveEnable is unsupported for NLB")
	}
	if aliyunSchedulers[attr.LbPolicy] == "" || attr.LbPolicy == "Sch" {
		return fmt.Errorf("lbPolicy %q is unsupported, want WRR, LEAST_CONN, or IP_HASH", attr.LbPolicy)
	}
	return validateProbe(attr.HealthCheck, nlbGroupProtocol(protocol), false)
}

func isNLBProtocol(protocol string) bool {
	switch strings.ToUpper(protocol) {
	case constant.ProtocolTCP, constant.ProtocolUDP, constant.ProtocolTCPSSL:
		return true
	default:
		return false
	}
}

// validateProbe enforces the product's protocol and numeric bounds at admission.
func validateProbe(h *networkextensionv1.ListenerHealthCheck, group string, alb bool) error {
	if h == nil || !h.Enabled {
		return nil
	}
	protocol := probeProtocol(h.HealthCheckProtocol, group)
	switch protocol {
	case constant.ProtocolTCP, constant.ProtocolHTTP:
	case constant.ProtocolHTTPS, albProtocolGRPC:
		if !alb {
			return errors.New("HTTPS and GRPC healthCheckProtocol require ALB")
		}
	case constant.ProtocolUDP:
		if alb || group != constant.ProtocolUDP {
			return errors.New("UDP healthCheckProtocol requires an NLB UDP group")
		}
	default:
		return errors.New("unsupported healthCheckProtocol")
	}
	if err := validateProbeTimes(h, protocol); err != nil {
		return err
	}
	return validateProbeHTTP(h, protocol, alb)
}

func validateProbeTimes(h *networkextensionv1.ListenerHealthCheck, protocol string) error {
	intervalMax := 50
	if protocol == constant.ProtocolUDP {
		intervalMax = 300
	}
	for _, field := range []struct {
		name            string
		input, min, max int
	}{
		{"timeout", h.Timeout, 1, 300},
		{"intervalTime", h.IntervalTime, 1, intervalMax},
		{"healthNum", h.HealthNum, 2, 10},
		{"unHealthNum", h.UnHealthNum, 2, 10},
		{"healthCheckPort", h.HealthCheckPort, 1, nlbMaxPort},
	} {
		if field.input != 0 && (field.input < field.min || field.input > field.max) {
			return fmt.Errorf("healthCheck.%s must be 0 or %d-%d", field.name, field.min, field.max)
		}
	}
	if protocol == constant.ProtocolUDP {
		const defaultProbeTime = 5
		timeout, interval := h.Timeout, h.IntervalTime
		if timeout == 0 {
			timeout = defaultProbeTime
		}
		if interval == 0 {
			interval = defaultProbeTime
		}
		if interval < timeout {
			return errors.New("UDP health check intervalTime must be at least timeout")
		}
	}
	return nil
}

func validateProbeHTTP(h *networkextensionv1.ListenerHealthCheck, protocol string, alb bool) error {
	if h.HTTPCodeValues != "" {
		return errors.New("Aliyun health checks require httpCode status classes")
	}
	if h.HTTPCheckMethod == "" && h.HTTPCheckPath == "" && h.HTTPCode == 0 {
		return nil
	}
	if protocol != constant.ProtocolHTTP && protocol != constant.ProtocolHTTPS {
		return errors.New("HTTP probe parameters require HTTP or HTTPS healthCheckProtocol")
	}
	// NLB creation supports a narrower character set than updates.
	pathPattern := nlbProbePath
	if alb {
		pathPattern = albProbePath
	}
	return validateHTTPProbeFields(h, pathPattern)
}

func validateHTTPProbeFields(h *networkextensionv1.ListenerHealthCheck, pathPattern *regexp.Regexp) error {
	method := strings.ToUpper(h.HTTPCheckMethod)
	if method != "" && method != "GET" && method != "HEAD" {
		return errors.New("httpCheckMethod must be GET or HEAD")
	}
	if h.HTTPCheckPath != "" && (len(h.HTTPCheckPath) > 80 || !pathPattern.MatchString(h.HTTPCheckPath)) {
		return errors.New("invalid httpCheckPath, want a path of at most 80 characters")
	}
	if h.HTTPCode < 0 || h.HTTPCode&^(2|4|8|16) != 0 {
		return errors.New("httpCode must be a combination of 2, 4, 8 or 16")
	}
	return nil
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
	protocolsByPort := make(map[int][]string, len(ingress.Spec.Rules))
	for index, rule := range ingress.Spec.Rules {
		protocol := strings.ToUpper(rule.Protocol)
		name := v.ruleListenerName(rule)
		if previous, ok := seenNames[name]; ok {
			return false, fmt.Sprintf(
				"spec.rules[%d] conflicts with spec.rules[%d] because they "+
					"generate the same Listener name",
				index, previous)
		}
		seenNames[name] = index
		for _, previous := range protocolsByPort[rule.Port] {
			if !v.ProtocolsSharePort(previous, protocol) {
				return false, fmt.Sprintf("%s and %s listeners cannot share port %d", previous, protocol, rule.Port)
			}
		}
		protocolsByPort[rule.Port] = append(protocolsByPort[rule.Port], protocol)
	}

	return v.checkIngressMappingConflicts(ingress.Spec.Rules, ingress.Spec.PortMappings)
}

func (v *aliyunValidater) ruleListenerName(rule networkextensionv1.IngressRule) string {
	if v.UseProtocolListenerName(rule.Protocol) ||
		v.isTCPUDPPortReuse && common.InLayer4Protocol(rule.Protocol) {
		return common.GetListenerNameWithProtocol("", rule.Protocol, rule.Port, 0)
	}
	return common.GetListenerName("", rule.Port)
}

// checkIngressMappingConflicts detects port overlaps between rules and portMappings or among portMappings.
func (v *aliyunValidater) checkIngressMappingConflicts(rules []networkextensionv1.IngressRule,
	mappings []networkextensionv1.IngressPortMapping) (bool, string) {
	for index, mapping := range mappings {
		start, end := common.GetIngressPortMappingRange(mapping)
		for ruleIndex, rule := range rules {
			if rule.Port >= start && rule.Port < end && !v.ProtocolsSharePort(mapping.Protocol, rule.Protocol) {
				return false, fmt.Sprintf(
					"spec.portMappings[%d] conflicts with spec.rules[%d] at port %d",
					index, ruleIndex, rule.Port)
			}
		}
		for otherIndex := index + 1; otherIndex < len(mappings); otherIndex++ {
			other := mappings[otherIndex]
			otherStart, otherEnd := common.GetIngressPortMappingRange(other)
			if start < otherEnd && otherStart < end && !v.ProtocolsSharePort(mapping.Protocol, other.Protocol) {
				return false, fmt.Sprintf(
					"spec.portMappings[%d] overlaps spec.portMappings[%d]", index, otherIndex)
			}
		}
	}
	return true, ""
}

// ProtocolsSharePort reports whether Aliyun permits both frontend protocols on one port.
func (v *aliyunValidater) ProtocolsSharePort(first, second string) bool {
	if albProtocolsSharePort(first, second) {
		return true
	}
	first, second = strings.ToUpper(first), strings.ToUpper(second)
	return v.isTCPUDPPortReuse && isNLBProtocol(first) && isNLBProtocol(second) &&
		(first == constant.ProtocolUDP) != (second == constant.ProtocolUDP)
}

func albProtocolsSharePort(first, second string) bool {
	first, second = strings.ToUpper(first), strings.ToUpper(second)
	return first == constant.ProtocolHTTPS && second == constant.ProtocolQUIC ||
		first == constant.ProtocolQUIC && second == constant.ProtocolHTTPS
}

// ValidatePodPortEntry accepts the declared port until its allocation width is known.
func (*aliyunValidater) ValidatePodPortEntry(_ *corev1.Pod, _ string, _ int, _ bool, _ string) error {
	return nil
}

// ValidatePodHostPortRange checks that the allocated backend range is contiguous.
func (*aliyunValidater) ValidatePodHostPortRange(pod *corev1.Pod, port, width int, protocol string, hostPort bool) error {
	if port < 1 || port > nlbMaxPort || width > nlbMaxPort-port+1 {
		return fmt.Errorf("backend port range starting at %d with length %d is out of range 1-%d",
			port, width, nlbMaxPort)
	}
	if !hostPort || width == 1 {
		return nil
	}
	for _, container := range pod.Spec.Containers {
		for _, base := range container.Ports {
			if int(base.ContainerPort) == port && common.PodHostPortMatches(base, protocol) {
				return validateHostPortSegment(container.Ports, base, width, protocol)
			}
		}
	}
	return fmt.Errorf("container port %d requires a matching positive HostPort for %s", port, protocol)
}

// validateHostPortSegment verifies consecutive HostPorts exist for each offset in a Pod port segment.
func validateHostPortSegment(ports []corev1.ContainerPort, base corev1.ContainerPort, width int, protocol string) error {
	if width > nlbMaxPort-int(base.HostPort)+1 {
		return fmt.Errorf("container port %d requires a valid HostPort for a segment of length %d",
			base.ContainerPort, width)
	}
	offsets := make(map[int32]bool, width)
	for _, port := range ports {
		offset := port.ContainerPort - base.ContainerPort
		if offset >= 0 && offset < int32(width) && common.PodHostPortMatches(port, protocol) &&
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

// UseProtocolListenerName gives co-located QUIC and HTTPS listeners distinct names.
func (*aliyunValidater) UseProtocolListenerName(protocol string) bool {
	return strings.EqualFold(protocol, constant.ProtocolQUIC)
}

// RequiresHostPort rejects zero HostPorts when resolving host-network backends.
func (*aliyunValidater) RequiresHostPort() bool { return true }

func validateListenerUptime(attr *networkextensionv1.IngressListenerAttribute, frontend string) error {
	if attr == nil {
		return nil
	}
	return validateUptimeURL(attr.UptimeCheck, frontend)
}

func validateUptimeURL(check *networkextensionv1.UptimeCheckConfig, frontend string) error {
	if !check.IsEnabled() || len(check.URLList) != 0 {
		return nil
	}
	protocol := check.Protocol
	if protocol == "" {
		protocol = (ProbeTargets{}).DefaultProbeProtocol(frontend)
	}
	if strings.EqualFold(protocol, constant.ProtocolHTTP) {
		return errors.New("url_list is required for Aliyun HTTP uptime checks")
	}
	return nil
}
