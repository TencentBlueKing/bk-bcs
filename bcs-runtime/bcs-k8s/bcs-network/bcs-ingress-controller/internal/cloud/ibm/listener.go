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

// Package ibm listener reconciliation:
//   - Standard HTTP/HTTPS listeners sync default_pool (when TargetGroup is set or routes is empty),
//     per-route forward_to_pool pools, listener attributes, and scoped cleanup.
//   - TCP+SNI listeners create a frontend TCP listener with sni_hostname forward_to_listener policies
//     routing to one HTTPS helper listener per unique certificate CRN and helper port.
//   - Segment listeners expand [Port, EndPort] into single-port listeners with shifted backend ports.
package ibm

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// EnsureListener reconciles an IBM VPC ALB listener, its default/route pools, members, and policies.
// Segment listeners (EndPort > 0) expand into individual single-port listeners because IBM ALB
// does not support multi-port listener ranges. All returned errors are wrapped with listener context.
func (a *ALB) EnsureListener(region string, listener *networkextensionv1.Listener) (id string, err error) {
	// Reject reconciliation while K8s deletion is in flight so Ensure cannot recreate deleted resources.
	if listener.DeletionTimestamp != nil {
		return "", pending("listener %s/%s is being deleted", listener.Namespace, listener.Name)
	}
	if listener.Spec.EndPort > 0 {
		return a.EnsureSegmentListener(region, listener)
	}
	prefix := scopePrefix(listener, a.clusterID)
	defName := defaultPoolName(listener, a.clusterID)
	// Validate listener-level attributes first, then routes.
	want, err := validateInput(listener)
	var routes []routeSpec
	if err == nil {
		routes, err = validateRoutes(listener, prefix)
	}
	if err != nil {
		blog.Infof("ibm listener %s/%s rejected: %s", listener.Namespace, listener.Name, err.Error())
		return "", wrapListenerErr(listener, "ensure", err)
	}
	id, err = a.ensureSingleListener(region, listener, want, routes, prefix, defName)
	return id, wrapListenerErr(listener, "ensure", err)
}

// ensureSingleListener loads the target ALB, checks capacity/capabilities, and delegates to SNI or standard sync.
// Calling writableLB first avoids mutating pools or listeners while the parent ALB is locked in a pending update.
func (a *ALB) ensureSingleListener(region string, ln *networkextensionv1.Listener, want poolWant,
	routes []routeSpec, prefix, defName string) (string, error) {
	lbID := ln.Spec.LoadbalancerID
	lb, err := a.loadApplication(region, lbID)
	if err != nil {
		return "", err
	}
	if err := writableLB(lb); err != nil {
		return "", err
	}
	if err := checkLBCapabilities(lb, want, routes); err != nil {
		return "", err
	}
	vpc, err := a.clients.get(region)
	if err != nil {
		return "", err
	}
	if want.sni && len(routes) != 0 {
		return ensureSNIListener(vpc, region, ln, want, routes, prefix, defName)
	}
	return ensureStandardListener(vpc, region, ln, want, routes, prefix, defName)
}

// ensureStandardListener reconciles pools, listener attributes, policies, and stale resources for non-SNI listeners.
// Order of operations: ensure pools -> ensure listener -> sync policies -> prune stale SNI helpers -> prune unused pools.
func ensureStandardListener(vpc *vpcv1.VpcV1, region string, ln *networkextensionv1.Listener, want poolWant,
	routes []routeSpec, prefix, defName string) (string, error) {
	lbID := ln.Spec.LoadbalancerID
	var defaultPoolID string
	var keepPools = map[string]bool{}
	// Always attach a deterministic default pool when there are no routes so create_pending
	// listeners (e.g., unbound PortPool/segment listeners) remain owned before sync finishes.
	if ln.Spec.TargetGroup != nil || len(routes) == 0 {
		keepPools[defName] = true
		var err error
		defaultPoolID, err = ensurePool(vpc, region, lbID, defName, want, ln.Spec.TargetGroup, false)
		if err != nil {
			return "", err
		}
	}
	// Ensure one backend pool per L7 route; routes may change pool protocol between syncs.
	for i := range routes {
		keepPools[routes[i].poolName] = true
		poolID, err := ensurePool(vpc, region, lbID, routes[i].poolName, routes[i].want, routes[i].targetGroup, true)
		if err != nil {
			return "", err
		}
		routes[i].targetID = poolID
	}
	listenerID, err := ensureVPCListener(vpc, region, ln, ln.Spec.Port, want, defaultPoolID, prefix, defName, routes)
	if err != nil {
		return "", err
	}
	if err := syncListenerPolicies(vpc, region, lbID, listenerID, prefix, routes); err != nil {
		return "", err
	}
	// If SNI was recently turned off, remove orphaned helper listeners before pruning their pools.
	if err := cleanupUnusedSNIHelpers(vpc, region, lbID, prefix, defName, ln.Spec.Port, nil); err != nil {
		return "", err
	}
	if err := cleanupScopedPools(vpc, region, lbID, prefix, defName, keepPools); err != nil {
		return "", err
	}
	return listenerID, nil
}

// ensureSNIListener models TCP+SNI routing using an unencrypted parent TCP listener forwarding to HTTPS helper listeners.
// Each helper port terminates TLS for its hostname group and dispatches to backend HTTP/HTTPS pools.
func ensureSNIListener(vpc *vpcv1.VpcV1, region string, ln *networkextensionv1.Listener, want poolWant,
	routes []routeSpec, prefix, defName string) (string, error) {
	lbID := ln.Spec.LoadbalancerID
	keepPools := map[string]bool{}
	var defaultPoolID string
	if ln.Spec.TargetGroup != nil {
		keepPools[defName] = true
		var err error
		defaultPoolID, err = ensurePool(vpc, region, lbID, defName, want, ln.Spec.TargetGroup, false)
		if err != nil {
			return "", err
		}
	}
	helperIDs, err := ensureSNIHelpers(vpc, region, ln, routes, prefix, defName, keepPools)
	if err != nil {
		return "", err
	}
	for i := range routes {
		routes[i].targetID = helperIDs[routes[i].helperPort]
	}
	parentID, err := ensureVPCListener(vpc, region, ln, ln.Spec.Port, want, defaultPoolID, prefix, defName, routes)
	if err != nil {
		return "", err
	}
	if err := syncListenerPolicies(vpc, region, lbID, parentID, prefix, routes); err != nil {
		return "", err
	}
	if err := cleanupUnusedSNIHelpers(vpc, region, lbID, prefix, defName, ln.Spec.Port, helperIDs); err != nil {
		return "", err
	}
	if err := cleanupScopedPools(vpc, region, lbID, prefix, defName, keepPools); err != nil {
		return "", err
	}
	return parentID, nil
}

// ensureSNIHelpers creates or reconciles one internal HTTPS helper listener per distinct SNI helperPort.
// Routes sharing the same certificate CRN and helper port are grouped onto one helper listener,
// while each path route inside that group gets its own HTTP/HTTPS backend pool.
func ensureSNIHelpers(vpc *vpcv1.VpcV1, region string, ln *networkextensionv1.Listener, routes []routeSpec,
	prefix, defName string, keepPools map[string]bool) (map[int]string, error) {
	lbID := ln.Spec.LoadbalancerID
	byPort := map[int][]routeSpec{}
	var ports []int
	for _, parent := range routes {
		if _, seen := byPort[parent.helperPort]; !seen {
			ports = append(ports, parent.helperPort)
		}
		byPort[parent.helperPort] = append(byPort[parent.helperPort], parent.paths...)
	}
	// Deterministic port order prevents churn if a sync encounters a pending resource mid-loop.
	sort.Ints(ports)
	helperIDs := make(map[int]string, len(ports))
	for _, port := range ports {
		group := byPort[port]
		for i := range group {
			keepPools[group[i].poolName] = true
			poolID, err := ensurePool(vpc, region, lbID, group[i].poolName, group[i].want, group[i].targetGroup, true)
			if err != nil {
				return nil, err
			}
			group[i].targetID = poolID
		}
		helperWant := poolWant{
			frontend: protoHTTPS, protocol: protoHTTPS,
			certificate: group[0].helperCert.CertID, mode: group[0].helperCert.Mode, ca: group[0].helperCert.CertCaID,
		}
		// Helper listeners must not reuse the parent CR's Status.ListenerID during ownership matching.
		helperLn := ln.DeepCopy()
		helperLn.Status.ListenerID = ""
		helperID, err := ensureVPCListener(vpc, region, helperLn, port, helperWant, "", prefix, defName, group)
		if err != nil {
			return nil, err
		}
		if err := syncListenerPolicies(vpc, region, lbID, helperID, prefix, group); err != nil {
			return nil, err
		}
		helperIDs[port] = helperID
	}
	return helperIDs, nil
}

// ensureVPCListener creates a VPC listener on port or reconciles an existing controller-owned listener.
// Unmanaged listeners or multi-port listeners overlapping the requested port return errConflict.
func ensureVPCListener(vpc *vpcv1.VpcV1, region string, ln *networkextensionv1.Listener, port int,
	want poolWant, defaultPoolID, prefix, defName string, initialPolicies []routeSpec) (string, error) {
	lbID := ln.Spec.LoadbalancerID
	all, err := listListeners(vpc, region, lbID)
	if err != nil {
		return "", err
	}
	// Inspect the ALB's listener list and fail early on overlap or unmanaged occupation.
	cover := listenersCovering(all, port)
	if len(cover) == 0 {
		return createVPCListener(vpc, region, lbID, port, want, defaultPoolID, initialPolicies)
	}
	if len(cover) > 1 {
		return "", fmt.Errorf("%w: port %d covered by multiple listeners", errConflict, port)
	}
	live := cover[0]
	id := core.StringNilMapper(live.ID)
	if *live.PortMin != int64(port) || *live.PortMax != int64(port) {
		return "", fmt.Errorf("%w: listener %s covers port range %d-%d, want %d", errConflict, id, *live.PortMin, *live.PortMax, port)
	}
	// Ownership check ensures we never overwrite a listener managed by another tool or Ingress CR.
	owned, err := isOwnedListener(vpc, region, lbID, live, ln.Status.ListenerID, prefix, defName)
	if err != nil {
		return "", err
	}
	if !owned {
		return "", fmt.Errorf("%w: port %d occupied by unmanaged listener %s", errConflict, port, id)
	}
	// Do not patch a listener while IBM VPC is still provisioning or updating it.
	if err := checkStatus("listener", id, live.ProvisioningStatus); err != nil {
		return "", err
	}
	if err := reconcileVPCListener(vpc, region, lbID, live, want, defaultPoolID); err != nil {
		return "", err
	}
	return id, nil
}

// isOwnedListener checks whether a live VPC listener belongs to this Listener CR via ID, pool name, or policy prefix.
// Checking both default pool and policies keeps ownership intact even when no default_pool is configured.
func isOwnedListener(vpc *vpcv1.VpcV1, region, lbID string, l vpcv1.LoadBalancerListener,
	recordedID, prefix, defName string) (bool, error) {
	id := core.StringNilMapper(l.ID)
	if recordedID != "" && recordedID == id {
		return true, nil
	}
	if l.DefaultPool != nil {
		name := core.StringNilMapper(l.DefaultPool.Name)
		if name == defName || strings.HasPrefix(name, prefix) {
			return true, nil
		}
	}
	// Inspect live policies last so pool-less listeners remain uniquely identifiable by prefix.
	policies, err := listPolicies(vpc, region, lbID, id)
	if err != nil {
		return false, err
	}
	for _, p := range policies {
		if strings.HasPrefix(core.StringNilMapper(p.Name), prefix) {
			return true, nil
		}
	}
	return false, nil
}

// createVPCListener creates a new VPC listener with optional default pool, initial policies, and TLS settings.
// Inline policies establish ownership atomically at creation time on listeners without a default pool.
// Returns errPending if IBM VPC responds with create_pending provisioning status.
func createVPCListener(vpc *vpcv1.VpcV1, region, lbID string, port int, want poolWant, defaultPoolID string,
	initialPolicies []routeSpec) (string, error) {
	proto := want.listenerProtocol()
	opts := vpc.NewCreateLoadBalancerListenerOptions(lbID, proto).SetPort(int64(port))
	if defaultPoolID != "" {
		opts.SetDefaultPool(&vpcv1.LoadBalancerPoolIdentityLoadBalancerPoolIdentityByID{ID: core.StringPtr(defaultPoolID)})
	}
	if len(initialPolicies) > 0 {
		opts.Policies = toPolicyPrototypes(initialPolicies)
	}
	// Attach server certificate CRN and optional mutual TLS CA certificate CRN for HTTPS listeners.
	if want.certificate != "" {
		opts.SetCertificateInstance(&vpcv1.CertificateInstanceIdentityByCRN{CRN: core.StringPtr(want.certificate)})
	}
	if want.mode == tlsModeMutual {
		opts.SetClientAuthentication(&vpcv1.LoadBalancerListenerClientAuthenticationPrototype{
			CertificateAuthority: &vpcv1.CertificateInstanceIdentityByCRN{CRN: core.StringPtr(want.ca)},
		})
	}
	var created *vpcv1.LoadBalancerListener
	_, err := callWrite(vpc, opCreateListener, region, lbID, "lb/"+lbID+"/listeners", func() (*core.DetailedResponse, error) {
		var resp *core.DetailedResponse
		var sdkErr error
		created, resp, sdkErr = vpc.CreateLoadBalancerListenerWithContext(context.Background(), opts)
		return resp, sdkErr
	})
	if err != nil {
		return "", err
	}
	if created == nil || core.StringNilMapper(created.ID) == "" {
		return "", fmt.Errorf("%w: listener CREATE response has no ID", errRead)
	}
	if err := checkStatus("listener", *created.ID, created.ProvisioningStatus); err != nil {
		return "", err
	}
	return *created.ID, nil
}

// reconcileVPCListener patches an existing listener when protocol, default pool, or TLS config drifts.
// A nil defaultPoolID sends explicit JSON null to detach any previously bound default_pool.
func reconcileVPCListener(vpc *vpcv1.VpcV1, region, lbID string, live vpcv1.LoadBalancerListener,
	want poolWant, defaultPoolID string) error {
	id := core.StringNilMapper(live.ID)
	patch := map[string]interface{}{}
	wantProto := want.listenerProtocol()
	// Only rewrite protocol, default_pool, or TLS fields that actually drifted from want.
	if core.StringNilMapper(live.Protocol) != wantProto {
		patch["protocol"] = wantProto
	}
	livePool := ""
	if live.DefaultPool != nil {
		livePool = core.StringNilMapper(live.DefaultPool.ID)
	}
	if livePool != defaultPoolID {
		if defaultPoolID == "" {
			patch["default_pool"] = nil
		} else {
			patch["default_pool"] = map[string]interface{}{"id": defaultPoolID}
		}
	}
	addTLSPatch(live, want, patch)
	if len(patch) == 0 {
		return nil
	}
	// Apply the merge patch via SDK and poll again if IBM transitions the listener to update_pending.
	var updated *vpcv1.LoadBalancerListener
	_, err := callWrite(vpc, opUpdateListener, region, lbID, "lb/"+lbID+"/listeners/"+id, func() (*core.DetailedResponse, error) {
		var resp *core.DetailedResponse
		var sdkErr error
		updated, resp, sdkErr = vpc.UpdateLoadBalancerListenerWithContext(context.Background(),
			vpc.NewUpdateLoadBalancerListenerOptions(lbID, id, patch))
		return resp, sdkErr
	})
	if err != nil {
		return err
	}
	if updated != nil {
		return checkStatus("listener", id, updated.ProvisioningStatus)
	}
	return nil
}

// addTLSPatch populates certificate_instance and client_authentication fields in a listener JSON Merge Patch.
// Setting certificate_instance or client_authentication to nil clears TLS when downgrading or disabling mTLS.
func addTLSPatch(live vpcv1.LoadBalancerListener, want poolWant, patch map[string]interface{}) {
	// Clear TLS configuration when transitioning away from HTTPS.
	if want.certificate == "" {
		if live.CertificateInstance != nil {
			patch["certificate_instance"] = nil
		}
		if live.ClientAuthentication != nil {
			patch["client_authentication"] = nil
		}
		return
	}
	// Update server certificate only when absent or changed.
	if live.CertificateInstance == nil || core.StringNilMapper(live.CertificateInstance.CRN) != want.certificate {
		patch["certificate_instance"] = map[string]interface{}{"crn": want.certificate}
	}
	// Reconcile mTLS client CA certificate; clear client_authentication in UNIDIRECTIONAL mode.
	if want.mode == tlsModeMutual {
		liveCA := ""
		if live.ClientAuthentication != nil && live.ClientAuthentication.CertificateAuthority != nil {
			liveCA = core.StringNilMapper(live.ClientAuthentication.CertificateAuthority.CRN)
		}
		if liveCA != want.ca {
			patch["client_authentication"] = map[string]interface{}{
				"certificate_authority": map[string]interface{}{"crn": want.ca},
			}
		}
	} else if live.ClientAuthentication != nil {
		patch["client_authentication"] = nil
	}
}

// cleanupUnusedSNIHelpers deletes any owned helper listeners no longer referenced by keep and returns errPending until gone.
// Deleting one listener at a time avoids overwhelming ALB async state transitions.
func cleanupUnusedSNIHelpers(vpc *vpcv1.VpcV1, region, lbID, prefix, defName string, parentPort int,
	keep map[int]string) error {
	all, err := listListeners(vpc, region, lbID)
	if err != nil {
		return err
	}
	// Skip the parent TCP listener port and any helper listener still active in keep.
	for _, l := range all {
		id := core.StringNilMapper(l.ID)
		port := int(*l.PortMin)
		if port == parentPort || keep[port] == id {
			continue
		}
		owned, err := isOwnedListener(vpc, region, lbID, l, "", prefix, defName)
		if err != nil {
			return err
		}
		if !owned {
			continue
		}
		return deleteVPCListener(vpc, region, lbID, l)
	}
	return nil
}

// cleanupScopedPools deletes pools owned by this Listener CR that are no longer kept or referenced by any listener.
// Checking referencedPoolIDs avoids 409 conflict errors if another listener still points to a candidate pool.
func cleanupScopedPools(vpc *vpcv1.VpcV1, region, lbID, prefix, defName string, keep map[string]bool) error {
	pools, err := listPools(vpc, region, lbID)
	if err != nil {
		return err
	}
	// Identify pools owned by this Listener CR whose names are not in the active keep set.
	var candidates []vpcv1.LoadBalancerPool
	for _, pl := range pools {
		name := core.StringNilMapper(pl.Name)
		if (name == defName || strings.HasPrefix(name, prefix)) && !keep[name] {
			candidates = append(candidates, pl)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	referenced, err := referencedPoolIDs(vpc, region, lbID)
	if err != nil {
		return err
	}
	// Delete only unreferenced candidates so in-flight listener transitions never fail on dependency checks.
	for _, pl := range candidates {
		id := core.StringNilMapper(pl.ID)
		if referenced[id] {
			continue
		}
		if err := deleteResource(vpc, opDeletePool, region, lbID, "lb/"+lbID+"/pools/"+id, pl.ProvisioningStatus,
			func() (*core.DetailedResponse, error) {
				return vpc.DeleteLoadBalancerPoolWithContext(context.Background(),
					vpc.NewDeleteLoadBalancerPoolOptions(lbID, id))
			}); err != nil {
			return err
		}
	}
	return nil
}

// referencedPoolIDs scans all listeners and policies on the ALB to collect every pool ID still in use.
// Covers both default_pool attachments and forward_to_pool L7 listener policies.
func referencedPoolIDs(vpc *vpcv1.VpcV1, region, lbID string) (map[string]bool, error) {
	refs := map[string]bool{}
	listeners, err := listListeners(vpc, region, lbID)
	if err != nil {
		return nil, err
	}
	for _, l := range listeners {
		if l.DefaultPool != nil && l.DefaultPool.ID != nil {
			refs[*l.DefaultPool.ID] = true
		}
		policies, err := listPolicies(vpc, region, lbID, *l.ID)
		if err != nil {
			return nil, err
		}
		for _, p := range policies {
			if core.StringNilMapper(p.Action) == actionForwardToPool {
				if id := policyTargetID(p); id != "" {
					refs[id] = true
				}
			}
		}
	}
	return refs, nil
}

// DeleteListener deletes all IBM VPC listeners and pools owned by the Listener CR.
// Missing or non-application load balancers are treated as already cleaned up.
func (a *ALB) DeleteListener(region string, ln *networkextensionv1.Listener) (err error) {
	if ln.Spec.EndPort > 0 {
		return a.DeleteSegmentListener(region, ln)
	}
	lbID := ln.Spec.LoadbalancerID
	lb, err := a.loadApplication(region, lbID)
	if err != nil {
		if errors.Is(err, cloud.ErrLoadbalancerUnsupportedType) {
			blog.Warnf("skip deleting listener %s/%s on unsupported loadbalancer %s: %v",
				ln.Namespace, ln.Name, lbID, err)
			return nil
		}
		if errors.Is(err, cloud.ErrLoadbalancerNotFound) {
			return nil
		}
		return wrapListenerErr(ln, "delete", err)
	}
	if err := writableLB(lb); err != nil {
		return wrapListenerErr(ln, "delete", err)
	}
	vpc, err := a.clients.get(region)
	if err != nil {
		return wrapListenerErr(ln, "delete", err)
	}
	return wrapListenerErr(ln, "delete", a.deleteOwnedResources(vpc, region, ln))
}

// deleteOwnedResources deletes listeners owned by the CR (parent before SNI helpers) and then cleans up scoped pools.
// Deleting proceeds asynchronously, returning errPending until every owned VPC listener is confirmed removed.
func (a *ALB) deleteOwnedResources(vpc *vpcv1.VpcV1, region string, ln *networkextensionv1.Listener) error {
	lbID := ln.Spec.LoadbalancerID
	prefix := scopePrefix(ln, a.clusterID)
	defName := defaultPoolName(ln, a.clusterID)
	listeners, err := listListeners(vpc, region, lbID)
	if err != nil {
		return err
	}
	var toDelete []vpcv1.LoadBalancerListener
	for _, l := range listeners {
		owned, err := isOwnedListener(vpc, region, lbID, l, ln.Status.ListenerID, prefix, defName)
		if err != nil {
			return err
		}
		if owned {
			toDelete = append(toDelete, l)
		}
	}
	// Delete parent port first so SNI forward_to_listener policies do not block helper listener deletion.
	sort.Slice(toDelete, func(i, j int) bool {
		return int(*toDelete[i].PortMin) == ln.Spec.Port && int(*toDelete[j].PortMin) != ln.Spec.Port
	})
	if len(toDelete) != 0 {
		return deleteVPCListener(vpc, region, lbID, toDelete[0])
	}
	return cleanupScopedPools(vpc, region, lbID, prefix, defName, nil)
}

func deleteVPCListener(vpc *vpcv1.VpcV1, region, lbID string, listener vpcv1.LoadBalancerListener) error {
	id := *listener.ID
	if err := deleteResource(vpc, opDeleteListener, region, lbID, "lb/"+lbID+"/listeners/"+id, listener.ProvisioningStatus,
		func() (*core.DetailedResponse, error) {
			return vpc.DeleteLoadBalancerListenerWithContext(context.Background(),
				vpc.NewDeleteLoadBalancerListenerOptions(lbID, id))
		}); err != nil {
		return err
	}
	return pending("confirm listener %s removal before deleting its dependencies", id)
}

// EnsureMultiListeners ensures listeners one by one, recording per-listener results.
// Failures are captured per listener key so healthy sibling listeners still report synced IDs.
func (a *ALB) EnsureMultiListeners(region, _ string, listeners []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	retMap := make(map[string]cloud.Result, len(listeners))
	for _, ln := range listeners {
		liID, err := a.EnsureListener(region, ln)
		if err != nil {
			retMap[ln.Name] = cloud.Result{IsError: true, Err: err}
		} else {
			retMap[ln.Name] = cloud.Result{IsError: false, Res: liID}
		}
	}
	return retMap, nil
}

// DeleteMultiListeners deletes listeners one by one and joins any errors.
// Joining errors preserves pending states across multiple listeners in one batch.
func (a *ALB) DeleteMultiListeners(region, _ string, listeners []*networkextensionv1.Listener) error {
	var errs []error
	for _, ln := range listeners {
		if err := a.DeleteListener(region, ln); err != nil {
			errs = append(errs, fmt.Errorf("listener %s/%s: %w", ln.Namespace, ln.Name, err))
		}
	}
	return errors.Join(errs...)
}

// EnsureSegmentListener expands a port segment into individual single-port listeners.
// IBM VPC ALB lacks native port-range backend port offset mapping, so each port in [Port, EndPort]
// becomes an independent VPC listener whose backend ports shift by offset.
func (a *ALB) EnsureSegmentListener(region string, listener *networkextensionv1.Listener) (string, error) {
	if listener.Spec.EndPort == 0 {
		return a.EnsureListener(region, listener)
	}
	if listener.Spec.EndPort < listener.Spec.Port {
		return "", wrapListenerErr(listener, "ensure segment", rejectedField("endPort", "must be >= port"))
	}
	var ids []string
	for offset, port := 0, listener.Spec.Port; port <= listener.Spec.EndPort; offset, port = offset+1, port+1 {
		li := segmentChildListener(listener, port, offset)
		id, err := a.EnsureListener(region, li)
		if err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ","), nil
}

// EnsureMultiSegmentListeners ensures multiple segment listeners and returns per-listener results.
// Used by worker synchronizers when bulk-reconciling PortPool or Ingress segment listeners.
func (a *ALB) EnsureMultiSegmentListeners(region, _ string, listeners []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	retMap := make(map[string]cloud.Result, len(listeners))
	for _, ln := range listeners {
		liID, err := a.EnsureSegmentListener(region, ln)
		if err != nil {
			retMap[ln.Name] = cloud.Result{IsError: true, Err: err}
		} else {
			retMap[ln.Name] = cloud.Result{IsError: false, Res: liID}
		}
	}
	return retMap, nil
}

// DeleteSegmentListener deletes all single-port listeners expanded from a port segment.
// Uses the same deterministic child naming as EnsureSegmentListener so pools are also pruned.
func (a *ALB) DeleteSegmentListener(region string, listener *networkextensionv1.Listener) error {
	if listener.Spec.EndPort == 0 {
		return a.DeleteListener(region, listener)
	}
	var pendingErr error
	for offset, port := 0, listener.Spec.Port; port <= listener.Spec.EndPort; offset, port = offset+1, port+1 {
		li := segmentChildListener(listener, port, offset)
		if err := a.DeleteListener(region, li); err != nil {
			if !cloud.IsPending(err) {
				return err
			}
			pendingErr = err
		}
	}
	return pendingErr
}

// segmentChildListener derives a deterministic single-port Listener copy with shifted backend ports.
func segmentChildListener(parent *networkextensionv1.Listener, port, offset int) *networkextensionv1.Listener {
	li := parent.DeepCopy()
	li.Name = fmt.Sprintf("%s-%d", parent.Name, port)
	li.Spec.Port = port
	li.Spec.EndPort = 0
	li.Status.ListenerID = ""
	if li.Spec.TargetGroup != nil {
		for j := range li.Spec.TargetGroup.Backends {
			li.Spec.TargetGroup.Backends[j].Port += offset
		}
	}
	return li
}

// checkLBCapabilities rejects listener or route features unsupported by the live ALB profile flags.
// Verifies AdvancedHealthChecksSupported, SourceIPSessionPersistenceSupported, and MtlsSupported
// across the default pool, every L7 route pool, and every SNI child path.
func checkLBCapabilities(lb *vpcv1.LoadBalancer, want poolWant, routes []routeSpec) error {
	wants := []poolWant{want}
	for _, r := range routes {
		wants = append(wants, r.want)
		for _, p := range r.paths {
			wants = append(wants, p.want)
		}
	}
	for _, w := range wants {
		// Custom HTTP methods or status code matchers require advanced health checks on the ALB instance.
		if w.healthProtocol != protoTCP && !w.defaultHTTP() {
			if lb.AdvancedHealthChecksSupported == nil || !*lb.AdvancedHealthChecksSupported {
				return rejectedField("healthCheck", "load balancer does not support advanced health checks")
			}
		}
		// Verify instance support for source_ip session persistence before mutating pools.
		if core.StringNilMapper(w.persistence) == vpcv1.LoadBalancerPoolSessionPersistenceTypeSourceIPConst {
			if lb.SourceIPSessionPersistenceSupported == nil || !*lb.SourceIPSessionPersistenceSupported {
				return rejectedField("listenerAttribute.ibmSessionPersistence", "load balancer does not support source_ip")
			}
		}
		// Mutual TLS requires client CA verification support on the target ALB.
		if w.mode == tlsModeMutual {
			if lb.MtlsSupported == nil || !*lb.MtlsSupported {
				return rejectedField("certificate.mode", "load balancer does not support mTLS")
			}
		}
	}
	return nil
}

// listenersCovering returns all ALB listeners whose [PortMin, PortMax] range includes port.
func listenersCovering(all []vpcv1.LoadBalancerListener, port int) []vpcv1.LoadBalancerListener {
	var out []vpcv1.LoadBalancerListener
	for _, l := range all {
		if l.PortMin != nil && l.PortMax != nil && int64(port) >= *l.PortMin && int64(port) <= *l.PortMax {
			out = append(out, l)
		}
	}
	return out
}

// validListenerRange validates that a listener reports a well-formed port range within [1, 65535].
func validListenerRange(l vpcv1.LoadBalancerListener) bool {
	return l.PortMin != nil && l.PortMax != nil && *l.PortMin >= 1 && *l.PortMax <= 65535 && *l.PortMin <= *l.PortMax
}
