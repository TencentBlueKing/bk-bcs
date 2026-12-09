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

// Package ibm validates listener attributes, health monitors, TLS certs, and session persistence,
// and reconciles IBM VPC ALB backend pools and pool members deterministically.
package ibm

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// Protocol, TLS mode, load-balancing policy, and default health check constants for IBM VPC pools.
const (
	// protoTCP, protoHTTP, and protoHTTPS name supported IBM ALB listener and pool protocols.
	protoTCP   = networkextensionv1.ProtocolTCP
	protoHTTP  = networkextensionv1.ProtocolHTTP
	protoHTTPS = networkextensionv1.ProtocolHTTPS

	// tlsModeMutual and tlsModeUnidirectional represent Kubernetes TLS mode values for HTTPS listeners.
	tlsModeMutual         = "MUTUAL"
	tlsModeUnidirectional = "UNIDIRECTIONAL"

	// lbPolicyWRR and lbPolicyLeastConn map Kubernetes lbPolicy values to IBM pool algorithms.
	lbPolicyWRR       = "WRR"
	lbPolicyLeastConn = "LEAST_CONN"

	// defaultHealthCode and hcDelay/hcRetries/hcTimeout define default probe intervals matching IBM ALB defaults.
	defaultHealthCode             = "200"
	hcDelay, hcRetries, hcTimeout = 5, 2, 2
)

// poolWant captures normalized listener, pool, health check, TLS, and session persistence settings.
// Used both to build create/update payloads and to detect configuration drift against live VPC pools.
type poolWant struct {
	// sni indicates TCP+SNI termination, forcing the parent listener protocol to TCP.
	sni bool
	// protocol is the normalized pool protocol (tcp, http, or https).
	protocol string
	// healthProtocol, healthPath, healthMethod, and healthCodes define the pool health monitor probe.
	healthProtocol, healthPath string
	healthMethod               string
	healthCodes                []string
	// frontend, certificate, mode, and ca specify frontend listener protocol and TLS CRNs.
	frontend, certificate string
	mode, ca              string
	// alg is the IBM pool algorithm (round_robin or least_connections).
	alg string
	// persistence and cookieName capture IBM session persistence configuration.
	persistence *string
	cookieName  *string
	// delay, retries, timeout, and port store health check timing and optional override port.
	delay, retries, timeout, port int64
}

// listenerProtocol returns the frontend VPC listener protocol, forcing TCP when SNI is active.
func (w poolWant) listenerProtocol() string {
	if w.sni {
		return protoTCP
	}
	if w.frontend != "" {
		return w.frontend
	}
	return w.protocol
}

// defaultHTTP reports whether HTTP health check method and status codes match IBM's default (GET 200).
func (w poolWant) defaultHTTP() bool {
	return w.healthMethod == "get" && strings.Join(w.healthCodes, ",") == defaultHealthCode
}

// findPoolByName finds a live VPC pool matching name, or returns nil when absent.
func findPoolByName(pools []vpcv1.LoadBalancerPool, name string) *vpcv1.LoadBalancerPool {
	for i := range pools {
		if core.StringNilMapper(pools[i].Name) == name {
			return &pools[i]
		}
	}
	return nil
}

// ensurePool creates or reconciles a named IBM VPC pool and its backend members, returning its pool ID.
// Default pools cannot change protocol in place (canChangeProto=false), whereas route pools may switch
// between HTTP and HTTPS when backendInsecure or targetGroupProtocol changes.
func ensurePool(vpc *vpcv1.VpcV1, region, lbID, name string, want poolWant,
	tg *networkextensionv1.ListenerTargetGroup, canChangeProto bool) (string, error) {
	pools, err := listPools(vpc, region, lbID)
	if err != nil {
		return "", err
	}
	backends := desiredBackends(want, tg)
	pl := findPoolByName(pools, name)
	if pl == nil {
		return createPool(vpc, region, lbID, name, want, backends)
	}
	id := core.StringNilMapper(pl.ID)
	proto := core.StringNilMapper(pl.Protocol)
	if proto != want.protocol && !canChangeProto {
		return "", fmt.Errorf("%w: pool %s has protocol %q, want %s", errConflict, id, proto, want.protocol)
	}
	// Do not modify pools or members while an earlier pool write is still pending.
	if err := checkStatus("pool", id, pl.ProvisioningStatus); err != nil {
		return "", err
	}
	if proto != want.protocol || !want.matches(*pl) {
		if err := updatePool(vpc, region, lbID, *pl, want); err != nil {
			return "", err
		}
	}
	if err := syncPoolMembers(vpc, region, lbID, id, want, backends); err != nil {
		return "", err
	}
	return id, nil
}

// desiredBackends filters zero-weight backends under least_connections, which IBM rejects as weighted zero members.
func desiredBackends(want poolWant, tg *networkextensionv1.ListenerTargetGroup) []networkextensionv1.ListenerBackend {
	if tg == nil {
		return nil
	}
	if want.alg != vpcv1.LoadBalancerPoolAlgorithmLeastConnectionsConst {
		return tg.Backends
	}
	out := make([]networkextensionv1.ListenerBackend, 0, len(tg.Backends))
	for _, b := range tg.Backends {
		if b.Weight != 0 {
			out = append(out, b)
		}
	}
	return out
}

// buildPoolMonitor constructs an IBM health monitor creation prototype from poolWant.
// Non-default HTTP method and status code matchers are omitted for TCP monitors and default GET-200 HTTP probes.
func buildPoolMonitor(want poolWant) *vpcv1.LoadBalancerPoolHealthMonitorPrototype {
	hm := &vpcv1.LoadBalancerPoolHealthMonitorPrototype{
		Delay: core.Int64Ptr(want.delay), MaxRetries: core.Int64Ptr(want.retries),
		Timeout: core.Int64Ptr(want.timeout), Type: core.StringPtr(want.healthProtocol),
	}
	// Attach URLPath and custom method/codes only for HTTP/HTTPS health monitors.
	if want.healthProtocol != protoTCP {
		hm.URLPath = core.StringPtr(want.healthPath)
		if !want.defaultHTTP() {
			hm.Request = &vpcv1.LoadBalancerPoolHealthMonitorTypeHttphttpsRequestPrototype{Method: core.StringPtr(want.healthMethod)}
			hm.Response = &vpcv1.LoadBalancerPoolHealthMonitorTypeHttphttpsResponsePrototype{Codes: want.healthCodes}
		}
	}
	if want.port != 0 {
		hm.Port = core.Int64Ptr(want.port)
	}
	return hm
}

// createPool provisions a new IBM VPC load balancer pool along with its initial members and persistence.
// Member weights are included only for weighted algorithms because IBM omits weight under least_connections.
func createPool(vpc *vpcv1.VpcV1, region, lbID, name string, want poolWant,
	backends []networkextensionv1.ListenerBackend) (string, error) {
	opts := vpc.NewCreateLoadBalancerPoolOptions(lbID, want.alg, buildPoolMonitor(want), want.protocol).SetName(name)
	weighted := want.alg == vpcv1.LoadBalancerPoolAlgorithmWeightedRoundRobinConst
	uniqueBackends, _ := dedupeBackends(backends)
	for _, b := range uniqueBackends {
		target, err := buildMemberTarget(vpc, b.IP)
		if err != nil {
			return "", err
		}
		m := vpcv1.LoadBalancerPoolMemberPrototype{Port: core.Int64Ptr(int64(b.Port)), Target: target}
		if weighted {
			m.Weight = core.Int64Ptr(int64(b.Weight))
		}
		opts.Members = append(opts.Members, m)
	}
	if core.StringNilMapper(want.persistence) != "" {
		opts.SetSessionPersistence(&vpcv1.LoadBalancerPoolSessionPersistencePrototype{
			Type: want.persistence, CookieName: want.cookieName,
		})
	}
	var created *vpcv1.LoadBalancerPool
	_, err := callWrite(vpc, opCreatePool, region, lbID, "lb/"+lbID+"/pools", func() (*core.DetailedResponse, error) {
		var resp *core.DetailedResponse
		var sdkErr error
		created, resp, sdkErr = vpc.CreateLoadBalancerPoolWithContext(context.Background(), opts)
		return resp, sdkErr
	})
	if err != nil {
		return "", err
	}
	if created == nil || core.StringNilMapper(created.ID) == "" {
		return "", fmt.Errorf("%w: pool CREATE response has no ID", errRead)
	}
	if err := checkStatus("pool", *created.ID, created.ProvisioningStatus); err != nil {
		return "", err
	}
	return *created.ID, nil
}

// updatePool patches algorithm, health monitor, protocol, and session persistence on an existing pool.
// Delegates RFC 7396 merge patch construction to buildPoolPatch before invoking the VPC update API.
func updatePool(vpc *vpcv1.VpcV1, region, lbID string, pl vpcv1.LoadBalancerPool, want poolWant) error {
	id := core.StringNilMapper(pl.ID)
	patch, err := buildPoolPatch(vpc, pl, want)
	if err != nil {
		return err
	}
	var updated *vpcv1.LoadBalancerPool
	_, err = callWrite(vpc, opUpdatePool, region, lbID, "lb/"+lbID+"/pools/"+id, func() (*core.DetailedResponse, error) {
		var resp *core.DetailedResponse
		var sdkErr error
		updated, resp, sdkErr = vpc.UpdateLoadBalancerPoolWithContext(context.Background(),
			vpc.NewUpdateLoadBalancerPoolOptions(lbID, id, patch))
		return resp, sdkErr
	})
	if err != nil {
		return err
	}
	if updated != nil {
		return checkStatus("pool", id, updated.ProvisioningStatus)
	}
	return nil
}

// buildPoolPatch builds an RFC 7396 JSON Merge Patch so cleared optional fields (like URLPath on TCP
// probes, port=0, or cookie_name when leaving app_cookie) are sent as explicit nulls rather than omitted.
func buildPoolPatch(vpc *vpcv1.VpcV1, pl vpcv1.LoadBalancerPool, want poolWant) (map[string]interface{}, error) {
	hm, err := vpc.NewLoadBalancerPoolHealthMonitorPatch(want.delay, want.retries, want.timeout, want.healthProtocol)
	if err != nil {
		return nil, fmt.Errorf("%w: build health monitor patch: %v", errWrite, err)
	}
	if want.healthProtocol != protoTCP {
		hm.URLPath = core.StringPtr(want.healthPath)
		current, _ := pl.HealthMonitor.(*vpcv1.LoadBalancerPoolHealthMonitor)
		defaults := poolWant{healthMethod: "get", healthCodes: []string{defaultHealthCode}}
		if !want.defaultHTTP() || current == nil || !defaults.matchesHTTP(current) {
			hm.Request = &vpcv1.LoadBalancerPoolHealthMonitorTypeHttphttpsRequestPatch{Method: core.StringPtr(want.healthMethod)}
			hm.Response = &vpcv1.LoadBalancerPoolHealthMonitorTypeHttphttpsResponsePatch{Codes: want.healthCodes}
		}
	}
	if want.port != 0 {
		hm.Port = core.Int64Ptr(want.port)
	}
	patch, err := (&vpcv1.LoadBalancerPoolPatch{Algorithm: core.StringPtr(want.alg), HealthMonitor: hm}).AsPatch()
	if err != nil {
		return nil, fmt.Errorf("%w: serialize pool patch: %v", errWrite, err)
	}
	if want.persistence != nil {
		patch["session_persistence"] = nil
		if *want.persistence != "" {
			sp := map[string]interface{}{"type": *want.persistence}
			// Explicit null clears any prior cookie_name when switching away from app_cookie.
			if *want.persistence != vpcv1.LoadBalancerPoolSessionPersistenceTypeAppCookieConst || want.cookieName != nil {
				sp["cookie_name"] = want.cookieName
			}
			patch["session_persistence"] = sp
		}
	}
	hmPatch, ok := patch["health_monitor"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%w: missing health_monitor object in pool patch", errWrite)
	}
	// Clear HTTP-specific probe subfields when switching the health monitor type back to TCP.
	if want.healthProtocol == protoTCP {
		hmPatch["url_path"] = nil
		hmPatch["request"] = nil
		hmPatch["response"] = nil
	}
	if want.port == 0 {
		hmPatch["port"] = nil
	}
	if core.StringNilMapper(pl.Protocol) != want.protocol {
		patch["protocol"] = want.protocol
	}
	return patch, nil
}

// matches reports whether the live IBM pool matches desired algorithm, health monitor, and persistence.
// Persistence comparison ignores fields when w.persistence is nil and compares cookieName only for app_cookie.
// Health check comparison delegates HTTP/HTTPS request method and normalized status code checks to matchesHTTP.
func (w poolWant) matches(pl vpcv1.LoadBalancerPool) bool {
	hm, _ := pl.HealthMonitor.(*vpcv1.LoadBalancerPoolHealthMonitor)
	persistence, cookieName := "", ""
	if pl.SessionPersistence != nil {
		persistence = core.StringNilMapper(pl.SessionPersistence.Type)
		cookieName = core.StringNilMapper(pl.SessionPersistence.CookieName)
	}
	return (w.persistence == nil || *w.persistence == persistence) &&
		(persistence != vpcv1.LoadBalancerPoolSessionPersistenceTypeAppCookieConst || w.cookieName == nil ||
			*w.cookieName == cookieName) &&
		hm != nil && core.StringNilMapper(pl.Algorithm) == w.alg && core.StringNilMapper(hm.Type) == w.healthProtocol &&
		(w.healthProtocol == protoTCP || (core.StringNilMapper(hm.URLPath) == w.healthPath && w.matchesHTTP(hm))) &&
		i64(hm.Delay) == w.delay && i64(hm.MaxRetries) == w.retries && i64(hm.Timeout) == w.timeout &&
		i64(hm.Port) == w.port
}

// matchesHTTP compares live HTTP/HTTPS health check request method and status codes with normalized expectations.
// Live responses omit Request/Response when using IBM defaults ("get", "200"), so nil fields default accordingly.
func (w poolWant) matchesHTTP(hm *vpcv1.LoadBalancerPoolHealthMonitor) bool {
	method, codes := "get", defaultHealthCode
	if hm.Request != nil && hm.Request.Method != nil {
		method = *hm.Request.Method
	}
	if hm.Response != nil && len(hm.Response.Codes) != 0 {
		codes = strings.Join(hm.Response.Codes, ",")
	}
	actual, err := normalizeHealthCodes(codes)
	return err == nil && method == w.healthMethod && strings.Join(actual, ",") == strings.Join(w.healthCodes, ",")
}

// memberTarget extracts backend IP address and port from a LoadBalancerPoolMember response.
func memberTarget(m vpcv1.LoadBalancerPoolMember) (ip string, port int64) {
	if m.Port != nil {
		port = *m.Port
	}
	if t, _ := m.Target.(*vpcv1.LoadBalancerPoolMemberTarget); t != nil {
		ip = core.StringNilMapper(t.Address)
	}
	return ip, port
}

// memberKey formats a pool member lookup key as ip:port.
func memberKey(ip string, port int) string {
	return fmt.Sprintf("%s:%d", ip, port)
}

// dedupeBackends deduplicates desired backends by ip:port while preserving first-seen order.
func dedupeBackends(backends []networkextensionv1.ListenerBackend) ([]networkextensionv1.ListenerBackend,
	map[string]networkextensionv1.ListenerBackend) {
	desired := make(map[string]networkextensionv1.ListenerBackend, len(backends))
	unique := make([]networkextensionv1.ListenerBackend, 0, len(backends))
	for _, b := range backends {
		key := memberKey(b.IP, int(b.Port))
		if _, seen := desired[key]; seen {
			continue
		}
		desired[key] = b
		unique = append(unique, b)
	}
	return unique, desired
}

// isValidMember reports whether a live pool member has a non-empty ID, target IP, and valid port.
func isValidMember(id, ip string, port int64) bool {
	return id != "" && ip != "" && port > 0 && port <= 65535
}

// partitionMembers splits live members into reusable endpoints keyed by ip:port and IDs to delete.
// Duplicate, failed, or undesired live members are marked as extras for deletion.
func partitionMembers(members []vpcv1.LoadBalancerPoolMember,
	desired map[string]networkextensionv1.ListenerBackend) (
	map[string]vpcv1.LoadBalancerPoolMember, []vpcv1.LoadBalancerPoolMember, error) {
	liveByKey := make(map[string]vpcv1.LoadBalancerPoolMember, len(members))
	var extras []vpcv1.LoadBalancerPoolMember
	for _, m := range members {
		id := core.StringNilMapper(m.ID)
		ip, port := memberTarget(m)
		if !isValidMember(id, ip, port) {
			return nil, nil, fmt.Errorf("%w: member has incomplete identity or target", errRead)
		}
		key := memberKey(ip, int(port))
		if _, ok := desired[key]; !ok || core.StringNilMapper(m.ProvisioningStatus) == statusFailed {
			extras = append(extras, m)
			continue
		}
		if _, dup := liveByKey[key]; dup {
			extras = append(extras, m)
			continue
		}
		// Reject mutation if any retained member is still transitioning asynchronously.
		if err := checkStatus("member", id, m.ProvisioningStatus); err != nil {
			return nil, nil, err
		}
		liveByKey[key] = m
	}
	return liveByKey, extras, nil
}

// syncPoolMembers deletes removed or failed pool members and creates or updates desired members in place.
// Extra or failed members are removed before additions so endpoint replacement stays idempotent.
func syncPoolMembers(vpc *vpcv1.VpcV1, region, lbID, poolID string, want poolWant,
	backends []networkextensionv1.ListenerBackend) error {
	members, err := listMembers(vpc, region, lbID, poolID)
	if err != nil {
		return err
	}
	uniqueBackends, desired := dedupeBackends(backends)
	liveByKey, extras, err := partitionMembers(members, desired)
	if err != nil {
		return err
	}
	for _, member := range extras {
		id := *member.ID
		target := "lb/" + lbID + "/pools/" + poolID + "/members/" + id
		if err := deleteResource(vpc, opDeleteMember, region, lbID, target, member.ProvisioningStatus,
			func() (*core.DetailedResponse, error) {
				return vpc.DeleteLoadBalancerPoolMemberWithContext(context.Background(),
					vpc.NewDeleteLoadBalancerPoolMemberOptions(lbID, poolID, id))
			}); err != nil {
			return err
		}
	}
	weighted := want.alg == vpcv1.LoadBalancerPoolAlgorithmWeightedRoundRobinConst
	for _, b := range uniqueBackends {
		live, exists := liveByKey[memberKey(b.IP, int(b.Port))]
		if !exists {
			_, err = createMember(vpc, region, lbID, poolID, b, weighted)
		} else if weighted && i64(live.Weight) != int64(b.Weight) {
			err = updateMemberWeight(vpc, region, lbID, poolID, *live.ID, int64(b.Weight))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// buildMemberTarget validates an IPv4 backend address and constructs the IBM VPC member target prototype.
func buildMemberTarget(vpc *vpcv1.VpcV1, ipStr string) (*vpcv1.LoadBalancerPoolMemberTargetPrototypeIP, error) {
	if ip := net.ParseIP(ipStr); ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("%w: invalid member IPv4 address %q", errWrite, ipStr)
	}
	return vpc.NewLoadBalancerPoolMemberTargetPrototypeIP(ipStr)
}

// createMember adds one backend endpoint member to an IBM VPC load balancer pool.
// Weight is set only when the pool algorithm uses per-member weights (weighted_round_robin).
func createMember(vpc *vpcv1.VpcV1, region, lbID, poolID string, b networkextensionv1.ListenerBackend,
	weighted bool) (*vpcv1.LoadBalancerPoolMember, error) {
	target, err := buildMemberTarget(vpc, b.IP)
	if err != nil {
		return nil, err
	}
	opts := vpc.NewCreateLoadBalancerPoolMemberOptions(lbID, poolID, int64(b.Port), target)
	if weighted {
		opts.SetWeight(int64(b.Weight))
	}
	var created *vpcv1.LoadBalancerPoolMember
	_, err = callWrite(vpc, opCreateMember, region, lbID, "lb/"+lbID+"/pools/"+poolID+"/members",
		func() (*core.DetailedResponse, error) {
			m, resp, sdkErr := vpc.CreateLoadBalancerPoolMemberWithContext(context.Background(), opts)
			created = m
			return resp, sdkErr
		})
	if err != nil {
		return nil, err
	}
	if created == nil || core.StringNilMapper(created.ID) == "" {
		return nil, fmt.Errorf("%w: pool %s member CREATE response has no ID", errRead, poolID)
	}
	return created, checkStatus("member", *created.ID, created.ProvisioningStatus)
}

// updateMemberWeight patches the routing weight on an existing pool member.
// Invoked only when the pool operates in weighted round-robin mode and weight has drifted.
func updateMemberWeight(vpc *vpcv1.VpcV1, region, lbID, poolID, memberID string, weight int64) error {
	patch := map[string]interface{}{"weight": weight}
	target := "lb/" + lbID + "/pools/" + poolID + "/members/" + memberID
	var updated *vpcv1.LoadBalancerPoolMember
	_, err := callWrite(vpc, opUpdateMember, region, lbID, target, func() (*core.DetailedResponse, error) {
		member, resp, sdkErr := vpc.UpdateLoadBalancerPoolMemberWithContext(context.Background(),
			vpc.NewUpdateLoadBalancerPoolMemberOptions(lbID, poolID, memberID, patch))
		updated = member
		return resp, sdkErr
	})
	if err != nil {
		return err
	}
	if updated == nil {
		return fmt.Errorf("%w: member %s UPDATE response is empty", errRead, memberID)
	}
	return checkStatus("member", memberID, updated.ProvisioningStatus)
}
