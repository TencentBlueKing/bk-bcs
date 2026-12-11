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
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/throttle"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
)

func TestNewAliyunCredentials(t *testing.T) {
	t.Setenv(EnvNameAliyunAccessKeyID, "env-id")
	t.Setenv(EnvNameAliyunAccessKeySecret, "env-secret")

	global, err := NewAliyun(nil)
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
	}, nil, nil)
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

func TestNewAliyunWithSecretMissingKey(t *testing.T) {
	for _, key := range []string{EnvNameAliyunAccessKeyID, EnvNameAliyunAccessKeySecret} {
		t.Run(key, func(t *testing.T) {
			data := map[string][]byte{}
			if key == EnvNameAliyunAccessKeyID {
				data[EnvNameAliyunAccessKeySecret] = []byte("test-secret")
			} else {
				data[EnvNameAliyunAccessKeyID] = []byte("test-id")
			}
			if _, err := NewAliyunWithSecret(data, nil, nil); err == nil || !strings.Contains(err.Error(), key) {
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

func TestAliyunThrottlerConfig(t *testing.T) {
	t.Setenv(envNameAliyunRateLimitQPS, "7")
	t.Setenv(envNameAliyunRateLimitBucketSize, "3")
	lb, err := newAliyun("id", "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	if qps, burst := lb.throttler.QPS(), lb.throttler.Burst(); qps != 7 || burst != 3 {
		t.Fatalf("limiter QPS/burst = %d/%d, want 7/3", qps, burst)
	}
}

func TestAliyunSDKTimeouts(t *testing.T) {
	lb, err := newAliyun("id", "secret", nil)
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
		listenerReply("lsn-1", sdkTestUID, constant.ProtocolTCP, "sg-1", nlbListenerDeleting),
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
	cache.SetDefault(sdkTestRegion+":"+sdkTestLB, &cloud.LoadBalanceObject{LbID: sdkTestLB, Region: sdkTestRegion})
	err := ListenerDeleter(lb, cache, nil)(listener.Namespace, sdkTestRegion, sdkTestLB, func() error {
		removals++
		return lb.DeleteListener(sdkTestRegion, listener)
	})

	require.Equal(t, 1, removals)
	require.Equal(t, nlbTaskAttempts, polls)
	require.Zero(t, lookups)
	require.ErrorIs(t, err, errWaitTimeout)
	require.EqualError(t, err, fmt.Sprintf(
		"timed out waiting to delete Aliyun NLB listener default/test-lsn after %d attempts: DeleteListener lsn-1 is Deleting",
		nlbTaskAttempts))
	require.False(t, isPending(err))
}

func newAliyunTestClient(t *testing.T, handler http.HandlerFunc) *aliyun {
	t.Helper()
	result, err := NewAliyunWithSecret(map[string][]byte{
		EnvNameAliyunAccessKeyID:     []byte("test-id"),
		EnvNameAliyunAccessKeySecret: []byte("test-secret"),
	}, nil, nil)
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
