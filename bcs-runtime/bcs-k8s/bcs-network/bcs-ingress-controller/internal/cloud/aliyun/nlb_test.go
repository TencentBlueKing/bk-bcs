/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	v1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	sdkTestRegion = "cn-hangzhou"
	sdkTestUID    = "uid-1"
	sdkTestLB     = "nlb-1"
)

var sdkTestTCPWant = nlbEnsureWant{
	ListenerProtocol: constant.ProtocolTCP, ServerGroupProtocol: constant.ProtocolTCP,
}

// TestNLBReplacesOwnedTCPProtocol checks that a TLS protocol switch releases the port first.
func TestNLBReplacesOwnedTCPProtocol(t *testing.T) {
	for _, previous := range []string{constant.ProtocolTCP, nlbProtocolTCPSSL} {
		t.Run(previous, func(t *testing.T) {
			l := &v1.Listener{ObjectMeta: metav1.ObjectMeta{UID: sdkTestUID},
				Spec: v1.ListenerSpec{LoadbalancerID: sdkTestLB, Protocol: constant.ProtocolTCP, Port: 443}}
			if previous == constant.ProtocolTCP {
				l.Spec.Protocol = constant.ProtocolTCPSSL
				l.Spec.Certificate = &v1.IngressListenerCertificate{Mode: certSingle, CertID: "cert-example"}
			}
			var writes []string
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				switch action := p.Get("Action"); action {
				case "ListServerGroups", "GetLoadBalancerAttribute":
					writeJSON(t, w, nlbReply{"VpcId": "vpc-example", "AddressType": "Intranet", "LoadBalancerName": "test"})
				case "ListListeners":
					writeJSON(t, w, nlbReply{"Listeners": []nlbReply{
						{"LoadBalancerId": sdkTestLB, "ListenerId": "lsn-old", "ListenerProtocol": previous,
							"ListenerStatus": aliyunRunning, "ListenerPort": 443, "Tags": albTestTags(sdkTestUID)},
						{"LoadBalancerId": sdkTestLB, "ListenerId": "lsn-udp", "ListenerProtocol": "UDP",
							"ListenerStatus": aliyunRunning, "ListenerPort": 443, "Tags": albTestTags("foreign")},
					}})
				default:
					writes = append(writes, action)
					if action == "DeleteListener" {
						expectParams(t, action, p, map[string]string{"ListenerId": "lsn-old"})
					}
					writeJSON(t, w, nlbReply{"ServerGroupId": "sgp-test"})
				}
			})
			_, err := lb.ensureListenerTask(sdkTestRegion, l).run()
			assertALBPending(t, err)
			require.Equal(t, []string{"DeleteListener"}, writes)
		})
	}
}

func expectParams(t *testing.T, name string, got map[string][]string, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if len(got[k]) == 0 || got[k][0] != v {
			t.Errorf("%s: parameter %s = %v, want %s (all: %v)", name, k, got[k], v, got)
		}
	}
}

func rejectParams(t *testing.T, name string, got map[string][]string, prefixes ...string) {
	t.Helper()
	for k := range got {
		for _, prefix := range prefixes {
			if strings.HasPrefix(k, prefix) {
				t.Errorf("%s sent forbidden parameter %s", name, k)
			}
		}
	}
}

func TestNLBWriteRequestShape(t *testing.T) {
	type request struct {
		action string
		fields map[string]string
	}
	uidTag := map[string]string{"Tag.1.Key": nlbTagKeyListenerUID, "Tag.1.Value": sdkTestUID}
	groupID, listenerID := "sgp-0001", "lsn-0001"
	owner := "ns/l1"
	server := nlbServer{IP: "10.0.0.1", Port: 8080}
	serverFields := map[string]string{
		"ServerGroupId": groupID, "Servers.1.ServerType": "Ip", "Servers.1.ServerId": server.IP,
		"Servers.1.ServerIp": server.IP, "Servers.1.Port": "8080", "Servers.1.Weight": "0",
	}

	removeFields := maps.Clone(serverFields)
	delete(removeFields, "Servers.1.Weight")
	updateFields := maps.Clone(serverFields)
	updateFields["Servers.1.Weight"] = "5"
	requests := []request{
		{nlbActionCreateServerGroup, map[string]string{
			"ServerGroupType": "Ip", "VpcId": "vpc-1", "ServerGroupName": "bcs-" + sdkTestUID,
		}},
		{nlbActionAddServers, serverFields},
		{nlbActionCreateListener, map[string]string{
			"LoadBalancerId": sdkTestLB, "ListenerPort": "80", "ServerGroupId": groupID,
		}},
		{nlbActionUpdateListener, map[string]string{"ListenerId": listenerID, "ServerGroupId": groupID}},
		{nlbActionUpdateServers, updateFields},
		{nlbActionRemoveServers, removeFields},
		{nlbActionUpdateGroup, map[string]string{"ServerGroupId": groupID, "Scheduler": "Wrr"}},
		{nlbActionDeleteListener, map[string]string{"ListenerId": listenerID}},
		{nlbActionDeleteServerGroup, map[string]string{"ServerGroupId": groupID}},
	}
	tokens := make(map[string]bool)
	for _, protocol := range []string{constant.ProtocolTCP, constant.ProtocolUDP} {
		t.Run(protocol, func(t *testing.T) {
			calls := 0
			limiter := &aliyunCountingLimiter{}
			a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				if calls >= len(requests) {
					t.Fatalf("unexpected call %s", p.Get("Action"))
				}
				want := requests[calls]
				calls++
				expectParams(t, want.action, p, want.fields)
				expectParams(t, want.action, p, map[string]string{"Action": want.action, "RegionId": sdkTestRegion})
				if limiter.accepts != calls {
					t.Fatalf("request %d (%s), limiter accepts = %d", calls, want.action, limiter.accepts)
				}
				assertNLBProtocolWrite(t, want.action, p, uidTag, protocol)
				checkNLBWriteToken(t, want.action, p, tokens)
				writeJSON(t, w, map[string]string{"ListenerId": listenerID, "ServerGroupId": groupID, "JobId": "job-1"})
			})
			a.throttler = limiter
			exerciseNLBWrites(t, a, owner, protocol, groupID, listenerID, server)
			if calls != len(requests) || limiter.accepts != calls {
				t.Fatalf("requests = %d, limiter accepts = %d, want %d of each", calls, limiter.accepts, len(requests))
			}
		})
	}
}

// assertNLBProtocolWrite preserves MR1 wire shape, especially the default UDP probe.
func assertNLBProtocolWrite(t *testing.T, action string, p url.Values, uidTag map[string]string, protocol string) {
	t.Helper()
	switch action {
	case nlbActionCreateServerGroup:
		expectParams(t, action, p, uidTag)
		expectParams(t, action, p, map[string]string{"Protocol": protocol})
		if protocol == constant.ProtocolUDP {
			expectParams(t, action, p, map[string]string{"HealthCheckConfig.HealthCheckType": "UDP"})
		} else {
			rejectParams(t, action, p, "HealthCheckConfig")
		}
	case nlbActionCreateListener:
		expectParams(t, action, p, uidTag)
		expectParams(t, action, p, map[string]string{"ListenerProtocol": protocol})
	case nlbActionRemoveServers:
		rejectParams(t, action, p, "Servers.1.Weight")
	}
	rejectParams(t, action, p, "Tag.2.", "DryRun", "PreserveClientIpEnabled",
		"CertificateIds", "CaCertificateIds", "CaEnabled")
}

// checkNLBWriteToken verifies each SDK write uses its own valid idempotency token.
func checkNLBWriteToken(t *testing.T, action string, p url.Values, tokens map[string]bool) {
	t.Helper()
	token := p.Get("ClientToken")
	if token == "" || len(token) > 64 || strings.IndexFunc(token, func(r rune) bool { return r > 127 }) >= 0 || tokens[token] {
		t.Errorf("%s: expected a unique token of 1 to 64 ASCII characters", action)
	}
	tokens[token] = true
}

// exerciseNLBWrites checks the IDs and errors returned by each established SDK write path.
func exerciseNLBWrites(t *testing.T, a *aliyun, owner, protocol, groupID, listenerID string, server nlbServer) {
	t.Helper()
	want := nlbEnsureWant{ListenerProtocol: protocol, ServerGroupProtocol: protocol}
	sg, err := a.createNLBServerGroup(sdkTestRegion, owner, sdkTestUID, "vpc-1", "bcs-"+sdkTestUID, want)
	require.NoError(t, err)
	require.Equal(t, groupID, sg)
	require.NoError(t, a.writeNLBServers(sdkTestRegion, owner, nlbActionAddServers, sg, []nlbServer{server}))
	id, err := a.createNLBListener(sdkTestRegion, owner, sdkTestLB, 80, sg, sdkTestUID, want)
	require.NoError(t, err)
	require.Equal(t, listenerID, id)
	require.NoError(t, a.updateNLBListener(sdkTestRegion, owner, id, sg, nil))
	server.Weight = 5
	require.NoError(t, a.writeNLBServers(sdkTestRegion, owner, nlbActionUpdateServers, sg, []nlbServer{server}))
	require.NoError(t, a.writeNLBServers(sdkTestRegion, owner, nlbActionRemoveServers, sg, []nlbServer{server}))
	require.NoError(t, a.writeNLBAttr(sdkTestRegion, owner, sg, "Wrr", nil, nil))
	require.NoError(t, a.deleteNLBListener(sdkTestRegion, owner, id))
	require.NoError(t, a.deleteNLBServerGroup(sdkTestRegion, owner, sg))
}

type nlbReply map[string]any

type nlbStep struct {
	action string
	reply  nlbReply
	params map[string]string
}

func groupReply(id, uid, proto, scheduler, status string) nlbReply {
	return nlbReply{
		"ServerGroupId": id, "ServerGroupName": serverGroupName(uid, "80", proto),
		"ServerGroupStatus": status, "Protocol": proto, "Scheduler": scheduler,
		"Tags": []nlbReply{{"Key": nlbTagKeyListenerUID, "Value": uid}},
	}
}

func listenerReply(id, uid, proto, group, status string) nlbReply {
	result := nlbReply{
		"ListenerId": id, "LoadBalancerId": sdkTestLB, "ListenerPort": 80, "ListenerProtocol": proto,
		"ListenerStatus": status, "ServerGroupId": group,
	}
	if uid != "" {
		result["Tags"] = []nlbReply{{"Key": nlbTagKeyListenerUID, "Value": uid}}
	}
	return result
}

func TestNLBSequence(t *testing.T) {
	lb := nlbStep{action: "GetLoadBalancerAttribute", reply: nlbReply{
		"LoadBalancerId": sdkTestLB, "VpcId": "vpc-1", "AddressType": "Intranet",
	}, params: map[string]string{"LoadBalancerId": sdkTestLB}}
	uidTag := map[string]string{"Tag.1.Key": nlbTagKeyListenerUID, "Tag.1.Value": sdkTestUID}
	job := nlbReply{"JobId": "job-1"}
	group := groupReply("sg-1", sdkTestUID, "TCP", "Wrr", "Available")
	udpGroup := groupReply("sg-udp", sdkTestUID, "UDP", "Wrr", "Available")
	foreignGroup := groupReply("sg-foreign", "foreign-uid", "TCP", "Wrr", "Available")
	otherUDPGroup := groupReply("sg-other-udp", "udp-uid", "UDP", "Wrr", "Available")
	groups := func(items ...nlbReply) nlbStep {
		return nlbStep{action: "ListServerGroups", reply: nlbReply{"ServerGroups": items}, params: uidTag}
	}
	listeners := func(items ...nlbReply) nlbStep {
		return nlbStep{action: "ListListeners", reply: nlbReply{"Listeners": items}, params: map[string]string{"LoadBalancerIds.1": sdkTestLB}}
	}
	members := func(group string, items ...nlbReply) nlbStep {
		return nlbStep{action: "ListServerGroupServers", reply: nlbReply{"Servers": items}, params: map[string]string{"ServerGroupId": group}}
	}
	createListener := func(proto, group, id string) nlbStep {
		return nlbStep{action: nlbActionCreateListener, reply: nlbReply{"ListenerId": id}, params: map[string]string{
			"ServerGroupId": group, "LoadBalancerId": sdkTestLB, "ListenerPort": "80", "ListenerProtocol": proto,
		}}
	}
	deleteGroup := func(id string) nlbStep {
		return nlbStep{action: nlbActionDeleteServerGroup, reply: job, params: map[string]string{"ServerGroupId": id}}
	}
	owned := listenerReply("lsn-1", sdkTestUID, "TCP", "sg-1", "Running")
	foreign := listenerReply("lsn-foreign", "foreign-uid", "TCP", "sg-foreign", "Running")
	untagged := listenerReply("lsn-untagged", "", "TCP", "sg-external", "Running")
	otherUDP := listenerReply("lsn-other-udp", "udp-uid", "UDP", "sg-other-udp", "Running")
	udp := listenerReply("lsn-udp", sdkTestUID, "UDP", "sg-udp", "Running")
	emptyMembers := members("sg-1")
	gone := groups(foreignGroup, otherUDPGroup)
	ready := groups(group, foreignGroup)
	deleteListener := nlbStep{action: nlbActionDeleteListener, reply: job, params: map[string]string{"ListenerId": "lsn-1"}}
	provisioning := listenerReply("lsn-1", sdkTestUID, "TCP", "sg-1", "Provisioning")
	deleting := listenerReply("lsn-1", sdkTestUID, "TCP", "sg-1", "Deleting")
	firstMember := nlbReply{"ServerIp": "192.0.2.1", "Port": 8080, "Weight": 10, "Status": "Available"}

	for _, tc := range []struct {
		name                 string
		protocol             string
		policy               string
		backends             []v1.ListenerBackend
		deleting             bool
		wait                 bool
		poolOwner            bool
		statusID, id, result string
		rounds               int
		steps                []nlbStep
	}{
		{name: "create group", result: "CreateServerGroup sg-1", steps: []nlbStep{gone, listeners(), lb, {
			action: nlbActionCreateServerGroup, reply: nlbReply{"ServerGroupId": "sg-1"}, params: map[string]string{
				"VpcId": "vpc-1", "Protocol": "TCP", "Scheduler": "Wrr", "ServerGroupName": group["ServerGroupName"].(string),
			},
		}}},
		{name: "create listener", result: "CreateListener lsn-1", steps: []nlbStep{
			ready, listeners(otherUDP), emptyMembers, createListener("TCP", "sg-1", "lsn-1"),
		}},
		{name: "public ensure waits for running", wait: true, id: "lsn-1", steps: []nlbStep{
			ready, listeners(), emptyMembers, createListener("TCP", "sg-1", "lsn-1"),
			ready, listeners(provisioning), emptyMembers,
			ready, listeners(owned), emptyMembers,
		}},
		{name: "public delete waits for both resources", wait: true, deleting: true, steps: []nlbStep{
			listeners(owned), deleteListener, listeners(deleting),
			listeners(), groups(group), deleteGroup("sg-1"),
			listeners(), gone,
		}},
		{name: "stable", id: "lsn-1", rounds: 3, steps: []nlbStep{ready, listeners(owned, otherUDP), emptyMembers}},
		{name: "foreign", statusID: "lsn-foreign", result: "occupied by another listener lsn-foreign",
			steps: []nlbStep{ready, listeners(foreign, otherUDP)}},
		{name: "untagged", statusID: "lsn-untagged", result: "occupied by another listener lsn-untagged",
			steps: []nlbStep{ready, listeners(untagged)}},
		{name: "delete listener", deleting: true, result: "DeleteListener lsn-1",
			steps: []nlbStep{listeners(owned, foreign, otherUDP), deleteListener}},
		{name: "delete group", deleting: true, result: "DeleteServerGroup sg-1",
			steps: []nlbStep{listeners(foreign, otherUDP), groups(group, foreignGroup, otherUDPGroup), deleteGroup("sg-1")}},
		{name: "gone", deleting: true, statusID: "lsn-foreign", rounds: 2,
			steps: []nlbStep{listeners(foreign, otherUDP), gone}},
		{name: "remove all members", poolOwner: true, result: "SyncMembers", steps: []nlbStep{ready, listeners(owned), members("sg-1", firstMember),
			{action: nlbActionRemoveServers, reply: job, params: map[string]string{
				"ServerGroupId": "sg-1", "Servers.1.ServerId": "192.0.2.1", "Servers.1.Port": "8080",
			}},
		}},
		{name: "provisioning listener stays pending", result: "EnsureListener lsn-1", rounds: 2,
			steps: []nlbStep{ready, listeners(listenerReply("lsn-1", sdkTestUID, "TCP", "sg-1", "Provisioning")), emptyMembers}},
		{name: "UDP settled beside foreign TCP", protocol: "UDP", id: "lsn-udp",
			steps: []nlbStep{groups(udpGroup, foreignGroup), listeners(udp, foreign), members("sg-udp")}},
		{name: "foreign UDP on same numeric port", protocol: "UDP", result: "occupied by another listener lsn-other-udp",
			steps: []nlbStep{groups(udpGroup, foreignGroup), listeners(otherUDP, foreign)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proto := tc.protocol
			if proto == "" {
				proto = "TCP"
			}
			l := testBaseListener(sdkTestLB, proto, 80)
			l.UID = sdkTestUID
			if tc.poolOwner {
				l.Labels = map[string]string{v1.LabelKeyForOwnerKind: constant.KindPortPool}
				l.Spec.TargetGroup = nil
			} else {
				l.Spec.TargetGroup.Backends = tc.backends
			}
			l.Spec.ListenerAttribute = &v1.IngressListenerAttribute{LbPolicy: tc.policy}
			l.Status.ListenerID = tc.statusID

			n := 0
			a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				action := p.Get("Action")
				require.Less(t, n, len(tc.steps), "unexpected call %d: %s", n+1, action)
				step := tc.steps[n]
				require.Equal(t, step.action, action, "call %d", n+1)
				n++
				expectParams(t, action, p, step.params)
				if tc.deleting && action == "ListListeners" {
					expectParams(t, action, p, uidTag)
				}
				writeJSON(t, w, step.reply)
			})
			for range max(1, tc.rounds) {
				n = 0
				id, err := runNLBSequenceStep(a, l, tc.wait, tc.deleting)
				require.Equal(t, len(tc.steps), n, "API calls, err=%v", err)
				require.Equal(t, tc.id, id, "returned ID, err=%v", err)
				if tc.result == "" {
					require.NoError(t, err)
					continue
				}
				require.ErrorContains(t, err, tc.result)
				require.Equal(t, !strings.HasPrefix(tc.result, "occupied"), isPending(err), "pending, err=%v", err)
			}
		})
	}
}

func runNLBSequenceStep(a *aliyun, l *v1.Listener, wait, deleting bool) (string, error) {
	switch {
	case wait && deleting:
		return "", a.DeleteListener(sdkTestRegion, l)
	case wait:
		return a.EnsureListener(sdkTestRegion, l)
	case deleting:
		return a.deleteListenerTask(sdkTestRegion, l).run()
	default:
		return a.ensureListenerTask(sdkTestRegion, l).run()
	}
}

func TestNLBEnsureBatchWaits(t *testing.T) {
	var listeners []*v1.Listener
	for _, name := range []string{"ready", "hard-error", "becomes-ready", "times-out"} {
		l := testBaseListener(sdkTestLB, "TCP", 80)
		l.Name, l.UID = name, types.UID(name)
		l.Spec.TargetGroup.Backends = nil
		listeners = append(listeners, l)
	}

	var rounds []string
	var uid string
	calls := make(map[string]int)
	a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListServerGroups":
			uid = p.Get("Tag.1.Value")
			calls[uid]++
			rounds = append(rounds, uid)
			writeJSON(t, w, nlbReply{"ServerGroups": []nlbReply{groupReply("sg-1", uid, "TCP", "Wrr", "Available")}})
		case "ListListeners":
			status, owner := "Running", uid
			switch uid {
			case "hard-error":
				owner = "foreign"
			case "becomes-ready":
				if calls[uid] == 1 {
					status = "Provisioning"
				}
			case "times-out":
				status = "Provisioning"
			}
			writeJSON(t, w, nlbReply{"Listeners": []nlbReply{listenerReply("lsn-1", owner, "TCP", "sg-1", status)}})
		case "ListServerGroupServers":
			writeJSON(t, w, nlbReply{"Servers": []nlbReply{}})
		default:
			t.Fatalf("unexpected API action %q", action)
		}
	})
	results, err := a.EnsureMultiListeners(sdkTestRegion, sdkTestLB, listeners)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rounds), 6)
	require.Equal(t, []string{"ready", "hard-error", "becomes-ready", "times-out", "becomes-ready", "times-out"}, rounds[:6])
	require.Equal(t, cloud.Result{Res: "lsn-1"}, results["ready"])
	require.Equal(t, cloud.Result{Res: "lsn-1"}, results["becomes-ready"])
	for name, want := range map[string]string{
		"hard-error": "occupied by another listener", "times-out": "after 25 attempts: EnsureListener lsn-1 is Provisioning",
	} {
		result := results[name]
		require.True(t, result.IsError, name)
		require.ErrorContains(t, result.Err, want)
		require.False(t, isPending(result.Err), name)
	}
	require.Equal(t, map[string]int{"ready": 1, "hard-error": 1, "becomes-ready": 2, "times-out": listenerTaskAttempts}, calls)
}

func TestNLBSegmentWaits(t *testing.T) {
	l := testBaseListener(sdkTestLB, "TCP", 80)
	l.UID, l.Spec.EndPort = sdkTestUID, 81
	l.Spec.TargetGroup.Backends = nil
	firstGroup := groupReply("sg-80", sdkTestUID, "TCP", "Wrr", "Available")
	secondGroup := groupReply("sg-81", sdkTestUID, "TCP", "Wrr", "Available")
	secondGroup["ServerGroupName"] = serverGroupName(sdkTestUID, "81", "TCP")
	rounds := 0
	var created []string
	a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListServerGroups":
			rounds++
			writeJSON(t, w, nlbReply{"ServerGroups": []nlbReply{firstGroup, secondGroup}})
		case "ListListeners":
			var found []nlbReply
			if rounds > 1 {
				require.Equal(t, []string{"80", "81"}, created)
				first := listenerReply("lsn-80", sdkTestUID, "TCP", "sg-80", "Running")
				second := listenerReply("lsn-81", sdkTestUID, "TCP", "sg-81", "Running")
				second["ListenerPort"] = 81
				found = []nlbReply{first, second}
			}
			writeJSON(t, w, nlbReply{"Listeners": found})
		case "ListServerGroupServers":
			writeJSON(t, w, nlbReply{"Servers": []nlbReply{}})
		case nlbActionCreateListener:
			port := p.Get("ListenerPort")
			created = append(created, port)
			writeJSON(t, w, nlbReply{"ListenerId": "lsn-" + port, "JobId": "job-" + port})
		default:
			t.Fatalf("unexpected API action %q", action)
		}
	})
	id, err := a.EnsureSegmentListener(sdkTestRegion, l)
	require.NoError(t, err)
	require.Equal(t, "lsn-80,lsn-81", id)
	require.Equal(t, 2, rounds)
	require.Equal(t, []string{"80", "81"}, created)
}

// TestNLBMemberSyncChunksOrder checks member changes are sent in bounded batches and read back.
func TestNLBMemberSyncChunksOrder(t *testing.T) {
	const sg = "sg-1"
	var want []v1.ListenerBackend
	var have, synced []nlbReply
	for i := 1; i <= nlbMemberBatch+1; i++ {
		ip := "192.0.2." + strconv.Itoa(i)
		want = append(want, v1.ListenerBackend{IP: ip, Port: 80, Weight: 50})
		synced = append(synced, nlbReply{"ServerIp": ip, "Port": 80, "Weight": 50, "Status": "Available"})
	}
	want = append(want, v1.ListenerBackend{IP: "198.51.100.1", Port: 80, Weight: 0})
	have = append(have, nlbReply{"ServerIp": "198.51.100.1", "Port": 80, "Weight": 10, "Status": "Available"})
	synced = append(synced, nlbReply{"ServerIp": "198.51.100.1", "Port": 80, "Weight": 0, "Status": "Available"})

	steps := []nlbStep{
		{action: "ListServerGroupServers", reply: nlbReply{"Servers": have}},
		{action: nlbActionAddServers, params: map[string]string{
			"Servers.1.ServerId": "192.0.2.1", "Servers.200.ServerId": "192.0.2.200",
		}},
		{action: nlbActionAddServers, params: map[string]string{
			"Servers.1.ServerId": "192.0.2.201",
		}},
		{action: nlbActionUpdateServers, params: map[string]string{"Servers.1.ServerId": "198.51.100.1", "Servers.1.Weight": "0"}},
		{action: "ListServerGroupServers", reply: nlbReply{"Servers": synced}},
	}
	calls := 0
	a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		if calls >= len(steps) || p.Get("Action") != steps[calls].action {
			t.Fatalf("unexpected action %v at %d", p.Get("Action"), calls)
		}
		step := steps[calls]
		calls++
		expectParams(t, step.action, p, step.params)
		expectParams(t, step.action, p, map[string]string{"ServerGroupId": sg})
		if prefix, ok := map[int]string{2: "Servers.201.", 3: "Servers.2."}[calls]; ok {
			rejectParams(t, step.action, p, prefix)
		}
		if step.reply == nil {
			writeJSON(t, w, nlbReply{"JobId": "job-1"})
		} else {
			writeJSON(t, w, step.reply)
		}
	})
	list := func(id string) ([]*nlbServer, error) { return a.listNLBServers(sdkTestRegion, id) }
	write := func(action, id string, batch []nlbServer) error {
		return a.writeNLBServers(sdkTestRegion, "ns/l1", action, id, batch)
	}
	err := syncMemberChunks("ns/l1", sg, want, list, write, nlbMemberBatch, nil)
	if !isPending(err) || calls != 4 {
		t.Fatalf("first round: err=%v calls=%d, want pending and four calls", err, calls)
	}
	if err := syncMemberChunks("ns/l1", sg, want, list, write, nlbMemberBatch, nil); err != nil || calls != 5 {
		t.Fatalf("readback: err=%v calls=%d, want one read and no write", err, calls)
	}
}

func TestNLBPorts(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		backends       []v1.ListenerBackend
		ports          [3]int
	}{
		{"fixed", "TCP", []v1.ListenerBackend{{IP: "192.0.2.1", Port: 9000, Weight: 10}}, [3]int{9000, 9001, 9002}},
		{"pool", "UDP", []v1.ListenerBackend{{IP: "192.0.2.2", Port: 24010, Weight: 10}}, [3]int{24010, 24011, 24012}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := testBaseListener(sdkTestLB, tc.protocol, 80)
			l.UID, l.Spec.EndPort = sdkTestUID, 82
			l.Spec.TargetGroup.Backends = tc.backends
			if tc.name == "pool" {
				l.Labels = map[string]string{v1.LabelKeyForOwnerKind: constant.KindPortPool}
			}

			fixture := newNLBPortsFixture(tc.protocol, tc.backends[0].IP, tc.ports)
			a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, parseRequest(t, r))
			})
			tests := []struct {
				end        int
				id, writes string
				cleanup    bool
			}{
				{82, "", "", false},
				{82, "", "", false},
				{82, "lsn-80,lsn-81,lsn-82", "", false},
				{81, "", "lsn-82", false},
				{81, "", "sg-82", false},
				{81, "lsn-80,lsn-81", "", false},
				{81, "", "lsn-80,lsn-81", true},
				{81, "", "sg-80,sg-81", true},
				{81, "", "", true},
			}
			for i, want := range tests {
				fixture.round, l.Spec.EndPort, fixture.deletes = i, want.end, nil
				id, err := runNLBSequenceStep(a, l, false, want.cleanup)

				if i < 2 || want.writes != "" {
					require.True(t, isPending(err), "round %d, err=%v", i, err)
				} else {
					require.NoError(t, err, "round %d", i)
				}
				require.Equal(t, want.id, id, "round %d", i)
				require.Equal(t, want.writes, strings.Join(fixture.deletes, ","), "round %d", i)
			}
			require.Equal(t, "sg-80,sg-82,sg-81", strings.Join(fixture.adds, ","))
		})
	}
}

type nlbPortsFixture struct {
	groups, members [3]nlbReply
	listeners       []nlbReply
	peer            nlbReply
	protocol        string
	round           int
	adds, deletes   []string
}

func newNLBPortsFixture(protocol, ip string, ports [3]int) *nlbPortsFixture {
	peerProto := "UDP"
	if protocol == "UDP" {
		peerProto = "TCP"
	}
	f := &nlbPortsFixture{protocol: protocol, peer: listenerReply("lsn-peer", "peer-uid", peerProto, "sg-peer", "Running")}
	var listeners [3]nlbReply
	for i, port := range ports {
		suffix := strconv.Itoa(80 + i)
		groupID, listenerID := "sg-"+suffix, "lsn-"+suffix
		group := groupReply(groupID, sdkTestUID, protocol, "Wrr", "Available")
		group["ServerGroupName"] = serverGroupName(sdkTestUID, suffix, protocol)
		f.groups[i] = group
		listeners[i] = listenerReply(listenerID, sdkTestUID, protocol, groupID, "Running")
		listeners[i]["ListenerPort"] = 80 + i
		f.members[i] = nlbReply{"ServerIp": ip, "Port": port, "Weight": 10, "Status": "Available"}
	}
	f.listeners = []nlbReply{listeners[2], f.peer, listeners[0], listeners[1]}
	return f
}

func (f *nlbPortsFixture) serve(t *testing.T, w http.ResponseWriter, p url.Values) {
	switch action := p.Get("Action"); action {
	case "ListServerGroups":
		writeJSON(t, w, nlbReply{"ServerGroups": f.serverGroups()})
	case "ListListeners":
		writeJSON(t, w, nlbReply{"Listeners": f.availableListeners()})
	case "ListServerGroupServers":
		group, err := strconv.Atoi(strings.TrimPrefix(p.Get("ServerGroupId"), "sg-"))
		require.NoError(t, err)
		require.Contains(t, []int{80, 81, 82}, group)
		servers := []nlbReply{f.members[group-80]}
		if f.round == 0 || (f.round == 1 && group == 81) {
			servers = nil
		}
		writeJSON(t, w, nlbReply{"Servers": servers})
	case nlbActionAddServers:
		group := p.Get("ServerGroupId")
		i, _ := strconv.Atoi(strings.TrimPrefix(group, "sg-"))
		expected := f.members[i-80]
		expectParams(t, action, p, map[string]string{"Servers.1.ServerId": expected["ServerIp"].(string),
			"Servers.1.Port": strconv.Itoa(expected["Port"].(int))})
		rejectParams(t, action, p, "Servers.2.")
		f.adds = append(f.adds, group)
		writeJSON(t, w, nlbReply{"JobId": "job"})
	case nlbActionDeleteListener, nlbActionDeleteServerGroup:
		f.deletes = append(f.deletes, p.Get("ListenerId")+p.Get("ServerGroupId"))
		writeJSON(t, w, nlbReply{"JobId": "job"})
	default:
		t.Fatalf("unexpected action %s", action)
	}
}

func (f *nlbPortsFixture) serverGroups() []nlbReply {
	switch {
	case f.round == 0:
		missing := groupReply("", sdkTestUID, f.protocol, "Wrr", "Available")
		missing["ServerGroupName"] = f.groups[1]["ServerGroupName"]
		return []nlbReply{f.groups[0], missing, f.groups[2]}
	case f.round == 8:
		return nil
	case f.round >= 5:
		return f.groups[:2]
	default:
		return f.groups[:]
	}
}

func (f *nlbPortsFixture) availableListeners() []nlbReply {
	switch {
	case f.round >= 7:
		return []nlbReply{f.peer}
	case f.round >= 4:
		return f.listeners[1:]
	default:
		return f.listeners
	}
}

// TestNLBEdgeFixes checks member deduplication and not-found responses.
func TestNLBEdgeFixes(t *testing.T) {
	t.Run("diffMembers deduplicates want", func(t *testing.T) {
		want := []v1.ListenerBackend{
			{IP: "192.0.2.1", Port: 8080, Weight: 100},
			{IP: "192.0.2.1", Port: 8080, Weight: 100},
			{IP: "192.0.2.2", Port: 8080, Weight: 50},
		}
		have := []*nlbServer{{IP: "192.0.2.2", Port: 8080, Weight: 100}}
		add, update, remove := diffMembers(want, have)
		if len(add) != 1 || len(update) != 1 || len(remove) != 0 {
			t.Fatalf("diffMembers = add:%v update:%v remove:%v", add, update, remove)
		}
	})

	t.Run("DescribeLoadBalancer case-insensitive not found", func(t *testing.T) {
		a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			p := parseRequest(t, r)
			if p.Get("Action") != "GetLoadBalancerAttribute" {
				t.Fatalf("unexpected action %s", p.Get("Action"))
			}
			w.WriteHeader(http.StatusNotFound)
			writeJSON(t, w, nlbReply{"Code": "ResourceNotFound.LoadBalancer", "Message": "missing"})
		})
		if _, err := a.DescribeLoadBalancer(sdkTestRegion, sdkTestLB, "", ""); !errors.Is(err, cloud.ErrLoadbalancerNotFound) {
			t.Fatalf("DescribeLoadBalancer err = %v, want ErrLoadbalancerNotFound", err)
		}
	})

}

// TestNLBSegmentTargetRetirement keeps active TCP and UDP mappings on the current NLB.
func TestNLBSegmentTargetRetirement(t *testing.T) {
	for _, tc := range []struct {
		name, ids, names string
		retire           bool
	}{
		{name: "regional ID in list", ids: "nlb-peer," + sdkTestRegion + ":" + sdkTestLB},
		{name: "regional name in list", names: "peer," + sdkTestRegion + ":local-name"},
		{name: "unqualified name in default region", names: "peer,local-name"},
		{name: "unqualified ID in default region", ids: "nlb-peer," + sdkTestLB},
		{name: "removed named target", names: sdkTestRegion + ":peer", retire: true},
		{name: "ID takes precedence", ids: "nlb-peer", names: sdkTestRegion + ":local-name", retire: true},
		{name: "same ID in another region", ids: "cn-other:" + sdkTestLB, retire: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testNLBSegmentRetirement(t, tc.ids, tc.names, tc.retire) })
	}
}

func testNLBSegmentRetirement(t *testing.T, ids, names string, retire bool) {
	t.Helper()
	annotations := map[string]string{v1.AnnotationKeyForLoadbalanceNames: names}
	if ids != "" {
		annotations[v1.AnnotationKeyForLoadbalanceIDs] = ids
	}
	ing := &v1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default", UID: sdkTestUID,
		Annotations: annotations}, Spec: v1.IngressSpec{PortMappings: []v1.IngressPortMapping{
		{Protocol: constant.ProtocolTCP, StartPort: 80, EndIndex: 1, SegmentLength: 2},
		{Protocol: constant.ProtocolUDP, StartPort: 80, EndIndex: 1, SegmentLength: 2},
	}}}
	var deleted []string
	listenersGone := false
	a := nlbRetirementClient(t, &deleted, &listenersGone)
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	a.kubeClient = k8sfake.NewFakeClientWithScheme(scheme, ing)
	l := testBaseListener(sdkTestLB, constant.ProtocolTCP, 80)
	l.Namespace, l.UID, l.Spec.EndPort = ing.Namespace, sdkTestUID, 81
	l.Labels = map[string]string{v1.LabelKeyForOwnerKind: constant.KindIngress}
	l.Status.Ingress = ing.Name
	_, err := a.deleteListenerTask(sdkTestRegion, l).run()
	if retire {
		if !isPending(err) || strings.Join(deleted, ",") != "lsn-tcp,lsn-udp" {
			t.Fatalf("removed NLB: deleted=%v err=%v, want both protocols retired", deleted, err)
		}
		listenersGone = true
		_, err = a.deleteListenerTask(sdkTestRegion, l).run()
		if !isPending(err) || strings.Join(deleted, ",") != "lsn-tcp,lsn-udp,sg-tcp,sg-udp" {
			t.Fatalf("group cleanup after listener readback: deleted=%v err=%v", deleted, err)
		}
	} else if err != nil || len(deleted) != 0 {
		t.Fatalf("active NLB: deleted=%v err=%v, want no retirement", deleted, err)
	}
}

func nlbRetirementClient(t *testing.T, deleted *[]string, listenersGone *bool) *aliyun {
	t.Helper()
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "GetLoadBalancerAttribute":
			expectParams(t, action, p, map[string]string{"RegionId": sdkTestRegion, "LoadBalancerId": sdkTestLB})
			writeJSON(t, w, nlbReply{"LoadBalancerName": "local-name", "AddressType": "Intranet", "VpcId": "vpc-test"})
		case "ListListeners":
			if *listenersGone {
				writeJSON(t, w, nlbReply{})
				return
			}
			tcp := listenerReply("lsn-tcp", sdkTestUID, "TCP", "sg-tcp", aliyunRunning)
			udp := listenerReply("lsn-udp", sdkTestUID, "UDP", "sg-udp", aliyunRunning)
			tcp["ListenerPort"], udp["ListenerPort"] = 80, 80
			writeJSON(t, w, nlbReply{"Listeners": []nlbReply{tcp, udp}})
		case "ListServerGroups":
			tcp := groupReply("sg-tcp", sdkTestUID, "TCP", "Wrr", aliyunAvailable)
			udp := groupReply("sg-udp", sdkTestUID, "UDP", "Wrr", aliyunAvailable)
			tcp["ServerGroupName"] = serverGroupName(sdkTestUID, sdkTestLB+"|80", constant.ProtocolTCP)
			udp["ServerGroupName"] = serverGroupName(sdkTestUID, sdkTestLB+"|80", constant.ProtocolUDP)
			writeJSON(t, w, nlbReply{"ServerGroups": []nlbReply{tcp, udp}})
		case nlbActionDeleteListener:
			*deleted = append(*deleted, p.Get("ListenerId"))
			writeJSON(t, w, nlbReply{})
		case nlbActionDeleteServerGroup:
			*deleted = append(*deleted, p.Get("ServerGroupId"))
			writeJSON(t, w, nlbReply{})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
}

// TestNLBTLSReadback exercises one effective listener through creation, mTLS rotation, and restoration.
func TestNLBTLSReadback(t *testing.T) {
	l := testBaseListener(sdkTestLB, constant.ProtocolTCPSSL, 80)
	l.UID = sdkTestUID
	l.Spec.TargetGroup = nil
	// The dynamic pool creates the identical shape, with an explicit one-port range and a copied certificate.
	l.Spec.EndPort = 80
	l.Labels = map[string]string{v1.LabelKeyForOwnerKind: constant.KindPortPool}
	rounds := []struct {
		name, mode, server, ca string
		cloud                  *nlbReply
		write                  string
	}{
		{"create single", certSingle, "server-one", "", nil, nlbActionCreateListener},
		{"enable mutual", certMutual, "server-one", "ca-one", nlbTLSReply("server-one", "", false), nlbActionUpdateListener},
		{"rotate both references", certMutual, "server-two", "ca-two", nlbTLSReply("server-one", "ca-one", true), nlbActionUpdateListener},
		{"mutual readback matches", certMutual, "server-two", "ca-two", nlbTLSReply("server-two", "ca-two", true), ""},
		{"restore single", certSingle, "server-two", "", nlbTLSReply("server-two", "ca-two", true), nlbActionUpdateListener},
		{"disabled CA stays inactive", certSingle, "server-two", "", nlbTLSReply("server-two", "ca-two", false), ""},
	}
	for _, tc := range rounds {
		t.Run(tc.name, func(t *testing.T) {
			l.Spec.Certificate = &v1.IngressListenerCertificate{Mode: tc.mode, CertID: tc.server, CertCaID: tc.ca}
			handler := nlbTLSSequence(t, tc.cloud, tc.write, tc.server, tc.ca)
			id, err := handler.ensureListenerTask(sdkTestRegion, l).run()
			if tc.write == "" {
				require.NoError(t, err)
				require.Equal(t, "lsn-tls", id)
			} else {
				assertALBPending(t, err)
			}
		})
	}
}

func nlbTLSReply(server, ca string, enabled bool) *nlbReply {
	reply := listenerReply("lsn-tls", sdkTestUID, "TCPSSL", "sg-tls", aliyunRunning)
	reply["CertificateIds"], reply["CaEnabled"] = []string{server}, enabled
	if ca != "" {
		reply["CaCertificateIds"] = []string{ca}
	}
	return &reply
}

func nlbTLSSequence(t *testing.T, current *nlbReply, write, server, ca string) *aliyun {
	t.Helper()
	var writes []string
	t.Cleanup(func() { require.Equal(t, write, strings.Join(writes, ",")) })
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListServerGroups":
			writeJSON(t, w, nlbReply{"ServerGroups": []nlbReply{groupReply("sg-tls", sdkTestUID, "TCP", "Wrr", aliyunAvailable)}})
		case "ListListeners":
			reply := nlbReply{}
			if current != nil {
				reply["Listeners"] = []nlbReply{*current}
			}
			writeJSON(t, w, reply)
		case "ListServerGroupServers":
			expectParams(t, action, p, map[string]string{"ServerGroupId": "sg-tls"})
			writeJSON(t, w, nlbReply{})
		case nlbActionCreateListener, nlbActionUpdateListener:
			writes = append(writes, action)
			assertNLBTLSWrite(t, action, p, server, ca)
			writeJSON(t, w, nlbReply{"ListenerId": "lsn-tls"})
		default:
			t.Fatalf("unexpected TLS action %s", action)
		}
	})
}

func assertNLBTLSWrite(t *testing.T, action string, p url.Values, server, ca string) {
	t.Helper()
	expectParams(t, action, p, map[string]string{"CertificateIds.1": server, "CaEnabled": strconv.FormatBool(ca != "")})
	if action == nlbActionCreateListener {
		expectParams(t, action, p, map[string]string{"ListenerProtocol": "TCPSSL", "ServerGroupId": "sg-tls"})
	} else {
		expectParams(t, action, p, map[string]string{"ListenerId": "lsn-tls"})
	}
	if ca != "" {
		expectParams(t, action, p, map[string]string{"CaCertificateIds.1": ca})
	} else {
		rejectParams(t, action, p, "CaCertificateIds.")
	}
}

// TestNLBTCPSSLGroupRequest checks that the TLS backend is a TCP group without source IP preservation.
func TestNLBTCPSSLGroupRequest(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		expectParams(t, "CreateServerGroup", p, map[string]string{
			"Action": "CreateServerGroup", "Protocol": "TCP", "PreserveClientIpEnabled": "false",
			"Scheduler": "Wlc", "HealthCheckConfig.HealthCheckEnabled": "true", "HealthCheckConfig.HealthCheckType": "TCP",
		})
		writeJSON(t, w, nlbReply{"ServerGroupId": "sg-tls"})
	})
	want := nlbEnsureWant{ListenerProtocol: "TCPSSL", ServerGroupProtocol: "TCP", Scheduler: "Wlc",
		Health: normalizeProbe(&v1.ListenerHealthCheck{Enabled: true}, "TCP")}
	id, err := lb.createNLBServerGroup(sdkTestRegion, "test", sdkTestUID, "vpc-test", "group", want)
	require.NoError(t, err)
	require.Equal(t, "sg-tls", id)
}

// TestNLBProbeSync verifies the exact probe update, stable readback, and disabling without resubmission.
func TestNLBProbeSync(t *testing.T) {
	h := &v1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTP", Timeout: 6, IntervalTime: 9,
		HealthNum: 3, UnHealthNum: 4, HealthCheckPort: 8100, HTTPCheckMethod: "HEAD", HTTPCheckPath: "/health", HTTPCode: 6}
	want := nlbEnsureWant{ListenerProtocol: "TCP", Scheduler: "sch", Health: normalizeProbe(h, "TCP")}
	found := &nlbServerGroup{ID: "sg", Scheduler: "Wrr", Health: &probeConfig{}}
	calls := 0
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		p := parseRequest(t, r)
		expectParams(t, nlbActionUpdateGroup, p, map[string]string{
			"Action": nlbActionUpdateGroup, "ServerGroupId": "sg", "HealthCheckConfig.HealthCheckEnabled": strconv.FormatBool(calls == 1),
		})
		if calls == 1 {
			expectNLBProbeEnable(t, p)
		} else {
			rejectParams(t, "disable NLB probe", p, "Scheduler", "HealthCheckConfig.HealthCheckType", "HealthCheckConfig.HealthCheckUrl")
		}
		writeJSON(t, w, nlbReply{"JobId": "job"})
	})
	assertALBPending(t, lb.syncNLBGroupAttr(sdkTestRegion, "test", want, found))
	found.Scheduler, found.Health = want.Scheduler, want.Health
	require.NoError(t, lb.syncNLBGroupAttr(sdkTestRegion, "test", want, found))
	want.Health = &probeConfig{}
	assertALBPending(t, lb.syncNLBGroupAttr(sdkTestRegion, "test", want, found))
	found.Health = &probeConfig{}
	require.NoError(t, lb.syncNLBGroupAttr(sdkTestRegion, "test", want, found))
	require.Equal(t, 2, calls)
}

func expectNLBProbeEnable(t *testing.T, p url.Values) {
	t.Helper()
	expectParams(t, "enable NLB probe", p, map[string]string{
		"Scheduler": "sch", "HealthCheckConfig.HealthCheckType": "HTTP", "HealthCheckConfig.HealthCheckConnectTimeout": "6",
		"HealthCheckConfig.HealthCheckInterval": "9", "HealthCheckConfig.HealthyThreshold": "3", "HealthCheckConfig.UnhealthyThreshold": "4",
		"HealthCheckConfig.HealthCheckConnectPort": "8100", "HealthCheckConfig.HttpCheckMethod": "HEAD", "HealthCheckConfig.HealthCheckUrl": "/health",
		"HealthCheckConfig.HealthCheckHttpCode.1": "http_2xx", "HealthCheckConfig.HealthCheckHttpCode.2": "http_3xx",
	})
}

// TestNLBHealthMetrics uses actual status IDs to exclude listeners outside the namespace and join normal members.
func TestNLBHealthMetrics(t *testing.T) {
	l := testBaseListener(sdkTestLB, constant.ProtocolTCPSSL, 80)
	l.Status.ListenerID = "lsn-managed,lsn-managed"
	l.Labels = map[string]string{v1.LabelKeyForLoadbalanceRegion: sdkTestRegion}
	scheme := runtime.NewScheme()
	require.NoError(t, v1.AddToScheme(scheme))
	lb := nlbHealthTestClient(t)
	lb.kubeClient = k8sfake.NewFakeClientWithScheme(scheme, l)
	status, err := lb.DescribeBackendStatus(sdkTestRegion, l.Namespace, []string{sdkTestLB})
	require.NoError(t, err)
	got := status[sdkTestLB]
	require.Len(t, got, 3)
	for _, entry := range got {
		require.Equal(t, "lsn-managed", entry.ListenerID)
		require.Equal(t, l.Namespace, entry.Namespace)
		require.Equal(t, constant.ProtocolTCPSSL, entry.Protocol)
	}
	require.Equal(t, cloud.BackendHealthStatusHealthy, got[0].Status)
	require.Equal(t, cloud.BackendHealthStatusUnhealthy, got[1].Status)
	require.Equal(t, cloud.BackendHealthStatusUnknown, got[2].Status)
}

// TestNLBHealthIncomplete rejects a response with more abnormalities than it can report.
func TestNLBHealthIncomplete(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		expectParams(t, "health", p, map[string]string{
			"Action": "GetListenerHealthStatus", "ListenerId": "lsn-test", "RegionId": sdkTestRegion,
		})
		rejectParams(t, "health", p, "NextToken", "MaxResults")
		writeJSON(t, w, nlbReply{"NextToken": "next-page"})
	})
	got, err := lb.readNLBGroupHealth(sdkTestRegion, &nlbListener{ID: "lsn-test", ServerGroupID: "sg"})
	require.ErrorContains(t, err, "incomplete")
	require.Equal(t, groupHealth{}, got)
}

func nlbHealthTestClient(t *testing.T) *aliyun {
	t.Helper()
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListListeners":
			writeJSON(t, w, nlbReply{"Listeners": []nlbReply{
				listenerReply("lsn-managed", sdkTestUID, "TCPSSL", "sg", aliyunRunning),
				listenerReply("lsn-external", "foreign", "TCP", "external", aliyunRunning),
			}})
		case "GetListenerHealthStatus":
			expectParams(t, action, p, map[string]string{"ListenerId": "lsn-managed", "RegionId": sdkTestRegion})
			rejectParams(t, action, p, "NextToken", "MaxResults")
			writeJSON(t, w, nlbReply{"ListenerHealthStatus": []nlbReply{{"ListenerId": "lsn-managed", "ServerGroupInfos": []nlbReply{{
				"ServerGroupId": "sg", "HeathCheckEnabled": true, "NonNormalServers": []nlbReply{
					{"ServerIp": "192.0.2.2", "Port": 8080, "Status": "Unhealthy"},
					{"ServerIp": "192.0.2.3", "Port": 8080, "Status": "Initial"},
				},
			}}}}})
		case "ListServerGroupServers":
			expectParams(t, action, p, map[string]string{"ServerGroupId": "sg"})
			writeJSON(t, w, nlbReply{"Servers": []nlbReply{
				{"ServerIp": "192.0.2.1", "Port": 8080}, {"ServerIp": "192.0.2.2", "Port": 8080}, {"ServerIp": "192.0.2.3", "Port": 8080},
			}})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
}
