/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

// Package aliyun implements the cloud LoadBalance and Validater interfaces for Alibaba Cloud NLB.
package aliyun

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/throttle"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/eventer"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/alibabacloud-go/darabonba-openapi/v2/models"
	nlbsdk "github.com/alibabacloud-go/nlb-20220430/v4/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/hashicorp/go-multierror"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// EnvNameAliyunAccessKeyID is the environment and Secret key for the Aliyun access key ID.
	EnvNameAliyunAccessKeyID = "ALIBABA_CLOUD_ACCESS_KEY_ID"
	// EnvNameAliyunAccessKeySecret is the environment and Secret key for the Aliyun access key secret.
	EnvNameAliyunAccessKeySecret = "ALIBABA_CLOUD_ACCESS_KEY_SECRET"
	// Rate limiting and OpenAPI transport timeout defaults for Aliyun NLB SDK calls.
	envNameAliyunRateLimitQPS        = "ALIBABA_CLOUD_RATELIMIT_QPS"
	envNameAliyunRateLimitBucketSize = "ALIBABA_CLOUD_RATELIMIT_BUCKET_SIZE"
	defaultRateLimitQPS              = 50
	defaultRateLimitBucketSize       = 50
	maxThrottleLatency               = 120 * time.Millisecond
	sdkConnectTimeoutMillis          = 10000
	sdkReadTimeoutMillis             = 30000
	nlbTaskAttempts                  = 25
	nlbTaskWaitInterval              = 2 * time.Second
)

var errWaitTimeout = errors.New("timed out")

// aliyun implements cloud.LoadBalance for Aliyun Network Load Balancer (NLB).
type aliyun struct {
	// kubeClient fetches parent Ingress resources for segment listener lifecycle tracking.
	kubeClient      client.Client
	accessKeyID     string
	accessKeySecret string
	// testEndpoint and testHTTPClient are populated only in unit tests.
	testEndpoint   string
	testHTTPClient dara.HttpClient
	throttler      throttle.RateLimiter
	pollInterval   time.Duration

	// mu protects lazy initialization of regional NLB SDK clients.
	mu         sync.Mutex
	nlbClients map[string]*nlbsdk.Client
}

// parsePositiveEnvInt64 reads a positive integer from env var name, falling back to fallback if unset or invalid.
func parsePositiveEnvInt64(name string, fallback int64) int64 {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed <= 0 {
		blog.Warnf("invalid %s %q, using default %d", name, raw, fallback)
		return fallback
	}
	return parsed
}

// acceptRequest acquires a token from the per-provider rate limiter and logs slow waits.
func (a *aliyun) acceptRequest(action string) {
	if a.throttler == nil {
		return
	}
	start := time.Now()
	a.throttler.Accept()
	if waited := time.Since(start); waited > maxThrottleLatency {
		blog.Warnf("aliyun api NLB.%s throttled for %s", action, waited)
	}
}

var _ cloud.LoadBalance = (*aliyun)(nil)

// NewAliyun creates a provider using the controller's global Aliyun credentials.
func NewAliyun(kubeClient client.Client) (cloud.LoadBalance, error) {
	return newAliyun(os.Getenv(EnvNameAliyunAccessKeyID), os.Getenv(EnvNameAliyunAccessKeySecret), kubeClient)
}

// NewAliyunWithSecret creates a provider using the credentials from a Namespace Secret.
func NewAliyunWithSecret(data map[string][]byte, kubeClient client.Client, _ eventer.WatchEventInterface) (
	cloud.LoadBalance, error) {
	accessKeyID, ok := data[EnvNameAliyunAccessKeyID]
	if !ok {
		return nil, fmt.Errorf("lost %s in secret", EnvNameAliyunAccessKeyID)
	}
	accessKeySecret, ok := data[EnvNameAliyunAccessKeySecret]
	if !ok {
		return nil, fmt.Errorf("lost %s in secret", EnvNameAliyunAccessKeySecret)
	}
	return newAliyun(string(accessKeyID), string(accessKeySecret), kubeClient)
}

// newAliyun validates credentials and constructs an aliyun provider with its own rate limiter.
func newAliyun(accessKeyID, accessKeySecret string, kubeClient client.Client) (*aliyun, error) {
	// Reject empty credentials early so controller startup or Secret sync fails fast.
	if accessKeyID == "" {
		return nil, fmt.Errorf("%s is empty", EnvNameAliyunAccessKeyID)
	}
	if accessKeySecret == "" {
		return nil, fmt.Errorf("%s is empty", EnvNameAliyunAccessKeySecret)
	}
	// Configure token-bucket throttling from env vars, falling back to safe defaults.
	qps := parsePositiveEnvInt64(envNameAliyunRateLimitQPS, defaultRateLimitQPS)
	bucketSize := parsePositiveEnvInt64(envNameAliyunRateLimitBucketSize, defaultRateLimitBucketSize)
	return &aliyun{
		kubeClient:      kubeClient,
		accessKeyID:     accessKeyID,
		accessKeySecret: accessKeySecret,
		throttler:       throttle.NewTokenBucket(qps, bucketSize),
		nlbClients:      make(map[string]*nlbsdk.Client),
		pollInterval:    nlbTaskWaitInterval,
	}, nil
}

// DescribeLoadBalancer finds an NLB by ID in the requested region.
func (a *aliyun) DescribeLoadBalancer(region, lbID, _, protocolLayer string) (*cloud.LoadBalanceObject, error) {
	// MR1 supports NLB instances only; lookup by name or L7 protocol layer is rejected.
	if !isNLBID(lbID) {
		return nil, fmt.Errorf("an Aliyun NLB ID is required, got %q", lbID)
	}
	if protocolLayer != "" && protocolLayer != constant.ProtocolLayerTransport {
		return nil, fmt.Errorf("Aliyun NLB does not support protocol layer %q", protocolLayer)
	}
	return a.getNLB(region, lbID)
}

// DescribeLoadBalancerWithNs describes a load balancer for the NamespacedLB interface.
func (a *aliyun) DescribeLoadBalancerWithNs(_ string, region, lbID, name, protocolLayer string) (
	*cloud.LoadBalanceObject, error) {
	return a.DescribeLoadBalancer(region, lbID, name, protocolLayer)
}

// IsNamespaced reports whether this provider instance is wrapped per Namespace.
func (a *aliyun) IsNamespaced() bool { return false }

// sdkConfig builds the OpenAPI client configuration for a specific Aliyun region.
func (a *aliyun) sdkConfig(region string) *models.Config {
	config := &models.Config{
		AccessKeyId:     dara.String(a.accessKeyID),
		AccessKeySecret: dara.String(a.accessKeySecret),
		RegionId:        dara.String(region),
		ConnectTimeout:  dara.Int(sdkConnectTimeoutMillis),
		ReadTimeout:     dara.Int(sdkReadTimeoutMillis),
	}
	// Override endpoint and HTTP transport when running against a mock server in tests.
	if a.testEndpoint != "" {
		config.Endpoint = dara.String(a.testEndpoint)
		config.Protocol = dara.String("http")
		config.HttpClient = a.testHTTPClient
	}
	return config
}

// nlbClient returns a cached regional NLB SDK client, creating one on first use.
func (a *aliyun) nlbClient(region string) (*nlbsdk.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.nlbClients[region]; ok {
		return c, nil
	}
	c, err := nlbsdk.NewClient(a.sdkConfig(region))
	if err != nil {
		return nil, fmt.Errorf("create NLB client for region %s: %w", region, err)
	}
	a.nlbClients[region] = c
	return c, nil
}

// getNLB queries NLB attributes by ID and maps Internet/Intranet addresses into LoadBalanceObject.
func (a *aliyun) getNLB(region, id string) (*cloud.LoadBalanceObject, error) {
	c, err := a.nlbClient(region)
	if err != nil {
		return nil, err
	}
	a.acceptRequest("GetLoadBalancerAttribute")
	start := time.Now()
	response, err := c.GetLoadBalancerAttribute(&nlbsdk.GetLoadBalancerAttributeRequest{
		LoadBalancerId: dara.String(id),
		RegionId:       dara.String(region),
	})
	reportRequest("NLB.GetLoadBalancerAttribute", start, err)
	if err != nil {
		// Translate Aliyun 404 ResourceNotFound.loadBalancer into cloud.ErrLoadbalancerNotFound.
		if isNotFoundError(err, nlbCodeLoadBalancerNotFound) {
			return nil, cloud.ErrLoadbalancerNotFound
		}
		return nil, fmt.Errorf("query NLB %s: %w", id, err)
	}
	body := response.Body
	// Map Aliyun AddressType ("Internet" / "Intranet") to BCS LoadBalanceType constants.
	var lbType string
	switch value(body.AddressType) {
	case "Internet":
		lbType = "OPEN"
	case "Intranet":
		lbType = "INTERNAL"
	default:
		return nil, fmt.Errorf("NLB %s has unsupported address type %q", id, value(body.AddressType))
	}
	if value(body.VpcId) == "" {
		return nil, fmt.Errorf("NLB %s must have a VPC", id)
	}
	return &cloud.LoadBalanceObject{
		LbID: id, Region: region, Name: value(body.LoadBalancerName),
		VPCID: value(body.VpcId), DNSName: value(body.DNSName),
		Type: lbType, IPs: collectNLBZoneIPs(body),
	}, nil
}

// collectNLBZoneIPs gathers public or private IPv4 addresses (and matching IPv6) from NLB zone mappings.
func collectNLBZoneIPs(body *nlbsdk.GetLoadBalancerAttributeResponseBody) []string {
	ips := make([]string, 0)
	addressType := value(body.AddressType)
	includeIPv6 := addressType == "Intranet" || value(body.Ipv6AddressType) == "Internet"
	for _, zone := range body.ZoneMappings {
		if zone == nil {
			continue
		}
		for _, address := range zone.LoadBalancerAddresses {
			if address == nil {
				continue
			}
			ipv4 := address.PrivateIPv4Address
			if addressType == "Internet" {
				ipv4 = address.PublicIPv4Address
			}
			if ip := value(ipv4); ip != "" {
				ips = append(ips, ip)
			}
			if ip := value(address.Ipv6Address); includeIPv6 && ip != "" {
				ips = append(ips, ip)
			}
		}
	}
	return ips
}

func value(input *string) string {
	if input == nil {
		return ""
	}
	return *input
}

func reportRequest(name string, start time.Time, err error) {
	status := cloud.MetricAPISuccess
	if err != nil {
		status = cloud.MetricAPIFailed
	}
	cloud.StatRequest(name, status, start, time.Now())
}

func unsupported(operation string) error {
	return fmt.Errorf("Aliyun %s is unsupported", operation)
}

type nlbTask struct {
	owner string
	run   func() (string, error)
}

// waitTaskDone advances unfinished listeners once per round before waiting for cloud state.
func (a *aliyun) waitTaskDone(action string, tasks []nlbTask) []cloud.Result {
	results := make([]cloud.Result, len(tasks))
	remaining := len(tasks)
	for attempt := 0; attempt < nlbTaskAttempts && remaining > 0; attempt++ {
		if attempt > 0 {
			time.Sleep(a.pollInterval)
		}
		for i, task := range tasks {
			if attempt > 0 && !isPending(results[i].Err) {
				continue
			}
			id, err := task.run()
			if !isPending(err) {
				remaining--
			} else if attempt == nlbTaskAttempts-1 {
				err = fmt.Errorf("%w waiting to %s Aliyun NLB listener %s after %d attempts: %v",
					errWaitTimeout, action, task.owner, nlbTaskAttempts, err)
			}
			results[i] = cloud.Result{IsError: err != nil, Err: err, Res: id}
		}
	}
	return results
}

func (a *aliyun) ensureNLBTask(region string, l *networkextensionv1.Listener) nlbTask {
	want, err := normalizeNLBEnsure(l)
	return nlbTask{owner: nlbListenerName(l), run: func() (string, error) {
		if err != nil {
			return "", err
		}
		return a.ensureNLB(region, l, want)
	}}
}

func (a *aliyun) deleteNLBTask(region string, l *networkextensionv1.Listener) nlbTask {
	if l == nil {
		return nlbTask{run: func() (string, error) { return "", errors.New("listener is nil") }}
	}
	// Require a UID so deletion only targets owned resources.
	if l.UID == "" {
		return nlbTask{run: func() (string, error) { return "", errors.New("a listener UID is required for NLB deletion") }}
	}
	return nlbTask{owner: nlbListenerName(l), run: func() (string, error) {
		return "", a.deleteNLB(region, l)
	}}
}

// EnsureListener ensures an NLB listener and waits for the desired state.
func (a *aliyun) EnsureListener(region string, listener *networkextensionv1.Listener) (string, error) {
	if listener == nil {
		return "", errors.New("listener is nil")
	}
	result := a.waitTaskDone("ensure", []nlbTask{a.ensureNLBTask(region, listener)})[0]
	return result.Res, result.Err
}

// DeleteListener deletes and waits for the owned cloud listener and server groups.
func (a *aliyun) DeleteListener(region string, listener *networkextensionv1.Listener) error {
	return a.waitTaskDone("delete", []nlbTask{a.deleteNLBTask(region, listener)})[0].Err
}

// EnsureMultiListeners ensures listeners in rounds and returns their final results.
func (a *aliyun) EnsureMultiListeners(region, _ string, listeners []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	tasks := make([]nlbTask, 0, len(listeners))
	for _, listener := range listeners {
		if listener == nil {
			return nil, errors.New("listener is nil")
		}
		tasks = append(tasks, a.ensureNLBTask(region, listener))
	}
	results := make(map[string]cloud.Result, len(listeners))
	for i, result := range a.waitTaskDone("ensure", tasks) {
		results[listeners[i].Name] = result
	}
	return results, nil
}

// DeleteMultiListeners deletes listeners in rounds and returns any final errors.
func (a *aliyun) DeleteMultiListeners(region, _ string, listeners []*networkextensionv1.Listener) error {
	tasks := make([]nlbTask, 0, len(listeners))
	for _, listener := range listeners {
		tasks = append(tasks, a.deleteNLBTask(region, listener))
	}
	var errs *multierror.Error
	for _, result := range a.waitTaskDone("delete", tasks) {
		if result.Err != nil {
			errs = multierror.Append(errs, result.Err)
		}
	}
	return errs.ErrorOrNil()
}

// EnsureSegmentListener ensures each NLB listener in a port range.
func (a *aliyun) EnsureSegmentListener(region string, l *networkextensionv1.Listener) (string, error) {
	return a.EnsureListener(region, l)
}

// EnsureMultiSegmentListeners ensures each segment and reports its combined result.
func (a *aliyun) EnsureMultiSegmentListeners(region, lbID string, listeners []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	return a.EnsureMultiListeners(region, lbID, listeners)
}

// DeleteSegmentListener removes the NLB resources released by a segment.
func (a *aliyun) DeleteSegmentListener(region string, l *networkextensionv1.Listener) error {
	return a.DeleteListener(region, l)
}

// DescribeBackendStatus reports that cloud backend health collection is unsupported.
func (a *aliyun) DescribeBackendStatus(_, _ string, _ []string) (map[string][]*cloud.BackendHealthStatus, error) {
	return nil, unsupported("DescribeBackendStatus")
}
