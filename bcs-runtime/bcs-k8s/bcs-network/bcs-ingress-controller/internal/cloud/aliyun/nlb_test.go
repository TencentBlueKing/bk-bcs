/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"errors"
	"net/http"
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

	removeFields := make(map[string]string, len(serverFields)-1)
	for key, value := range serverFields {
		if key != "Servers.1.Weight" {
			removeFields[key] = value
		}
	}
	updateFields := make(map[string]string, len(serverFields))
	for key, value := range serverFields {
		updateFields[key] = value
	}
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
				switch want.action {
				case nlbActionCreateServerGroup:
					expectParams(t, want.action, p, uidTag)
					expectParams(t, want.action, p, map[string]string{"Protocol": protocol})
					if protocol == constant.ProtocolUDP {
						expectParams(t, want.action, p, map[string]string{"HealthCheckConfig.HealthCheckType": "UDP"})
					} else {
						rejectParams(t, want.action, p, "HealthCheckConfig")
					}
				case nlbActionCreateListener:
					expectParams(t, want.action, p, uidTag)
					expectParams(t, want.action, p, map[string]string{"ListenerProtocol": protocol})
				case nlbActionRemoveServers:
					rejectParams(t, want.action, p, "Servers.1.Weight")
				}
				rejectParams(t, want.action, p, "Tag.2.", "DryRun", "PreserveClientIpEnabled",
					"CertificateIds", "CaCertificateIds", "CaEnabled")
				token := p.Get("ClientToken")
				if token == "" || len(token) > 64 || strings.IndexFunc(token, func(r rune) bool { return r > 127 }) >= 0 || tokens[token] {
					t.Errorf("%s: expected a unique token of 1 to 64 ASCII characters", want.action)
				}
				tokens[token] = true
				writeJSON(t, w, map[string]string{"ListenerId": listenerID, "ServerGroupId": groupID, "JobId": "job-1"})
			})
			a.throttler = limiter
			want := nlbEnsureWant{ListenerProtocol: protocol, ServerGroupProtocol: protocol}
			sg, err := a.createNLBServerGroup(sdkTestRegion, owner, sdkTestUID, "vpc-1", "bcs-"+sdkTestUID, want)
			if err != nil || sg != groupID {
				t.Fatalf("create group = %q, %v", sg, err)
			}
			if err := a.writeNLBServers(sdkTestRegion, owner, nlbActionAddServers, sg, []nlbServer{server}); err != nil {
				t.Fatal(err)
			}
			id, err := a.createNLBListener(sdkTestRegion, owner, sdkTestLB, 80, sg, sdkTestUID, want)
			if err != nil || id != listenerID {
				t.Fatalf("create listener = %q, %v", id, err)
			}
			if err := a.updateNLBListener(sdkTestRegion, owner, id, sg); err != nil {
				t.Fatal(err)
			}
			server.Weight = 5
			if err := a.writeNLBServers(sdkTestRegion, owner, nlbActionUpdateServers, sg, []nlbServer{server}); err != nil {
				t.Fatal(err)
			}
			if err := a.writeNLBServers(sdkTestRegion, owner, nlbActionRemoveServers, sg, []nlbServer{server}); err != nil {
				t.Fatal(err)
			}
			if err := a.writeNLBAttr(sdkTestRegion, owner, sg, "Wrr"); err != nil {
				t.Fatal(err)
			}
			server.Weight = 0
			if err := a.deleteNLBListener(sdkTestRegion, owner, id); err != nil {
				t.Fatal(err)
			}
			if err := a.deleteNLBServerGroup(sdkTestRegion, owner, sg); err != nil {
				t.Fatal(err)
			}
			if calls != len(requests) || limiter.accepts != calls {
				t.Fatalf("requests = %d, limiter accepts = %d, want %d of each", calls, limiter.accepts, len(requests))
			}
		})
	}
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
			for round := 0; round == 0 || round < tc.rounds; round++ {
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

			var groups, listeners, member [3]nlbReply
			peer := listenerReply("lsn-peer", "peer-uid", "TCP", "sg-peer", "Running")
			peer["ListenerProtocol"] = "UDP"
			if tc.protocol == "UDP" {
				peer["ListenerProtocol"] = "TCP"
			}
			for i, port := range tc.ports {
				suffix := strconv.Itoa(80 + i)
				sgID, listenerID := "sg-"+suffix, "lsn-"+suffix
				group := groupReply(sgID, sdkTestUID, tc.protocol, "Wrr", "Available")
				group["ServerGroupName"] = serverGroupName(sdkTestUID, suffix, tc.protocol)
				groups[i] = group
				listeners[i] = listenerReply(listenerID, sdkTestUID, tc.protocol, sgID, "Running")
				listeners[i]["ListenerPort"] = 80 + i
				ip := tc.backends[0].IP
				member[i] = nlbReply{"ServerIp": ip, "Port": port, "Weight": 10, "Status": "Available"}
			}
			missing := groupReply("", sdkTestUID, tc.protocol, "Wrr", "Available")
			missing["ServerGroupName"] = groups[1]["ServerGroupName"]
			all := []nlbReply{listeners[2], peer, listeners[0], listeners[1]}
			fixture := nlbPortFixture{
				groups: [9][]nlbReply{
					{groups[0], missing, groups[2]}, groups[:], groups[:], groups[:], groups[:],
					groups[:2], groups[:2], groups[:2], nil,
				},
				listeners: [9][]nlbReply{
					all, all, all, all, all[1:], all[1:], all[1:], {peer}, {peer},
				},
				member: member,
			}
			a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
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
			require.Equal(t, []string{"sg-80", "sg-82", "sg-81"}, fixture.adds)
		})
	}
}

type nlbPortFixture struct {
	groups, listeners [9][]nlbReply
	member            [3]nlbReply
	round             int
	adds, deletes     []string
}

func (f *nlbPortFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	p := parseRequest(t, r)
	switch action := p.Get("Action"); action {
	case "ListServerGroups":
		writeJSON(t, w, nlbReply{"ServerGroups": f.groups[f.round]})
	case "ListListeners":
		writeJSON(t, w, nlbReply{"Listeners": f.listeners[f.round]})
	case "ListServerGroupServers":
		i, err := strconv.Atoi(strings.TrimPrefix(p.Get("ServerGroupId"), "sg-"))
		require.NoError(t, err)
		require.GreaterOrEqual(t, i, 80)
		require.LessOrEqual(t, i, 82)
		var servers []nlbReply
		if f.round > 0 && (f.round != 1 || i != 81) {
			servers = []nlbReply{f.member[i-80]}
		}
		writeJSON(t, w, nlbReply{"Servers": servers})
	case nlbActionAddServers:
		group := p.Get("ServerGroupId")
		i, _ := strconv.Atoi(strings.TrimPrefix(group, "sg-"))
		expected := f.member[i-80]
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

// TestNLBEdgeFixes checks deduplication and not-found responses.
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

// TestNLBOrphanSegment uses recorded listener IDs when the Ingress is gone.
func TestNLBOrphanSegment(t *testing.T) {
	var deletes []string
	a := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListListeners":
			item := listenerReply("lsn-90", "ing-uid", "TCP", "sg-90", aliyunRunning)
			item["ListenerPort"] = 90
			writeJSON(t, w, nlbReply{"Listeners": []nlbReply{item}})
		case nlbActionDeleteListener:
			deletes = append(deletes, p.Get("ListenerId"))
			writeJSON(t, w, nlbReply{"JobId": "job"})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	a.kubeClient = k8sfake.NewFakeClientWithScheme(scheme)

	l := testBaseListener(sdkTestLB, constant.ProtocolTCP, 90)
	l.UID, l.Spec.EndPort = sdkTestUID, 91
	l.Labels = map[string]string{v1.LabelKeyForOwnerKind: constant.KindIngress}
	l.Status.Ingress = "missing-ing"
	l.Status.ListenerID = "lsn-90"

	if _, err := a.deleteListenerTask(sdkTestRegion, l).run(); !isPending(err) || strings.Join(deletes, ",") != "lsn-90" {
		t.Fatalf("orphan delete with ID: deletes=%v err=%v", deletes, err)
	}

	deletes = nil
	l.Status.ListenerID = ""
	if err := a.DeleteSegmentListener(sdkTestRegion, l); err != nil || len(deletes) != 0 {
		t.Fatalf("orphan delete without ID: deletes=%v err=%v", deletes, err)
	}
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
