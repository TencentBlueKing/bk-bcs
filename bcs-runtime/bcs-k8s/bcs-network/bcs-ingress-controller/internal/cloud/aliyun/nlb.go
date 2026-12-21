/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	nlbsdk "github.com/alibabacloud-go/nlb-20220430/v4/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/google/uuid"
	gocache "github.com/patrickmn/go-cache"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// NLB API error codes and lifecycle states returned by Aliyun NLB.
const (
	nlbCodeListenerNotFound     = "ResourceNotFound.listener"
	nlbCodeLoadBalancerNotFound = "ResourceNotFound.loadBalancer"
	nlbCodeServerGroupNotFound  = "ResourceNotFound.serverGroup"
	nlbCodePortConflict         = "Conflict.Port"
)

// nlbListener holds the subset of cloud listener fields used during NLB reconciliation.
type nlbListener struct {
	ID, Protocol, Status, ServerGroupID string
	Port                                int
	Tags                                map[string]string
}

// nlbServerGroup holds the subset of cloud server group fields used during NLB reconciliation.
type nlbServerGroup struct {
	ID, Name, Status, Scheduler, Protocol string
	Tags                                  map[string]string
}

// nlbWrite executes a rate-limited NLB write operation and reports request metrics.
// Every NLB write logs begin/end with the owning listener, action, target, and returned JobId.
func (a *aliyun) nlbWrite(region, owner, action, target string,
	call func(*nlbsdk.Client) (string, error)) error {
	return sdkWrite(a, region, "NLB", owner, action, target, a.nlbClient, call)
}

// createNLBServerGroup provisions an IP-type NLB server group tagged with the owning UID.
// It uses a fresh ASCII ClientToken per request for idempotency and binds the group to vpc.
func (a *aliyun) createNLBServerGroup(region, owner, uid, vpc, name string,
	want nlbEnsureWant) (string, error) {
	var id string
	err := a.nlbWrite(region, owner, nlbActionCreateServerGroup, name, func(c *nlbsdk.Client) (string, error) {
		// Tag the server group with the owning UID for orphan detection and cleanup.
		request := &nlbsdk.CreateServerGroupRequest{
			ClientToken:     dara.String(uuid.NewString()),
			RegionId:        dara.String(region),
			ServerGroupName: dara.String(name),
			ServerGroupType: dara.String(nlbServerGroupTypeIP),
			Protocol:        dara.String(want.ServerGroupProtocol),
			VpcId:           dara.String(vpc),
			Tag: []*nlbsdk.CreateServerGroupRequestTag{
				{Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid)},
			},
		}
		// Only set Scheduler when explicitly specified; otherwise rely on NLB default.
		if want.Scheduler != "" {
			request.Scheduler = dara.String(want.Scheduler)
		}
		// UDP server groups must explicitly enable UDP health checks; TCP uses NLB defaults.
		if want.ServerGroupProtocol == constant.ProtocolUDP {
			request.HealthCheckConfig = &nlbsdk.CreateServerGroupRequestHealthCheckConfig{
				HealthCheckType: dara.String(constant.ProtocolUDP),
			}
		}
		response, err := c.CreateServerGroup(request)
		if err != nil {
			return "", err
		}
		if id = value(response.Body.ServerGroupId); id == "" {
			return value(response.Body.JobId), errors.New("NLB CreateServerGroup returned no server group ID")
		}
		return value(response.Body.JobId), nil
	})
	return id, err
}

// createNLBListener creates an NLB listener on the target port bound to the given server group.
// The owning K8s UID is attached via Tag so cross-cluster or external listeners are never overwritten.
func (a *aliyun) createNLBListener(region, owner, lb string, port int, sgID, uid string,
	want nlbEnsureWant) (string, error) {
	var id string
	err := a.nlbWrite(region, owner, nlbActionCreateListener, sgID, func(c *nlbsdk.Client) (string, error) {
		request := &nlbsdk.CreateListenerRequest{
			ClientToken:      dara.String(uuid.NewString()),
			RegionId:         dara.String(region),
			LoadBalancerId:   dara.String(lb),
			ListenerPort:     dara.Int32(int32(port)),
			ListenerProtocol: dara.String(want.ListenerProtocol),
			ServerGroupId:    dara.String(sgID),
			Tag: []*nlbsdk.CreateListenerRequestTag{
				{Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid)},
			},
		}
		response, err := c.CreateListener(request)
		if err != nil {
			return "", err
		}
		jobID := value(response.Body.JobId)
		id = value(response.Body.ListenerId)
		if id == "" {
			return jobID, errors.New("NLB CreateListener returned no listener ID")
		}
		return jobID, nil
	})
	return id, err
}

// updateNLBListener rebinds an existing NLB listener to a new server group.
func (a *aliyun) updateNLBListener(region, owner, listenerID, serverGroupID string) error {
	return a.nlbWrite(region, owner, nlbActionUpdateListener, listenerID, func(c *nlbsdk.Client) (string, error) {
		request := &nlbsdk.UpdateListenerAttributeRequest{
			ClientToken: dara.String(uuid.NewString()),
			RegionId:    dara.String(region),
			ListenerId:  dara.String(listenerID),
		}
		request.ServerGroupId = dara.String(serverGroupID)
		response, err := c.UpdateListenerAttribute(request)
		if err != nil {
			return "", err
		}
		return value(response.Body.JobId), nil
	})
}

// deleteNLBListener deletes a cloud NLB listener by ID.
func (a *aliyun) deleteNLBListener(region, owner, id string) error {
	return a.nlbWrite(region, owner, nlbActionDeleteListener, id, func(c *nlbsdk.Client) (string, error) {
		response, err := c.DeleteListener(&nlbsdk.DeleteListenerRequest{
			ClientToken: dara.String(uuid.NewString()),
			RegionId:    dara.String(region),
			ListenerId:  dara.String(id),
		})
		if err != nil {
			return "", err
		}
		return value(response.Body.JobId), nil
	})
}

// deleteNLBServerGroup deletes a cloud NLB server group by ID.
func (a *aliyun) deleteNLBServerGroup(region, owner, id string) error {
	err := a.nlbWrite(region, owner, nlbActionDeleteServerGroup, id, func(c *nlbsdk.Client) (string, error) {
		response, err := c.DeleteServerGroup(&nlbsdk.DeleteServerGroupRequest{
			ClientToken:   dara.String(uuid.NewString()),
			RegionId:      dara.String(region),
			ServerGroupId: dara.String(id),
		})
		if err != nil {
			return "", err
		}
		return value(response.Body.JobId), nil
	})
	if strings.EqualFold(nlbErrorCode(err), "Conflict.Lock") {
		return &pendingError{message: err.Error(), cause: err}
	}
	return err
}

// nlbListenersRequest builds a paginated ListListeners request optionally filtered by UID tag.
func nlbListenersRequest(region, lb, uid, nextToken string) *nlbsdk.ListListenersRequest {
	request := &nlbsdk.ListListenersRequest{
		LoadBalancerIds: []*string{dara.String(lb)},
		MaxResults:      dara.Int32(nlbPageSize),
		RegionId:        dara.String(region),
	}
	if uid != "" {
		request.Tag = []*nlbsdk.ListListenersRequestTag{
			{Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid)},
		}
	}
	if nextToken != "" {
		request.NextToken = dara.String(nextToken)
	}
	return request
}

// nlbListLsnTagKV extracts a (key, value) pair from a ListListeners tag element.
func nlbListLsnTagKV(t *nlbsdk.ListListenersResponseBodyListenersTags) (*string, *string) {
	if t == nil {
		return nil, nil
	}
	return t.Key, t.Value
}

// queryNLBListeners lists all listeners on lb, filtering locally by lb and optional UID tag.
func (a *aliyun) queryNLBListeners(region, lb, uid string) ([]*nlbListener, error) {
	var matches []*nlbListener
	err := pageNLB(a, region, "ListListeners", "list NLB listeners of "+lb,
		func(c *nlbsdk.Client, nextToken string) (*nlbsdk.ListListenersResponse, error) {
			return c.ListListeners(nlbListenersRequest(region, lb, uid, nextToken))
		},
		func(r *nlbsdk.ListListenersResponse) string {
			for _, l := range r.Body.Listeners {
				if l == nil || value(l.LoadBalancerId) != lb {
					continue
				}
				tags := collectTags(l.Tags, nlbListLsnTagKV)
				if uid != "" && tags[nlbTagKeyListenerUID] != uid {
					continue
				}
				matches = append(matches, &nlbListener{
					ID: value(l.ListenerId), Protocol: value(l.ListenerProtocol),
					Status: value(l.ListenerStatus), ServerGroupID: value(l.ServerGroupId),
					Port: int(dara.Int32Value(l.ListenerPort)), Tags: tags,
				})
			}
			return value(r.Body.NextToken)
		})
	if err != nil {
		return nil, err
	}
	return matches, nil
}

// listNLBServerGroups lists all server groups in region owned by uid.
func (a *aliyun) listNLBServerGroups(region, uid string) ([]*nlbServerGroup, error) {
	var groups []*nlbServerGroup
	err := pageNLB(a, region, "ListServerGroups", "list NLB server groups",
		func(c *nlbsdk.Client, nextToken string) (*nlbsdk.ListServerGroupsResponse, error) {
			request := &nlbsdk.ListServerGroupsRequest{
				MaxResults: dara.Int32(nlbPageSize),
				RegionId:   dara.String(region),
				Tag: []*nlbsdk.ListServerGroupsRequestTag{
					{Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid)},
				},
			}
			if nextToken != "" {
				request.NextToken = dara.String(nextToken)
			}
			return c.ListServerGroups(request)
		},
		func(r *nlbsdk.ListServerGroupsResponse) string {
			for _, g := range r.Body.ServerGroups {
				if group := parseNLBServerGroup(g); group != nil && group.Tags[nlbTagKeyListenerUID] == uid {
					groups = append(groups, group)
				}
			}
			return value(r.Body.NextToken)
		})
	if err != nil {
		return nil, err
	}
	return groups, nil
}

// parseNLBServerGroup converts an SDK server group item into the internal nlbServerGroup representation.
func parseNLBServerGroup(g *nlbsdk.ListServerGroupsResponseBodyServerGroups) *nlbServerGroup {
	if g == nil {
		return nil
	}
	return &nlbServerGroup{
		ID: value(g.ServerGroupId), Name: value(g.ServerGroupName), Status: value(g.ServerGroupStatus),
		Scheduler: value(g.Scheduler), Protocol: value(g.Protocol),
		Tags: collectTags(g.Tags, func(t *nlbsdk.ListServerGroupsResponseBodyServerGroupsTags) (*string, *string) {
			if t == nil {
				return nil, nil
			}
			return t.Key, t.Value
		}),
	}
}

// nlbServersRequest builds a paginated ListServerGroupServers request for sgID.
func nlbServersRequest(region, sgID, nextToken string) *nlbsdk.ListServerGroupServersRequest {
	request := &nlbsdk.ListServerGroupServersRequest{
		ServerGroupId: dara.String(sgID),
		MaxResults:    dara.Int32(nlbPageSize),
		RegionId:      dara.String(region),
	}
	if nextToken != "" {
		request.NextToken = dara.String(nextToken)
	}
	return request
}

// listNLBServers lists all registered IP backend members of a server group.
func (a *aliyun) listNLBServers(region, sgID string) ([]*nlbServer, error) {
	var servers []*nlbServer
	err := pageNLB(a, region, "ListServerGroupServers", "list NLB servers of "+sgID,
		func(c *nlbsdk.Client, nextToken string) (*nlbsdk.ListServerGroupServersResponse, error) {
			return c.ListServerGroupServers(nlbServersRequest(region, sgID, nextToken))
		},
		func(r *nlbsdk.ListServerGroupServersResponse) string {
			for _, s := range r.Body.Servers {
				if s != nil {
					servers = append(servers, &nlbServer{
						IP: value(s.ServerIp), Status: value(s.Status),
						Port: int(dara.Int32Value(s.Port)), Weight: int(dara.Int32Value(s.Weight)),
					})
				}
			}
			return value(r.Body.NextToken)
		})
	if err != nil {
		return nil, err
	}
	return servers, nil
}

// writeNLBServers dispatches Add, Remove, or Update member batch calls against a server group.
func (a *aliyun) writeNLBServers(region, owner, action, sg string, servers []nlbServer) error {
	return a.nlbWrite(region, owner, action, sg, func(c *nlbsdk.Client) (string, error) {
		switch action {
		case nlbActionAddServers:
			items := mapServerItems(servers, func(s nlbServer) *nlbsdk.AddServersToServerGroupRequestServers {
				return &nlbsdk.AddServersToServerGroupRequestServers{
					ServerType: dara.String(nlbServerGroupTypeIP), ServerId: dara.String(s.IP),
					ServerIp: dara.String(s.IP), Port: dara.Int32(int32(s.Port)), Weight: dara.Int32(int32(s.Weight)),
				}
			})
			return execMemberWrite(func() (*nlbsdk.AddServersToServerGroupResponse, error) {
				return c.AddServersToServerGroup(&nlbsdk.AddServersToServerGroupRequest{
					ClientToken:   dara.String(uuid.NewString()),
					RegionId:      dara.String(region),
					ServerGroupId: dara.String(sg),
					Servers:       items,
				})
			}, func(r *nlbsdk.AddServersToServerGroupResponse) *string {
				return r.Body.JobId
			})
		case nlbActionRemoveServers:
			items := mapServerItems(servers, func(s nlbServer) *nlbsdk.RemoveServersFromServerGroupRequestServers {
				return &nlbsdk.RemoveServersFromServerGroupRequestServers{
					ServerType: dara.String(nlbServerGroupTypeIP), ServerId: dara.String(s.IP),
					ServerIp: dara.String(s.IP), Port: dara.Int32(int32(s.Port)),
				}
			})
			return execMemberWrite(func() (*nlbsdk.RemoveServersFromServerGroupResponse, error) {
				return c.RemoveServersFromServerGroup(&nlbsdk.RemoveServersFromServerGroupRequest{
					ClientToken:   dara.String(uuid.NewString()),
					RegionId:      dara.String(region),
					ServerGroupId: dara.String(sg),
					Servers:       items,
				})
			}, func(r *nlbsdk.RemoveServersFromServerGroupResponse) *string {
				return r.Body.JobId
			})
		case nlbActionUpdateServers:
			items := mapServerItems(servers, func(s nlbServer) *nlbsdk.UpdateServerGroupServersAttributeRequestServers {
				return &nlbsdk.UpdateServerGroupServersAttributeRequestServers{
					ServerType: dara.String(nlbServerGroupTypeIP), ServerId: dara.String(s.IP),
					ServerIp: dara.String(s.IP), Port: dara.Int32(int32(s.Port)), Weight: dara.Int32(int32(s.Weight)),
				}
			})
			return execMemberWrite(func() (*nlbsdk.UpdateServerGroupServersAttributeResponse, error) {
				return c.UpdateServerGroupServersAttribute(&nlbsdk.UpdateServerGroupServersAttributeRequest{
					ClientToken:   dara.String(uuid.NewString()),
					RegionId:      dara.String(region),
					ServerGroupId: dara.String(sg),
					Servers:       items,
				})
			}, func(r *nlbsdk.UpdateServerGroupServersAttributeResponse) *string {
				return r.Body.JobId
			})
		}
		return "", fmt.Errorf("NLB %s is not a member write", action)
	})
}

// writeNLBAttr updates the scheduling algorithm of an existing NLB server group.
func (a *aliyun) writeNLBAttr(region, owner, sgID, sched string) error {
	return a.nlbWrite(region, owner, nlbActionUpdateGroup, sgID, func(c *nlbsdk.Client) (string, error) {
		request := &nlbsdk.UpdateServerGroupAttributeRequest{
			RegionId:      dara.String(region),
			ClientToken:   dara.String(uuid.NewString()),
			ServerGroupId: dara.String(sgID),
			Scheduler:     dara.String(sched),
		}
		response, err := c.UpdateServerGroupAttribute(request)
		if err != nil {
			return "", err
		}
		return value(response.Body.JobId), nil
	})
}

// getNLBSegmentIngress resolves the parent Ingress UID for Ingress-owned port segments
// so shrunk or retired segment ports on the same Ingress can be tracked together.
func (a *aliyun) getNLBSegmentIngress(l *networkextensionv1.Listener) (*networkextensionv1.Ingress, string, error) {
	if l.Spec.EndPort == 0 || l.Labels[networkextensionv1.LabelKeyForOwnerKind] != constant.KindIngress {
		return nil, string(l.UID), nil
	}
	ingress := &networkextensionv1.Ingress{}
	key := types.NamespacedName{Namespace: l.Namespace, Name: l.Status.Ingress}
	if err := a.kubeClient.Get(context.Background(), key, ingress); err != nil {
		return nil, "", fmt.Errorf("get Ingress %s for NLB segment: %w", key, err)
	}
	return ingress, string(ingress.UID), nil
}

// ensureNLB reconciles one single-port or segment Listener against Aliyun NLB.
// For Ingress-owned segment listeners, retired listeners and server groups from shrunk ranges
// or protocol switches are removed before ensuring the active ports.
func (a *aliyun) ensureNLB(region string, l *networkextensionv1.Listener, want nlbEnsureWant) (string, error) {
	// Resolve the owning UID (Ingress UID for Ingress-owned segments, Listener UID otherwise).
	ingress, uid, err := a.getNLBSegmentIngress(l)
	if err != nil {
		return "", err
	}
	// Query existing server groups tagged with the owning UID.
	groups, err := a.listNLBServerGroups(region, uid)
	if err != nil {
		return "", wrapTransientErr(err)
	}
	// List all listeners on the LB (without UID filter) to detect foreign port conflicts.
	listeners, err := a.queryNLBListeners(region, l.Spec.LoadbalancerID, "")
	if err != nil {
		return "", wrapTransientErr(err)
	}
	owner, scope := nlbListenerName(l), ""
	if ingress != nil {
		// Scope group names by LB ID so Ingress segments on different NLB instances stay isolated.
		scope = l.Spec.LoadbalancerID + "|"
		// Remove listeners and server groups belonging to shrunk or protocol-switched segments first.
		retired, err := a.retiredNLBGroupNames(region, l, ingress, want.ListenerProtocol)
		if err != nil {
			return "", err
		}
		if err := a.removeNLBListeners(region, owner, uid, retiredNLBListeners(listeners, uid, scope, retired), 0, 0, ""); err != nil {
			return "", err
		}
		if err := a.removeNLBGroups(region, owner, groups, nil, retired); err != nil {
			return "", err
		}
	}
	return a.syncNLBPorts(region, l, uid, owner, scope, want, groups, listeners)
}

// syncNLBPorts ensures every port in [Port, EndPort] before cleaning up obsolete listeners/groups.
// Returns comma-separated listener IDs once all ports in the range are Running and synced.
func (a *aliyun) syncNLBPorts(region string, l *networkextensionv1.Listener, uid, owner, scope string,
	want nlbEnsureWant, groups []*nlbServerGroup, listeners []*nlbListener) (string, error) {
	// Single-port listeners set EndPort to 0; normalize to [Port, Port].
	end := l.Spec.EndPort
	if end == 0 {
		end = l.Spec.Port
	}
	ids, keepGroups, portErr := a.ensureNLBPorts(region, l, uid, owner, scope, want, groups, listeners, end)
	if portErr != nil {
		// Defer orphan cleanup until all target ports succeed so sibling groups are not dropped mid-flight.
		return "", portErr
	}
	// Single-port listeners do not perform segment orphan cleanup.
	if keepGroups == nil {
		return strings.Join(ids, ","), nil
	}
	// Clean up out-of-range listeners first, then unreferenced server groups.
	if err := a.removeNLBListeners(region, owner, uid, listeners, l.Spec.Port, end, want.ListenerProtocol); err != nil {
		return "", err
	}
	if err := a.removeNLBGroups(region, owner, groups, keepGroups, nil); err != nil {
		return "", err
	}
	return strings.Join(ids, ","), nil
}

// ensureNLBPorts reconciles each sub-port sequentially and aggregates hard/pending errors.
func (a *aliyun) ensureNLBPorts(region string, l *networkextensionv1.Listener, uid, owner, scope string,
	want nlbEnsureWant, groups []*nlbServerGroup, listeners []*nlbListener, end int) ([]string, map[string]bool, error) {
	byPort := make(map[int]*nlbListener)
	for _, cur := range listeners {
		if strings.EqualFold(cur.Protocol, want.ListenerProtocol) {
			byPort[cur.Port] = cur
		}
	}
	ids := make([]string, 0, end-l.Spec.Port+1)
	var keepGroups map[string]bool
	if scope == "" {
		keepGroups = make(map[string]bool)
	}
	var portErr error
	vpc := ""
	for port := l.Spec.Port; port <= end; port++ {
		child := want
		if end > l.Spec.Port {
			child.Backends = nlbPortBackends(want.Backends, port-l.Spec.Port)
		}
		name := serverGroupName(uid, scope+strconv.Itoa(port), want.ServerGroupProtocol)
		id, groupID, err := a.ensureNLBPort(region, l.Spec.LoadbalancerID, uid, owner, name, port,
			child, byPort[port], groups, &vpc)
		if err != nil {
			// Preserve the first hard error over any pending error so terminal failures surface immediately.
			if portErr == nil || isPending(portErr) {
				portErr = err
			}
			continue
		}
		ids = append(ids, id)
		if keepGroups != nil {
			keepGroups[groupID] = true
		}
	}
	return ids, keepGroups, portErr
}

// nlbPortBackends shifts each backend port by offset for segment sub-ports.
func nlbPortBackends(backends []networkextensionv1.ListenerBackend, offset int) []networkextensionv1.ListenerBackend {
	var perPort []networkextensionv1.ListenerBackend
	for _, b := range backends {
		b.Port += offset
		perPort = append(perPort, b)
	}
	return perPort
}

// ensureNLBPort ensures the server group, backend members, and listener for a single port.
// Refuses to touch existing listeners whose UID tag does not match uid.
func (a *aliyun) ensureNLBPort(region, lbID, uid, owner, name string, port int, want nlbEnsureWant,
	cur *nlbListener, groups []*nlbServerGroup, vpc *string) (string, string, error) {
	if cur != nil && cur.Tags[nlbTagKeyListenerUID] != uid {
		return "", "", fmt.Errorf("NLB port %d on %s is occupied by another listener %s", port, lbID, cur.ID)
	}
	group := findMatchingNLBGroup(groups, name, want.ServerGroupProtocol)
	if group == nil {
		// Resolve the NLB's VPC ID lazily on first missing server group.
		if *vpc == "" {
			lb, err := a.getNLB(region, lbID)
			if err != nil {
				return "", "", wrapTransientErr(err)
			}
			*vpc = lb.VPCID
		}
		id, err := a.createNLBServerGroup(region, owner, uid, *vpc, name, want)
		if err != nil {
			return "", "", wrapTransientErr(err)
		}
		return "", "", pendingErr(nlbActionCreateServerGroup, id, "creating")
	}
	// Reconcile server group attributes and backend members before creating or rebinding the listener.
	groupID, err := a.ensureNLBGroup(region, owner, want, group)
	if err != nil {
		return "", "", err
	}
	id, err := a.ensureNLBListener(region, lbID, uid, owner, groupID, port, want, cur)
	return id, groupID, err
}

// ensureNLBGroup reconciles server group availability, scheduler, and backend members.
// Waits until the group is Available before mutating its scheduler or backend list.
func (a *aliyun) ensureNLBGroup(region, owner string, want nlbEnsureWant, found *nlbServerGroup) (string, error) {
	if found.ID == "" || found.Status != aliyunAvailable {
		return "", pendingErr("EnsureServerGroup", found.ID, found.Status)
	}
	if !strings.EqualFold(want.Scheduler, found.Scheduler) {
		if err := a.writeNLBAttr(region, owner, found.ID, want.Scheduler); err != nil {
			return "", wrapTransientErr(err)
		}
		return "", pendingErr(nlbActionUpdateGroup, found.ID, "updating")
	}
	if err := syncMemberChunks(owner, found.ID, want.Backends,
		func(id string) ([]*nlbServer, error) { return a.listNLBServers(region, id) },
		func(action, id string, batch []nlbServer) error {
			return a.writeNLBServers(region, owner, action, id, batch)
		},
		nlbMemberBatch, nil,
	); err != nil {
		return "", err
	}
	return found.ID, nil
}

// findMatchingNLBGroup returns the server group matching both name and backend protocol.
func findMatchingNLBGroup(groups []*nlbServerGroup, name, proto string) *nlbServerGroup {
	for _, g := range groups {
		if g.Name == name && strings.EqualFold(g.Protocol, proto) {
			return g
		}
	}
	return nil
}

// ensureNLBListener creates, validates, or rebinds a cloud NLB listener.
func (a *aliyun) ensureNLBListener(region, lbID, uid, owner, sgID string, port int,
	want nlbEnsureWant, cur *nlbListener) (string, error) {
	if cur == nil {
		id, err := a.createNLBListener(region, owner, lbID, port, sgID, uid, want)
		if isPortConflictError(err) {
			return "", fmt.Errorf("NLB port %d on %s is already occupied: %w", port, lbID, err)
		}
		if err != nil {
			return "", wrapTransientErr(err)
		}
		return "", pendingErr(nlbActionCreateListener, id, "creating")
	}
	// Keep stopped or provisioning listeners as pending rather than auto-starting them.
	if cur.ID == "" || cur.Status != aliyunRunning {
		return "", pendingErr("EnsureListener", cur.ID, cur.Status)
	}
	if cur.ServerGroupID != sgID {
		if err := a.updateNLBListener(region, owner, cur.ID, sgID); err != nil {
			return "", wrapTransientErr(err)
		}
		return "", pendingErr(nlbActionUpdateListener, cur.ID, "updating")
	}
	return cur.ID, nil
}

// removeNLBListeners deletes owned listeners outside the active [start, end] range and protocol.
// Ignores 404 NotFound responses so deletion remains idempotent across retries.
func (a *aliyun) removeNLBListeners(region, owner, uid string, listeners []*nlbListener,
	start, end int, protocol string) error {
	var pending error
	for _, cur := range listeners {
		if cur.Tags[nlbTagKeyListenerUID] != uid ||
			(cur.Port >= start && cur.Port <= end && strings.EqualFold(cur.Protocol, protocol)) {
			continue
		}
		// Skip issuing DeleteListener again if the listener is already in Deleting state.
		if cur.Status != aliyunDeleting {
			err := a.deleteNLBListener(region, owner, cur.ID)
			if isNotFoundError(err, nlbCodeListenerNotFound) || isNotFoundError(err, nlbCodeLoadBalancerNotFound) {
				continue
			}
			if err != nil {
				return wrapTransientErr(err)
			}
		}
		pending = pendingErr(nlbActionDeleteListener, cur.ID, aliyunDeleting)
	}
	return pending
}

// removeNLBGroups deletes unused owned server groups not in keepIDs (or matching retiredNames).
// Returns a pending error while any deletion is still in progress.
func (a *aliyun) removeNLBGroups(region, owner string, groups []*nlbServerGroup, keepIDs, retiredNames map[string]bool) error {
	var pending error
	for _, group := range groups {
		// Skip active groups in keepIDs or groups outside the explicit retiredNames filter.
		if keepIDs[group.ID] || (retiredNames != nil && !retiredNames[group.Name]) {
			continue
		}
		// Only issue a delete request when the server group is not already Deleting.
		if group.Status != aliyunDeleting {
			err := wrapTransientErr(a.deleteNLBServerGroup(region, owner, group.ID))
			if isNotFoundError(err, nlbCodeServerGroupNotFound) {
				continue
			}
			if err != nil {
				if !isPending(err) {
					return err
				}
				pending = err
				continue
			}
		}
		pending = pendingErr(nlbActionDeleteServerGroup, group.ID, aliyunDeleting)
	}
	return pending
}

// deleteNLB deletes all NLB listeners and server groups owned by l.
// Uses Ingress UID scoping for Ingress-owned segments so sibling active segments are preserved.
func (a *aliyun) deleteNLB(region string, l *networkextensionv1.Listener) error {
	ingress, uid, err := a.getNLBSegmentIngress(l)
	if err != nil {
		if k8serrors.IsNotFound(errors.Unwrap(err)) {
			return a.deleteOrphanNLBSegment(region, l)
		}
		return err
	}
	owner := nlbListenerName(l)
	// Query listeners tagged with the owning UID; ignore LB-not-found if the NLB was already removed.
	listeners, err := a.queryNLBListeners(region, l.Spec.LoadbalancerID, uid)
	if err != nil && !isNotFoundError(err, nlbCodeLoadBalancerNotFound) {
		return wrapTransientErr(err)
	}
	var retired map[string]bool
	if ingress != nil {
		// Restrict deletion to retired ports so other active segments on the same Ingress remain intact.
		retired, err = a.retiredNLBGroupNames(region, l, ingress, "")
		if err != nil {
			return err
		}
		listeners = retiredNLBListeners(listeners, uid, l.Spec.LoadbalancerID+"|", retired)
	}
	// Delete listeners first so server groups become unreferenced before group deletion.
	if err := a.removeNLBListeners(region, owner, uid, listeners, 0, 0, ""); err != nil {
		return err
	}
	groups, err := a.listNLBServerGroups(region, uid)
	if err != nil {
		return wrapTransientErr(err)
	}
	return a.removeNLBGroups(region, owner, groups, nil, retired)
}

// deleteOrphanNLBSegment cleans up cloud listeners recorded in l.Status.ListenerID when the parent Ingress is gone.
// Unblocks finalizer removal if no recorded listener IDs remain on the load balancer.
func (a *aliyun) deleteOrphanNLBSegment(region string, l *networkextensionv1.Listener) error {
	idSet := make(map[string]bool)
	for _, id := range strings.Split(l.Status.ListenerID, ",") {
		if id = strings.TrimSpace(id); id != "" {
			idSet[id] = true
		}
	}
	if len(idSet) == 0 {
		return nil
	}
	listeners, err := a.queryNLBListeners(region, l.Spec.LoadbalancerID, "")
	if isNotFoundError(err, nlbCodeLoadBalancerNotFound) {
		return nil
	}
	if err != nil {
		return wrapTransientErr(err)
	}
	byUID := make(map[string][]*nlbListener)
	for _, cur := range listeners {
		if uid := cur.Tags[nlbTagKeyListenerUID]; idSet[cur.ID] && uid != "" {
			byUID[uid] = append(byUID[uid], cur)
		}
	}
	owner := nlbListenerName(l)
	for uid, matched := range byUID {
		if err := a.removeNLBListeners(region, owner, uid, matched, 0, 0, ""); err != nil {
			return err
		}
	}
	return nil
}

// retiredNLBGroupNames computes server group names in [Port, EndPort] no longer claimed by ingress.
// Preserves groups still referenced by active segment PortMappings when ingress is not deleting.
func (a *aliyun) retiredNLBGroupNames(region string, l *networkextensionv1.Listener, ingress *networkextensionv1.Ingress,
	keepProtocol string) (map[string]bool, error) {
	uid, scope := string(ingress.UID), l.Spec.LoadbalancerID+"|"
	retired := make(map[string]bool)
	var mappings []networkextensionv1.IngressPortMapping
	// When the Ingress is not deleting and still targets this LB, inspect active PortMappings.
	if ingress.DeletionTimestamp == nil {
		active, err := a.ingressTargetsNLB(region, l.Spec.LoadbalancerID, ingress)
		if err != nil {
			return nil, err
		}
		if active {
			mappings = ingress.Spec.PortMappings
		}
	}
	// Check both TCP and UDP so protocol switches on the same port range also retire old groups.
	for _, protocol := range []string{constant.ProtocolTCP, constant.ProtocolUDP} {
		if protocol == keepProtocol {
			continue
		}
		for port := l.Spec.Port; port <= l.Spec.EndPort; port++ {
			if !nlbSegmentUsesPort(mappings, protocol, port) {
				retired[serverGroupName(uid, scope+strconv.Itoa(port), protocol)] = true
			}
		}
	}
	return retired, nil
}

func (a *aliyun) ingressTargetsNLB(region, lbID string, ingress *networkextensionv1.Ingress) (bool, error) {
	targets, byID := ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs]
	if !byID {
		targets = ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceNames]
	}
	var candidates []string
	for _, target := range strings.Split(targets, ",") {
		targetRegion, name, qualified := strings.Cut(target, constant.DelimiterForLbID)
		if !qualified {
			targetRegion, name = a.defaultRegion, target
		}
		if targetRegion == region {
			candidates = append(candidates, name)
		}
	}
	if byID {
		return slices.Contains(candidates, lbID), nil
	}
	if len(candidates) == 0 {
		return false, nil
	}
	// Read the current LB name under the same identity and region used for its listeners.
	lb, err := a.getNLB(region, lbID)
	if errors.Is(err, cloud.ErrLoadbalancerNotFound) {
		return false, nil
	}
	if err != nil {
		return false, wrapTransientErr(err)
	}
	return slices.Contains(candidates, lb.Name), nil
}

// nlbSegmentUsesPort reports whether any active segment PortMapping on the Ingress still claims (protocol, port).
func nlbSegmentUsesPort(mappings []networkextensionv1.IngressPortMapping, protocol string, port int) bool {
	for _, mapping := range mappings {
		if mapping.IgnoreSegment || mapping.SegmentLength <= 1 || !strings.EqualFold(mapping.Protocol, protocol) {
			continue
		}
		start, end := getIngressPortMappingRange(mapping)
		if port >= start && port < end {
			return true
		}
	}
	return false
}

// retiredNLBListeners filters listeners whose derived server group names are in the retired set.
func retiredNLBListeners(listeners []*nlbListener, uid, scope string, retired map[string]bool) []*nlbListener {
	var result []*nlbListener
	for _, cur := range listeners {
		if retired[serverGroupName(uid, scope+strconv.Itoa(cur.Port), cur.Protocol)] {
			result = append(result, cur)
		}
	}
	return result
}

// ListenerDeleter wraps UID-based deletion with cached load balancer metadata lookup.
// After a cache hit, a deletion error before the polling budget is exhausted triggers a cloud lookup.
// If the load balancer is gone, it evicts the stale cache entry and retries removal to clean up orphaned server groups.
func ListenerDeleter(lbClient cloud.LoadBalance, lbIDCache, lbNameCache *gocache.Cache) func(string, string, string, func() error) error {
	return func(namespace, region, lbID string, remove func() error) error {
		key := cloud.LBCacheKey(constant.CloudAliyun, lbClient, namespace, region, lbID)
		if lbIDCache != nil {
			if obj, ok := lbIDCache.Get(key); ok {
				cached, ok := obj.(*cloud.LoadBalanceObject)
				if !ok {
					return fmt.Errorf("cached object for %s is not LoadBalanceObject", key)
				}
				return retryLBTargetDeletion(lbClient, lbIDCache, lbNameCache, namespace, region, lbID, key, cached, remove)
			}
		}
		lb, err := describeDeleteTarget(lbClient, namespace, region, lbID)
		if err != nil && !errors.Is(err, cloud.ErrLoadbalancerNotFound) {
			return fmt.Errorf("cloud lb client DescribeLoadBalancer failed, err %w", err)
		}
		if lb != nil {
			cacheDeleteTarget(lbIDCache, lbClient, namespace, lb.LbID, lb)
			cacheDeleteTarget(lbNameCache, lbClient, namespace, lb.Name, lb)
		}
		return remove()
	}
}

func cacheDeleteTarget(cache *gocache.Cache, lbClient cloud.LoadBalance, namespace, target string, lb *cloud.LoadBalanceObject) {
	if cache != nil && target != "" {
		cache.SetDefault(cloud.LBCacheKey(constant.CloudAliyun, lbClient, namespace, lb.Region, target), lb)
	}
}

func describeDeleteTarget(lbClient cloud.LoadBalance, namespace, region, lbID string) (*cloud.LoadBalanceObject, error) {
	layer := constant.ProtocolLayerTransport
	if isALBID(lbID) {
		layer = constant.ProtocolLayerApplication
	}
	if lbClient.IsNamespaced() {
		return lbClient.DescribeLoadBalancerWithNs(namespace, region, lbID, "", layer)
	}
	return lbClient.DescribeLoadBalancer(region, lbID, "", layer)
}

func retryLBTargetDeletion(lbClient cloud.LoadBalance, lbIDCache, lbNameCache *gocache.Cache,
	namespace, region, lbID, key string, cached *cloud.LoadBalanceObject, remove func() error) error {
	err := remove()
	if err == nil || errors.Is(err, errWaitTimeout) {
		return err
	}
	if _, lookupErr := describeDeleteTarget(lbClient, namespace, region, lbID); !errors.Is(lookupErr, cloud.ErrLoadbalancerNotFound) {
		return err
	}
	if lbID != "" {
		lbIDCache.Delete(key)
	}
	if lbNameCache != nil && cached.Name != "" {
		lbNameCache.Delete(cloud.LBCacheKey(constant.CloudAliyun, lbClient, namespace, region, cached.Name))
	}
	// Server groups can outlive their load balancer, so retry cleanup once the cache is invalidated.
	return remove()
}
