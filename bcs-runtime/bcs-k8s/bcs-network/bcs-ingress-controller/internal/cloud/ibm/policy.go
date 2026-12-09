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

// Package ibm validates and reconciles IBM VPC ALB listener forwarding policies and rules.
// It converts Ingress/Listener L7 routes into priority-ordered VPC policies and manages
// priority slot swaps, in-place rule updates, and TCP+SNI helper routing.
package ibm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/ibm/routeprotocol"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// IBM VPC listener policy actions and rule condition constants.
const (
	// actionForwardToPool routes HTTP/HTTPS requests to a backend pool.
	actionForwardToPool = vpcv1.LoadBalancerListenerPolicyActionForwardToPoolConst
	// actionForwardToListener routes TCP+SNI connections to an internal HTTPS helper listener.
	actionForwardToListener = vpcv1.LoadBalancerListenerPolicyActionForwardToListenerConst

	// ruleHostname matches the HTTP Host header in L7 forwarding rules.
	ruleHostname = vpcv1.LoadBalancerListenerPolicyRuleTypeHostnameConst
	// rulePath matches the HTTP request URL path in L7 forwarding rules.
	rulePath = vpcv1.LoadBalancerListenerPolicyRuleTypePathConst
	// ruleSNIHostname matches the TLS ClientHello SNI extension on TCP listeners.
	ruleSNIHostname = vpcv1.LoadBalancerListenerPolicyRuleTypeSniHostnameConst
	// ruleEquals matches exact string equality.
	ruleEquals = vpcv1.LoadBalancerListenerPolicyRuleConditionEqualsConst
	// ruleStartsWith matches URL path prefixes derived from trailing-* patterns.
	ruleStartsWith = vpcv1.LoadBalancerListenerPolicyRuleConditionStartsWithConst
	// ruleMatchesRegex matches Perl-compatible regular expressions on IBM VPC ALB.
	ruleMatchesRegex = vpcv1.LoadBalancerListenerPolicyRuleConditionMatchesRegexConst
)

// ruleTuple mirrors the comparable fields of an IBM LoadBalancerListenerPolicyRule
// so desired policy conditions can be diffed deterministically against live VPC state.
type ruleTuple struct {
	Type      string
	Condition string
	Value     string
	Field     string
}

// routeSpec describes one desired listener policy, its backend pool, and optional TCP+SNI helper routing.
// Standard HTTP/HTTPS listeners populate forward_to_pool routes; TCP+SNI listeners group child paths
// beneath parent forward_to_listener entries targeting HTTPS helper listeners.
type routeSpec struct {
	// name and poolName identify the deterministic IBM VPC policy and target pool.
	name     string
	poolName string
	// priority is the unique 1..10 evaluation order on the target VPC listener.
	priority int64
	// action and targetID specify either forward_to_pool or forward_to_listener.
	action      string
	targetID    string
	conditions  []ruleTuple
	targetGroup *networkextensionv1.ListenerTargetGroup
	want        poolWant
	// SNI fields (populated when parent is TCP+SNI):
	// rawDomain groups path routes under one parent policy; helperPort/helperCert/helperHost configure the HTTPS helper.
	rawDomain  string
	helperPort int
	helperCert *networkextensionv1.IngressListenerCertificate
	helperHost ruleTuple
	paths      []routeSpec
}

// validateRoutes validates every ListenerRule on a listener, assigns priorities, and groups TCP+SNI routes.
// Policy and pool names are derived deterministically via sha256(prefix/port/conditions/occurrence)
// so duplicate host/path entries receive unique names while preserving idempotent updates.
func validateRoutes(ln *networkextensionv1.Listener, prefix string) ([]routeSpec, error) {
	var routes []routeSpec
	used := map[[2]int64]bool{}
	occ := map[string]int{}
	sni := isSNI(ln)
	frontend := strings.ToLower(ln.Spec.Protocol)

	// Process each rule, track explicit priorities, and compute deterministic resource names.
	for _, rule := range ln.Spec.Rules {
		var prio int64
		var helperPort int
		attr := rule.ListenerAttribute
		if attr != nil {
			cp := *attr
			prio, cp.Priority = int64(cp.Priority), 0
			helperPort, cp.IBMSNIListenerPort = cp.IBMSNIListenerPort, 0
			attr = &cp
		}
		rt, err := validateSingleRoute(ln, rule, attr, helperPort, frontend, sni)
		if err != nil {
			return nil, err
		}
		portKey := int64(rt.helperPort)
		if prio < 0 || prio > constant.IBMMaxPoliciesPerListener || prio != 0 && used[[2]int64{portKey, prio}] {
			return nil, rejectedField("rules.listenerAttribute.priority",
				fmt.Sprintf("must be 0 or unique within 1-%d per listener", constant.IBMMaxPoliciesPerListener))
		}
		used[[2]int64{portKey, prio}] = true
		keyBytes, _ := json.Marshal(rt.conditions)
		idx := occ[string(keyBytes)]
		occ[string(keyBytes)] = idx + 1
		idKey := fmt.Sprintf("%s/%d/%s/%d", prefix, ln.Spec.Port, string(keyBytes), idx)
		rt.name = scopedName(prefix, "pol-"+idKey)
		rt.poolName = scopedName(prefix, "pool-"+idKey)
		rt.priority = prio
		routes = append(routes, rt)
	}
	if err := assignPriorities(routes, used); err != nil {
		return nil, err
	}
	// Group child L7 path routes under one parent forward_to_listener policy per SNI domain.
	if sni {
		if err := validateSNIGroups(routes); err != nil {
			return nil, err
		}
		routes = groupSNIRoutes(routes, prefix)
	}
	// IBM VPC enforces a hard ceiling of 10 policies on any single listener.
	if len(routes) > constant.IBMMaxPoliciesPerListener {
		return nil, rejectedField("rules", fmt.Sprintf("requires at most %d policies per listener",
			constant.IBMMaxPoliciesPerListener))
	}
	return routes, nil
}

// validateSingleRoute validates one ListenerRule, normalizes its pool configuration, and builds conditions.
// Returns a populated routeSpec with target pool configuration and compiled rule conditions.
func validateSingleRoute(ln *networkextensionv1.Listener, rule networkextensionv1.ListenerRule,
	attr *networkextensionv1.IngressListenerAttribute, helperPort int, frontend string, sni bool) (routeSpec, error) {
	if err := validateRouteBasics(rule, sni || frontend == protoHTTPS); err != nil {
		return routeSpec{}, err
	}
	if sni {
		if err := validateSNIRoute(ln, rule, helperPort); err != nil {
			return routeSpec{}, err
		}
		frontend = protoHTTPS
	}
	poolProto := resolveRoutePoolProto(frontend, attr, rule.TargetGroup)
	if poolProto != protoHTTP && poolProto != protoHTTPS {
		return routeSpec{}, rejectedField("rules.targetGroup.protocol", "must be HTTP or HTTPS")
	}
	want, err := buildRouteWant(attr, frontend, poolProto, helperPort, rule.Certificate, sni)
	if err != nil {
		return routeSpec{}, err
	}
	conds, helperHost, err := buildRouteConditions(rule, sni)
	if err != nil {
		return routeSpec{}, err
	}
	return routeSpec{
		action: actionForwardToPool, conditions: conds, targetGroup: rule.TargetGroup, want: want,
		rawDomain: rule.Domain, helperPort: helperPort, helperCert: rule.Certificate, helperHost: helperHost,
	}, nil
}

// validateRouteBasics checks host/path presence, character rules, certificate allowance, and backend targets.
// Literal domains forbid spaces, percents, slashes, and control characters; regex (~) domains are parsed later.
func validateRouteBasics(rule networkextensionv1.ListenerRule, allowCertificate bool) error {
	if rule.Domain == "" && rule.Path == "" ||
		!strings.HasPrefix(rule.Domain, "~") && strings.ContainsAny(rule.Domain, "% /\\\t\r\n") ||
		rule.RuleID != "" {
		return rejectedField("rules", "requires hostname or path and no ruleID")
	}
	if !allowCertificate && rule.Certificate != nil {
		return rejectedField("rules.certificate", "requires HTTPS or TCP+SNI")
	}
	return validateBackends(rule.TargetGroup, 65535)
}

// validateSNIRoute verifies TCP+SNI route constraints: targetGroup, non-glob domain, and helper port.
// Each SNI route requires an explicit backend targetGroup and a dedicated helperPort != parent listener port.
func validateSNIRoute(ln *networkextensionv1.Listener, rule networkextensionv1.ListenerRule, helperPort int) error {
	if rule.TargetGroup == nil {
		return rejectedField("rules.targetGroup", "requires a backend for each SNI route")
	}
	if rule.Domain == "" || !strings.HasPrefix(rule.Domain, "~") && strings.ContainsAny(rule.Domain, "*?") {
		return rejectedField("rules.domain", "requires a hostname without wildcards for SNI")
	}
	if helperPort < 1 || helperPort > 65535 || helperPort == ln.Spec.Port {
		return rejectedField("rules.listenerAttribute.ibmSniListenerPort",
			"requires an independent helper port within 1-65535")
	}
	return nil
}

// buildRouteWant parses listener attributes and TLS settings into the target poolWant state.
// Strips backendInsecure before generic parseListenerAttr because poolProto already reflects it.
func buildRouteWant(attr *networkextensionv1.IngressListenerAttribute, frontend, poolProto string,
	helperPort int, cert *networkextensionv1.IngressListenerCertificate, sni bool) (poolWant, error) {
	if attr != nil && attr.BackendInsecure {
		cp := *attr
		cp.BackendInsecure = false
		attr = &cp
	}
	want, err := parseListenerAttr(attr, protoHTTP, poolProto)
	if err != nil {
		return poolWant{}, err
	}
	want.frontend, want.protocol = frontend, poolProto
	if !sni {
		return want, nil
	}
	// Reuse parseHTTPS to validate the per-route server/mTLS certificate for the helper HTTPS listener.
	helperSpec := networkextensionv1.ListenerSpec{
		Port: helperPort, Protocol: protoHTTPS, Certificate: cert,
		TargetGroup: &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: poolProto},
	}
	return parseHTTPS(&helperSpec, want)
}

// buildRouteConditions converts rule Domain/Path into validated IBM policy conditions and SNI helper host rule.
// Each compiled condition must pass IBM's 128-byte UTF-8 and URL-unescape checks.
func buildRouteConditions(rule networkextensionv1.ListenerRule, sni bool) ([]ruleTuple, ruleTuple, error) {
	conds := routeConditions(rule.Domain, rule.Path)
	for _, c := range conds {
		if !validRouteValue(c) {
			return nil, ruleTuple{}, rejectedField("rules."+c.Type, "requires valid UTF-8 and at most 128 bytes")
		}
	}
	helperHost, err := validateRouteHost(rule.Domain, conds[0], sni)
	if err != nil {
		return nil, ruleTuple{}, err
	}
	return conds, helperHost, nil
}

// resolveRoutePoolProto chooses the backend pool protocol from listener protocol, backendInsecure, and targetGroup.
// Explicit targetGroupProtocol takes precedence over backendInsecure and parent listener protocol.
func resolveRoutePoolProto(frontend string, attr *networkextensionv1.IngressListenerAttribute,
	tg *networkextensionv1.ListenerTargetGroup) string {
	var explicit string
	if tg != nil {
		explicit = tg.TargetGroupProtocol
	}
	return strings.ToLower(routeprotocol.Resolve(frontend, explicit, attr))
}

// assignPriorities fills unspecified priorities in [1, IBMMaxPoliciesPerListener] without colliding per listener.
// For TCP+SNI routes, priority uniqueness is scoped by helperPort so independent helper listeners do not collide.
func assignPriorities(routes []routeSpec, used map[[2]int64]bool) error {
	for i := range routes {
		if routes[i].priority != 0 {
			continue
		}
		portKey := int64(routes[i].helperPort)
		next := int64(1)
		for used[[2]int64{portKey, next}] {
			next++
		}
		if next > constant.IBMMaxPoliciesPerListener {
			return rejectedField("rules", fmt.Sprintf("requires at most %d policies per listener",
				constant.IBMMaxPoliciesPerListener))
		}
		routes[i].priority = next
		used[[2]int64{portKey, next}] = true
	}
	return nil
}

// validateSNIGroups enforces consistent certificates per hostname and disjoint helper ports across certificate groups.
// Each distinct TLS certificate tuple maps 1-to-1 with an internal HTTPS helper listener port on the ALB.
func validateSNIGroups(routes []routeSpec) error {
	hosts, ports, groups := map[string]string{}, map[int]string{}, map[string]int{}
	for _, r := range routes {
		certBytes, _ := json.Marshal(r.helperCert)
		group := string(certBytes)
		if hosts[r.rawDomain] != "" && hosts[r.rawDomain] != group {
			return rejectedField("rules.certificate", "must match for the same SNI hostname")
		}
		hosts[r.rawDomain] = group
		if groups[group] != 0 && groups[group] != r.helperPort {
			return rejectedField("rules.listenerAttribute.ibmSniListenerPort", "must match for the same certificate")
		}
		if ports[r.helperPort] != "" && ports[r.helperPort] != group {
			return rejectedField("rules.listenerAttribute.ibmSniListenerPort", "must differ between certificate groups")
		}
		groups[group], ports[r.helperPort] = r.helperPort, group
	}
	return nil
}

// groupSNIRoutes aggregates TCP+SNI path routes by hostname under one forward_to_listener parent policy per domain.
// Parent policy priority is assigned sequentially from 1 per SNI hostname; child path policies retain rule priorities.
func groupSNIRoutes(routes []routeSpec, prefix string) []routeSpec {
	var grouped []routeSpec
	hosts := map[string]int{}
	for _, r := range routes {
		childPath := r
		childPath.conditions = append([]ruleTuple(nil), r.conditions...)
		// Replace the parent SNI host condition with the HTTP Host header regex (matching optional :port).
		childPath.conditions[0] = r.helperHost
		childPath.poolName = scopedName(prefix, fmt.Sprintf("sni-pool-%d-%s", r.helperPort, r.name))
		childPath.name = scopedName(prefix, fmt.Sprintf("sni-pol-%d-%s", r.helperPort, r.name))

		if at, ok := hosts[r.rawDomain]; ok {
			grouped[at].paths = append(grouped[at].paths, childPath)
			continue
		}
		hosts[r.rawDomain] = len(grouped)
		parent := routeSpec{
			name:       scopedName(prefix, fmt.Sprintf("sni-parent-%d-%s", r.helperPort, r.rawDomain)),
			priority:   int64(len(grouped) + 1),
			action:     actionForwardToListener,
			conditions: []ruleTuple{sniParentCondition(r)},
			helperPort: r.helperPort,
			helperCert: r.helperCert,
			want:       r.want,
			paths:      []routeSpec{childPath},
		}
		grouped = append(grouped, parent)
	}
	return grouped
}

// sniParentCondition converts the hostname rule of a route into a VPC sni_hostname rule for the TCP listener.
func sniParentCondition(r routeSpec) ruleTuple {
	c := r.conditions[0]
	c.Type = ruleSNIHostname
	return c
}

// routeConditions translates Kubernetes Domain/Path patterns into IBM ALB policy rule conditions.
// Leading '~' on domains becomes matches_regex; glob '*?' on domains translates to anchored regex;
// trailing '*' on paths becomes starts_with.
func routeConditions(domain, path string) []ruleTuple {
	var conditions []ruleTuple
	for _, rule := range []ruleTuple{{Type: ruleHostname, Value: domain}, {Type: rulePath, Value: path}} {
		if rule.Value == "" {
			continue
		}
		value := rule.Value
		rule.Condition = ruleEquals
		if rule.Type == ruleHostname && strings.HasPrefix(value, "~") {
			rule.Condition, rule.Value = ruleMatchesRegex, value[1:]
		} else if rule.Type == rulePath && len(value) > 1 && strings.HasSuffix(value, "*") {
			rule.Condition, rule.Value = ruleStartsWith, strings.TrimSuffix(value, "*")
		} else if rule.Type == ruleHostname && strings.ContainsAny(value, "*?") {
			rule.Condition = ruleMatchesRegex
			rule.Value = "^" + strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(value)) + "$"
		}
		conditions = append(conditions, rule)
	}
	return conditions
}

// validateRouteHost verifies regex hostnames and builds the helper Host header regex allowing optional :port.
// SNI regex domains must already include ^ and $ anchors so appending (:[0-9]+)?$ preserves full-host matching.
func validateRouteHost(domain string, host ruleTuple, sni bool) (ruleTuple, error) {
	var parsed *syntax.Regexp
	if strings.HasPrefix(domain, "~") {
		if host.Value == "" || strings.HasPrefix(host.Value, "~") {
			return ruleTuple{}, rejectedField("rules.domain", "requires a nonempty regex with one ~ prefix")
		}
		var err error
		parsed, err = syntax.Parse(host.Value, syntax.Perl)
		if err != nil {
			return ruleTuple{}, rejectedField("rules.domain", "invalid regex: "+err.Error())
		}
	}
	if !sni {
		return ruleTuple{}, nil
	}
	value := "^" + regexp.QuoteMeta(host.Value) + "(:[0-9]+)?$"
	if parsed != nil {
		if !strings.HasPrefix(host.Value, "^") || !strings.HasSuffix(host.Value, "$") {
			return ruleTuple{}, rejectedField("rules.domain", "SNI regex requires ^ and $ anchors")
		}
		value = "^(?:" + host.Value[1:len(host.Value)-1] + ")(:[0-9]+)?$"
	}
	helper := ruleTuple{Type: ruleHostname, Condition: ruleMatchesRegex, Value: value}
	if !validRouteValue(helper) {
		return ruleTuple{}, rejectedField("rules.domain", "SNI hostname regex exceeds 128 bytes")
	}
	return helper, nil
}

// validRouteValue verifies IBM's 128-byte limit, valid UTF-8, and valid path URL unescaping.
func validRouteValue(c ruleTuple) bool {
	value := c.Value
	var err error
	if c.Type == rulePath && (c.Condition == ruleEquals || c.Condition == ruleStartsWith) {
		value, err = url.PathUnescape(value)
	}
	return err == nil && len(c.Value) <= 128 && utf8.ValidString(c.Value) && utf8.ValidString(value)
}

// ruleTupleOf normalizes an IBM SDK policy rule struct into a comparable ruleTuple.
func ruleTupleOf(r vpcv1.LoadBalancerListenerPolicyRule) ruleTuple {
	return ruleTuple{
		Type: core.StringNilMapper(r.Type), Condition: core.StringNilMapper(r.Condition),
		Value: core.StringNilMapper(r.Value), Field: core.StringNilMapper(r.Field),
	}
}

// ruleMatches compares a live ruleTuple with the desired condition after IBM path unescaping.
func ruleMatches(actual, expected ruleTuple) bool {
	if expected.Type == rulePath && (expected.Condition == ruleEquals || expected.Condition == ruleStartsWith) {
		if v, err := url.PathUnescape(expected.Value); err == nil {
			expected.Value = v
		}
	}
	return actual == expected
}

// syncListenerPolicies reconciles desired policies before removing obsolete scoped policies.
// A route-only listener can rely on its existing policies for ownership across asynchronous retries.
func syncListenerPolicies(vpc *vpcv1.VpcV1, region, lbID, listenerID, prefix string, routes []routeSpec) error {
	livePolicies, err := listPolicies(vpc, region, lbID, listenerID)
	if err != nil {
		return err
	}
	desiredByName := make(map[string]routeSpec, len(routes))
	for _, r := range routes {
		desiredByName[r.name] = r
	}
	sorted := append([]routeSpec(nil), routes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].priority < sorted[j].priority })
	for _, rt := range sorted {
		if err := ensurePolicy(vpc, region, lbID, listenerID, prefix, rt, &livePolicies); err != nil {
			return err
		}
	}
	for _, lp := range livePolicies {
		name := core.StringNilMapper(lp.Name)
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if desired, keep := desiredByName[name]; keep && core.StringNilMapper(lp.Action) == desired.action {
			continue
		}
		if err := deletePolicy(vpc, region, lbID, listenerID, lp); err != nil {
			return err
		}
	}
	return nil
}

// ensurePolicy creates or updates a single listener policy, vacating conflicting priority slots first.
// Updates livePolicies in place so subsequent iterations see current slot ownership.
func ensurePolicy(vpc *vpcv1.VpcV1, region, lbID, listenerID, prefix string, rt routeSpec,
	livePolicies *[]vpcv1.LoadBalancerListenerPolicy) error {
	var match *vpcv1.LoadBalancerListenerPolicy
	var occupant *vpcv1.LoadBalancerListenerPolicy
	usedSlots := map[int64]bool{}
	// Scan existing policies to locate our policy by deterministic name and any occupant holding rt.priority.
	for i := range *livePolicies {
		p := &(*livePolicies)[i]
		usedSlots[*p.Priority] = true
		if *p.Name == rt.name {
			match = p
		} else if *p.Priority == rt.priority {
			occupant = p
		}
	}
	if match != nil {
		if core.StringNilMapper(match.Action) != rt.action {
			return fmt.Errorf("%w: listener %s priority %d policy %s has a different action",
				errConflict, listenerID, *match.Priority, *match.ID)
		}
		if err := checkStatus("policy", *match.ID, match.ProvisioningStatus); err != nil {
			return err
		}
		// Move the blocking occupant aside before shifting match into rt.priority.
		if *match.Priority != rt.priority && occupant != nil {
			if err := vacateSlot(vpc, region, lbID, listenerID, prefix, occupant, usedSlots, livePolicies); err != nil {
				return err
			}
		}
		if err := reconcileExistingPolicy(vpc, region, lbID, listenerID, *match, rt); err != nil {
			return err
		}
		*match.Priority = rt.priority
		return nil
	}
	// Vacate the desired priority slot before creating a new policy at rt.priority.
	if occupant != nil {
		if err := vacateSlot(vpc, region, lbID, listenerID, prefix, occupant, usedSlots, livePolicies); err != nil {
			return err
		}
	}
	created, err := createPolicy(vpc, region, lbID, listenerID, rt)
	if err != nil {
		return err
	}
	// Track the newly created policy so subsequent routes in the same loop know its slot is taken.
	created.Name, created.Priority = core.StringPtr(rt.name), core.Int64Ptr(rt.priority)
	*livePolicies = append(*livePolicies, *created)
	return nil
}

// vacateSlot moves an occupying policy to a free priority slot (or deletes it when all 10 slots are full).
// IBM VPC rejects duplicate priorities on a listener even momentarily, so swaps must vacate or delete first.
func vacateSlot(vpc *vpcv1.VpcV1, region, lbID, listenerID, prefix string, occupant *vpcv1.LoadBalancerListenerPolicy,
	usedSlots map[int64]bool, livePolicies *[]vpcv1.LoadBalancerListenerPolicy) error {
	if !strings.HasPrefix(*occupant.Name, prefix) {
		return fmt.Errorf("%w: listener %s priority %d occupied by unmanaged policy %s",
			errConflict, listenerID, *occupant.Priority, *occupant.ID)
	}
	if err := checkStatus("policy", *occupant.ID, occupant.ProvisioningStatus); err != nil {
		return err
	}
	// Prefer a temporary unused slot so the existing policy avoids delete-and-recreate churn.
	for slot := int64(1); slot <= constant.IBMMaxPoliciesPerListener; slot++ {
		if !usedSlots[slot] {
			if err := patchPolicy(vpc, region, lbID, listenerID, *occupant.ID,
				map[string]interface{}{"priority": slot}); err != nil {
				return err
			}
			delete(usedSlots, *occupant.Priority)
			usedSlots[slot] = true
			*occupant.Priority = slot
			return nil
		}
	}
	// In a full listener, release the slot only while another scoped policy can establish ownership.
	otherOwned := false
	for _, p := range *livePolicies {
		if *p.ID != *occupant.ID && strings.HasPrefix(*p.Name, prefix) {
			otherOwned = true
			break
		}
	}
	if !otherOwned {
		return fmt.Errorf("%w: listener %s priority %d is the only managed policy and has no free slot",
			errConflict, listenerID, *occupant.Priority)
	}
	if err := deletePolicy(vpc, region, lbID, listenerID, *occupant); err != nil {
		return err
	}
	delete(usedSlots, *occupant.Priority)
	var remaining []vpcv1.LoadBalancerListenerPolicy
	for _, p := range *livePolicies {
		if *p.ID != *occupant.ID {
			remaining = append(remaining, p)
		}
	}
	*livePolicies = remaining
	return nil
}

// reconcileExistingPolicy patches priority/target mismatches on a policy and syncs its child rules.
// Policy action cannot be changed via PATCH; any change to forwarding target ID updates the union target field.
func reconcileExistingPolicy(vpc *vpcv1.VpcV1, region, lbID, listenerID string,
	live vpcv1.LoadBalancerListenerPolicy, rt routeSpec) error {
	patch := map[string]interface{}{}
	if *live.Priority != rt.priority {
		patch["priority"] = rt.priority
	}
	if policyTargetID(live) != rt.targetID {
		patch["target"] = map[string]interface{}{"id": rt.targetID}
	}
	if len(patch) > 0 {
		if err := patchPolicy(vpc, region, lbID, listenerID, *live.ID, patch); err != nil {
			return err
		}
	}
	return syncPolicyRules(vpc, region, lbID, listenerID, *live.ID, rt.conditions)
}

// policyTargetID safely reads the target ID from a LoadBalancerListenerPolicy union field.
// Returns an empty string if the policy has no target reference populated.
func policyTargetID(p vpcv1.LoadBalancerListenerPolicy) string {
	if t, ok := p.Target.(*vpcv1.LoadBalancerListenerPolicyTarget); ok && t != nil {
		return core.StringNilMapper(t.ID)
	}
	return ""
}

// policyTargetPrototype constructs either a listener identity (SNI) or pool identity (standard L7) target.
func policyTargetPrototype(action, targetID string) vpcv1.LoadBalancerListenerPolicyTargetPrototypeIntf {
	if action == actionForwardToListener {
		return &vpcv1.LoadBalancerListenerPolicyTargetPrototypeLoadBalancerListenerIdentity{ID: core.StringPtr(targetID)}
	}
	return &vpcv1.LoadBalancerListenerPolicyTargetPrototypeLoadBalancerPoolIdentity{ID: core.StringPtr(targetID)}
}

// policyRulePrototypes translates ruleTuples into IBM SDK policy rule prototypes for policy creation.
// Optional Field (header/query key) is omitted when empty to satisfy VPC schema validation.
func policyRulePrototypes(conds []ruleTuple) []vpcv1.LoadBalancerListenerPolicyRulePrototype {
	rules := make([]vpcv1.LoadBalancerListenerPolicyRulePrototype, 0, len(conds))
	for _, c := range conds {
		rule := vpcv1.LoadBalancerListenerPolicyRulePrototype{
			Type: core.StringPtr(c.Type), Condition: core.StringPtr(c.Condition), Value: core.StringPtr(c.Value),
		}
		if c.Field != "" {
			rule.Field = core.StringPtr(c.Field)
		}
		rules = append(rules, rule)
	}
	return rules
}

// toPolicyPrototypes converts sorted routeSpecs into inline prototypes attached during listener creation.
// Sorting by priority keeps initial creation order predictable in SDK logs and tests.
func toPolicyPrototypes(routes []routeSpec) []vpcv1.LoadBalancerListenerPolicyPrototype {
	sorted := append([]routeSpec(nil), routes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].priority < sorted[j].priority })
	out := make([]vpcv1.LoadBalancerListenerPolicyPrototype, 0, len(sorted))
	for _, rt := range sorted {
		out = append(out, vpcv1.LoadBalancerListenerPolicyPrototype{
			Name:     core.StringPtr(rt.name),
			Action:   core.StringPtr(rt.action),
			Priority: core.Int64Ptr(rt.priority),
			Target:   policyTargetPrototype(rt.action, rt.targetID),
			Rules:    policyRulePrototypes(rt.conditions),
		})
	}
	return out
}

// createPolicy creates a listener policy via IBM VPC API and verifies its provisioning status.
func createPolicy(vpc *vpcv1.VpcV1, region, lbID, listenerID string, rt routeSpec) (*vpcv1.LoadBalancerListenerPolicy, error) {
	opts := vpc.NewCreateLoadBalancerListenerPolicyOptions(lbID, listenerID, rt.action, rt.priority).SetName(rt.name)
	opts.Target = policyTargetPrototype(rt.action, rt.targetID)
	opts.Rules = policyRulePrototypes(rt.conditions)
	var created *vpcv1.LoadBalancerListenerPolicy
	target := "lb/" + lbID + "/listeners/" + listenerID + "/policies"
	_, err := callWrite(vpc, opCreatePolicy, region, lbID, target, func() (*core.DetailedResponse, error) {
		var resp *core.DetailedResponse
		var sdkErr error
		created, resp, sdkErr = vpc.CreateLoadBalancerListenerPolicyWithContext(context.Background(), opts)
		return resp, sdkErr
	})
	if err != nil {
		return nil, err
	}
	if created == nil || core.StringNilMapper(created.ID) == "" {
		return nil, fmt.Errorf("%w: listener %s policy CREATE response has no ID", errRead, listenerID)
	}
	return created, checkStatus("policy", *created.ID, created.ProvisioningStatus)
}

// patchPolicy sends a JSON Merge Patch update to an existing listener policy.
func patchPolicy(vpc *vpcv1.VpcV1, region, lbID, listenerID, policyID string, patch map[string]interface{}) error {
	target := "lb/" + lbID + "/listeners/" + listenerID + "/policies/" + policyID
	var updated *vpcv1.LoadBalancerListenerPolicy
	_, err := callWrite(vpc, opUpdatePolicy, region, lbID, target, func() (*core.DetailedResponse, error) {
		var resp *core.DetailedResponse
		var sdkErr error
		updated, resp, sdkErr = vpc.UpdateLoadBalancerListenerPolicyWithContext(context.Background(),
			vpc.NewUpdateLoadBalancerListenerPolicyOptions(lbID, listenerID, policyID, patch))
		return resp, sdkErr
	})
	if err != nil {
		return err
	}
	if updated != nil {
		return checkStatus("policy", policyID, updated.ProvisioningStatus)
	}
	return nil
}

// deletePolicy deletes a listener policy and tolerates 404 responses when already absent.
func deletePolicy(vpc *vpcv1.VpcV1, region, lbID, listenerID string, policy vpcv1.LoadBalancerListenerPolicy) error {
	policyID := *policy.ID
	target := "lb/" + lbID + "/listeners/" + listenerID + "/policies/" + policyID
	return deleteResource(vpc, opDeletePolicy, region, lbID, target, policy.ProvisioningStatus, func() (*core.DetailedResponse, error) {
		return vpc.DeleteLoadBalancerListenerPolicyWithContext(context.Background(),
			vpc.NewDeleteLoadBalancerListenerPolicyOptions(lbID, listenerID, policyID))
	})
}

// syncPolicyRules reconciles a policy's rules in place to match desired conditions and deletes extra rules.
func syncPolicyRules(vpc *vpcv1.VpcV1, region, lbID, listenerID, policyID string, desired []ruleTuple) error {
	live, err := listRules(vpc, region, lbID, listenerID, policyID)
	if err != nil {
		return err
	}
	used := make([]bool, len(live))
	// Ensure every desired rule condition exists and matches; reuse same-Type slots via in-place PATCH.
	for _, want := range desired {
		matchedIdx := findMatchingRuleIdx(live, used, want)
		if matchedIdx >= 0 {
			used[matchedIdx] = true
			if err := checkStatus("rule", *live[matchedIdx].ID, live[matchedIdx].ProvisioningStatus); err != nil {
				return err
			}
			if !ruleMatches(ruleTupleOf(live[matchedIdx]), want) {
				if err := updateRule(vpc, region, lbID, listenerID, policyID, *live[matchedIdx].ID, want); err != nil {
					return err
				}
			}
			continue
		}
		if err := createRule(vpc, region, lbID, listenerID, policyID, want); err != nil {
			return err
		}
	}
	// Delete any stale live rules not matched by desired conditions.
	for i, r := range live {
		if used[i] {
			continue
		}
		target := "lb/" + lbID + "/listeners/" + listenerID + "/policies/" + policyID + "/rules/" + *r.ID
		if err := deleteResource(vpc, opDeleteRule, region, lbID, target, r.ProvisioningStatus, func() (*core.DetailedResponse, error) {
			return vpc.DeleteLoadBalancerListenerPolicyRuleWithContext(context.Background(),
				vpc.NewDeleteLoadBalancerListenerPolicyRuleOptions(lbID, listenerID, policyID, *r.ID))
		}); err != nil {
			return err
		}
	}
	return nil
}

// findMatchingRuleIdx finds an exact rule match or an unused rule of the same Type/Field for in-place patching.
func findMatchingRuleIdx(live []vpcv1.LoadBalancerListenerPolicyRule, used []bool, want ruleTuple) int {
	for i, r := range live {
		if !used[i] && ruleMatches(ruleTupleOf(r), want) {
			return i
		}
	}
	for i, r := range live {
		if !used[i] && *r.Type == want.Type && core.StringNilMapper(r.Field) == want.Field {
			return i
		}
	}
	return -1
}

// createRule creates one policy rule under the given listener policy.
func createRule(vpc *vpcv1.VpcV1, region, lbID, listenerID, policyID string, want ruleTuple) error {
	opts := vpc.NewCreateLoadBalancerListenerPolicyRuleOptions(lbID, listenerID, policyID, want.Condition, want.Type, want.Value)
	if want.Field != "" {
		opts.SetField(want.Field)
	}
	target := "lb/" + lbID + "/listeners/" + listenerID + "/policies/" + policyID + "/rules"
	var created *vpcv1.LoadBalancerListenerPolicyRule
	_, err := callWrite(vpc, opCreateRule, region, lbID, target, func() (*core.DetailedResponse, error) {
		rule, resp, sdkErr := vpc.CreateLoadBalancerListenerPolicyRuleWithContext(context.Background(), opts)
		created = rule
		return resp, sdkErr
	})
	if err != nil {
		return err
	}
	if created == nil || core.StringNilMapper(created.ID) == "" {
		return fmt.Errorf("%w: policy %s rule CREATE response has no ID", errRead, policyID)
	}
	return checkStatus("rule", *created.ID, created.ProvisioningStatus)
}

// updateRule updates an existing policy rule condition and value in place.
func updateRule(vpc *vpcv1.VpcV1, region, lbID, listenerID, policyID, ruleID string, want ruleTuple) error {
	patch := map[string]interface{}{"condition": want.Condition, "value": want.Value}
	target := "lb/" + lbID + "/listeners/" + listenerID + "/policies/" + policyID + "/rules/" + ruleID
	var updated *vpcv1.LoadBalancerListenerPolicyRule
	_, err := callWrite(vpc, opUpdateRule, region, lbID, target, func() (*core.DetailedResponse, error) {
		rule, resp, sdkErr := vpc.UpdateLoadBalancerListenerPolicyRuleWithContext(context.Background(),
			vpc.NewUpdateLoadBalancerListenerPolicyRuleOptions(lbID, listenerID, policyID, ruleID, patch))
		updated = rule
		return resp, sdkErr
	})
	if err != nil {
		return err
	}
	if updated == nil {
		return fmt.Errorf("%w: rule %s UPDATE response is empty", errRead, ruleID)
	}
	return checkStatus("rule", ruleID, updated.ProvisioningStatus)
}
