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
	"slices"
	"strings"
	"time"

	albsdk "github.com/alibabacloud-go/alb-20200616/v2/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/google/uuid"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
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
	albCertAttachBatch   = 15
	albCertDetachBatch   = 20
)

var albRemotePrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
}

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

// findALBListener selects a compatible frontend port and verifies the Kubernetes ownership tag.
func (a *aliyun) findALBListener(region string, l *networkextensionv1.Listener, uid string) (*albListener, error) {
	listeners, err := a.listALBListeners(region, l.Spec.LoadbalancerID)
	if err != nil {
		return nil, wrapTransientErr(err)
	}
	var previous *albListener
	for _, cur := range listeners {
		if int(dara.Int32Value(cur.ListenerPort)) != l.Spec.Port {
			continue
		}
		owned := collectTags(cur.Tags, albListenerTag)[nlbTagKeyListenerUID] == uid
		protocol := dara.StringValue(cur.ListenerProtocol)
		if owned && !strings.EqualFold(protocol, l.Spec.Protocol) {
			previous = cur
			continue
		}
		if albProtocolsSharePort(l.Spec.Protocol, protocol) {
			continue
		}
		// A shared ALB can already have a listener on this port from another cluster.
		if !owned {
			return nil, fmt.Errorf("ALB port %d on %s is already occupied", l.Spec.Port, l.Spec.LoadbalancerID)
		}
		return cur, nil
	}
	return previous, nil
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
			return dara.StringValue(response.Body.NextToken)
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
	id, status := dara.StringValue(cur.ListenerId), dara.StringValue(cur.ListenerStatus)
	if status != aliyunRunning {
		return "", pendingErr("EnsureListener", id, status)
	}
	if dara.StringValue(cur.ListenerProtocol) != want.Protocol {
		// The protocol of an ALB listener is immutable.
		return "", a.deleteALBListener(region, owner, id)
	}
	if want.CertID == "" {
		return id, nil
	}
	return a.syncALBListenerTLS(region, owner, id, want)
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
	if want.Protocol == constant.ProtocolHTTPS {
		req.CaEnabled = dara.Bool(want.CAID != "")
		if want.CAID != "" {
			req.CaCertificates = []*albsdk.CreateListenerRequestCaCertificates{{CertificateId: dara.String(want.CAID)}}
		}
		if want.HTTP2 {
			req.Http2Enabled = dara.Bool(true)
		}
	}
	return a.albChange(region, nlbListenerName(l), nlbActionCreateListener, l.Spec.LoadbalancerID,
		func(c *albsdk.Client) error { _, err := c.CreateListener(req); return err })
}

// readALBListener reads the effective listener attributes after provisioning and writes.
func (a *aliyun) readALBListener(region, id string) (*albsdk.GetListenerAttributeResponseBody, error) {
	c, err := a.albClient(region)
	if err != nil {
		return nil, err
	}
	const action = "GetListenerAttribute"
	a.acceptRequest("ALB", action, false)
	start := time.Now()
	response, err := c.GetListenerAttribute(&albsdk.GetListenerAttributeRequest{ListenerId: dara.String(id)})
	reportRequest("ALB."+action, start, err)
	if isNotFoundError(err, albListenerNotFound) {
		return nil, pendingErr(action, id, "not visible")
	}
	if err != nil {
		return nil, wrapTransientErr(err)
	}
	return response.Body, nil
}

// syncALBListenerTLS waits for each async change before processing another certificate batch.
func (a *aliyun) syncALBListenerTLS(region, owner, id string, want albEnsureWant) (string, error) {
	got, err := a.readALBListener(region, id)
	if err != nil {
		return "", err
	}
	want = keepALBDefaultCert(want, got)
	req := albTLSDiff(id, want, got)
	if want.Protocol == constant.ProtocolQUIC {
		if req == nil {
			return id, nil
		}
		return "", a.updateALBListenerTLS(region, owner, id, req)
	}
	additional, err := a.listALBAdditional(region, id)
	if err != nil {
		return "", err
	}
	if req != nil {
		// ALB requires the certificate to be detached as an additional certificate before promotion.
		if len(req.Certificates) != 0 && slices.Contains(additional, want.CertID) {
			return "", a.removeALBAdditional(region, owner, id, []string{want.CertID})
		}
		return "", a.updateALBListenerTLS(region, owner, id, req)
	}
	if err := a.syncALBAdditional(region, owner, id, additional, want.AdditionalCerts); err != nil {
		return "", err
	}
	return id, nil
}

// keepALBDefaultCert avoids promoting a new SNI certificate while the current default is still wanted.
func keepALBDefaultCert(want albEnsureWant, got *albsdk.GetListenerAttributeResponseBody) albEnsureWant {
	if want.Protocol != constant.ProtocolHTTPS || len(got.Certificates) != 1 {
		return want
	}
	current := dara.StringValue(got.Certificates[0].CertificateId)
	if i := slices.Index(want.AdditionalCerts, current); i >= 0 {
		want.AdditionalCerts = slices.Concat([]string{want.CertID}, want.AdditionalCerts[:i], want.AdditionalCerts[i+1:])
		want.CertID = current
	}
	return want
}

func albTLSDiff(id string, want albEnsureWant, got *albsdk.GetListenerAttributeResponseBody) *albsdk.UpdateListenerAttributeRequest {
	req := &albsdk.UpdateListenerAttributeRequest{
		ClientToken: dara.String(uuid.NewString()), ListenerId: dara.String(id),
	}
	if len(got.Certificates) != 1 || dara.StringValue(got.Certificates[0].CertificateId) != want.CertID {
		req.Certificates = []*albsdk.UpdateListenerAttributeRequestCertificates{{CertificateId: dara.String(want.CertID)}}
	}
	if want.Protocol == constant.ProtocolHTTPS {
		req.CaEnabled, req.CaCertificates = albCADiff(want.CAID, got)
		if want.HTTP2 && !dara.BoolValue(got.Http2Enabled) {
			req.Http2Enabled = dara.Bool(true)
		}
	}
	if len(req.Certificates) == 0 && req.CaEnabled == nil && req.Http2Enabled == nil {
		return nil
	}
	return req
}

// albCADiff ignores the inactive CA retained by ALB after mutual authentication is turned off.
func albCADiff(id string, got *albsdk.GetListenerAttributeResponseBody) (*bool,
	[]*albsdk.UpdateListenerAttributeRequestCaCertificates) {
	if id == "" {
		if dara.BoolValue(got.CaEnabled) {
			return dara.Bool(false), nil
		}
		return nil, nil
	}
	if dara.BoolValue(got.CaEnabled) && len(got.CaCertificates) == 1 && dara.StringValue(got.CaCertificates[0].CertificateId) == id {
		return nil, nil
	}
	return dara.Bool(true), []*albsdk.UpdateListenerAttributeRequestCaCertificates{{CertificateId: dara.String(id)}}
}

func (a *aliyun) updateALBListenerTLS(region, owner, id string, req *albsdk.UpdateListenerAttributeRequest) error {
	return a.albChange(region, owner, nlbActionUpdateListener, id,
		func(c *albsdk.Client) error { _, err := c.UpdateListenerAttribute(req); return err })
}

// listALBAdditional reads all server certificate bindings of a controller-owned HTTPS listener.
func (a *aliyun) listALBAdditional(region, id string) ([]string, error) {
	const action = "ListListenerCertificates"
	var entries []*albsdk.ListListenerCertificatesResponseBodyCertificates
	err := pageSDK(a, region, "ALB", action, a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.ListListenerCertificatesResponse, error) {
			return c.ListListenerCertificates(&albsdk.ListListenerCertificatesRequest{
				CertificateType: dara.String("Server"), ListenerId: dara.String(id),
				MaxResults: dara.Int32(nlbPageSize), NextToken: optionalString(token),
			})
		}, func(r *albsdk.ListListenerCertificatesResponse) string {
			entries = append(entries, r.Body.Certificates...)
			return dara.StringValue(r.Body.NextToken)
		})
	if err != nil {
		return nil, wrapTransientErr(err)
	}
	var ids []string
	for _, entry := range entries {
		switch status := dara.StringValue(entry.Status); status {
		case "Associating", "Dissociating", "Diassociating":
			return nil, pendingErr(action, id, status)
		}
		if !dara.BoolValue(entry.IsDefault) {
			ids = append(ids, dara.StringValue(entry.CertificateId))
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// syncALBAdditional keeps existing bindings until all replacements are associated.
func (a *aliyun) syncALBAdditional(region, owner, id string, current, wanted []string) error {
	var add []string
	for _, cert := range wanted {
		if !slices.Contains(current, cert) {
			add = append(add, cert)
		}
	}
	if len(add) == 0 {
		var remove []string
		for _, cert := range current {
			if !slices.Contains(wanted, cert) {
				remove = append(remove, cert)
			}
		}
		if len(remove) != 0 {
			return a.removeALBAdditional(region, owner, id, remove[:min(len(remove), albCertDetachBatch)])
		}
		return nil
	}
	req := &albsdk.AssociateAdditionalCertificatesWithListenerRequest{
		ListenerId: dara.String(id), ClientToken: dara.String(uuid.NewString()),
	}
	for _, cert := range add[:min(len(add), albCertAttachBatch)] {
		req.Certificates = append(req.Certificates, &albsdk.AssociateAdditionalCertificatesWithListenerRequestCertificates{
			CertificateId: dara.String(cert),
		})
	}
	return a.albChange(region, owner, "AssociateAdditionalCertificatesWithListener", id,
		func(c *albsdk.Client) error { _, err := c.AssociateAdditionalCertificatesWithListener(req); return err })
}

func (a *aliyun) removeALBAdditional(region, owner, id string, ids []string) error {
	req := &albsdk.DissociateAdditionalCertificatesFromListenerRequest{
		ListenerId: dara.String(id), ClientToken: dara.String(uuid.NewString()),
	}
	for _, cert := range ids {
		req.Certificates = append(req.Certificates, &albsdk.DissociateAdditionalCertificatesFromListenerRequestCertificates{
			CertificateId: dara.String(cert),
		})
	}
	return a.albChange(region, owner, "DissociateAdditionalCertificatesFromListener", id,
		func(c *albsdk.Client) error {
			_, err := c.DissociateAdditionalCertificatesFromListener(req)
			return err
		})
}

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
		id := dara.StringValue(cur.ListenerId)
		if dara.StringValue(cur.ListenerStatus) == aliyunDeleting {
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
			return dara.StringValue(response.Body.NextToken)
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
		byName[dara.StringValue(g.ServerGroupName)] = g
	}
	ids := make([]string, len(wanted))
	var prefixes []netip.Prefix
	var pending error
	for i, want := range wanted {
		name := serverGroupName(uid, want.Scope, want.Protocol)
		group := byName[name]
		id, err := a.prepareALBGroup(region, lbID, uid, owner, name, want, group)
		if err == nil {
			if len(want.Backends) != 0 && prefixes == nil {
				prefixes, err = a.albVPCCIDRs(region, dara.StringValue(group.VpcId))
				if err != nil {
					return nil, wrapTransientErr(err)
				}
			}
			ids[i] = id
			err = a.syncALBMembers(region, owner, id, want.Backends, prefixes)
		}
		switch {
		case isPending(err):
			pending = err
		case err != nil:
			return nil, err
		}
	}
	return ids, pending
}

// prepareALBGroup resolves an available group with its desired attributes before membership changes.
func (a *aliyun) prepareALBGroup(region, lbID, uid, owner, name string, want albGroupWant,
	group *albGroup) (string, error) {
	if group == nil {
		return "", a.createALBGroup(region, lbID, uid, owner, name, want)
	}
	id, status := dara.StringValue(group.ServerGroupId), dara.StringValue(group.ServerGroupStatus)
	if status != aliyunAvailable {
		return "", pendingErr("EnsureServerGroup", id, status)
	}
	return id, a.syncALBGroupAttr(region, owner, want, group)
}

// createALBGroup creates an IP server group in the load balancer's VPC.
// Membership and forwarding are reconciled on later passes once the new group is available.
func (a *aliyun) createALBGroup(region, lbID, uid, owner, name string, want albGroupWant) error {
	lb, err := a.getALB(region, lbID)
	if err != nil {
		return err
	}
	// Both nested configs are required on create, even when disabled.
	probe := &probeConfig{}
	if want.Health != nil {
		probe = want.Health
	}
	health := albsdk.CreateServerGroupRequestHealthCheckConfig(*albProbeRequest(probe))
	sticky := albsdk.CreateServerGroupRequestStickySessionConfig(*albStickyRequest(dara.Int32Value(want.SessionTime)))
	req := &albsdk.CreateServerGroupRequest{
		ClientToken:     dara.String(uuid.NewString()),
		ServerGroupName: dara.String(name), ServerGroupType: dara.String("Ip"),
		Protocol: dara.String(want.Protocol), VpcId: dara.String(lb.VPCID),
		Scheduler: optionalString(want.Scheduler), UpstreamKeepaliveEnabled: want.KeepAlive,
		HealthCheckConfig: &health, StickySessionConfig: &sticky,
		Tag: []*albsdk.CreateServerGroupRequestTag{{
			Key: dara.String(nlbTagKeyListenerUID), Value: dara.String(uid),
		}},
	}
	return a.albChange(region, owner, nlbActionCreateServerGroup, name,
		func(c *albsdk.Client) error { _, err := c.CreateServerGroup(req); return err })
}

func albProbeRequest(probe *probeConfig) *albsdk.UpdateServerGroupAttributeRequestHealthCheckConfig {
	return &albsdk.UpdateServerGroupAttributeRequestHealthCheckConfig{
		HealthCheckEnabled: dara.Bool(probe.Enabled), HealthCheckProtocol: probe.Protocol,
		HealthCheckTimeout: probe.Timeout, HealthCheckInterval: probe.Interval,
		HealthyThreshold: probe.Healthy, UnhealthyThreshold: probe.Unhealthy,
		HealthCheckConnectPort: probe.Port, HealthCheckMethod: probe.HTTPMethod,
		HealthCheckPath: probe.HTTPPath, HealthCheckCodes: probe.HTTPCodes,
	}
}

func albReadProbe(probe *albsdk.ListServerGroupsResponseBodyServerGroupsHealthCheckConfig) *probeConfig {
	if probe == nil {
		return &probeConfig{}
	}
	return &probeConfig{
		Enabled: dara.BoolValue(probe.HealthCheckEnabled), Protocol: probe.HealthCheckProtocol,
		Timeout: probe.HealthCheckTimeout, Interval: probe.HealthCheckInterval,
		Healthy: probe.HealthyThreshold, Unhealthy: probe.UnhealthyThreshold,
		Port: probe.HealthCheckConnectPort, HTTPMethod: probe.HealthCheckMethod,
		HTTPPath: probe.HealthCheckPath, HTTPCodes: probe.HealthCheckCodes,
	}
}

func albStickyRequest(timeout int32) *albsdk.UpdateServerGroupAttributeRequestStickySessionConfig {
	req := &albsdk.UpdateServerGroupAttributeRequestStickySessionConfig{
		StickySessionEnabled: dara.Bool(timeout != 0),
	}
	if timeout != 0 {
		req.StickySessionType, req.CookieTimeout = dara.String("Insert"), dara.Int32(timeout)
	}
	return req
}

func albStickyChanged(timeout int32, got *albsdk.ListServerGroupsResponseBodyServerGroupsStickySessionConfig) bool {
	enabled := got != nil && dara.BoolValue(got.StickySessionEnabled)
	if timeout == 0 || !enabled {
		return enabled != (timeout != 0)
	}
	return dara.StringValue(got.StickySessionType) != "Insert" || dara.Int32Value(got.CookieTimeout) != timeout
}

// syncALBGroupAttr updates only changed settings and waits for their readback before membership changes.
func (a *aliyun) syncALBGroupAttr(region, owner string, want albGroupWant, group *albGroup) error {
	req := albGroupAttrDiff(want, group)
	if req == nil {
		return nil
	}
	return a.albChange(region, owner, nlbActionUpdateGroup, dara.StringValue(group.ServerGroupId),
		func(c *albsdk.Client) error { _, err := c.UpdateServerGroupAttribute(req); return err })
}

func albGroupAttrDiff(want albGroupWant, group *albGroup) *albsdk.UpdateServerGroupAttributeRequest {
	req := &albsdk.UpdateServerGroupAttributeRequest{
		ServerGroupId: group.ServerGroupId, ClientToken: dara.String(uuid.NewString()),
	}
	if albSchedulerChanged(want.Scheduler, dara.StringValue(group.Scheduler)) {
		req.Scheduler = dara.String(want.Scheduler)
	}
	if probeChanged(want.Health, albReadProbe(group.HealthCheckConfig)) {
		req.HealthCheckConfig = albProbeRequest(want.Health)
	}
	if albKeepAliveChanged(want.KeepAlive, group.UpstreamKeepaliveEnabled) {
		req.UpstreamKeepaliveEnabled = want.KeepAlive
	}
	if want.SessionTime != nil && albStickyChanged(*want.SessionTime, group.StickySessionConfig) {
		req.StickySessionConfig = albStickyRequest(dara.Int32Value(want.SessionTime))
	}
	if req.Scheduler == nil && req.HealthCheckConfig == nil && !albSessionSettingsChanged(req) {
		return nil
	}
	return req
}

func albSchedulerChanged(want, current string) bool {
	if current == "" {
		current = aliyunSchedulers[""]
	}
	return want != "" && !strings.EqualFold(want, current)
}

func albSessionSettingsChanged(req *albsdk.UpdateServerGroupAttributeRequest) bool {
	return req.UpstreamKeepaliveEnabled != nil || req.StickySessionConfig != nil
}

func albKeepAliveChanged(want, current *bool) bool {
	return want != nil && *want != dara.BoolValue(current)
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
		id := dara.StringValue(g.ServerGroupId)
		if keep[id] {
			continue
		}
		if dara.StringValue(g.ServerGroupStatus) == aliyunDeleting {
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
		ip = ip.Unmap()
		isRemote := !prefixContainsIP(prefixes, ip)
		if isRemote && !prefixContainsIP(albRemotePrefixes, ip) {
			return nil, fmt.Errorf("ALB backend IP %s is outside the server group VPC and supported remote IP ranges", ip)
		}
		remote[memberKey{b.IP, b.Port}] = isRemote
	}
	return remote, nil
}

func prefixContainsIP(prefixes []netip.Prefix, ip netip.Addr) bool {
	return slices.ContainsFunc(prefixes, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
}

// albVPCCIDRs caches successful group VPC reads across reconciliation passes.
// The cached prefixes are read-only and scoped to this client's identity.
func (a *aliyun) albVPCCIDRs(region, vpcID string) ([]netip.Prefix, error) {
	if vpcID == "" {
		return nil, errors.New("ALB server group has no VPC ID")
	}
	key := common.BuildRegionName(region, vpcID)
	if cached, ok := a.albVPCCIDRCache.Get(key); ok {
		return cached.([]netip.Prefix), nil
	}
	prefixes, err := a.describeALBVPCCIDRs(region, vpcID)
	if err != nil {
		return nil, err
	}
	a.albVPCCIDRCache.SetDefault(key, prefixes)
	return prefixes, nil
}

func (a *aliyun) describeALBVPCCIDRs(region, vpcID string) ([]netip.Prefix, error) {
	c, err := a.vpcClient(region)
	if err != nil {
		return nil, err
	}
	body, err := a.readOpenAPIRPC(c, "VPC", "DescribeVpcs", "2016-04-28", map[string]*string{
		"RegionId": dara.String(region), "VpcId": dara.String(vpcID),
	})
	if err != nil {
		return nil, fmt.Errorf("describe VPC %s in %s: %w", vpcID, region, err)
	}
	return parseALBVPCCIDRs(body, vpcID)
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
					IP: dara.StringValue(s.ServerIp), Port: int(dara.Int32Value(s.Port)),
					Weight: int(dara.Int32Value(s.Weight)), Status: dara.StringValue(s.Status),
					Remote: dara.BoolValue(s.RemoteIpEnabled),
				})
			}
			return dara.StringValue(response.Body.NextToken)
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
			return dara.StringValue(response.Body.NextToken)
		})
	return rules, err
}

// syncALBRules reserves explicit priorities and reconciles the rules managed by this Listener.
func (a *aliyun) syncALBRules(region, owner, id, uid string, wanted []albRouteWant, groups []string) error {
	rules, err := a.listALBRules(region, id)
	if err != nil {
		return wrapTransientErr(err)
	}
	byRoute, used, foreign := indexALBRules(rules, uid)
	retained := make(map[albRouteKey]*albRule, len(wanted))
	reserved := make(map[int32]bool, len(wanted))
	for _, want := range wanted {
		if foreign[want.Key] {
			return fmt.Errorf("an unmanaged ALB rule already uses host %q and path %q on %s", want.Key.Host, want.Key.Path, owner)
		}
		retained[want.Key] = byRoute[want.Key]
		if want.Priority != 0 {
			if blocker := used[want.Priority]; blocker != nil && !ownedALBRule(blocker, uid) {
				return fmt.Errorf("ALB rule priority conflict on %s: rule %s occupies priority %d",
					owner, dara.StringValue(blocker.RuleId), want.Priority)
			}
			reserved[want.Priority] = true
		}
	}
	for key, stale := range byRoute {
		if _, keep := retained[key]; keep {
			continue
		}
		if err := a.deleteALBRule(region, owner, stale); err != nil {
			return err
		}
		delete(used, dara.Int32Value(stale.Priority))
	}
	return a.applyALBRuleDiff(region, owner, id, uid, wanted, groups, retained, used, reserved)
}

// applyALBRuleDiff creates missing rules before updating existing rules.
func (a *aliyun) applyALBRuleDiff(region, owner, id, uid string, wanted []albRouteWant, groups []string,
	retained map[albRouteKey]*albRule, used map[int32]*albRule, reserved map[int32]bool) error {
	for _, want := range wanted {
		if retained[want.Key] != nil {
			continue
		}
		priority := want.Priority
		if priority == 0 {
			priority = albFreePriority(used, reserved)
			if priority == 0 {
				return fmt.Errorf("no ALB rule priority available on listener %s", owner)
			}
		}
		return a.createALBRule(region, owner, id, uid, groups[want.Group], want.Key, priority)
	}
	if err := a.syncALBPriorities(region, owner, id, wanted, retained, used, reserved); err != nil {
		return err
	}
	for _, want := range wanted {
		if cur := retained[want.Key]; cur != nil {
			if err := a.updateALBRoute(region, owner, groups[want.Group], cur); err != nil {
				return err
			}
		}
	}
	return nil
}

func indexALBRules(rules []*albRule, uid string) (map[albRouteKey]*albRule, map[int32]*albRule,
	map[albRouteKey]bool) {
	byRoute := make(map[albRouteKey]*albRule, len(rules))
	used := make(map[int32]*albRule, len(rules))
	foreign := make(map[albRouteKey]bool)
	for _, rule := range rules {
		used[dara.Int32Value(rule.Priority)] = rule
		key := albCloudRouteKey(rule)
		if ownedALBRule(rule, uid) {
			byRoute[key] = rule
		} else {
			foreign[key] = true
		}
	}
	return byRoute, used, foreign
}

func ownedALBRule(rule *albRule, uid string) bool {
	for _, tag := range rule.Tags {
		if dara.StringValue(tag.Key) == nlbTagKeyListenerUID {
			return dara.StringValue(tag.Value) == uid
		}
	}
	return false
}

// syncALBPriorities computes final values for existing rules before submitting changes.
// All retained rules must be Available before priority or group updates can proceed.
func (a *aliyun) syncALBPriorities(region, owner, id string, wanted []albRouteWant, byRoute map[albRouteKey]*albRule,
	used map[int32]*albRule, reserved map[int32]bool) error {
	var updates []*albsdk.UpdateRulesAttributeRequestRules
	for _, want := range wanted {
		cur := byRoute[want.Key]
		if cur == nil {
			continue
		}
		if status := dara.StringValue(cur.RuleStatus); status != aliyunAvailable {
			return pendingErr("EnsureRule", dara.StringValue(cur.RuleId), status)
		}
		current := dara.Int32Value(cur.Priority)
		priority := want.Priority
		if priority == 0 && reserved[current] {
			priority = albFreePriority(used, reserved)
			if priority == 0 {
				return fmt.Errorf("no spare ALB rule priority to free %d on %s", current, owner)
			}
			used[priority] = cur
		}
		if priority == 0 || priority == current {
			continue
		}
		updates = append(updates, &albsdk.UpdateRulesAttributeRequestRules{RuleId: cur.RuleId, Priority: dara.Int32(priority)})
	}
	if len(updates) == 0 {
		return nil
	}
	req := &albsdk.UpdateRulesAttributeRequest{ClientToken: dara.String(uuid.NewString()), Rules: updates}
	err := a.albChange(region, owner, "UpdateRulesAttribute", id,
		func(c *albsdk.Client) error { _, err := c.UpdateRulesAttribute(req); return err })
	return albPriorityConflict(err)
}

func albFreePriority(used map[int32]*albRule, reserved map[int32]bool) int32 {
	for p := int32(1); p <= albMaxRulePriority; p++ {
		if used[p] == nil && !reserved[p] {
			return p
		}
	}
	return 0
}

func albPriorityConflict(err error) error {
	if strings.EqualFold(nlbErrorCode(err), "Conflict.Priority") {
		return &pendingError{message: err.Error(), cause: err}
	}
	return err
}

// albCloudRouteKey reads the first value from each recognized host or path condition.
// Hostnames compare case-insensitively. Later conditions of the same type replace earlier values.
func albCloudRouteKey(rule *albRule) albRouteKey {
	var key albRouteKey
	for _, cond := range rule.RuleConditions {
		switch dara.StringValue(cond.Type) {
		case "Host":
			if cond.HostConfig != nil && len(cond.HostConfig.Values) > 0 {
				key.Host = strings.ToLower(dara.StringValue(cond.HostConfig.Values[0]))
			}
		case "Path":
			if cond.PathConfig != nil && len(cond.PathConfig.Values) > 0 {
				key.Path = dara.StringValue(cond.PathConfig.Values[0])
			}
		}
	}
	return key
}

// updateALBRoute updates a group's rule reference in place.
func (a *aliyun) updateALBRoute(region, owner, group string, cur *albRule) error {
	if albRuleGroupMatches(cur, group) {
		return nil
	}
	ruleID := dara.StringValue(cur.RuleId)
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
	if len(actions) != 1 || dara.StringValue(actions[0].Type) != albForwardGroup || actions[0].ForwardGroupConfig == nil {
		return false
	}
	tuples := actions[0].ForwardGroupConfig.ServerGroupTuples
	return len(tuples) == 1 && dara.StringValue(tuples[0].ServerGroupId) == group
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
	return albPriorityConflict(err)
}

// deleteALBRule waits for an in-flight deletion and accepts an already absent rule.
// The removed rule must no longer hold a group reference before that group is eligible for cleanup.
func (a *aliyun) deleteALBRule(region, owner string, rule *albRule) error {
	id := dara.StringValue(rule.RuleId)
	if dara.StringValue(rule.RuleStatus) == aliyunDeleting {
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

// albBackendHealth filters a shared ALB to this namespace's listener IDs and checked UID tags.
func (a *aliyun) albBackendHealth(region, lb string, managed map[string]*networkextensionv1.Listener) (
	[]*cloud.BackendHealthStatus, error) {
	listeners, err := a.listALBListeners(region, lb)
	if err != nil {
		return nil, err
	}
	var result []*cloud.BackendHealthStatus
	for _, cur := range listeners {
		owner := managed[dara.StringValue(cur.ListenerId)]
		if owner == nil || collectTags(cur.Tags, albListenerTag)[nlbTagKeyListenerUID] != string(owner.UID) {
			continue
		}
		statuses, err := a.albListenerHealth(region, owner, cur)
		if err != nil {
			return nil, err
		}
		result = append(result, statuses...)
	}
	return result, nil
}

type albHealthKey struct {
	ruleID, groupID string
}

// albListenerHealth associates each rule's observation with that rule's own host and path.
func (a *aliyun) albListenerHealth(region string, owner *networkextensionv1.Listener, cur *albListener) (
	[]*cloud.BackendHealthStatus, error) {
	id := dara.StringValue(cur.ListenerId)
	routes, err := a.albHealthRoutes(region, id, string(owner.UID), owner.Spec.Rules)
	if err != nil {
		return nil, err
	}
	groups, err := a.readALBHealth(region, id)
	if err != nil {
		return nil, err
	}
	return a.albHealthStatuses(region, owner, cur, routes, groups)
}

func (a *aliyun) albHealthStatuses(region string, owner *networkextensionv1.Listener, cur *albListener,
	routes map[string]albRouteKey, groups map[albHealthKey]groupHealth) ([]*cloud.BackendHealthStatus, error) {
	var result []*cloud.BackendHealthStatus
	groupServers := make(map[string][]*nlbServer, len(groups))
	for key, health := range groups {
		route, managed := routes[key.ruleID]
		if !managed {
			continue
		}
		servers, cached := groupServers[key.groupID]
		if !cached {
			var err error
			servers, err = a.listALBServers(region, key.groupID)
			if err != nil {
				return nil, err
			}
			groupServers[key.groupID] = servers
		}
		for _, server := range servers {
			result = append(result, &cloud.BackendHealthStatus{
				ListenerID: dara.StringValue(cur.ListenerId), ListenerPort: int(dara.Int32Value(cur.ListenerPort)),
				Protocol: strings.ToUpper(dara.StringValue(cur.ListenerProtocol)), Namespace: owner.Namespace,
				Host: route.Host, Path: route.Path, IP: server.IP, Port: server.Port, Status: health.memberStatus(server),
			})
		}
	}
	return result, nil
}

// albHealthRoutes resolves declared routes against rule IDs owned by this Listener.
// The default action carries no host or path.
func (a *aliyun) albHealthRoutes(region, id, uid string, wanted []networkextensionv1.ListenerRule) (map[string]albRouteKey, error) {
	routes := map[string]albRouteKey{"": {}}
	if len(wanted) == 0 {
		return routes, nil
	}
	rules, err := a.listALBRules(region, id)
	if err != nil {
		return nil, err
	}
	known := make(map[albRouteKey]bool, len(wanted))
	for _, want := range wanted {
		known[albRouteKey{Host: strings.ToLower(want.Domain), Path: want.Path}] = true
	}
	for _, rule := range rules {
		if key := albCloudRouteKey(rule); known[key] && ownedALBRule(rule, uid) {
			routes[dara.StringValue(rule.RuleId)] = key
		}
	}
	return routes, nil
}

func (a *aliyun) readALBHealth(region, id string) (map[albHealthKey]groupHealth, error) {
	groups := make(map[albHealthKey]groupHealth)
	err := pageSDK(a, region, "ALB", "GetListenerHealthStatus", a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.GetListenerHealthStatusResponse, error) {
			return c.GetListenerHealthStatus(&albsdk.GetListenerHealthStatusRequest{
				ListenerId: dara.String(id), IncludeRule: dara.Bool(true), NextToken: optionalString(token),
			})
		}, func(r *albsdk.GetListenerHealthStatusResponse) string {
			readALBListenerHealth(id, groups, r.Body.ListenerHealthStatus)
			readALBRuleHealth(groups, r.Body.RuleHealthStatus)
			return dara.StringValue(r.Body.NextToken)
		})
	return groups, err
}

func readALBListenerHealth(id string, groups map[albHealthKey]groupHealth,
	listeners []*albsdk.GetListenerHealthStatusResponseBodyListenerHealthStatus) {
	for _, listener := range listeners {
		if dara.StringValue(listener.ListenerId) != id {
			continue
		}
		for _, group := range listener.ServerGroupInfos {
			if dara.StringValue(group.ActionType) != "TrafficMirror" {
				key := albHealthKey{groupID: dara.StringValue(group.ServerGroupId)}
				collectALBHealth(groups, key, dara.StringValue(group.HealthCheckEnabled), group.NonNormalServers)
			}
		}
	}
}

func readALBRuleHealth(groups map[albHealthKey]groupHealth, rules []*albsdk.GetListenerHealthStatusResponseBodyRuleHealthStatus) {
	for _, rule := range rules {
		for _, group := range rule.ServerGroupInfos {
			if dara.StringValue(group.ActionType) != "TrafficMirror" {
				key := albHealthKey{ruleID: dara.StringValue(rule.RuleId), groupID: dara.StringValue(group.ServerGroupId)}
				collectALBHealth(groups, key, dara.StringValue(group.HealthCheckEnabled), group.NonNormalServers)
			}
		}
	}
}

func collectALBHealth[T healthMember](groups map[albHealthKey]groupHealth, key albHealthKey, enabled string, items []T) {
	health := groups[key]
	if health.abnormal == nil {
		health.abnormal = make(map[memberKey]string)
	}
	health.enabled = health.enabled || strings.EqualFold(enabled, "on")
	collectAbnormal(health.abnormal, items)
	groups[key] = health
}
