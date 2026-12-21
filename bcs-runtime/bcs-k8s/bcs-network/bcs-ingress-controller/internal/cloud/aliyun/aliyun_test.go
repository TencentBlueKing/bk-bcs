/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

package aliyun

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/alibabacloud-go/tea/dara"
	gocache "github.com/patrickmn/go-cache"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/throttle"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/stretchr/testify/require"
)

// TestNewAliyunCredentials separates global and namespace-scoped Aliyun clients.
func TestNewAliyunCredentials(t *testing.T) {
	t.Setenv(EnvNameAliyunAccessKeyID, "env-id")
	t.Setenv(EnvNameAliyunAccessKeySecret, "env-secret")

	global, err := NewAliyun(nil, sdkTestRegion)
	if err != nil {
		t.Fatalf("NewAliyun() error = %v", err)
	}
	if got := global.(*aliyun).accessKeyID; got != "env-id" {
		t.Fatalf("global access key id = %q, want env-id", got)
	}
	if got := global.(*aliyun).accessKeySecret; got != "env-secret" {
		t.Fatalf("global access key secret = %q, want env-secret", got)
	}

	namespaced, err := NewAliyunWithSecret(map[string][]byte{
		EnvNameAliyunAccessKeyID:     []byte("ns-id"),
		EnvNameAliyunAccessKeySecret: []byte("ns-secret"),
	}, nil, sdkTestRegion)
	if err != nil {
		t.Fatalf("NewAliyunWithSecret() error = %v", err)
	}
	if got := namespaced.(*aliyun).accessKeyID; got != "ns-id" {
		t.Fatalf("namespaced access key id = %q, want ns-id", got)
	}
	if got := namespaced.(*aliyun).accessKeySecret; got != "ns-secret" {
		t.Fatalf("namespaced access key secret = %q, want ns-secret", got)
	}
	if global.(*aliyun).throttler == namespaced.(*aliyun).throttler {
		t.Fatal("global and namespaced credentials share a limiter")
	}
}

// TestNewAliyunWithSecretMissingKey checks both required inputs.
func TestNewAliyunWithSecretMissingKey(t *testing.T) {
	for _, key := range []string{EnvNameAliyunAccessKeyID, EnvNameAliyunAccessKeySecret} {
		t.Run(key, func(t *testing.T) {
			data := map[string][]byte{}
			if key == EnvNameAliyunAccessKeyID {
				data[EnvNameAliyunAccessKeySecret] = []byte("test-secret")
			} else {
				data[EnvNameAliyunAccessKeyID] = []byte("test-id")
			}
			if _, err := NewAliyunWithSecret(data, nil, sdkTestRegion); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("error = %v, want an error for %s", err, key)
			}
		})
	}
}

func TestDescribeLoadBalancerID(t *testing.T) {
	limiter := &aliyunCountingLimiter{}
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		expectParams(t, "GetLoadBalancerAttribute", parseRequest(t, r), map[string]string{
			"Action": "GetLoadBalancerAttribute", "LoadBalancerId": sdkTestLB, "RegionId": sdkTestRegion,
		})
		writeJSON(t, w, nlbReply{
			"LoadBalancerId": sdkTestLB, "LoadBalancerName": "tcp", "VpcId": "vpc-b",
			"LoadBalancerType": "Network", "AddressType": "Intranet", "DNSName": "nlb.example.invalid",
			"ZoneMappings": []nlbReply{{"LoadBalancerAddresses": []nlbReply{{
				"PublicIPv4Address": "203.0.113.1", "PrivateIPv4Address": "10.1.0.1",
				"Ipv6Address": "2001:db8::3", "Ipv4LocalAddresses": []string{"172.16.0.2"},
			}}}},
		})
	})
	lb.throttler = limiter

	got, err := lb.DescribeLoadBalancer(sdkTestRegion, sdkTestLB, "different-name", constant.ProtocolLayerTransport)
	if err != nil {
		t.Fatal(err)
	}
	if limiter.accepts != 1 {
		t.Fatalf("GetLoadBalancerAttribute accepts = %d, want 1", limiter.accepts)
	}
	if got.LbID != sdkTestLB || got.Region != sdkTestRegion || got.Name != "tcp" ||
		got.VPCID != "vpc-b" || got.DNSName != "nlb.example.invalid" ||
		got.Type != "INTERNAL" || !reflect.DeepEqual(got.IPs, []string{"10.1.0.1", "2001:db8::3"}) {
		t.Fatalf("unexpected intranet NLB result: %+v", got)
	}
}

func TestDescribeLBPermissionErr(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		writeJSON(t, w, map[string]string{"Code": "Forbidden.RAM", "Message": "permission denied"})
	})

	_, err := lb.DescribeLoadBalancer("cn-hangzhou", "nlb-test", "", constant.ProtocolLayerTransport)
	if err == nil || errors.Is(err, cloud.ErrLoadbalancerNotFound) || !strings.Contains(err.Error(), "Forbidden.RAM") {
		t.Fatalf("error = %v, want preserved permission error", err)
	}
}

// TestDescribeNLBByName checks exact names and ambiguity across pages.
func TestDescribeNLBByName(t *testing.T) {
	for _, test := range []struct {
		name       string
		firstPage  string
		secondPage string
		wantErr    string
	}{
		{name: "exact on second page", firstPage: "tcp-other", secondPage: "tcp"},
		{name: "no match", firstPage: "tcp-other", secondPage: "TCP", wantErr: "not found"},
		{name: "duplicate exact match", firstPage: "tcp", secondPage: "tcp", wantErr: "use a load balancer ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				values := parseRequest(t, r)
				if values.Get("Action") == "GetLoadBalancerAttribute" {
					expectParams(t, "get", values, map[string]string{"LoadBalancerId": sdkTestLB})
					writeJSON(t, w, nlbReply{"AddressType": "Intranet", "VpcId": "vpc-test", "LoadBalancerName": "tcp"})
					return
				}
				expectParams(t, "list", values, map[string]string{
					"Action": "ListLoadBalancers", "RegionId": sdkTestRegion, "LoadBalancerNames.1": "tcp",
				})
				name, next, id := test.firstPage, "next", "nlb-other"
				if values.Get("NextToken") == "next" {
					name, next, id = test.secondPage, "", sdkTestLB
				}
				writeJSON(t, w, nlbReply{"NextToken": next, "LoadBalancers": []nlbReply{{
					"LoadBalancerName": name, "LoadBalancerId": id,
				}}})
			})
			result, err := lb.DescribeLoadBalancer(sdkTestRegion, "", "tcp", constant.ProtocolLayerTransport)
			assertNLBNameResult(t, result, err, calls, test.wantErr)
		})
	}
}

func assertNLBNameResult(t *testing.T, result *cloud.LoadBalanceObject, err error, calls int, wantErr string) {
	t.Helper()
	if wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), wantErr) || calls != 2 {
			t.Fatalf("lookup = %v, %v in %d calls, want %q after both pages", result, err, calls, wantErr)
		}
		return
	}
	if err != nil || result.LbID != sdkTestLB || calls != 3 {
		t.Fatalf("lookup = %v, %v in %d calls, want %s after both pages", result, err, calls, sdkTestLB)
	}
}

// TestAliyunThrottlerConfig uses the configured rate and bucket size.
func TestAliyunThrottlerConfig(t *testing.T) {
	t.Setenv(envNameAliyunRateLimitQPS, "7")
	t.Setenv(envNameAliyunRateLimitBucketSize, "3")
	lb, err := newAliyun("id", "secret", nil, sdkTestRegion)
	if err != nil {
		t.Fatal(err)
	}
	if qps, burst := lb.throttler.QPS(), lb.throttler.Burst(); qps != 7 || burst != 3 {
		t.Fatalf("limiter QPS/burst = %d/%d, want 7/3", qps, burst)
	}
}

// TestAliyunSDKTimeouts checks the SDK transport settings for regional clients.
func TestAliyunSDKTimeouts(t *testing.T) {
	lb, err := newAliyun("id", "secret", nil, sdkTestRegion)
	if err != nil {
		t.Fatalf("newAliyun() error = %v", err)
	}
	cfg, err := lb.nlbClient("cn-beijing")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnectTimeout == nil || *cfg.ConnectTimeout != 10000 {
		t.Fatalf("ConnectTimeout = %v, want 10000", cfg.ConnectTimeout)
	}
	if cfg.ReadTimeout == nil || *cfg.ReadTimeout != 30000 {
		t.Fatalf("ReadTimeout = %v, want 30000", cfg.ReadTimeout)
	}
}

func TestCachedNLBDeleteWaitTimeout(t *testing.T) {
	listener := testBaseListener(sdkTestLB, constant.ProtocolTCP, 80)
	listener.UID = sdkTestUID
	listing := nlbReply{"Listeners": []nlbReply{
		listenerReply("lsn-1", sdkTestUID, constant.ProtocolTCP, "sg-1", aliyunDeleting),
	}}
	var polls, lookups, removals int
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch action := parseRequest(t, r).Get("Action"); action {
		case "ListListeners":
			polls++
			writeJSON(t, w, listing)
		case "GetLoadBalancerAttribute":
			lookups++
			w.WriteHeader(http.StatusNotFound)
			writeJSON(t, w, nlbReply{"Code": nlbCodeLoadBalancerNotFound, "Message": "missing"})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
	cache := gocache.New(gocache.NoExpiration, 0)
	cache.SetDefault(cloud.LBCacheKey(constant.CloudAliyun, lb, listener.Namespace, sdkTestRegion, sdkTestLB), &cloud.LoadBalanceObject{LbID: sdkTestLB, Region: sdkTestRegion})
	err := ListenerDeleter(lb, cache, nil)(listener.Namespace, sdkTestRegion, sdkTestLB, func() error {
		removals++
		return lb.DeleteListener(sdkTestRegion, listener)
	})

	require.Equal(t, 1, removals)
	require.Equal(t, listenerTaskAttempts, polls)
	require.Zero(t, lookups)
	require.ErrorIs(t, err, errWaitTimeout)
	require.EqualError(t, err, fmt.Sprintf(
		"timed out waiting to delete Aliyun NLB listener default/test-lsn after %d attempts: DeleteListener lsn-1 is Deleting",
		listenerTaskAttempts))
	require.False(t, isPending(err))
}

func newAliyunTestClient(t *testing.T, handler http.HandlerFunc) *aliyun {
	t.Helper()
	result, err := NewAliyunWithSecret(map[string][]byte{
		EnvNameAliyunAccessKeyID:     []byte("test-id"),
		EnvNameAliyunAccessKeySecret: []byte("test-secret"),
	}, nil, sdkTestRegion)
	if err != nil {
		t.Fatalf("NewAliyunWithSecret() error = %v", err)
	}
	client := result.(*aliyun)
	client.throttler = throttle.NewMockRateLimiter()
	client.pollInterval = 0
	client.testEndpoint = "aliyun.test"
	client.testHTTPClient = localHTTPClient{handler: handler}
	return client
}

func parseRequest(t *testing.T, r *http.Request) url.Values {
	t.Helper()
	values := r.URL.Query()
	for key, headerValues := range r.Header {
		if strings.EqualFold(key, "x-acs-action") && len(headerValues) != 0 {
			values.Set("Action", headerValues[0])
			break
		}
	}
	if r.Body != nil {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		body, err := url.ParseQuery(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		for key, valuesInBody := range body {
			values[key] = append(values[key], valuesInBody...)
		}
	}
	return values
}

func writeJSON(t *testing.T, w http.ResponseWriter, body interface{}) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
}

type localHTTPClient struct {
	handler http.Handler
}

func (c localHTTPClient) Call(request *http.Request, _ *http.Transport) (*http.Response, error) {
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, request)
	return response.Result(), nil
}

type aliyunCountingLimiter struct {
	throttle.RateLimiter
	accepts int
}

func (l *aliyunCountingLimiter) Accept() { l.accepts++ }

// TestDescribeALBByName verifies that L7 discovery uses the regional ALB endpoint.
func TestDescribeALBByName(t *testing.T) {
	actions := []string{}
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		params := parseRequest(t, r)
		action := params.Get("Action")
		actions = append(actions, action)
		if action == "ListLoadBalancers" {
			expectParams(t, action, params, map[string]string{"LoadBalancerNames.1": "web"})
			writeJSON(t, w, nlbReply{"LoadBalancers": []nlbReply{{"LoadBalancerId": "alb-test", "LoadBalancerName": "web"}}})
			return
		}
		expectParams(t, action, params, map[string]string{"LoadBalancerId": "alb-test"})
		writeJSON(t, w, nlbReply{
			"LoadBalancerId": "alb-test", "AddressType": "Intranet", "VpcId": "vpc-test", "LoadBalancerName": "web",
			"DNSName": "web.example.invalid", "ZoneMappings": []nlbReply{{"LoadBalancerAddresses": []nlbReply{{
				"Address": "192.0.2.7", "IntranetAddress": "10.0.0.7",
			}}}},
		})
	})
	got, err := lb.DescribeLoadBalancer(sdkTestRegion, "", "web", constant.ProtocolLayerApplication)
	if err != nil || got.LbID != "alb-test" || got.VPCID != "vpc-test" || !reflect.DeepEqual(got.IPs, []string{"10.0.0.7"}) {
		t.Fatalf("DescribeLoadBalancer() = %+v, %v", got, err)
	}
	if !reflect.DeepEqual(actions, []string{"ListLoadBalancers", "GetLoadBalancerAttribute"}) {
		t.Fatalf("ALB calls = %v", actions)
	}
}

// TestALBListenerWrites checks creation with an empty default group's ID and certificate rotation after readback.
func TestALBListenerWrites(t *testing.T) {
	for _, tc := range []struct {
		name, cert, cloudCert string
		wantAction            string
	}{
		{name: "HTTP", wantAction: "CreateListener"},
		{name: "existing HTTP", cloudCert: "unused"},
		{name: "HTTPS", cert: "cert-new", wantAction: "CreateListener"},
		{name: "rotate certificate", cert: "cert-new", cloudCert: "cert-old", wantAction: "UpdateListenerAttribute"},
		{name: "already converged", cert: "cert-new", cloudCert: "cert-new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := ""
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				switch action := p.Get("Action"); action {
				case "GetListenerAttribute":
					if tc.cert == "" {
						t.Fatal("HTTP listener does not need a certificate read")
					}
					writeJSON(t, w, nlbReply{"Certificates": []nlbReply{{"CertificateId": tc.cloudCert}}})
				case "CreateListener", "UpdateListenerAttribute":
					writer = action
					if action == "CreateListener" {
						expectParams(t, action, p, map[string]string{
							"LoadBalancerId": "alb-test", "ListenerPort": "8443",
							"DefaultActions.1.ForwardGroupConfig.ServerGroupTuples.1.ServerGroupId": "sgp-default",
							"Tag.1.Value": "owner",
						})
					} else {
						rejectParams(t, action, p, "DefaultActions.")
					}
					if tc.cert != "" {
						expectParams(t, action, p, map[string]string{"Certificates.1.CertificateId": tc.cert})
					}
					writeJSON(t, w, nlbReply{"ListenerId": "lsn-test"})
				default:
					t.Errorf("unexpected action %q", action)
				}
			})
			assertALBListenerWrite(t, lb, tc.cert, tc.cloudCert, tc.wantAction == "")
			if writer != tc.wantAction {
				t.Fatalf("write %q, want %q", writer, tc.wantAction)
			}
		})
	}
}

func assertALBListenerWrite(t *testing.T, lb *aliyun, cert, cloudCert string, ready bool) {
	t.Helper()
	l := &networkextensionv1.Listener{
		ObjectMeta: metav1.ObjectMeta{Name: "test", UID: "owner"},
		Spec:       networkextensionv1.ListenerSpec{LoadbalancerID: "alb-test", Port: 8443, Protocol: constant.ProtocolHTTP},
	}
	var current *albListener
	if cert != "" {
		l.Spec.Protocol = constant.ProtocolHTTPS
		l.Spec.Certificate = &networkextensionv1.IngressListenerCertificate{CertID: cert}
	}
	if cloudCert != "" {
		current = &albListener{
			ListenerId: dara.String("lsn-test"), ListenerProtocol: dara.String(l.Spec.Protocol),
			ListenerStatus: dara.String(aliyunRunning),
		}
	}
	id, err := lb.ensureALBListener(sdkTestRegion, l, normalizeALBEnsure(l), current, "sgp-default")
	if ready {
		if err != nil || id != "lsn-test" {
			t.Fatalf("ready id = %q, err = %v", id, err)
		}
		return
	}
	assertALBPending(t, err)
}

func albTestForward(group string) nlbReply {
	return nlbReply{"Type": "ForwardGroup", "ForwardGroupConfig": nlbReply{
		"ServerGroupTuples": []nlbReply{{"ServerGroupId": group}},
	}}
}

func assertALBPending(t *testing.T, err error) {
	t.Helper()
	if !isPending(err) {
		t.Fatalf("expected pending readback, got %v", err)
	}
}

// TestALBEnsureWaits checks that a single ensure call observes the new listener running.
func TestALBEnsureWaits(t *testing.T) {
	l := testBaseListener("alb-test", constant.ProtocolHTTP, 80)
	l.UID = "owner"
	l.Spec.TargetGroup = nil
	groups := nlbStep{action: "ListServerGroups", reply: nlbReply{"ServerGroups": []nlbReply{{
		"ServerGroupId": "sgp-default", "ServerGroupStatus": aliyunAvailable,
		"ServerGroupName": serverGroupName("owner", "default", constant.ProtocolHTTP), "Tags": albTestTags("owner"),
	}}}}
	members := nlbStep{action: "ListServerGroupServers", reply: nlbReply{"Servers": []nlbReply{}}}
	listeners := func(status string) nlbStep {
		return nlbStep{action: "ListListeners", reply: nlbReply{"Listeners": []nlbReply{{
			"ListenerId": "lsn-test", "ListenerPort": 80, "ListenerStatus": status,
			"ListenerProtocol": "HTTP", "Tags": albTestTags("owner"),
		}}}}
	}
	steps := []nlbStep{
		{action: "ListListeners", reply: nlbReply{}}, groups, members,
		{action: "CreateListener", reply: nlbReply{"ListenerId": "lsn-test"}, params: map[string]string{
			"LoadBalancerId": "alb-test", "Tag.1.Value": "owner",
			"DefaultActions.1.ForwardGroupConfig.ServerGroupTuples.1.ServerGroupId": "sgp-default",
		}},
		listeners("Provisioning"), groups, members,
		listeners(aliyunRunning), groups, members,
		{action: "ListRules", reply: nlbReply{}},
	}
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		require.NotEmpty(t, steps, p.Get("Action"))
		step := steps[0]
		steps = steps[1:]
		require.Equal(t, step.action, p.Get("Action"))
		expectParams(t, step.action, p, step.params)
		writeJSON(t, w, step.reply)
	})
	id, err := lb.EnsureListener(sdkTestRegion, l)
	require.NoError(t, err)
	require.Equal(t, "lsn-test", id)
	require.Empty(t, steps)
}

// TestALBAdvancesIndependentGroups exercises a pass with creation and membership pending.
func TestALBAdvancesIndependentGroups(t *testing.T) {
	l := testBaseListener("alb-test", constant.ProtocolHTTP, 80)
	l.UID = "owner"
	want := albEnsureWant{Groups: []albGroupWant{{Scope: "starting", Protocol: constant.ProtocolHTTP}}}
	groups := []nlbReply{{
		"ServerGroupId": "sgp-starting", "ServerGroupStatus": "Creating", "Tags": albTestTags("owner"),
		"ServerGroupName": serverGroupName("owner", "starting", constant.ProtocolHTTP),
	}}
	for _, scope := range []string{"first", "second"} {
		want.Groups = append(want.Groups, albGroupWant{Scope: scope, Protocol: constant.ProtocolHTTP,
			Backends: []networkextensionv1.ListenerBackend{{IP: "192.0.2.10", Port: 8080, Weight: 10}}})
		groups = append(groups, nlbReply{
			"ServerGroupId": "sgp-" + scope, "ServerGroupStatus": aliyunAvailable, "Tags": albTestTags("owner"),
			"ServerGroupName": serverGroupName("owner", scope, constant.ProtocolHTTP), "VpcId": "vpc-target",
		})
	}
	want.Groups = append(want.Groups, albGroupWant{Scope: "missing", Protocol: constant.ProtocolHTTP})
	steps := []nlbStep{
		{action: "ListListeners", reply: nlbReply{}},
		{action: "ListServerGroups", reply: nlbReply{"ServerGroups": groups}},
		{action: "DescribeVpcs", reply: nlbReply{"Vpcs": nlbReply{"Vpc": []nlbReply{{
			"VpcId": "vpc-target", "CidrBlock": "192.0.2.0/24",
		}}}}},
		{action: "ListServerGroupServers", reply: nlbReply{}, params: map[string]string{"ServerGroupId": "sgp-first"}},
		{action: nlbActionAddServers, reply: nlbReply{}, params: map[string]string{"ServerGroupId": "sgp-first"}},
		{action: "ListServerGroupServers", reply: nlbReply{}, params: map[string]string{"ServerGroupId": "sgp-second"}},
		{action: nlbActionAddServers, reply: nlbReply{}, params: map[string]string{"ServerGroupId": "sgp-second"}},
		{action: "GetLoadBalancerAttribute", reply: nlbReply{"VpcId": "vpc-target", "AddressType": "Intranet"}},
		{action: nlbActionCreateServerGroup, reply: nlbReply{}, params: map[string]string{
			"ServerGroupName": serverGroupName("owner", "missing", constant.ProtocolHTTP),
		}},
	}
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		require.NotEmpty(t, steps, p.Get("Action"))
		step := steps[0]
		steps = steps[1:]
		require.Equal(t, step.action, p.Get("Action"))
		expectParams(t, step.action, p, step.params)
		writeJSON(t, w, step.reply)
	})
	id, err := lb.ensureALB(sdkTestRegion, l, want)
	assertALBPending(t, err)
	require.Empty(t, id)
	require.Empty(t, steps)
}

// TestALBRouteSwitch checks that existing priority stays stable while new routes use a free priority.
func TestALBRouteSwitch(t *testing.T) {
	for _, tc := range []struct {
		name, ruleGroup, action string
	}{
		{name: "stable", ruleGroup: "sgp-new"},
		{name: "switch existing target", ruleGroup: "sgp-old", action: "UpdateRuleAttribute"},
		{name: "new route uses gap", action: "CreateRule"},
		{name: "delete stale route", ruleGroup: "sgp-old", action: "DeleteRule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wrote string
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				action := p.Get("Action")
				if action == "ListRules" {
					expectParams(t, action, p, map[string]string{"ListenerIds.1": "lsn-test", "Direction": "Request"})
					writeJSON(t, w, nlbReply{"Rules": albTestRules(tc.ruleGroup)})
					return
				}
				wrote = action
				assertALBRuleWrite(t, action, p)
				writeJSON(t, w, nlbReply{"RuleId": "rule-7"})
			})
			want := []albRouteWant{{Key: albRouteKey{Path: "/sibling"}, Group: 0}}
			if tc.action != "DeleteRule" {
				want = append(want, albRouteWant{Key: albRouteKey{Host: "web.example.invalid", Path: "/games"}, Group: 1})
			}
			err := lb.syncALBRules(sdkTestRegion, "test", "lsn-test", "owner", want, []string{"sgp-sibling", "sgp-new"})
			if tc.action == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertALBPending(t, err)
			}
			if wrote != tc.action {
				t.Fatalf("wrote %q, want %q", wrote, tc.action)
			}
		})
	}
}

// TestALBRejectsForeignRoute checks that a rule owned by another Listener is left untouched.
func TestALBRejectsForeignRoute(t *testing.T) {
	rules := albTestRules("sgp-old")
	rules[2]["Tags"] = albTestTags("other")
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "ListRules", parseRequest(t, r).Get("Action"))
		writeJSON(t, w, nlbReply{"Rules": rules})
	})
	want := []albRouteWant{{Key: albRouteKey{Host: "web.example.invalid", Path: "/games"}}}
	err := lb.syncALBRules(sdkTestRegion, "test", "lsn-test", "owner", want, []string{"sgp-new"})
	require.ErrorContains(t, err, "an unmanaged ALB rule already uses")
}

func assertALBRuleWrite(t *testing.T, action string, p url.Values) {
	t.Helper()
	if p.Get("ClientToken") == "" {
		t.Errorf("%s did not send a ClientToken", action)
	}
	if action == "DeleteRule" {
		expectParams(t, action, p, map[string]string{"RuleId": "rule-7"})
	} else {
		expectParams(t, action, p, map[string]string{
			"RuleActions.1.ForwardGroupConfig.ServerGroupTuples.1.ServerGroupId": "sgp-new",
		})
	}
	if action == "CreateRule" {
		expectParams(t, action, p, map[string]string{
			"Priority": "2", "RuleConditions.1.HostConfig.Values.1": "web.example.invalid",
			"RuleConditions.2.PathConfig.Values.1": "/games",
			"Tag.1.Key":                            nlbTagKeyListenerUID, "Tag.1.Value": "owner",
		})
	}
	if action == "UpdateRuleAttribute" {
		expectParams(t, action, p, map[string]string{"RuleId": "rule-7"})
		if p.Has("Priority") {
			t.Error("updating a group must retain the rule priority")
		}
	}
}

func albTestRules(group string) []nlbReply {
	rules := []nlbReply{{"ListenerId": "lsn-test", "Priority": 4, "RuleId": "sibling", "RuleStatus": aliyunAvailable,
		"RuleActions":    []nlbReply{albTestForward("sgp-sibling")},
		"RuleConditions": []nlbReply{{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/sibling"}}}},
		"Tags":           albTestTags("owner"),
	}, {
		"ListenerId": "lsn-test", "Priority": 1, "RuleId": "foreign", "RuleStatus": aliyunAvailable,
		"RuleConditions": []nlbReply{{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/foreign"}}}},
	}}
	if group == "" {
		return rules
	}
	return append(rules, nlbReply{
		"ListenerId": "lsn-test", "Priority": 7, "RuleId": "rule-7", "RuleStatus": aliyunAvailable,
		"RuleActions": []nlbReply{albTestForward(group)},
		"Tags":        albTestTags("owner"),
		"RuleConditions": []nlbReply{
			{"Type": "Host", "HostConfig": nlbReply{"Values": []string{"web.example.invalid"}}},
			{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/games"}}},
		},
	})
}

// TestALBGroupRequiredConfig verifies the two explicit disabled settings required by CreateServerGroup.
func TestALBGroupRequiredConfig(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		params := parseRequest(t, r)
		switch action := params.Get("Action"); action {
		case "GetLoadBalancerAttribute":
			writeJSON(t, w, nlbReply{"AddressType": "Intranet", "VpcId": "vpc-test"})
		case "CreateServerGroup":
			expectParams(t, action, params, map[string]string{
				"ServerGroupName": "bcs-test", "VpcId": "vpc-test", "ServerGroupType": "Ip",
				"Protocol": "HTTP", "HealthCheckConfig.HealthCheckEnabled": "false",
				"StickySessionConfig.StickySessionEnabled": "false", "Tag.1.Value": "owner",
			})
			writeJSON(t, w, nlbReply{"ServerGroupId": "sgp-test"})
		default:
			t.Errorf("unexpected action %q", action)
		}
	})
	assertALBPending(t, lb.createALBGroup(sdkTestRegion, "alb-test", "owner", "test", "bcs-test", constant.ProtocolHTTP))
}

// TestALBMemberWeightReadback checks that a local member is added, updated, and then left unchanged.
func TestALBMemberWeightReadback(t *testing.T) {
	const groupID = "sgp-test"
	const ip = "192.0.2.10"
	prefixes := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	var readWeight, wantWeight int
	var actions []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		params := parseRequest(t, r)
		action := params.Get("Action")
		actions = append(actions, action)
		expectParams(t, action, params, map[string]string{"ServerGroupId": groupID})
		switch action {
		case "ListServerGroupServers":
			servers := []nlbReply{}
			if readWeight != 0 {
				servers = append(servers, nlbReply{
					"ServerIp": ip, "Port": 8080, "Weight": readWeight, "Status": aliyunAvailable, "RemoteIpEnabled": false,
				})
			}
			writeJSON(t, w, nlbReply{"Servers": servers})
		case nlbActionAddServers, nlbActionUpdateServers:
			expectParams(t, action, params, map[string]string{
				"Servers.1.ServerType": "Ip", "Servers.1.ServerId": ip, "Servers.1.ServerIp": ip,
				"Servers.1.Port": "8080", "Servers.1.Weight": strconv.Itoa(wantWeight),
			})
			rejectParams(t, action, params, "Servers.2.")
			if action == nlbActionAddServers {
				expectParams(t, action, params, map[string]string{"Servers.1.RemoteIpEnabled": "false"})
			}
			writeJSON(t, w, nlbReply{})
		default:
			t.Fatalf("unexpected action %q", action)
		}
	})
	for _, tc := range []struct {
		name                   string
		readWeight, wantWeight int
		writeAction            string
	}{
		{name: "add absent member", wantWeight: 10, writeAction: nlbActionAddServers},
		{name: "update old weight", readWeight: 10, wantWeight: 60, writeAction: nlbActionUpdateServers},
		{name: "matching weight", readWeight: 60, wantWeight: 60},
	} {
		readWeight, wantWeight = tc.readWeight, tc.wantWeight
		actions = nil
		want := []networkextensionv1.ListenerBackend{{IP: ip, Port: 8080, Weight: tc.wantWeight}}
		err := lb.syncALBMembers(sdkTestRegion, "test", groupID, want, prefixes)
		wantActions := []string{"ListServerGroupServers"}
		if tc.writeAction != "" {
			wantActions = append(wantActions, tc.writeAction)
			assertALBPending(t, err)
		} else if err != nil {
			t.Fatalf("%s: got %v", tc.name, err)
		}
		if !reflect.DeepEqual(actions, wantActions) {
			t.Fatalf("%s: actions = %v, want %v", tc.name, actions, wantActions)
		}
	}
}

// TestALBDeleteReadback checks that one delete call confirms listener and group removal.
func TestALBDeleteReadback(t *testing.T) {
	listenerGone := false
	groupsGone := false
	var writes []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListListeners":
			listeners := []nlbReply{{"ListenerId": "foreign", "Tags": albTestTags("other")}}
			if !listenerGone {
				listeners = append(listeners, nlbReply{"ListenerId": "lsn-owned", "Tags": albTestTags("owner")})
			}
			writeJSON(t, w, nlbReply{"Listeners": listeners})
		case "DeleteListener":
			writes = append(writes, action)
			expectParams(t, action, p, map[string]string{"ListenerId": "lsn-owned"})
			writeJSON(t, w, nlbReply{})
			listenerGone = true
		case "ListServerGroups":
			if !listenerGone {
				t.Error("groups cannot be inspected for cleanup until listener deletion is read back")
			}
			groups := []nlbReply{{"ServerGroupId": "sgp-other", "Tags": albTestTags("other")}}
			if !groupsGone {
				groups = append(groups, nlbReply{"ServerGroupId": "sgp-owned", "Tags": albTestTags("owner")})
			}
			writeJSON(t, w, nlbReply{"ServerGroups": groups})
		case "DeleteServerGroup":
			writes = append(writes, action)
			expectParams(t, action, p, map[string]string{"ServerGroupId": "sgp-owned"})
			writeJSON(t, w, nlbReply{})
			groupsGone = true
		default:
			t.Errorf("unexpected action %q", action)
		}
	})
	l := &networkextensionv1.Listener{
		ObjectMeta: metav1.ObjectMeta{Name: "test", UID: "owner"},
		Spec:       networkextensionv1.ListenerSpec{LoadbalancerID: "alb-test"},
	}
	if err := lb.DeleteListener(sdkTestRegion, l); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(writes, []string{"DeleteListener", "DeleteServerGroup"}) {
		t.Fatalf("deleted resources = %v", writes)
	}
}

func albTestTags(uid string) []nlbReply {
	return []nlbReply{{"Key": nlbTagKeyListenerUID, "Value": uid}}
}

// TestALBDeletesIndependentGroups keeps removing groups while other deletes converge.
func TestALBDeletesIndependentGroups(t *testing.T) {
	var deleted []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		expectParams(t, "delete group", p, map[string]string{"Action": "DeleteServerGroup"})
		deleted = append(deleted, p.Get("ServerGroupId"))
		writeJSON(t, w, nlbReply{})
	})
	groups := []*albGroup{
		{ServerGroupId: dara.String("sgp-deleting"), ServerGroupStatus: dara.String(aliyunDeleting)},
		{ServerGroupId: dara.String("sgp-first")},
		{ServerGroupId: dara.String("sgp-second")},
	}
	assertALBPending(t, lb.removeALBGroups(sdkTestRegion, "owner", groups, nil))
	if !reflect.DeepEqual(deleted, []string{"sgp-first", "sgp-second"}) {
		t.Fatalf("deleted groups = %v", deleted)
	}
}

// TestALBRulePriorityConflict retries against a fresh priority snapshot.
func TestALBRulePriorityConflict(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		expectParams(t, "create rule", p, map[string]string{"Action": "CreateRule"})
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(t, w, nlbReply{"Code": "Conflict.Priority"})
	})
	err := lb.createALBRule(sdkTestRegion, "test", "lsn-test", "owner", "sgp-test", albRouteKey{Path: "/test"}, 1)
	assertALBPending(t, err)
}

// TestNLBDeletesIndependentGroups retries busy groups while removing other retired groups.
func TestNLBDeletesIndependentGroups(t *testing.T) {
	for _, code := range []string{"ResourceInUse.ServerGroup", "Conflict.Lock"} {
		t.Run(code, func(t *testing.T) {
			var deleted []string
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				expectParams(t, "delete group", p, map[string]string{"Action": "DeleteServerGroup"})
				id := p.Get("ServerGroupId")
				deleted = append(deleted, id)
				if id == "sgp-busy" {
					w.WriteHeader(http.StatusBadRequest)
					writeJSON(t, w, nlbReply{"Code": code})
					return
				}
				writeJSON(t, w, nlbReply{})
			})
			groups := []*nlbServerGroup{{ID: "sgp-busy"}, {ID: "sgp-next"}}
			assertALBPending(t, lb.removeNLBGroups(sdkTestRegion, "owner", groups, nil, nil))
			if !reflect.DeepEqual(deleted, []string{"sgp-busy", "sgp-next"}) {
				t.Fatalf("deleted groups = %v", deleted)
			}
		})
	}
}

// TestALBRouteCleanupReadback keeps the default group while deleting an unreferenced route group.
func TestALBRouteCleanupReadback(t *testing.T) {
	var round int
	var writes []string
	l := &networkextensionv1.Listener{ObjectMeta: metav1.ObjectMeta{Name: "test", UID: "owner"},
		Spec: networkextensionv1.ListenerSpec{LoadbalancerID: "alb-test", Protocol: constant.ProtocolHTTP, Port: 80}}
	lb := albRouteCleanupClient(t, &round, &writes)
	for i, want := range [][]string{{"DeleteRule"}, {"DeleteServerGroup"}, nil} {
		round = i
		writes = nil
		id, err := lb.ensureListenerTask(sdkTestRegion, l).run()
		if want != nil {
			assertALBPending(t, err)
		} else if err != nil || id != "lsn-test" {
			t.Fatalf("final readback id=%q err=%v", id, err)
		}
		if !reflect.DeepEqual(writes, want) {
			t.Fatalf("writes = %v, want %v", writes, want)
		}
	}
}

func albRouteCleanupClient(t *testing.T, round *int, writes *[]string) *aliyun {
	t.Helper()
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		reply := nlbReply{}
		switch action := p.Get("Action"); action {
		case "ListListeners":
			reply = nlbReply{"Listeners": []nlbReply{{"ListenerId": "lsn-test", "ListenerPort": 80,
				"ListenerStatus": aliyunRunning, "ListenerProtocol": "HTTP", "Tags": albTestTags("owner")}}}
		case "ListServerGroups":
			groups := []nlbReply{{"ServerGroupId": "sgp-default", "ServerGroupStatus": aliyunAvailable,
				"ServerGroupName": serverGroupName("owner", "default", constant.ProtocolHTTP), "Tags": albTestTags("owner")}}
			if *round < 2 {
				groups = append(groups, nlbReply{"ServerGroupId": "sgp-stale", "Tags": albTestTags("owner")})
			}
			reply = nlbReply{"ServerGroups": groups}
		case "ListServerGroupServers":
			expectParams(t, action, p, map[string]string{"ServerGroupId": "sgp-default"})
		case "ListRules":
			if *round == 0 {
				reply = nlbReply{"Rules": []nlbReply{{"RuleId": "rule-stale", "Priority": 1, "Tags": albTestTags("owner")}}}
			}
		case "DeleteRule":
			expectParams(t, action, p, map[string]string{"RuleId": "rule-stale"})
			*writes = append(*writes, action)
		case "DeleteServerGroup":
			expectParams(t, action, p, map[string]string{"ServerGroupId": "sgp-stale"})
			*writes = append(*writes, action)
		default:
			t.Fatalf("unexpected action %s", action)
		}
		writeJSON(t, w, reply)
	})
}

// TestALBMemberVPC checks that the target VPC's primary and secondary ranges are local.
func TestALBMemberVPC(t *testing.T) {
	for _, vpcCode := range []string{"", "Throttling", "Forbidden"} {
		t.Run("VPC-"+vpcCode, func(t *testing.T) { testALBMemberVPC(t, vpcCode) })
	}
}

func testALBMemberVPC(t *testing.T, vpcCode string) {
	t.Helper()
	wanted := []albGroupWant{{Protocol: constant.ProtocolHTTP, Backends: []networkextensionv1.ListenerBackend{
		{IP: "192.0.2.10", Port: 8080, Weight: 10},
		{IP: "198.51.100.10", Port: 8080, Weight: 10},
		{IP: "203.0.113.10", Port: 8080, Weight: 10},
	}}}
	groups := []*albGroup{{ServerGroupName: dara.String(serverGroupName("owner", "", constant.ProtocolHTTP)),
		ServerGroupStatus: dara.String(aliyunAvailable), ServerGroupId: dara.String("sgp-test"), VpcId: dara.String("vpc-target")}}
	var actions []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		action := p.Get("Action")
		actions = append(actions, action)
		switch action {
		case "DescribeVpcs":
			expectParams(t, action, p, map[string]string{"RegionId": sdkTestRegion, "VpcId": "vpc-target"})
			if vpcCode != "" {
				w.WriteHeader(http.StatusForbidden)
				writeJSON(t, w, nlbReply{"Code": vpcCode, "Message": "lookup failed"})
				return
			}
			writeJSON(t, w, nlbReply{"Vpcs": nlbReply{"Vpc": []nlbReply{
				{"VpcId": "vpc-target", "CidrBlock": "192.0.2.0/24",
					"SecondaryCidrBlocks": nlbReply{"SecondaryCidrBlock": []string{"198.51.100.0/24"}}},
			}}})
		case "ListServerGroupServers":
			writeJSON(t, w, nlbReply{})
		case nlbActionAddServers:
			for i, backend := range wanted[0].Backends {
				key := "Servers." + strconv.Itoa(i+1) + "."
				expectParams(t, action, p, map[string]string{key + "ServerIp": backend.IP,
					key + "RemoteIpEnabled": strconv.FormatBool(backend.IP == "203.0.113.10")})
			}
			writeJSON(t, w, nlbReply{})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
	want := []string{"DescribeVpcs"}
	if vpcCode == "" {
		want = append(want, "ListServerGroupServers", nlbActionAddServers, "ListServerGroupServers", nlbActionAddServers)
	} else {
		want = append(want, "DescribeVpcs")
	}
	for i := 0; i < 2; i++ {
		_, err := lb.ensureALBGroups(sdkTestRegion, "alb-test", "owner", "test", wanted, groups)
		if vpcCode == "Forbidden" {
			require.Equal(t, vpcCode, nlbErrorCode(err))
		} else {
			assertALBPending(t, err)
		}
	}
	require.Equal(t, want, actions)
}

// TestALBRemoteMemberReadback verifies change, failure and eventual state for the same IP and port.
func TestALBRemoteMemberReadback(t *testing.T) {
	const ip = "203.0.113.10"
	var state, write string
	lb := albRemoteChangeClient(t, &state, &write, ip)
	for _, tc := range []struct{ state, action, code string }{
		{"failed", nlbActionRemoveServers, "Forbidden"}, {"local", nlbActionRemoveServers, ""},
		{"removing", "", ""}, {"missing", nlbActionAddServers, ""}, {"remote", "", ""},
	} {
		state, write = tc.state, ""
		wanted := []networkextensionv1.ListenerBackend{{IP: ip, Port: 8080, Weight: 10}}
		err := lb.syncALBMembers(sdkTestRegion, "test", "sgp-test", wanted, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")})
		if write != tc.action {
			t.Fatalf("%s: wrote %q, want %q", state, write, tc.action)
		}
		switch {
		case tc.code != "":
			if err == nil || nlbErrorCode(err) != tc.code {
				t.Fatalf("%s: err=%v, want %s", state, err, tc.code)
			}
		case state == "remote":
			if err != nil {
				t.Fatal(err)
			}
		default:
			assertALBPending(t, err)
		}
	}
}

func albRemoteChangeClient(t *testing.T, state, write *string, ip string) *aliyun {
	t.Helper()
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListServerGroupServers":
			var servers []nlbReply
			if *state != "missing" {
				status := aliyunAvailable
				if *state == "removing" {
					status = aliyunDeleting
				}
				servers = append(servers, nlbReply{"ServerIp": ip, "Port": 8080, "Weight": 10,
					"Status": status, "RemoteIpEnabled": *state == "remote"})
			}
			writeJSON(t, w, nlbReply{"Servers": servers})
		case nlbActionRemoveServers, nlbActionAddServers:
			*write = action
			expectParams(t, action, p, map[string]string{"Servers.1.ServerId": ip, "Servers.1.Port": "8080"})
			if action == nlbActionAddServers {
				expectParams(t, action, p, map[string]string{"Servers.1.RemoteIpEnabled": "true"})
			}
			if *state == "failed" {
				w.WriteHeader(http.StatusForbidden)
				writeJSON(t, w, nlbReply{"Code": "Forbidden", "Message": "cannot remove member"})
				return
			}
			writeJSON(t, w, nlbReply{})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
}

// TestALBListenerDeleterLookup ensures an alb- target uses ALB during stale cache recheck.
func TestALBListenerDeleterLookup(t *testing.T) {
	const id = "alb-test"
	var lookups, removes int
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		lookups++
		p := parseRequest(t, r)
		expectParams(t, p.Get("Action"), p, map[string]string{"Action": "GetLoadBalancerAttribute", "LoadBalancerId": id})
		if p.Has("RegionId") {
			t.Error("ALB read used the NLB request's RegionId parameter")
		}
		w.WriteHeader(http.StatusNotFound)
		writeJSON(t, w, nlbReply{"Code": albLBNotFound})
	})
	cache := gocache.New(gocache.NoExpiration, 0)
	key := cloud.LBCacheKey(constant.CloudAliyun, lb, "default", sdkTestRegion, id)
	cache.SetDefault(key, &cloud.LoadBalanceObject{LbID: id, Region: sdkTestRegion})
	err := ListenerDeleter(lb, cache, nil)("default", sdkTestRegion, id, func() error {
		removes++
		if removes == 1 {
			return errors.New("readback failed")
		}
		return nil
	})
	if _, hit := cache.Get(key); err != nil || lookups != 1 || removes != 2 || hit {
		t.Fatalf("recheck err=%v lookups=%d removes=%d cached=%t", err, lookups, removes, hit)
	}
}
