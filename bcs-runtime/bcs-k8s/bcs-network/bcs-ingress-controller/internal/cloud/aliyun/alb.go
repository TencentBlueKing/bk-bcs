/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License").
 */

package aliyun

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	albsdk "github.com/alibabacloud-go/alb-20200616/v2/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/alibabacloud-go/darabonba-openapi/v2/models"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/google/uuid"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	albLBNotFound        = "ResourceNotFound.LoadBalancer"
	albListenerNotFound  = "ResourceNotFound.Listener"
	albGroupNotFound     = "ResourceNotFound.ServerGroup"
	albRuleNotFound      = "ResourceNotFound.Rule"
	albForwardGroup      = "ForwardGroup"
	albMaxRulePriority   = 10000
	albMemberUpdateBatch = 40
	albVPCCIDRCacheTTL   = time.Minute
)

type albListener = albsdk.ListListenersResponseBodyListeners
type albGroup = albsdk.ListServerGroupsResponseBodyServerGroups
type albRule = albsdk.ListRulesResponseBodyRules

// ensureALB waits for member readiness before publishing references to server groups.
// The default group must exist before the Listener can be created.
// Request rules must reflect the new group IDs before old groups can be removed.
// A pending result defers readiness until the next pass reads fresh cloud state.
func (a *aliyun) ensureALB(region string, l *networkextensionv1.Listener, want albEnsureWant) (string, error) {
	uid, owner := string(l.UID), nlbListenerName(l)
	cur, err := a.findALBListener(region, l, uid)
	if err != nil {
		return "", err
	}
	groups, err := a.listALBGroups(region, uid)
	if err != nil {
		return "", wrapTransientErr(err)
	}
	groupIDs, err := a.ensureALBGroups(region, l.Spec.LoadbalancerID, uid, owner, want.Groups, groups)
	if err != nil {
		return "", err
	}
	id, err := a.ensureALBListener(region, l, want, cur, groupIDs[0])
	if err != nil {
		return "", err
	}
	if err := a.syncALBRules(region, owner, id, uid, want.Rules, groupIDs); err != nil {
		return "", err
	}
	if err := a.removeALBGroups(region, owner, groups, groupIDs); err != nil {
		return "", err
	}
	return id, nil
}

// findALBListener selects by frontend port and verifies the Kubernetes ownership tag.
func (a *aliyun) findALBListener(region string, l *networkextensionv1.Listener, uid string) (*albListener, error) {
	listeners, err := a.listALBListeners(region, l.Spec.LoadbalancerID)
	if err != nil {
		return nil, wrapTransientErr(err)
	}
	for _, cur := range listeners {
		if int(dara.Int32Value(cur.ListenerPort)) != l.Spec.Port {
			continue
		}
		// A shared ALB can already have a listener on this port from another cluster.
		if collectTags(cur.Tags, albListenerTag)[nlbTagKeyListenerUID] != uid {
			return nil, fmt.Errorf("ALB port %d on %s is already occupied", l.Spec.Port, l.Spec.LoadbalancerID)
		}
		return cur, nil
	}
	return nil, nil
}

// listALBListeners lists all pages for the specified load balancer.
// Ownership filtering stays with the caller because an unowned listener can occupy the port.
func (a *aliyun) listALBListeners(region, lb string) ([]*albListener, error) {
	var listeners []*albListener
	err := pageSDK(a, region, "ALB", "ListListeners", a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.ListListenersResponse, error) {
			req := &albsdk.ListListenersRequest{
				LoadBalancerIds: []*string{dara.String(lb)}, MaxResults: dara.Int32(nlbPageSize),
			}
			if token != "" {
				req.NextToken = dara.String(token)
			}
			return c.ListListeners(req)
		}, func(response *albsdk.ListListenersResponse) string {
			listeners = append(listeners, response.Body.Listeners...)
			return value(response.Body.NextToken)
		})
	return listeners, err
}

// albListenerTag adapts the generated listener tag to the shared tag reader.
func albListenerTag(tag *albsdk.ListListenersResponseBodyListenersTags) (*string, *string) {
	return tag.Key, tag.Value
}

// ensureALBListener waits for the cloud Listener to reach Running before checking its settings.
// An incompatible immutable protocol is handled by deleting the current cloud listener.
// A missing desired certificate skips the certificate read for this listener.
func (a *aliyun) ensureALBListener(region string, l *networkextensionv1.Listener,
	want albEnsureWant, cur *albListener, groupID string) (string, error) {
	owner := nlbListenerName(l)
	if cur == nil {
		return "", a.createALBListener(region, l, want, groupID)
	}
	id, status := value(cur.ListenerId), value(cur.ListenerStatus)
	if status != aliyunRunning {
		return "", pendingErr("EnsureListener", id, status)
	}
	if value(cur.ListenerProtocol) != want.Protocol {
		// The protocol of an ALB listener is immutable.
		return "", a.deleteALBListener(region, owner, id)
	}
	if want.CertID == "" {
		return id, nil
	}
	return a.syncALBCert(region, owner, id, want.CertID)
}

// createALBListener attaches the default action in the same request that creates the listener.
// The owner UID tag lets later readback distinguish this resource on a shared ALB.
// The HTTPS certificate is sent at creation when one was supplied.
func (a *aliyun) createALBListener(region string, l *networkextensionv1.Listener, want albEnsureWant, groupID string) error {
	req := &albsdk.CreateListenerRequest{
		ClientToken:      dara.String(uuid.NewString()),
		LoadBalancerId:   dara.String(l.Spec.LoadbalancerID),
		ListenerPort:     dara.Int32(int32(l.Spec.Port)),
		ListenerProtocol: dara.String(want.Protocol),
		DefaultActions: []*albsdk.CreateListenerRequestDefaultActions{{
			Type: dara.String(albForwardGroup),
			ForwardGroupConfig: &albsdk.CreateListenerRequestDefaultActionsForwardGroupConfig{
				ServerGroupTuples: []*albsdk.CreateListenerRequestDefaultActionsForwardGroupConfigServerGroupTuples{{
					ServerGroupId: dara.String(groupID),
				}},
			},
		}},
		Tag: []*albsdk.CreateListenerRequestTag{{
			Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(string(l.UID)),
		}},
	}
	if want.CertID != "" {
		req.Certificates = []*albsdk.CreateListenerRequestCertificates{{CertificateId: dara.String(want.CertID)}}
	}
	return a.albChange(region, nlbListenerName(l), nlbActionCreateListener, l.Spec.LoadbalancerID,
		func(c *albsdk.Client) error { _, err := c.CreateListener(req); return err })
}

// syncALBCert reads the effective certificate from the listener attributes endpoint.
// A missing resource during readback is pending because a list result may become visible first.
// The listener is reported ready only when the observed certificate set matches the request.
func (a *aliyun) syncALBCert(region, owner, id, certID string) (string, error) {
	c, err := a.albClient(region)
	if err != nil {
		return "", err
	}
	const action = "GetListenerAttribute"
	a.acceptRequest(action)
	start := time.Now()
	response, err := c.GetListenerAttribute(&albsdk.GetListenerAttributeRequest{ListenerId: dara.String(id)})
	reportRequest("ALB."+action, start, err)
	if isNotFoundError(err, albListenerNotFound) {
		return "", pendingErr(action, id, "not visible")
	}
	if err != nil {
		return "", wrapTransientErr(err)
	}
	if albCertMatches(response.Body.Certificates, certID) {
		return id, nil
	}
	req := &albsdk.UpdateListenerAttributeRequest{
		ClientToken: dara.String(uuid.NewString()), ListenerId: dara.String(id),
		Certificates: []*albsdk.UpdateListenerAttributeRequestCertificates{{CertificateId: dara.String(certID)}},
	}
	return "", a.albChange(region, owner, nlbActionUpdateListener, id,
		func(c *albsdk.Client) error { _, err := c.UpdateListenerAttribute(req); return err })
}

// albCertMatches requires exactly the single certificate configured by the Listener.
func albCertMatches(certs []*albsdk.GetListenerAttributeResponseBodyCertificates, certID string) bool {
	return len(certs) == 1 && value(certs[0].CertificateId) == certID
}

// albChange marks an accepted mutation pending so reconciliation waits for readback.
func (a *aliyun) albChange(region, owner, action, target string, call func(*albsdk.Client) error) error {
	if err := a.albWrite(region, owner, action, target, call); err != nil {
		return err
	}
	return pendingErr(action, target, "updating")
}

// albWrite applies shared request accounting and retryable error classification to ALB writes.
func (a *aliyun) albWrite(region, owner, action, target string, call func(*albsdk.Client) error) error {
	return wrapTransientErr(sdkWrite(a, region, "ALB", owner, action, target, a.albClient,
		func(c *albsdk.Client) (string, error) { return "", call(c) }))
}

// deleteALBListener submits a delete for the cloud resource ID read by its caller.
// The asynchronous delete is confirmed by a subsequent list.
func (a *aliyun) deleteALBListener(region, owner, id string) error {
	return a.albChange(region, owner, nlbActionDeleteListener, id, func(c *albsdk.Client) error {
		_, err := c.DeleteListener(&albsdk.DeleteListenerRequest{
			ListenerId: dara.String(id), ClientToken: dara.String(uuid.NewString()),
		})
		return err
	})
}

// deleteALB removes only resources tagged with this Kubernetes Listener UID.
// The listener owns its request rules and their group references.
// Once the listener is absent, deletion can proceed even if the load balancer itself was removed.
func (a *aliyun) deleteALB(region string, l *networkextensionv1.Listener) error {
	uid, owner := string(l.UID), nlbListenerName(l)
	listeners, err := a.listALBListeners(region, l.Spec.LoadbalancerID)
	if err != nil && !isNotFoundError(err, albLBNotFound) {
		return wrapTransientErr(err)
	}
	for _, cur := range listeners {
		if collectTags(cur.Tags, albListenerTag)[nlbTagKeyListenerUID] != uid {
			continue
		}
		id := value(cur.ListenerId)
		if value(cur.ListenerStatus) == aliyunDeleting {
			return pendingErr(nlbActionDeleteListener, id, aliyunDeleting)
		}
		if err := a.deleteALBListener(region, owner, id); !isNotFoundError(err, albListenerNotFound) {
			return err
		}
	}
	// Deleting an ALB listener also deletes its rules. The group can only be removed after the listener disappears.
	groups, err := a.listALBGroups(region, uid)
	if err != nil {
		return wrapTransientErr(err)
	}
	return a.removeALBGroups(region, owner, groups, nil)
}

// listALBGroups scopes reuse and cleanup to the Kubernetes Listener UID.
// A Listener recreated with the same name receives a new UID and its own groups.
func (a *aliyun) listALBGroups(region, uid string) ([]*albGroup, error) {
	var groups []*albGroup
	err := pageSDK(a, region, "ALB", "ListServerGroups", a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.ListServerGroupsResponse, error) {
			req := &albsdk.ListServerGroupsRequest{
				MaxResults: dara.Int32(nlbPageSize),
				Tag: []*albsdk.ListServerGroupsRequestTag{{
					Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid),
				}},
			}
			if token != "" {
				req.NextToken = dara.String(token)
			}
			return c.ListServerGroups(req)
		}, func(response *albsdk.ListServerGroupsResponse) string {
			for _, g := range response.Body.ServerGroups {
				tags := collectTags(g.Tags, func(t *albsdk.ListServerGroupsResponseBodyServerGroupsTags) (*string, *string) {
					return t.Key, t.Value
				})
				if tags[nlbTagKeyListenerUID] == uid {
					groups = append(groups, g)
				}
			}
			return value(response.Body.NextToken)
		})
	return groups, err
}

// ensureALBGroups resolves the desired group names in the order used by Listener actions.
// Pending groups allow other groups to advance, but the IDs are usable only on success.
// VPC prefixes are loaded once per pass when a group first needs IP classification.
func (a *aliyun) ensureALBGroups(region, lbID, uid, owner string, wanted []albGroupWant,
	groups []*albGroup) ([]string, error) {
	byName := make(map[string]*albGroup, len(groups))
	for _, g := range groups {
		byName[value(g.ServerGroupName)] = g
	}
	ids := make([]string, len(wanted))
	var prefixes []netip.Prefix
	var pending error
	for i, want := range wanted {
		name := serverGroupName(uid, want.Scope, want.Protocol)
		group := byName[name]
		var err error
		switch {
		case group == nil:
			err = a.createALBGroup(region, lbID, uid, owner, name, want.Protocol)
		case value(group.ServerGroupStatus) != aliyunAvailable:
			err = pendingErr("EnsureServerGroup", value(group.ServerGroupId), value(group.ServerGroupStatus))
		default:
			if len(want.Backends) != 0 && prefixes == nil {
				prefixes, err = a.albVPCCIDRs(region, value(group.VpcId))
				if err != nil {
					return nil, wrapTransientErr(err)
				}
			}
			ids[i] = value(group.ServerGroupId)
			err = a.syncALBMembers(region, owner, ids[i], want.Backends, prefixes)
		}
		if err == nil {
			continue
		}
		if !isPending(err) {
			return nil, err
		}
		pending = err
	}
	return ids, pending
}

// createALBGroup creates an IP server group in the load balancer's VPC.
// Membership and forwarding are reconciled on later passes once the new group is available.
func (a *aliyun) createALBGroup(region, lbID, uid, owner, name, protocol string) error {
	lb, err := a.getALB(region, lbID)
	if err != nil {
		return err
	}
	// ALB rejected group creation in ACK when either config was omitted.
	// Send both explicitly disabled for the default group and for route groups.
	req := &albsdk.CreateServerGroupRequest{
		ClientToken:     dara.String(uuid.NewString()),
		ServerGroupName: dara.String(name),
		ServerGroupType: dara.String("Ip"),
		Protocol:        dara.String(protocol),
		VpcId:           dara.String(lb.VPCID),
		HealthCheckConfig: &albsdk.CreateServerGroupRequestHealthCheckConfig{
			HealthCheckEnabled: dara.Bool(false),
		},
		StickySessionConfig: &albsdk.CreateServerGroupRequestStickySessionConfig{
			StickySessionEnabled: dara.Bool(false),
		},
		Tag: []*albsdk.CreateServerGroupRequestTag{{
			Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid),
		}},
	}
	return a.albChange(region, owner, nlbActionCreateServerGroup, name,
		func(c *albsdk.Client) error { _, err := c.CreateServerGroup(req); return err })
}

// removeALBGroups attempts each independent stale group in one pass.
// An in-flight deletion is recorded as pending while other groups can still be submitted.
// A missing group is complete. A hard failure stops the cleanup pass.
func (a *aliyun) removeALBGroups(region, owner string, groups []*albGroup, keepIDs []string) error {
	keep := make(map[string]bool, len(keepIDs))
	for _, id := range keepIDs {
		keep[id] = true
	}
	var pending error
	for _, g := range groups {
		id := value(g.ServerGroupId)
		if keep[id] {
			continue
		}
		if value(g.ServerGroupStatus) == aliyunDeleting {
			pending = pendingErr(nlbActionDeleteServerGroup, id, aliyunDeleting)
			continue
		}
		err := a.albChange(region, owner, nlbActionDeleteServerGroup, id, func(c *albsdk.Client) error {
			_, err := c.DeleteServerGroup(&albsdk.DeleteServerGroupRequest{
				ServerGroupId: dara.String(id), ClientToken: dara.String(uuid.NewString()),
			})
			return err
		})
		if isNotFoundError(err, albGroupNotFound) {
			continue
		}
		if !isPending(err) {
			return err
		}
		pending = err
	}
	return pending
}

// syncALBMembers uses shared member reconciliation for additions, weights and removals.
// ALB additionally compares whether IP targets were registered as remote.
func (a *aliyun) syncALBMembers(region, owner, id string, wanted []networkextensionv1.ListenerBackend,
	prefixes []netip.Prefix) error {
	remote, err := albRemoteFlags(wanted, prefixes)
	if err != nil {
		return err
	}
	return syncMemberChunks(owner, id, wanted,
		func(group string) ([]*nlbServer, error) { return a.listALBServers(region, group) },
		func(action, group string, batch []nlbServer) error {
			return a.writeALBServers(region, owner, action, group, batch)
		}, albMemberUpdateBatch, remote)
}

// albRemoteFlags classifies each backend address against the target VPC prefixes.
// Unmap IPv4-mapped addresses before checking them against IPv4 prefixes.
// Use the address and port as the member key so the diff matches the write model.
func albRemoteFlags(backends []networkextensionv1.ListenerBackend, prefixes []netip.Prefix) (map[memberKey]bool, error) {
	remote := make(map[memberKey]bool, len(backends))
	for _, b := range backends {
		ip, err := netip.ParseAddr(b.IP)
		if err != nil {
			return nil, fmt.Errorf("invalid ALB backend IP %q: %w", b.IP, err)
		}
		isRemote := true
		for _, prefix := range prefixes {
			if prefix.Contains(ip.Unmap()) {
				isRemote = false
				break
			}
		}
		remote[memberKey{b.IP, b.Port}] = isRemote
	}
	return remote, nil
}

// albVPCCIDRs caches successful group VPC reads across reconciliation passes.
// The cached prefixes are read-only and scoped to this client's identity.
func (a *aliyun) albVPCCIDRs(region, vpcID string) ([]netip.Prefix, error) {
	if vpcID == "" {
		return nil, errors.New("ALB server group has no VPC ID")
	}
	key := region + ":" + vpcID
	if cached, ok := a.albVPCCIDRCache.Get(key); ok {
		return cached.([]netip.Prefix), nil
	}
	config := a.sdkConfig(region)
	if a.testEndpoint == "" {
		config.Endpoint = dara.String("vpc." + region + ".aliyuncs.com")
	}
	c, err := openapi.NewClient(config)
	if err != nil {
		return nil, fmt.Errorf("create VPC client for %s: %w", region, err)
	}
	const action = "DescribeVpcs"
	params := &models.Params{
		Action: dara.String(action), Version: dara.String("2016-04-28"), Method: dara.String("POST"),
		Pathname: dara.String("/"), Protocol: dara.String("HTTPS"), Style: dara.String("RPC"),
		AuthType: dara.String("AK"), BodyType: dara.String("json"), ReqBodyType: dara.String("formData"),
	}
	req := &models.OpenApiRequest{Query: map[string]*string{
		"RegionId": dara.String(region), "VpcId": dara.String(vpcID),
	}}
	a.acceptRequest(action)
	start := time.Now()
	response, err := c.CallApi(params, req, &dara.RuntimeOptions{})
	reportRequest("VPC."+action, start, err)
	if err != nil {
		return nil, fmt.Errorf("describe VPC %s in %s: %w", vpcID, region, err)
	}
	prefixes, err := parseALBVPCCIDRs(response["body"], vpcID)
	if err != nil {
		return nil, err
	}
	a.albVPCCIDRCache.SetDefault(key, prefixes)
	return prefixes, nil
}

// parseALBVPCCIDRs collects primary, secondary and IPv6 ranges from the VPC response.
// A missing VPC fails the read instead of categorizing every member as remote.
func parseALBVPCCIDRs(body interface{}, vpcID string) ([]netip.Prefix, error) {
	var response struct {
		Vpcs struct {
			Vpc []struct {
				CidrBlock, Ipv6CidrBlock string
				SecondaryCidrBlocks      struct{ SecondaryCidrBlock []string }
				Ipv6CidrBlocks           struct {
					Ipv6CidrBlock []struct{ Ipv6CidrBlock string }
				}
			}
		}
	}
	if err := dara.Convert(body, &response); err != nil {
		return nil, fmt.Errorf("decode CIDRs for VPC %s: %w", vpcID, err)
	}
	if len(response.Vpcs.Vpc) == 0 {
		return nil, fmt.Errorf("DescribeVpcs did not return VPC %s", vpcID)
	}
	vpc := response.Vpcs.Vpc[0]
	cidrs := append([]string{vpc.CidrBlock, vpc.Ipv6CidrBlock}, vpc.SecondaryCidrBlocks.SecondaryCidrBlock...)
	for _, ipv6 := range vpc.Ipv6CidrBlocks.Ipv6CidrBlock {
		cidrs = append(cidrs, ipv6.Ipv6CidrBlock)
	}
	return parseVPCPrefixes(cidrs, vpcID)
}

// parseVPCPrefixes parses every nonempty range before classification begins.
// An invalid range could incorrectly classify local IPs as remote, so return its parse error.
func parseVPCPrefixes(cidrs []string, id string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, cidr := range cidrs {
		if cidr == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR returned for VPC %s: %w", id, err)
		}
		prefixes = append(prefixes, prefix)
	}
	if len(prefixes) == 0 {
		return nil, fmt.Errorf("DescribeVpcs returned no CIDRs for VPC %s", id)
	}
	return prefixes, nil
}

// listALBServers maps paginated cloud membership to the shared reconciliation model.
// The snapshot includes the observed remote-IP flag and member status for readback.
func (a *aliyun) listALBServers(region, id string) ([]*nlbServer, error) {
	var servers []*nlbServer
	err := pageSDK(a, region, "ALB", "ListServerGroupServers", a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.ListServerGroupServersResponse, error) {
			req := &albsdk.ListServerGroupServersRequest{
				ServerGroupId: dara.String(id), MaxResults: dara.Int32(nlbPageSize),
			}
			if token != "" {
				req.NextToken = dara.String(token)
			}
			return c.ListServerGroupServers(req)
		}, func(response *albsdk.ListServerGroupServersResponse) string {
			for _, s := range response.Body.Servers {
				servers = append(servers, &nlbServer{
					IP: value(s.ServerIp), Port: int(dara.Int32Value(s.Port)),
					Weight: int(dara.Int32Value(s.Weight)), Status: value(s.Status),
					Remote: dara.BoolValue(s.RemoteIpEnabled),
				})
			}
			return value(response.Body.NextToken)
		})
	return servers, err
}

// writeALBServers uses separate request models for member add, update and removal.
// ALB accepts the remote-IP flag on addition while a weight change uses the attribute endpoint.
func (a *aliyun) writeALBServers(region, owner, action, group string, servers []nlbServer) error {
	return a.albWrite(region, owner, action, group, func(c *albsdk.Client) error {
		id, token := dara.String(group), dara.String(uuid.NewString())
		switch action {
		case nlbActionAddServers:
			items := mapServerItems(servers, func(s nlbServer) *albsdk.AddServersToServerGroupRequestServers {
				return &albsdk.AddServersToServerGroupRequestServers{
					ServerType: dara.String("Ip"), ServerId: dara.String(s.IP), ServerIp: dara.String(s.IP),
					Port: dara.Int32(int32(s.Port)), Weight: dara.Int32(int32(s.Weight)),
					RemoteIpEnabled: dara.Bool(s.Remote),
				}
			})
			_, err := c.AddServersToServerGroup(&albsdk.AddServersToServerGroupRequest{
				ServerGroupId: id, ClientToken: token, Servers: items,
			})
			return err
		case nlbActionUpdateServers:
			items := mapServerItems(servers, func(s nlbServer) *albsdk.UpdateServerGroupServersAttributeRequestServers {
				return &albsdk.UpdateServerGroupServersAttributeRequestServers{
					ServerType: dara.String("Ip"), ServerId: dara.String(s.IP), ServerIp: dara.String(s.IP),
					Port: dara.Int32(int32(s.Port)), Weight: dara.Int32(int32(s.Weight)),
				}
			})
			_, err := c.UpdateServerGroupServersAttribute(&albsdk.UpdateServerGroupServersAttributeRequest{
				ServerGroupId: id, ClientToken: token, Servers: items,
			})
			return err
		case nlbActionRemoveServers:
			items := mapServerItems(servers, func(s nlbServer) *albsdk.RemoveServersFromServerGroupRequestServers {
				return &albsdk.RemoveServersFromServerGroupRequestServers{
					ServerType: dara.String("Ip"), ServerId: dara.String(s.IP), ServerIp: dara.String(s.IP),
					Port: dara.Int32(int32(s.Port)),
				}
			})
			_, err := c.RemoveServersFromServerGroup(&albsdk.RemoveServersFromServerGroupRequest{
				ServerGroupId: id, ClientToken: token, Servers: items,
			})
			return err
		default:
			return fmt.Errorf("ALB %s is not a member write", action)
		}
	})
}

// listALBRules reads only request rules associated with the target listener.
func (a *aliyun) listALBRules(region, id string) ([]*albRule, error) {
	var rules []*albRule
	err := pageSDK(a, region, "ALB", "ListRules", a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.ListRulesResponse, error) {
			req := &albsdk.ListRulesRequest{
				ListenerIds: []*string{dara.String(id)}, Direction: dara.String("Request"), MaxResults: dara.Int32(nlbPageSize),
			}
			if token != "" {
				req.NextToken = dara.String(token)
			}
			return c.ListRules(req)
		}, func(response *albsdk.ListRulesResponse) string {
			rules = append(rules, response.Body.Rules...)
			return value(response.Body.NextToken)
		})
	return rules, err
}

// syncALBRules indexes the cloud rules by the normalized host and path key.
// Desired rules are reconciled before stale rules so traffic can move to the new groups first.
// Reserve priorities from the entire readback when allocating the next new rule.
func (a *aliyun) syncALBRules(region, owner, id, uid string, wanted []albRouteWant, groups []string) error {
	rules, err := a.listALBRules(region, id)
	if err != nil {
		return wrapTransientErr(err)
	}
	byRoute := make(map[albRouteKey]*albRule, len(rules))
	used := make(map[int32]bool, len(rules))
	foreign := make(map[albRouteKey]bool)
	for _, rule := range rules {
		used[dara.Int32Value(rule.Priority)] = true
		key := albCloudRouteKey(rule)
		if ownedALBRule(rule, uid) {
			byRoute[key] = rule
		} else {
			foreign[key] = true
		}
	}
	for _, want := range wanted {
		if foreign[want.Key] {
			return fmt.Errorf("an unmanaged ALB rule already uses host %q and path %q on %s", want.Key.Host, want.Key.Path, owner)
		}
	}
	for _, want := range wanted {
		cur := byRoute[want.Key]
		if err := a.syncALBRoute(region, owner, id, uid, want.Key, groups[want.Group], cur, used); err != nil {
			return err
		}
		delete(byRoute, want.Key)
	}
	for _, stale := range byRoute {
		if err := a.deleteALBRule(region, owner, stale); err != nil {
			return err
		}
	}
	return nil
}

func ownedALBRule(rule *albRule, uid string) bool {
	for _, tag := range rule.Tags {
		if dara.StringValue(tag.Key) == nlbTagKeyListenerUID {
			return dara.StringValue(tag.Value) == uid
		}
	}
	return false
}

// albCloudRouteKey reads the first value from each recognized host or path condition.
// Hostnames compare case-insensitively. Later conditions of the same type replace earlier values.
func albCloudRouteKey(rule *albRule) albRouteKey {
	var key albRouteKey
	for _, cond := range rule.RuleConditions {
		switch value(cond.Type) {
		case "Host":
			if cond.HostConfig != nil && len(cond.HostConfig.Values) > 0 {
				key.Host = strings.ToLower(value(cond.HostConfig.Values[0]))
			}
		case "Path":
			if cond.PathConfig != nil && len(cond.PathConfig.Values) > 0 {
				key.Path = value(cond.PathConfig.Values[0])
			}
		}
	}
	return key
}

// syncALBRoute creates an absent route or updates its group reference in place.
// An existing rule must be Available before mutation or a successful readiness result.
func (a *aliyun) syncALBRoute(region, owner, id, uid string, key albRouteKey,
	group string, cur *albRule, used map[int32]bool) error {
	if cur == nil {
		for priority := int32(1); priority <= albMaxRulePriority; priority++ {
			if !used[priority] {
				return a.createALBRule(region, owner, id, uid, group, key, priority)
			}
		}
		return fmt.Errorf("no ALB rule priority available on listener %s", owner)
	}
	ruleID, status := value(cur.RuleId), value(cur.RuleStatus)
	if status != aliyunAvailable {
		return pendingErr("EnsureRule", ruleID, status)
	}
	if albRuleGroupMatches(cur, group) {
		return nil
	}
	// Keep the existing priority so a backend change preserves evaluation order for overlapping rules.
	req := &albsdk.UpdateRuleAttributeRequest{
		RuleId: dara.String(ruleID), ClientToken: dara.String(uuid.NewString()),
		RuleActions: []*albsdk.UpdateRuleAttributeRequestRuleActions{{
			Type: dara.String(albForwardGroup), Order: dara.Int32(1),
			ForwardGroupConfig: &albsdk.UpdateRuleAttributeRequestRuleActionsForwardGroupConfig{
				ServerGroupTuples: []*albsdk.UpdateRuleAttributeRequestRuleActionsForwardGroupConfigServerGroupTuples{{
					ServerGroupId: dara.String(group), Weight: dara.Int32(100),
				}},
			},
		}},
	}
	return a.albChange(region, owner, "UpdateRuleAttribute", ruleID,
		func(c *albsdk.Client) error { _, err := c.UpdateRuleAttribute(req); return err })
}

// albRuleGroupMatches checks for the single forward action expected by a managed route.
// Multiple destinations fail this check and trigger an in-place action update.
func albRuleGroupMatches(rule *albRule, group string) bool {
	actions := rule.RuleActions
	if len(actions) != 1 || value(actions[0].Type) != albForwardGroup || actions[0].ForwardGroupConfig == nil {
		return false
	}
	tuples := actions[0].ForwardGroupConfig.ServerGroupTuples
	return len(tuples) == 1 && value(tuples[0].ServerGroupId) == group
}

// createALBRule sends a request rule using the selected priority and nonempty route conditions.
// A concurrent priority conflict becomes pending so the next list can expose the newly occupied slot.
func (a *aliyun) createALBRule(region, owner, id, uid, group string, key albRouteKey, priority int32) error {
	req := &albsdk.CreateRuleRequest{
		ListenerId: dara.String(id), Direction: dara.String("Request"), ClientToken: dara.String(uuid.NewString()),
		RuleName: dara.String(fmt.Sprintf("bcs-%d", priority)), Priority: dara.Int32(priority),
		Tag: []*albsdk.CreateRuleRequestTag{{Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid)}},
		RuleActions: []*albsdk.CreateRuleRequestRuleActions{{
			Type: dara.String(albForwardGroup), Order: dara.Int32(1),
			ForwardGroupConfig: &albsdk.CreateRuleRequestRuleActionsForwardGroupConfig{
				ServerGroupTuples: []*albsdk.CreateRuleRequestRuleActionsForwardGroupConfigServerGroupTuples{{
					ServerGroupId: dara.String(group), Weight: dara.Int32(100),
				}},
			},
		}},
	}
	if key.Host != "" {
		req.RuleConditions = append(req.RuleConditions, &albsdk.CreateRuleRequestRuleConditions{
			Type:       dara.String("Host"),
			HostConfig: &albsdk.CreateRuleRequestRuleConditionsHostConfig{Values: []*string{dara.String(key.Host)}},
		})
	}
	if key.Path != "" {
		req.RuleConditions = append(req.RuleConditions, &albsdk.CreateRuleRequestRuleConditions{
			Type:       dara.String("Path"),
			PathConfig: &albsdk.CreateRuleRequestRuleConditionsPathConfig{Values: []*string{dara.String(key.Path)}},
		})
	}
	err := a.albChange(region, owner, "CreateRule", id,
		func(c *albsdk.Client) error { _, err := c.CreateRule(req); return err })
	if strings.EqualFold(nlbErrorCode(err), "Conflict.Priority") {
		return &pendingError{message: err.Error(), cause: err}
	}
	return err
}

// deleteALBRule waits for an in-flight deletion and accepts an already absent rule.
// The removed rule must no longer hold a group reference before that group is eligible for cleanup.
func (a *aliyun) deleteALBRule(region, owner string, rule *albRule) error {
	id := value(rule.RuleId)
	if value(rule.RuleStatus) == aliyunDeleting {
		return pendingErr("DeleteRule", id, aliyunDeleting)
	}
	err := a.albChange(region, owner, "DeleteRule", id, func(c *albsdk.Client) error {
		_, err := c.DeleteRule(&albsdk.DeleteRuleRequest{RuleId: dara.String(id), ClientToken: dara.String(uuid.NewString())})
		return err
	})
	if isNotFoundError(err, albRuleNotFound) {
		return nil
	}
	return err
}
