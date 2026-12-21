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

	albsdk "github.com/alibabacloud-go/alb-20200616/v2/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/throttle"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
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
	if global.(*aliyun).requestBucket("ALB.ListListeners", "ALB", "ListListeners", false) ==
		namespaced.(*aliyun).requestBucket("ALB.ListListeners", "ALB", "ListListeners", false) {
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
	bucket := lb.requestBucket("ALB.ListListeners", "ALB", "ListListeners", false)
	if qps, burst := bucket.QPS(), bucket.Burst(); qps != 7 || burst != 3 {
		t.Fatalf("limiter QPS/burst = %d/%d, want 7/3", qps, burst)
	}
}

// TestAliyunActionBuckets checks independent product and action permits and their quotas.
func TestAliyunActionBuckets(t *testing.T) {
	t.Setenv(envNameAliyunRateLimitQPS, "100")
	t.Setenv(envNameAliyunRateLimitBucketSize, "100")
	lb, err := newAliyun("test-id", "test-secret", nil, sdkTestRegion)
	require.NoError(t, err)
	alb := lb.requestBucket("ALB.ListListeners", "ALB", "ListListeners", false)
	nlb := lb.requestBucket("NLB.ListListeners", "NLB", "ListListeners", false)
	create := lb.requestBucket("ALB.CreateListener", "ALB", "CreateListener", true)
	require.Same(t, alb, lb.requestBucket("ALB.ListListeners", "ALB", "ListListeners", false))
	require.NotSame(t, alb, nlb)
	require.NotSame(t, alb, create)
	require.Equal(t, [3]int64{33, 20, 3}, [3]int64{alb.QPS(), nlb.QPS(), create.QPS()})
}

// TestCASCertificateExpiry reads paginated certificate metadata and converts milliseconds.
func TestCASCertificateExpiry(t *testing.T) {
	var pages []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		expectParams(t, "read certificate metadata", p, map[string]string{"Action": "ListCertificates", "ShowSize": "50"})
		page := p.Get("CurrentPage")
		pages = append(pages, page)
		id := "unrelated-ap-southeast-1"
		if page == "2" {
			id = "cert-example-ap-southeast-1"
		}
		writeJSON(t, w, nlbReply{"ShowSize": 1, "TotalCount": 0, "CertificateList": []nlbReply{
			{"CertIdentifier": id, "CertificateId": 5123, "NotAfter": int64(1_749_580_567_000)},
		}})
	})
	lb.defaultRegion = "ap-southeast-1"
	got, err := lb.DescribeCertificateExpiry("default", []string{"cert-example-ap-southeast-1", "5123"})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "2"}, pages)
	require.Equal(t, map[string]int64{"cert-example-ap-southeast-1": 1_749_580_567, "5123": 1_749_580_567}, got)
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
				case "ListListenerCertificates":
					writeJSON(t, w, nlbReply{})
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

// TestALBAdvancesIndependentGroups covers creation, attribute updates and membership in one pass.
func TestALBAdvancesIndependentGroups(t *testing.T) {
	l := testBaseListener("alb-test", constant.ProtocolHTTP, 80)
	l.UID = "owner"
	want := albEnsureWant{Groups: []albGroupWant{
		{Scope: "starting", Protocol: constant.ProtocolHTTP},
		{Scope: "attribute", Protocol: constant.ProtocolHTTP, Scheduler: "Wrr",
			Backends: []networkextensionv1.ListenerBackend{{IP: "192.0.2.10", Port: 8080, Weight: 10}}},
	}}
	groups := []nlbReply{{
		"ServerGroupId": "sgp-starting", "ServerGroupStatus": "Creating", "Tags": albTestTags("owner"),
		"ServerGroupName": serverGroupName("owner", "starting", constant.ProtocolHTTP),
	}, {
		"ServerGroupId": "sgp-attribute", "ServerGroupStatus": aliyunAvailable, "Tags": albTestTags("owner"),
		"ServerGroupName": serverGroupName("owner", "attribute", constant.ProtocolHTTP),
		"VpcId":           "vpc-target", "Scheduler": "Wlc",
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
		{action: nlbActionUpdateGroup, reply: nlbReply{},
			params: map[string]string{"ServerGroupId": "sgp-attribute", "Scheduler": "Wrr"}},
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
					rules := albTestRules(tc.ruleGroup)
					rules[0]["Priority"] = 4
					rules = append(rules, nlbReply{
						"ListenerId": "lsn-test", "Priority": 1, "RuleId": "foreign", "RuleStatus": aliyunAvailable,
						"RuleConditions": []nlbReply{{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/foreign"}}}},
					})
					writeJSON(t, w, nlbReply{"Rules": rules})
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

// TestALBRuleOrder checks the order of rule writes across pending readbacks.
func TestALBRuleOrder(t *testing.T) {
	rules := albTestRules("sgp-old")
	deleting := albTestRules("sgp-old")
	deleting[1]["RuleStatus"] = aliyunDeleting
	replacement := func(status string) nlbReply {
		return nlbReply{
			"Priority": 2, "RuleId": "replacement", "RuleStatus": status, "Tags": albTestTags("owner"),
			"RuleActions":    []nlbReply{albTestForward("sgp-new")},
			"RuleConditions": []nlbReply{{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/replacement"}}}},
		}
	}
	steps := []nlbStep{
		{action: "ListRules", reply: nlbReply{"Rules": rules}},
		{action: "DeleteRule", params: map[string]string{"RuleId": "rule-7"}, reply: nlbReply{}},
		{action: "ListRules", reply: nlbReply{"Rules": deleting}},
		{action: "ListRules", reply: nlbReply{"Rules": rules[:1]}},
		{action: "CreateRule", params: map[string]string{
			"Priority": "2", "RuleConditions.1.PathConfig.Values.1": "/replacement",
		}, reply: nlbReply{}},
		{action: "ListRules", reply: nlbReply{"Rules": []nlbReply{rules[0], replacement("Provisioning")}}},
		{action: "ListRules", reply: nlbReply{"Rules": []nlbReply{rules[0], replacement(aliyunAvailable)}}},
		{action: "UpdateRulesAttribute", params: map[string]string{
			"Rules.1.RuleId": "sibling", "Rules.1.Priority": "8",
		}, reply: nlbReply{}},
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
	want := []albRouteWant{
		{Key: albRouteKey{Path: "/sibling"}, Priority: 8},
		{Key: albRouteKey{Path: "/replacement"}, Group: 1, Priority: 2},
	}
	for range 5 {
		err := lb.syncALBRules(sdkTestRegion, "test", "lsn-test", "owner", want, []string{"sgp-sibling", "sgp-new"})
		assertALBPending(t, err)
	}
	require.Empty(t, steps)
}

// TestALBRejectsForeignRoute checks for conflicts before any rule writes.
func TestALBRejectsForeignRoute(t *testing.T) {
	rules := albTestRules("sgp-old")
	rules[1]["Tags"] = albTestTags("other")
	for _, tc := range []struct {
		name string
		want albRouteWant
		err  string
	}{
		{"same route", albRouteWant{Key: albRouteKey{Host: "web.example.invalid", Path: "/games"}}, "an unmanaged ALB rule already uses"},
		{"same priority", albRouteWant{Key: albRouteKey{Path: "/new"}, Priority: 7}, "rule rule-7 occupies priority 7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "ListRules", parseRequest(t, r).Get("Action"))
				writeJSON(t, w, nlbReply{"Rules": rules})
			})
			err := lb.syncALBRules(sdkTestRegion, "test", "lsn-test", "owner", []albRouteWant{tc.want}, []string{"sgp-new"})
			require.ErrorContains(t, err, tc.err)
		})
	}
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
	rules := []nlbReply{{"ListenerId": "lsn-test", "Priority": 1, "RuleId": "sibling", "RuleStatus": aliyunAvailable, "Tags": albTestTags("owner"),
		"RuleActions":    []nlbReply{albTestForward("sgp-sibling")},
		"RuleConditions": []nlbReply{{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/sibling"}}}},
	}}
	if group == "" {
		return rules
	}
	return append(rules, nlbReply{
		"ListenerId": "lsn-test", "Priority": 7, "RuleId": "rule-7", "RuleStatus": aliyunAvailable, "Tags": albTestTags("owner"),
		"RuleActions": []nlbReply{albTestForward(group)},
		"RuleConditions": []nlbReply{
			{"Type": "Host", "HostConfig": nlbReply{"Values": []string{"web.example.invalid"}}},
			{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/games"}}},
		},
	})
}

// TestALBFindSharedPort covers the two listener identities allowed on one ALB port.
func TestALBFindSharedPort(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		expectParams(t, "list shared port", parseRequest(t, r), map[string]string{"Action": "ListListeners"})
		writeJSON(t, w, nlbReply{"Listeners": []nlbReply{
			{"ListenerId": "lsn-https", "ListenerPort": 443, "ListenerProtocol": "HTTPS", "Tags": albTestTags("https-owner")},
			{"ListenerId": "lsn-quic", "ListenerPort": 443, "ListenerProtocol": "QUIC", "Tags": albTestTags("quic-owner")},
		}})
	})
	l := testBaseListener("alb-test", "QUIC", 443)
	cur, err := lb.findALBListener(sdkTestRegion, l, "quic-owner")
	require.NoError(t, err)
	require.Equal(t, "lsn-quic", dara.StringValue(cur.ListenerId))
	_, err = lb.findALBListener(sdkTestRegion, l, "other-owner")
	require.ErrorContains(t, err, "occupied")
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
	assertALBPending(t, lb.createALBGroup(sdkTestRegion, "alb-test", "owner", "test", "bcs-test", albGroupWant{Protocol: constant.ProtocolHTTP}))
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
	err := lb.createALBRule(sdkTestRegion, "owner", "lsn-test", "owner", "sgp-test", albRouteKey{Path: "/test"}, 1)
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

// TestALBVPCCache keeps successful CIDR reads under the correct regional VPC key.
func TestALBVPCCache(t *testing.T) {
	var calls int
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		p := parseRequest(t, r)
		expectParams(t, "vpc network", p, map[string]string{"Action": "DescribeVpcs", "VpcId": "vpc-example"})
		writeJSON(t, w, nlbReply{"Vpcs": nlbReply{"Vpc": []nlbReply{{"CidrBlock": "192.0.2.0/24"}}}})
	})
	for _, region := range []string{"cn-hangzhou", "cn-hangzhou", "cn-beijing"} {
		cidrs, err := lb.albVPCCIDRs(region, "vpc-example")
		require.NoError(t, err)
		require.Equal(t, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, cidrs)
	}
	require.Equal(t, 2, calls)
}

// TestALBVPCClientReuse checks whether CIDR misses reuse SDK clients by region and identity.
func TestALBVPCClientReuse(t *testing.T) {
	first := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, nlbReply{"Vpcs": nlbReply{"Vpc": []nlbReply{{"CidrBlock": "192.0.2.0/24"}}}})
	}
	second := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, nlbReply{"Vpcs": nlbReply{"Vpc": []nlbReply{{"CidrBlock": "198.51.100.0/24"}}}})
	}
	lb := newAliyunTestClient(t, first)
	_, err := lb.albVPCCIDRs(sdkTestRegion, "vpc-first")
	require.NoError(t, err)
	lb.albVPCCIDRCache.Flush()
	// A newly built SDK client will pick up the replacement transport.
	lb.testHTTPClient = localHTTPClient{handler: http.HandlerFunc(second)}
	other := newAliyunTestClient(t, second)
	other.accessKeyID = "other-test-id"
	for _, tc := range []struct {
		name, region, vpc, want string
		client                  *aliyun
	}{
		{"cleared CIDR", sdkTestRegion, "vpc-first", "192.0.2.0/24", lb},
		{"different VPC", sdkTestRegion, "vpc-second", "192.0.2.0/24", lb},
		{"different region", "cn-beijing", "vpc-first", "198.51.100.0/24", lb},
		{"different identity", sdkTestRegion, "vpc-first", "198.51.100.0/24", other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cidrs, err := tc.client.albVPCCIDRs(tc.region, tc.vpc)
			require.NoError(t, err)
			require.Equal(t, []netip.Prefix{netip.MustParsePrefix(tc.want)}, cidrs)
		})
	}
}

// TestALBRemoteRanges validates the supported remote ranges after checking the local VPC.
func TestALBRemoteRanges(t *testing.T) {
	local := []netip.Prefix{netip.MustParsePrefix("2001:db8::/32")}
	for _, ip := range []string{"10.1.2.3", "100.64.2.3", "172.16.2.3", "192.168.2.3"} {
		flags, err := albRemoteFlags([]networkextensionv1.ListenerBackend{{IP: ip, Port: 80}}, local)
		require.NoError(t, err)
		require.True(t, flags[memberKey{ip, 80}])
	}
	_, err := albRemoteFlags([]networkextensionv1.ListenerBackend{{IP: "192.0.2.10", Port: 80}}, local)
	require.ErrorContains(t, err, "supported remote IP ranges")
	flags, err := albRemoteFlags([]networkextensionv1.ListenerBackend{{IP: "2001:db8::1", Port: 80}}, local)
	require.NoError(t, err)
	require.False(t, flags[memberKey{"2001:db8::1", 80}])
}

func testALBMemberVPC(t *testing.T, vpcCode string) {
	t.Helper()
	wanted := []albGroupWant{{Protocol: constant.ProtocolHTTP, Backends: []networkextensionv1.ListenerBackend{
		{IP: "192.0.2.10", Port: 8080, Weight: 10},
		{IP: "198.51.100.10", Port: 8080, Weight: 10},
		{IP: "100.64.0.10", Port: 8080, Weight: 10},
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
					key + "RemoteIpEnabled": strconv.FormatBool(backend.IP == "100.64.0.10")})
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
	const ip = "100.64.0.10"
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

// TestALBMutualTLSReadback covers create, update, rotation, and inactive retained CA bindings.
func TestALBMutualTLSReadback(t *testing.T) {
	for _, tc := range []struct {
		name, action, fromServer, fromCA, server, ca string
		fromEnabled, http2                           bool
	}{
		{name: "create mutual", action: nlbActionCreateListener, server: "server-1", ca: "ca-1"},
		{name: "enable mutual", action: nlbActionUpdateListener, fromServer: "server-1", server: "server-1", ca: "ca-1"},
		{name: "rotate pair", action: nlbActionUpdateListener, fromServer: "server-1", fromCA: "ca-1", fromEnabled: true,
			server: "server-2", ca: "ca-2"},
		{name: "stable pair", fromServer: "server-2", fromCA: "ca-2", fromEnabled: true, server: "server-2", ca: "ca-2"},
		{name: "disable mutual", action: nlbActionUpdateListener, fromServer: "server-2", fromCA: "ca-2", fromEnabled: true, server: "server-2"},
		{name: "stable disabled", fromServer: "server-2", fromCA: "ca-2", server: "server-2"},
		{name: "enable HTTP2 for RPC", action: nlbActionUpdateListener, fromServer: "server-2", server: "server-2", http2: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := testBaseListener("alb-test", constant.ProtocolHTTPS, 443)
			want := albEnsureWant{Protocol: constant.ProtocolHTTPS, CertID: tc.server, CAID: tc.ca, HTTP2: tc.http2}
			actual := nlbReply{"Certificates": []nlbReply{{"CertificateId": tc.fromServer}}, "CaEnabled": tc.fromEnabled}
			if tc.fromCA != "" {
				actual["CaCertificates"] = []nlbReply{{"CertificateId": tc.fromCA}}
			}
			lb := albTLSReadbackClient(t, tc.action, want, actual)
			var current *albListener
			if tc.fromServer != "" {
				current = &albListener{ListenerId: dara.String("lsn-test"), ListenerStatus: dara.String(aliyunRunning),
					ListenerProtocol: dara.String("HTTPS")}
			}
			id, err := lb.ensureALBListener(sdkTestRegion, l, want, current, "sg-default")
			if tc.action == "" {
				require.NoError(t, err)
				require.Equal(t, "lsn-test", id)
			} else {
				assertALBPending(t, err)
			}
		})
	}
}

func albTLSReadbackClient(t *testing.T, write string, want albEnsureWant, actual nlbReply) *aliyun {
	t.Helper()
	var writes []string
	t.Cleanup(func() { require.Equal(t, write, strings.Join(writes, ",")) })
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "GetListenerAttribute":
			writeJSON(t, w, actual)
		case "ListListenerCertificates":
			writeJSON(t, w, nlbReply{})
		case nlbActionCreateListener, nlbActionUpdateListener:
			writes = append(writes, action)
			assertALBTLSWrite(t, action, p, want, actual)
			writeJSON(t, w, nlbReply{"ListenerId": "lsn-test"})
		default:
			t.Fatalf("unexpected TLS action %s", action)
		}
	})
}

func assertALBTLSWrite(t *testing.T, action string, p url.Values, want albEnsureWant, actual nlbReply) {
	t.Helper()
	if action == nlbActionCreateListener || actual["Certificates"].([]nlbReply)[0]["CertificateId"] != want.CertID {
		expectParams(t, action, p, map[string]string{"Certificates.1.CertificateId": want.CertID})
	} else {
		rejectParams(t, action, p, "Certificates.")
	}
	if want.CAID != "" {
		expectParams(t, action, p, map[string]string{"CaCertificates.1.CertificateId": want.CAID, "CaEnabled": "true"})
	} else if actual["CaEnabled"] == true {
		expectParams(t, action, p, map[string]string{"CaEnabled": "false"})
		rejectParams(t, action, p, "CaCertificates.")
	}
	if want.HTTP2 {
		expectParams(t, action, p, map[string]string{"Http2Enabled": "true"})
	}
}

// TestALBSNIConsistentBindings checks both the attachment and cleanup batches with paged certificate readback.
func TestALBSNIConsistentBindings(t *testing.T) {
	tests := []struct {
		name, action, first, second, expected string
		current, desired                      int
	}{
		{"stable shared", "", "default-id", "default-id", "", 1, 1},
		{"associate first batch", "AssociateAdditionalCertificatesWithListener", "default-id", "default-id", "cert-00", 0, 23},
		{"associate remaining page", "AssociateAdditionalCertificatesWithListener", "default-id", "default-id", "cert-21", 21, 23},
		{"remove stale while keeping shared", "DissociateAdditionalCertificatesFromListener", "default-id", "default-id", "cert-01", 3, 1},
		{"restore single", "DissociateAdditionalCertificatesFromListener", "default-id", "default-id", "cert-00", 23, 0},
		{"promote existing additional", "DissociateAdditionalCertificatesFromListener", "default-id", "cert-00", "cert-00", 1, 0},
		{"rotate default", "UpdateListenerAttribute", "default-id", "server-new", "server-new", 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := albEnsureWant{Protocol: "HTTPS", CertID: tc.second}
			for n := range tc.desired {
				want.AdditionalCerts = append(want.AdditionalCerts, fmt.Sprintf("cert-%02d", n))
			}
			client := albSNITestClient(t, tc.first, tc.current, tc.action, tc.expected)
			id, err := client.syncALBListenerTLS(sdkTestRegion, "test", "lsn-test", want)
			if tc.action == "" {
				require.NoError(t, err)
				require.Equal(t, "lsn-test", id)
			} else {
				assertALBPending(t, err)
			}
		})
	}
}

func albSNITestClient(t *testing.T, defaultID string, count int, write, first string) *aliyun {
	t.Helper()
	var pages int
	var writes []string
	t.Cleanup(func() { require.Equal(t, write, strings.Join(writes, ",")); require.Equal(t, 2, pages) })
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "GetListenerAttribute":
			writeJSON(t, w, nlbReply{"Certificates": []nlbReply{{"CertificateId": defaultID}}})
		case "ListListenerCertificates":
			pages++
			expectParams(t, action, p, map[string]string{"ListenerId": "lsn-test", "CertificateType": "Server"})
			writeJSON(t, w, albSNITestPage(defaultID, count, p.Get("NextToken") != ""))
		case write:
			writes = append(writes, action)
			expectParams(t, action, p, map[string]string{"Certificates.1.CertificateId": first})
			require.NotEmpty(t, p.Get("ClientToken"))
			rejectParams(t, action, p, "Certificates.21.")
			if count == 23 && action == "DissociateAdditionalCertificatesFromListener" {
				expectParams(t, action, p, map[string]string{"Certificates.20.CertificateId": "cert-19"})
			}
			if count == 0 {
				expectParams(t, action, p, map[string]string{"Certificates.15.CertificateId": "cert-14"})
				rejectParams(t, action, p, "Certificates.16.")
			}
			writeJSON(t, w, nlbReply{})
		default:
			t.Fatalf("unexpected certificate action %s", action)
		}
	})
}

func albSNITestPage(defaultID string, count int, next bool) nlbReply {
	if !next {
		return nlbReply{"NextToken": "page-2", "Certificates": []nlbReply{{"CertificateId": defaultID, "IsDefault": true}}}
	}
	certs := make([]nlbReply, count)
	for n := range count {
		certs[n] = nlbReply{"CertificateId": fmt.Sprintf("cert-%02d", n), "Status": "Associated"}
	}
	return nlbReply{"Certificates": certs}
}

// TestALBSNIKeepsDefault verifies that a lower-sorting SNI certificate remains an additional binding.
func TestALBSNIKeepsDefault(t *testing.T) {
	const attach = "AssociateAdditionalCertificatesWithListener"
	const detach = "DissociateAdditionalCertificatesFromListener"
	server := nlbReply{"CertificateId": "z", "IsDefault": true}
	additional := nlbReply{"CertificateId": "a", "Status": "Associated"}
	var bindings []nlbReply
	var writes []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "GetListenerAttribute":
			writeJSON(t, w, nlbReply{"Certificates": []nlbReply{server}})
		case "ListListenerCertificates":
			writeJSON(t, w, nlbReply{"Certificates": bindings})
		default:
			writes = append(writes, action)
			expectParams(t, action, p, map[string]string{"Certificates.1.CertificateId": "a"})
			rejectParams(t, action, p, "Certificates.2.")
			writeJSON(t, w, nlbReply{})
		}
	})
	expanded := albEnsureWant{Protocol: constant.ProtocolHTTPS, CertID: "a", AdditionalCerts: []string{"z"}}
	single := albEnsureWant{Protocol: constant.ProtocolHTTPS, CertID: "z"}
	for _, step := range []struct {
		want     albEnsureWant
		bindings []nlbReply
		action   string
	}{
		{expanded, []nlbReply{server}, attach},
		{expanded, []nlbReply{server, additional}, ""},
		{single, []nlbReply{server, additional}, detach},
		{single, []nlbReply{server}, ""},
	} {
		bindings, writes = step.bindings, nil
		id, err := lb.syncALBListenerTLS(sdkTestRegion, "test", "lsn-test", step.want)
		require.Equal(t, []string{"z"}, expanded.AdditionalCerts)
		if step.action == "" {
			require.Empty(t, writes)
			require.NoError(t, err)
			require.Equal(t, "lsn-test", id)
		} else {
			require.Equal(t, []string{step.action}, writes)
			assertALBPending(t, err)
		}
	}
}

// TestALBSNIRotationReadback keeps the old binding until the replacement is associated.
func TestALBSNIRotationReadback(t *testing.T) {
	old := nlbReply{"CertificateId": "old", "Status": "Associated"}
	next := nlbReply{"CertificateId": "new", "Status": "Associated"}
	pending := nlbReply{"CertificateId": "new", "Status": "Associating"}
	readbacks := [][]nlbReply{{old}, {old, pending}, {old, next}, {next}}
	var reads int
	var writes []string
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "GetListenerAttribute":
			writeJSON(t, w, nlbReply{"Certificates": []nlbReply{{"CertificateId": "default"}}})
		case "ListListenerCertificates":
			writeJSON(t, w, nlbReply{"Certificates": readbacks[reads]})
			reads++
		case "AssociateAdditionalCertificatesWithListener":
			require.Equal(t, 1, reads)
			require.Equal(t, "new", p.Get("Certificates.1.CertificateId"))
			writes = append(writes, "new")
			writeJSON(t, w, nlbReply{})
		case "DissociateAdditionalCertificatesFromListener":
			require.Equal(t, 3, reads)
			require.Equal(t, "old", p.Get("Certificates.1.CertificateId"))
			writes = append(writes, "old")
			writeJSON(t, w, nlbReply{})
		default:
			t.Fatalf("unexpected certificate action %s", action)
		}
	})
	want := albEnsureWant{Protocol: "HTTPS", CertID: "default", AdditionalCerts: []string{"new"}}
	for range 3 {
		_, err := lb.syncALBListenerTLS(sdkTestRegion, "test", "lsn-test", want)
		assertALBPending(t, err)
	}
	id, err := lb.syncALBListenerTLS(sdkTestRegion, "test", "lsn-test", want)
	require.NoError(t, err)
	require.Equal(t, "lsn-test", id)
	require.Equal(t, []string{"new", "old"}, writes)
}

// TestALBQUICDefaultForward verifies that standalone QUIC sends a single certificate and an HTTP group action.
func TestALBQUICDefaultForward(t *testing.T) {
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		expectParams(t, "create QUIC", p, map[string]string{
			"Action": "CreateListener", "ListenerProtocol": "QUIC", "Certificates.1.CertificateId": "server-id",
			"DefaultActions.1.ForwardGroupConfig.ServerGroupTuples.1.ServerGroupId": "sg-http",
		})
		rejectParams(t, "create QUIC", p, "CaEnabled", "CaCertificates.", "Http2Enabled", "QuicConfig.")
		writeJSON(t, w, nlbReply{"ListenerId": "lsn-quic"})
	})
	l := testBaseListener("alb-test", "QUIC", 443)
	l.Spec.Certificate = &networkextensionv1.IngressListenerCertificate{Mode: certSingle, CertID: "server-id"}
	want := normalizeALBEnsure(l)
	require.Equal(t, constant.ProtocolHTTP, want.Groups[0].Protocol)
	assertALBPending(t, lb.createALBListener(sdkTestRegion, l, want, "sg-http"))
}

// TestALBPriorityMoves checks direct updates, an explicit swap, and no-op readback.
func TestALBPriorityMoves(t *testing.T) {
	for _, tc := range []struct {
		name         string
		a, b         int32
		wantA, wantB int32
		updates      map[string]string
	}{
		{"empty slot", 7, 8, 9, 0, map[string]string{"Rules.1.RuleId": "rule-7", "Rules.1.Priority": "9"}},
		{"swap explicit priorities", 7, 8, 8, 7, map[string]string{
			"Rules.1.RuleId": "rule-7", "Rules.1.Priority": "8",
			"Rules.2.RuleId": "sibling", "Rules.2.Priority": "7",
		}},
		{"existing explicit remains", 8, 7, 8, 7, nil},
		{"displace automatic only on conflict", 7, 8, 8, 0, map[string]string{
			"Rules.1.RuleId": "rule-7", "Rules.1.Priority": "8",
			"Rules.2.RuleId": "sibling", "Rules.2.Priority": "1",
		}},
		{"existing auto remains", 7, 8, 0, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := albTestRules("sgp-new")
			rules[0]["Priority"], rules[1]["Priority"] = tc.b, tc.a
			writes := 0
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				switch action := p.Get("Action"); action {
				case "ListRules":
					writeJSON(t, w, nlbReply{"Rules": rules})
				case "UpdateRulesAttribute":
					writes++
					expectParams(t, action, p, tc.updates)
					rejectParams(t, action, p, "Rules.1.RuleConditions.", "Rules.1.RuleActions.", "Rules.3.")
					writeJSON(t, w, nlbReply{})
				default:
					t.Fatalf("unexpected priority action %s", action)
				}
			})
			want := []albRouteWant{
				{Key: albRouteKey{Host: "web.example.invalid", Path: "/games"}, Group: 0, Priority: tc.wantA},
				{Key: albRouteKey{Path: "/sibling"}, Group: 1, Priority: tc.wantB},
			}
			err := lb.syncALBRules(sdkTestRegion, "test", "lsn-test", "owner", want, []string{"sgp-new", "sgp-sibling"})
			if tc.updates == nil {
				require.NoError(t, err)
				require.Zero(t, writes)
				return
			}
			assertALBPending(t, err)
			require.Equal(t, 1, writes)
		})
	}
}

// TestALBPriorityGuards checks reservations and a full listener.
func TestALBPriorityGuards(t *testing.T) {
	used := make(map[int32]*albRule, albMaxRulePriority)
	for i := int32(1); i <= albMaxRulePriority; i++ {
		used[i] = &albRule{}
	}
	occupant := used[1]
	occupant.Priority = dara.Int32(1)
	occupant.RuleStatus = dara.String(aliyunAvailable)
	a := &aliyun{}
	key := albRouteKey{Path: "/sibling"}
	require.ErrorContains(t, a.syncALBPriorities(sdkTestRegion, "test", "lsn-test", []albRouteWant{{Key: key}},
		map[albRouteKey]*albRule{key: occupant}, used, map[int32]bool{1: true}), "no spare")
	delete(used, 2)
	delete(used, 3)
	require.Equal(t, int32(3), albFreePriority(used, map[int32]bool{2: true}))
}

// TestALBRuleOwnership checks ownership by Listener UID.
func TestALBRuleOwnership(t *testing.T) {
	for _, tc := range []struct {
		tag   string
		owned bool
	}{
		{"other", false},
		{"owner", true},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			var rule albRule
			require.NoError(t, dara.Convert(nlbReply{"Tags": albTestTags(tc.tag)}, &rule))
			require.Equal(t, tc.owned, ownedALBRule(&rule, "owner"))
		})
	}
}

// TestALBUpstreamSDKValues checks protocol-specific create requests and noncolliding group identities.
func TestALBUpstreamSDKValues(t *testing.T) {
	for _, protocol := range []string{"HTTP", "HTTPS", "gRPC"} {
		t.Run(protocol, func(t *testing.T) {
			uid, scope := "owner", "route|app.example.invalid|/app"
			name := serverGroupName(uid, scope, protocol)
			lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				p := parseRequest(t, r)
				switch action := p.Get("Action"); action {
				case "GetLoadBalancerAttribute":
					writeJSON(t, w, nlbReply{"LoadBalancerId": "alb-test", "VpcId": "vpc", "LoadBalancerName": "alias", "AddressType": "Intranet"})
				case "CreateServerGroup":
					expectParams(t, action, p, map[string]string{
						"ServerGroupName": name, "Protocol": protocol, "HealthCheckConfig.HealthCheckEnabled": "false",
					})
					writeJSON(t, w, nlbReply{"ServerGroupId": "sgp-next"})
				default:
					t.Fatalf("unexpected action %s", action)
				}
			})
			assertALBPending(t, lb.createALBGroup(sdkTestRegion, "alb-test", uid, "test", name, albGroupWant{Protocol: protocol}))
			require.NotEqual(t, serverGroupName(uid, scope, "UDP"), name)
		})
	}
}

// TestALBGroupAttributeWrite covers one HTTP group changing probe, cookie persistence, and keepalive.
func TestALBGroupAttributeWrite(t *testing.T) {
	h := &networkextensionv1.ListenerHealthCheck{Enabled: true, Timeout: 5, IntervalTime: 7,
		HealthNum: 3, UnHealthNum: 4, HealthCheckPort: 8081, HTTPCheckPath: "/health", HTTPCheckMethod: "GET", HTTPCode: 6}
	attr := &networkextensionv1.IngressListenerAttribute{
		BackendInsecure: true, LbPolicy: "IP_HASH", SessionTime: 60, KeepAliveEnable: 1, HealthCheck: h,
	}
	rule := networkextensionv1.ListenerRule{ListenerAttribute: attr,
		TargetGroup: &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: "HTTP"}}
	want := normalizeALBGroup(rule, albRouteKey{Path: "/"})
	found := &albGroup{ServerGroupId: dara.String("sgp-test"), Scheduler: dara.String("Wrr"),
		UpstreamKeepaliveEnabled: dara.Bool(false)}
	var writes int
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		writes++
		expectALBGroupWrite(t, p, writes == 1)
		writeJSON(t, w, nlbReply{})
	})
	assertALBPending(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, found))
	found.Scheduler, found.UpstreamKeepaliveEnabled = dara.String("Sch"), dara.Bool(true)
	found.HealthCheckConfig = albTestProbeReadback(want.Health)
	found.StickySessionConfig = &albsdk.ListServerGroupsResponseBodyServerGroupsStickySessionConfig{
		StickySessionEnabled: dara.Bool(true), StickySessionType: dara.String("Insert"), CookieTimeout: dara.Int32(60),
	}
	require.NoError(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, found))

	attr.SessionTime, attr.KeepAliveEnable, h.Enabled = 0, 0, false
	want = normalizeALBGroup(rule, albRouteKey{Path: "/"})
	assertALBPending(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, found))
	found.UpstreamKeepaliveEnabled = dara.Bool(false)
	found.HealthCheckConfig.HealthCheckEnabled = dara.Bool(false)
	found.StickySessionConfig.StickySessionEnabled = dara.Bool(false)
	require.NoError(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, found))
	require.Equal(t, 2, writes)
}

// TestALBProbeRestoreDefaults covers removing the probe, then enabling it with omitted settings.
func TestALBProbeRestoreDefaults(t *testing.T) {
	group := &albGroup{ServerGroupId: dara.String("sgp-test"), Scheduler: dara.String("Wrr"),
		HealthCheckConfig: albTestProbeReadback(&probeConfig{Enabled: true, Protocol: dara.String("HTTP"),
			Interval: dara.Int32(5), Timeout: dara.Int32(3), Healthy: dara.Int32(2), Unhealthy: dara.Int32(2),
			Port: dara.Int32(8080), HTTPPath: dara.String("/custom-health"), HTTPMethod: dara.String("HEAD"),
			HTTPCodes: []*string{dara.String("http_2xx")}}),
	}
	var writes []url.Values
	lb := newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writes = append(writes, parseRequest(t, r))
		writeJSON(t, w, nlbReply{})
	})
	rule := networkextensionv1.ListenerRule{TargetGroup: &networkextensionv1.ListenerTargetGroup{TargetGroupProtocol: "gRPC"}}
	key := albRouteKey{Path: "/"}
	want := normalizeALBGroup(rule, key)
	assertALBPending(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, group))
	group.HealthCheckConfig.HealthCheckEnabled = dara.Bool(false)
	require.NoError(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, group))
	require.Len(t, writes, 1)
	expectParams(t, "disable probe", writes[0], map[string]string{
		"Action": "UpdateServerGroupAttribute", "HealthCheckConfig.HealthCheckEnabled": "false",
	})
	rejectParams(t, "disable probe", writes[0], "HealthCheckConfig.HealthCheckConnectPort", "HealthCheckConfig.HealthCheckPath",
		"HealthCheckConfig.HealthCheckInterval", "HealthCheckConfig.HealthCheckTimeout", "HealthCheckConfig.HealthyThreshold",
		"HealthCheckConfig.UnhealthyThreshold")

	rule.ListenerAttribute = &networkextensionv1.IngressListenerAttribute{
		HealthCheck: &networkextensionv1.ListenerHealthCheck{Enabled: true, HealthCheckProtocol: "HTTP"},
	}
	want = normalizeALBGroup(rule, key)
	assertALBPending(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, group))
	require.Len(t, writes, 2)
	expectParams(t, "restore probe defaults", writes[1], map[string]string{
		"Action": "UpdateServerGroupAttribute", "ServerGroupId": "sgp-test",
		"HealthCheckConfig.HealthCheckEnabled": "true", "HealthCheckConfig.HealthCheckProtocol": "HTTP",
		"HealthCheckConfig.HealthCheckConnectPort": "0", "HealthCheckConfig.HealthCheckInterval": "2",
		"HealthCheckConfig.HealthCheckTimeout": "5", "HealthCheckConfig.HealthyThreshold": "3",
		"HealthCheckConfig.UnhealthyThreshold": "3", "HealthCheckConfig.HealthCheckPath": "/",
		"HealthCheckConfig.HealthCheckMethod": "HEAD", "HealthCheckConfig.HealthCheckCodes.1": "http_2xx",
	})
	group.HealthCheckConfig.HealthCheckEnabled = dara.Bool(true)
	require.NotNil(t, albGroupAttrDiff(want, group))

	group.HealthCheckConfig = albTestProbeReadback(&probeConfig{Enabled: true, Protocol: dara.String("HTTP"),
		Interval: dara.Int32(2), Timeout: dara.Int32(5), Healthy: dara.Int32(3), Unhealthy: dara.Int32(3),
		Port: dara.Int32(0), HTTPPath: dara.String("/"), HTTPMethod: dara.String("HEAD"),
		HTTPCodes: []*string{dara.String("http_2xx")}})
	require.NoError(t, lb.syncALBGroupAttr(sdkTestRegion, "test", want, group))
	require.Len(t, writes, 2)
}

func albTestProbeReadback(p *probeConfig) *albsdk.ListServerGroupsResponseBodyServerGroupsHealthCheckConfig {
	return &albsdk.ListServerGroupsResponseBodyServerGroupsHealthCheckConfig{
		HealthCheckEnabled: dara.Bool(p.Enabled), HealthCheckProtocol: p.Protocol,
		HealthCheckTimeout: p.Timeout, HealthCheckInterval: p.Interval, HealthCheckMethod: p.HTTPMethod,
		HealthCheckPath: p.HTTPPath, HealthCheckCodes: p.HTTPCodes, HealthyThreshold: p.Healthy,
		UnhealthyThreshold: p.Unhealthy, HealthCheckConnectPort: p.Port,
	}
}

func expectALBGroupWrite(t *testing.T, p url.Values, enabled bool) {
	t.Helper()
	b := strconv.FormatBool(enabled)
	expectParams(t, "update ALB group", p, map[string]string{
		"Action": "UpdateServerGroupAttribute", "ServerGroupId": "sgp-test",
		"HealthCheckConfig.HealthCheckEnabled": b, "StickySessionConfig.StickySessionEnabled": b, "UpstreamKeepaliveEnabled": b,
	})
	if !enabled {
		rejectParams(t, "disable group options", p, "Scheduler", "HealthCheckConfig.HealthCheckPath", "StickySessionConfig.CookieTimeout")
		return
	}
	expectParams(t, "enable group options", p, map[string]string{
		"Scheduler": "Sch", "StickySessionConfig.StickySessionType": "Insert", "StickySessionConfig.CookieTimeout": "60",
		"HealthCheckConfig.HealthCheckProtocol": "HTTP", "HealthCheckConfig.HealthCheckTimeout": "5",
		"HealthCheckConfig.HealthCheckInterval": "7", "HealthCheckConfig.HealthyThreshold": "3",
		"HealthCheckConfig.UnhealthyThreshold": "4", "HealthCheckConfig.HealthCheckConnectPort": "8081",
		"HealthCheckConfig.HealthCheckMethod": "GET", "HealthCheckConfig.HealthCheckPath": "/health",
		"HealthCheckConfig.HealthCheckCodes.1": "http_2xx", "HealthCheckConfig.HealthCheckCodes.2": "http_3xx",
	})
}

// TestALBHealthRouteMetrics proves that two rule IDs using the same group keep independent health samples.
func TestALBHealthRouteMetrics(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(strconv.FormatBool(failed), func(t *testing.T) {
			l := testBaseListener("alb-test", "HTTPS", 443)
			l.Status.ListenerID = "lsn-metrics"
			l.Labels = map[string]string{networkextensionv1.LabelKeyForLoadbalanceRegion: sdkTestRegion}
			l.Spec.Rules = []networkextensionv1.ListenerRule{
				{Domain: "app.example.invalid", Path: "/one"}, {Domain: "app.example.invalid", Path: "/two"},
			}
			scheme := runtime.NewScheme()
			require.NoError(t, networkextensionv1.AddToScheme(scheme))
			lb := albHealthTestClient(t, string(l.UID), failed)
			lb.kubeClient = k8sfake.NewFakeClientWithScheme(scheme, l)
			result, err := lb.DescribeBackendStatus(sdkTestRegion, l.Namespace, []string{"alb-test"})
			if failed {
				require.ErrorContains(t, err, "GetListenerHealthStatus")
				require.Nil(t, result)
				return
			}
			assertALBHealthMetrics(t, result["alb-test"], l.Namespace)
		})
	}
}

func assertALBHealthMetrics(t *testing.T, rows []*cloud.BackendHealthStatus, ns string) {
	t.Helper()
	require.Len(t, rows, 2)
	statusByPath := make(map[string]string)
	for _, row := range rows {
		require.Equal(t, "app.example.invalid", row.Host)
		require.Equal(t, 443, row.ListenerPort)
		require.Equal(t, "lsn-metrics", row.ListenerID)
		require.Equal(t, "HTTPS", row.Protocol)
		require.Equal(t, "192.0.2.1", row.IP)
		require.Equal(t, 8080, row.Port)
		require.Equal(t, ns, row.Namespace)
		statusByPath[row.Path] = row.Status
	}
	require.Equal(t, map[string]string{"/one": cloud.BackendHealthStatusUnhealthy, "/two": cloud.BackendHealthStatusHealthy}, statusByPath)
}

func albHealthTestClient(t *testing.T, uid string, failed bool) *aliyun {
	t.Helper()
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		switch action := p.Get("Action"); action {
		case "ListListeners":
			writeJSON(t, w, nlbReply{"Listeners": []nlbReply{
				{"ListenerId": "lsn-metrics", "ListenerPort": 443, "ListenerProtocol": "HTTPS", "Tags": albTestTags(uid)},
				{"ListenerId": "lsn-other", "ListenerPort": 444, "ListenerProtocol": "HTTPS", "Tags": albTestTags("other")},
			}})
		case "ListRules":
			expectParams(t, action, p, map[string]string{"ListenerIds.1": "lsn-metrics"})
			writeJSON(t, w, nlbReply{"Rules": albMetricRules(uid)})
		case "GetListenerHealthStatus":
			expectParams(t, action, p, map[string]string{"IncludeRule": "true", "ListenerId": "lsn-metrics"})
			rejectParams(t, action, p, "MaxResults")
			if failed {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(t, w, nlbReply{"Code": "Error.TestHealth"})
			} else {
				writeJSON(t, w, albMetricPage(p.Get("NextToken")))
			}
		case "ListServerGroupServers":
			expectParams(t, action, p, map[string]string{"ServerGroupId": "sgp-metrics"})
			m := nlbReply{"ServerIp": "192.0.2.1", "Port": 8080}
			writeJSON(t, w, nlbReply{"Servers": []nlbReply{m, m}})
		default:
			t.Fatalf("unexpected action %s", action)
		}
	})
}

func albMetricRules(uid string) []nlbReply {
	var rules []nlbReply
	for _, rule := range []struct{ id, path, uid string }{
		{"one", "/one", uid}, {"two", "/two", uid}, {"other", "/two", "other"},
	} {
		rules = append(rules, nlbReply{"RuleId": "rule-" + rule.id, "Tags": albTestTags(rule.uid), "RuleConditions": []nlbReply{
			{"Type": "Host", "HostConfig": nlbReply{"Values": []string{"app.example.invalid"}}},
			{"Type": "Path", "PathConfig": nlbReply{"Values": []string{rule.path}}},
		}})
	}
	return rules
}

func albMetricPage(token string) nlbReply {
	g := nlbReply{"ServerGroupId": "sgp-metrics", "HealthCheckEnabled": "on", "ActionType": albForwardGroup}
	if token != "" {
		return nlbReply{"RuleHealthStatus": []nlbReply{
			{"RuleId": "rule-two", "ServerGroupInfos": []nlbReply{g}},
			{"RuleId": "rule-other", "ServerGroupInfos": []nlbReply{{"ServerGroupId": "other-group"}}},
		}}
	}
	g["NonNormalServers"] = []nlbReply{{"ServerIp": "192.0.2.1", "Port": 8080, "Status": "Unhealthy"}}
	return nlbReply{"NextToken": "page-two", "RuleHealthStatus": []nlbReply{
		{"RuleId": "rule-one", "ServerGroupInfos": []nlbReply{g}},
	}}
}

// TestALBUpstreamSwitchSequence verifies that a new protocol group is populated before redirection and that cleanup waits for readback.
func TestALBUpstreamSwitchSequence(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"HTTP to HTTPS", "HTTP", "HTTPS"}, {"HTTPS back to HTTP", "HTTPS", "HTTP"},
		{"HTTP to gRPC", "HTTP", "gRPC"}, {"gRPC back to HTTP", "gRPC", "HTTP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := testBaseListener("alb-test", "HTTPS", 443)
			l.Spec.TargetGroup = nil
			l.Spec.Certificate = &networkextensionv1.IngressListenerCertificate{Mode: certSingle, CertID: "server-id"}
			l.Spec.Rules = []networkextensionv1.ListenerRule{{Path: "/app", TargetGroup: &networkextensionv1.ListenerTargetGroup{
				TargetGroupProtocol: tc.to, Backends: []networkextensionv1.ListenerBackend{{IP: "192.0.2.10", Port: 8080, Weight: 10}},
			}}}
			uid := string(l.UID)
			from, to := serverGroupName(uid, "route||/app", tc.from), serverGroupName(uid, "route||/app", tc.to)
			for phase, action := range []string{"CreateServerGroup", "AddServersToServerGroup", "UpdateRuleAttribute", "DeleteServerGroup", ""} {
				lb := albProtocolSwitchClient(t, l, phase, from, to, action, tc.to)
				id, err := lb.ensureListenerTask(sdkTestRegion, l).run()
				if action == "" {
					require.NoError(t, err)
					require.Equal(t, "lsn-test", id)
				} else {
					assertALBPending(t, err)
				}
			}
		})
	}
}

func albProtocolSwitchClient(t *testing.T, l *networkextensionv1.Listener, phase int, from, to, want, protocol string) *aliyun {
	t.Helper()
	var writes []string
	t.Cleanup(func() { require.Equal(t, want, strings.Join(writes, ","), "phase %d", phase) })
	return newAliyunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		p := parseRequest(t, r)
		if p.Get("Action") == want {
			writes = append(writes, want)
			assertALBProtocolWrite(t, p, want, to, protocol)
			writeJSON(t, w, nlbReply{"ServerGroupId": "sgp-next"})
			return
		}
		reply := albProtocolReadback(t, p, l, phase, from, to)
		writeJSON(t, w, reply)
	})
}

func assertALBProtocolWrite(t *testing.T, p url.Values, action, groupName, protocol string) {
	t.Helper()
	switch action {
	case "CreateServerGroup":
		expectParams(t, action, p, map[string]string{"ServerGroupName": groupName, "Protocol": protocol})
	case "AddServersToServerGroup":
		expectParams(t, action, p, map[string]string{"ServerGroupId": "sgp-next", "Servers.1.ServerIp": "192.0.2.10"})
	case "UpdateRuleAttribute":
		expectParams(t, action, p, map[string]string{
			"RuleId": "rule-original", "RuleActions.1.ForwardGroupConfig.ServerGroupTuples.1.ServerGroupId": "sgp-next",
		})
		rejectParams(t, action, p, "Priority")
	case "DeleteServerGroup":
		expectParams(t, action, p, map[string]string{"ServerGroupId": "sgp-old"})
	}
}

func albProtocolReadback(t *testing.T, p url.Values, l *networkextensionv1.Listener, phase int, from, to string) nlbReply {
	t.Helper()
	switch action := p.Get("Action"); action {
	case "ListListeners":
		return nlbReply{"Listeners": []nlbReply{{"ListenerId": "lsn-test", "ListenerPort": 443, "ListenerProtocol": "HTTPS",
			"ListenerStatus": aliyunRunning, "Tags": albTestTags(string(l.UID))}}}
	case "ListServerGroups":
		return albSwitchGroups(string(l.UID), phase, from, to)
	case "ListServerGroupServers":
		return albSwitchMembers(p.Get("ServerGroupId"), phase)
	case "GetLoadBalancerAttribute":
		return nlbReply{"LoadBalancerId": "alb-test", "VpcId": "vpc-target", "AddressType": "Intranet"}
	case "DescribeVpcs":
		return nlbReply{"Vpcs": nlbReply{"Vpc": []nlbReply{{"VpcId": "vpc-target", "CidrBlock": "192.0.2.0/24"}}}}
	case "GetListenerAttribute":
		return nlbReply{"Http2Enabled": true, "Certificates": []nlbReply{{"CertificateId": "server-id"}}}
	case "ListListenerCertificates":
		return nlbReply{}
	case "ListRules":
		return albSwitchRules(phase, string(l.UID))
	default:
		t.Fatalf("unexpected phase %d action %s", phase, action)
		return nil
	}
}

// albSwitchGroups represents the five independent readbacks around create, membership, routing and cleanup.
func albSwitchGroups(uid string, phase int, from, to string) nlbReply {
	groups := []nlbReply{albSwitchGroup(uid, serverGroupName(uid, "default", "HTTP"), "sgp-default")}
	if phase < 4 {
		groups = append(groups, albSwitchGroup(uid, from, "sgp-old"))
	}
	if phase > 0 {
		groups = append(groups, albSwitchGroup(uid, to, "sgp-next"))
	}
	return nlbReply{"ServerGroups": groups}
}

func albSwitchGroup(uid, name, id string) nlbReply {
	return nlbReply{"ServerGroupId": id, "ServerGroupName": name, "VpcId": "vpc-target",
		"ServerGroupStatus": aliyunAvailable, "Tags": albTestTags(uid)}
}

func albSwitchMembers(id string, phase int) nlbReply {
	if id != "sgp-next" || phase < 2 {
		return nlbReply{}
	}
	return nlbReply{"Servers": []nlbReply{{"ServerIp": "192.0.2.10", "Port": 8080, "Weight": 10,
		"Status": aliyunAvailable, "RemoteIpEnabled": false}}}
}

func albSwitchRules(phase int, uid string) nlbReply {
	g := "sgp-old"
	if phase >= 3 {
		g = "sgp-next"
	}
	return nlbReply{"Rules": []nlbReply{{"RuleId": "rule-original", "Priority": 7, "RuleStatus": aliyunAvailable, "Tags": albTestTags(uid),
		"RuleActions": []nlbReply{albTestForward(g)}, "RuleConditions": []nlbReply{
			{"Type": "Path", "PathConfig": nlbReply{"Values": []string{"/app"}}},
		},
	}}}
}
