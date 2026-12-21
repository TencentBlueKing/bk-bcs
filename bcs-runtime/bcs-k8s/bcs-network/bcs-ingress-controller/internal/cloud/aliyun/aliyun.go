/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 */

// Package aliyun implements the cloud LoadBalance and Validater interfaces for Alibaba Cloud ALB and NLB.
package aliyun

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/throttle"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	albsdk "github.com/alibabacloud-go/alb-20200616/v2/client"
	"github.com/alibabacloud-go/darabonba-openapi/v2/models"
	nlbsdk "github.com/alibabacloud-go/nlb-20220430/v4/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/hashicorp/go-multierror"
	gocache "github.com/patrickmn/go-cache"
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
	listenerTaskAttempts             = 25
	listenerTaskWaitInterval         = 2 * time.Second
)

var errWaitTimeout = errors.New("timed out")

// aliyun implements cloud.LoadBalance for both Aliyun load balancer products.
type aliyun struct {
	// kubeClient fetches parent Ingress resources for segment listener lifecycle tracking.
	kubeClient      client.Client
	defaultRegion   string
	accessKeyID     string
	accessKeySecret string
	// testEndpoint and testHTTPClient are populated only in unit tests.
	testEndpoint   string
	testHTTPClient dara.HttpClient
	throttler      throttle.RateLimiter
	pollInterval   time.Duration

	// mu protects lazy initialization of regional SDK clients under the same identity.
	mu         sync.Mutex
	nlbClients map[string]*nlbsdk.Client
	albClients map[string]*albsdk.Client

	albVPCCIDRCache *gocache.Cache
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
		blog.Warnf("aliyun api %s throttled for %s", action, waited)
	}
}

var _ cloud.LoadBalance = (*aliyun)(nil)

// NewAliyun creates a provider using the controller's global Aliyun credentials.
func NewAliyun(kubeClient client.Client, defaultRegion string) (cloud.LoadBalance, error) {
	return newAliyun(os.Getenv(EnvNameAliyunAccessKeyID), os.Getenv(EnvNameAliyunAccessKeySecret), kubeClient, defaultRegion)
}

// NewAliyunWithSecret creates a provider using the credentials from a Namespace Secret.
func NewAliyunWithSecret(data map[string][]byte, kubeClient client.Client, defaultRegion string) (
	cloud.LoadBalance, error) {
	accessKeyID, ok := data[EnvNameAliyunAccessKeyID]
	if !ok {
		return nil, fmt.Errorf("lost %s in secret", EnvNameAliyunAccessKeyID)
	}
	accessKeySecret, ok := data[EnvNameAliyunAccessKeySecret]
	if !ok {
		return nil, fmt.Errorf("lost %s in secret", EnvNameAliyunAccessKeySecret)
	}
	return newAliyun(string(accessKeyID), string(accessKeySecret), kubeClient, defaultRegion)
}

// newAliyun validates credentials and constructs an aliyun provider with its own rate limiter.
func newAliyun(accessKeyID, accessKeySecret string, kubeClient client.Client, defaultRegion string) (*aliyun, error) {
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
		defaultRegion:   defaultRegion,
		accessKeyID:     accessKeyID,
		accessKeySecret: accessKeySecret,
		throttler:       throttle.NewTokenBucket(qps, bucketSize),
		nlbClients:      make(map[string]*nlbsdk.Client),
		albClients:      make(map[string]*albsdk.Client),
		pollInterval:    listenerTaskWaitInterval,
		albVPCCIDRCache: gocache.New(albVPCCIDRCacheTTL, albVPCCIDRCacheTTL),
	}, nil
}

// DescribeLoadBalancer finds a load balancer by ID or exact name in the requested region.
// An explicit protocol layer determines the product before resolving names or checking IDs.
// With no layer, an ALB ID selects ALB and all other lookups use NLB.
func (a *aliyun) DescribeLoadBalancer(region, lbID, name, protocolLayer string) (*cloud.LoadBalanceObject, error) {
	product, matches, find, describe := "NLB", isNLBID, a.findNLBByName, a.getNLB
	if protocolLayer == constant.ProtocolLayerApplication || (protocolLayer == "" && isALBID(lbID)) {
		product, matches, find, describe = "ALB", isALBID, a.findALBByName, a.getALB
	} else if protocolLayer != "" && protocolLayer != constant.ProtocolLayerTransport {
		return nil, fmt.Errorf("Aliyun does not support protocol layer %q", protocolLayer)
	}
	if lbID == "" {
		var err error
		lbID, err = find(region, name)
		if err != nil {
			return nil, err
		}
	}
	if !matches(lbID) {
		return nil, fmt.Errorf("an Aliyun %s ID is required, got %q", product, lbID)
	}
	return describe(region, lbID)
}

// findALBByName filters paginated ALB matches by exact name.
func (a *aliyun) findALBByName(region, name string) (string, error) {
	return findRegionalLB(a, region, "ALB", name, a.albClient,
		func(c *albsdk.Client, token string) (*albsdk.ListLoadBalancersResponse, error) {
			return c.ListLoadBalancers(&albsdk.ListLoadBalancersRequest{
				LoadBalancerNames: []*string{dara.String(name)}, MaxResults: dara.Int32(nlbPageSize),
				NextToken: optionalPageToken(token),
			})
		})
}

// findNLBByName requires one exact match across all pages because NLB names are not unique.
func (a *aliyun) findNLBByName(region, name string) (string, error) {
	return findRegionalLB(a, region, "NLB", name, a.nlbClient,
		func(c *nlbsdk.Client, token string) (*nlbsdk.ListLoadBalancersResponse, error) {
			return c.ListLoadBalancers(&nlbsdk.ListLoadBalancersRequest{
				RegionId: dara.String(region), LoadBalancerNames: []*string{dara.String(name)},
				LoadBalancerType: dara.String("network"), MaxResults: dara.Int32(nlbPageSize),
				NextToken: optionalPageToken(token),
			})
		})
}

// findRegionalLB requires one exact name across the complete regional result.
// It returns the shared not-found sentinel for an absent name and rejects ambiguity.
func findRegionalLB[Client, Item any, LB interface {
	*Item
	GetLoadBalancerId() *string
	GetLoadBalancerName() *string
}, Body interface {
	GetLoadBalancers() []LB
	GetNextToken() *string
}, Response interface{ GetBody() Body }](a *aliyun, region, product, name string, open func(string) (Client, error),
	list func(Client, string) (Response, error)) (string, error) {
	var matches []string
	err := pageSDK(a, region, product, "ListLoadBalancers", open, list, func(response Response) string {
		body := response.GetBody()
		for _, item := range body.GetLoadBalancers() {
			if item != nil && value(item.GetLoadBalancerName()) == name {
				matches = append(matches, value(item.GetLoadBalancerId()))
			}
		}
		return value(body.GetNextToken())
	})
	if err != nil {
		return "", fmt.Errorf("list %ss in %s named %q: %w", product, region, name, err)
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%s %q in %s: %w", product, name, region, cloud.ErrLoadbalancerNotFound)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("multiple %ss named %q in %s, use a load balancer ID", product, name, region)
	}
}

// optionalPageToken omits the continuation token from the initial request.
func optionalPageToken(token string) *string {
	if token == "" {
		return nil
	}
	return dara.String(token)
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

// nlbClient returns a cached NLB SDK client for the requested region.
func (a *aliyun) nlbClient(region string) (*nlbsdk.Client, error) {
	return cachedSDKClient(a, region, "NLB", a.nlbClients, nlbsdk.NewClient)
}

func (a *aliyun) albClient(region string) (*albsdk.Client, error) {
	return cachedSDKClient(a, region, "ALB", a.albClients, albsdk.NewClient)
}

// cachedSDKClient reuses a regional client within the selected product's cache.
// A failed initialization leaves the region eligible for another attempt.
func cachedSDKClient[Client any](a *aliyun, region, product string, clients map[string]*Client,
	newClient func(*models.Config) (*Client, error)) (*Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := clients[region]; c != nil {
		return c, nil
	}
	c, err := newClient(a.sdkConfig(region))
	if err != nil {
		return nil, fmt.Errorf("create %s client for region %s: %w", product, region, err)
	}
	clients[region] = c
	return c, nil
}

// getALB maps a confirmed missing ALB to the sentinel used by cache eviction.
func (a *aliyun) getALB(region, id string) (*cloud.LoadBalanceObject, error) {
	c, err := a.albClient(region)
	if err != nil {
		return nil, err
	}
	const action = "GetLoadBalancerAttribute"
	a.acceptRequest(action)
	start := time.Now()
	response, err := c.GetLoadBalancerAttribute(&albsdk.GetLoadBalancerAttributeRequest{LoadBalancerId: dara.String(id)})
	reportRequest("ALB."+action, start, err)
	if isNotFoundError(err, albLBNotFound) {
		return nil, cloud.ErrLoadbalancerNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("query ALB %s: %w", id, err)
	}
	body := response.Body
	lb, err := aliyunLoadBalancer(region, id, "ALB", value(body.LoadBalancerName), value(body.VpcId),
		value(body.DNSName), value(body.AddressType))
	if err != nil {
		return nil, err
	}
	lb.IPs = collectALBZoneIPs(body, lb.Type == "INTERNAL")
	return lb, nil
}

// collectALBZoneIPs prefers a zone's intranet address for an internal ALB when available.
// Primary and IPv6 addresses can repeat across address records and are returned once.
func collectALBZoneIPs(body *albsdk.GetLoadBalancerAttributeResponseBody, internal bool) []string {
	ips := make([]string, 0)
	seen := make(map[string]bool)
	for _, zone := range body.ZoneMappings {
		for _, address := range zone.LoadBalancerAddresses {
			primary := value(address.Address)
			if ip := value(address.IntranetAddress); internal && ip != "" {
				primary = ip
			}
			for _, ip := range []string{primary, value(address.Ipv6Address)} {
				if ip != "" && !seen[ip] {
					seen[ip] = true
					ips = append(ips, ip)
				}
			}
		}
	}
	return ips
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
	lb, err := aliyunLoadBalancer(region, id, "NLB", value(body.LoadBalancerName), value(body.VpcId),
		value(body.DNSName), value(body.AddressType))
	if err != nil {
		return nil, err
	}
	lb.IPs = collectNLBZoneIPs(body)
	return lb, nil
}

// aliyunLoadBalancer normalizes the two products' address types and requires a VPC for backend registration.
func aliyunLoadBalancer(region, id, product, name, vpc, dns, addressType string) (*cloud.LoadBalanceObject, error) {
	if vpc == "" {
		return nil, fmt.Errorf("%s %s must have a VPC", product, id)
	}
	lb := &cloud.LoadBalanceObject{LbID: id, Region: region, Name: name, VPCID: vpc, DNSName: dns}
	switch strings.ToLower(addressType) {
	case "internet":
		lb.Type = "OPEN"
	case "intranet":
		lb.Type = "INTERNAL"
	default:
		return nil, fmt.Errorf("%s %s has unsupported address type %q", product, id, addressType)
	}
	return lb, nil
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

type listenerTask struct {
	owner   string
	product string
	run     func() (string, error)
}

// waitTaskDone advances unfinished listeners once per round before waiting for cloud state.
func (a *aliyun) waitTaskDone(action string, tasks []listenerTask) []cloud.Result {
	results := make([]cloud.Result, len(tasks))
	remaining := len(tasks)
	for attempt := 0; attempt < listenerTaskAttempts && remaining > 0; attempt++ {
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
			} else if attempt == listenerTaskAttempts-1 {
				err = fmt.Errorf("%w waiting to %s Aliyun %s listener %s after %d attempts: %v",
					errWaitTimeout, action, task.product, task.owner, listenerTaskAttempts, err)
			}
			results[i] = cloud.Result{IsError: err != nil, Err: err, Res: id}
		}
	}
	return results
}

func (a *aliyun) ensureListenerTask(region string, l *networkextensionv1.Listener) listenerTask {
	owner := nlbListenerName(l)
	if isALBID(l.Spec.LoadbalancerID) {
		want := normalizeALBEnsure(l)
		return listenerTask{owner: owner, product: "ALB", run: func() (string, error) {
			return a.ensureALB(region, l, want)
		}}
	}
	want, err := normalizeNLBEnsure(l)
	return listenerTask{owner: owner, product: "NLB", run: func() (string, error) {
		if err != nil {
			return "", err
		}
		return a.ensureNLB(region, l, want)
	}}
}

func (a *aliyun) deleteListenerTask(region string, l *networkextensionv1.Listener) listenerTask {
	if l == nil {
		return listenerTask{run: func() (string, error) { return "", errors.New("listener is nil") }}
	}
	owner := nlbListenerName(l)
	if isALBID(l.Spec.LoadbalancerID) {
		return listenerTask{owner: owner, product: "ALB", run: func() (string, error) {
			return "", a.deleteALB(region, l)
		}}
	}
	// Require a UID so NLB deletion only targets owned resources.
	if l.UID == "" {
		return listenerTask{run: func() (string, error) { return "", errors.New("a listener UID is required for NLB deletion") }}
	}
	return listenerTask{owner: owner, product: "NLB", run: func() (string, error) {
		return "", a.deleteNLB(region, l)
	}}
}

// EnsureListener reconciles the target load balancer and waits for the desired state.
func (a *aliyun) EnsureListener(region string, listener *networkextensionv1.Listener) (string, error) {
	if listener == nil {
		return "", errors.New("listener is nil")
	}
	result := a.waitTaskDone("ensure", []listenerTask{a.ensureListenerTask(region, listener)})[0]
	return result.Res, result.Err
}

// DeleteListener deletes and waits for the owned cloud listener and server groups.
func (a *aliyun) DeleteListener(region string, listener *networkextensionv1.Listener) error {
	return a.waitTaskDone("delete", []listenerTask{a.deleteListenerTask(region, listener)})[0].Err
}

// EnsureMultiListeners ensures listeners in rounds and returns their final results.
func (a *aliyun) EnsureMultiListeners(region, _ string, listeners []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	tasks := make([]listenerTask, 0, len(listeners))
	for _, listener := range listeners {
		if listener == nil {
			return nil, errors.New("listener is nil")
		}
		tasks = append(tasks, a.ensureListenerTask(region, listener))
	}
	results := make(map[string]cloud.Result, len(listeners))
	for i, result := range a.waitTaskDone("ensure", tasks) {
		results[listeners[i].Name] = result
	}
	return results, nil
}

// DeleteMultiListeners deletes listeners in rounds and returns any final errors.
func (a *aliyun) DeleteMultiListeners(region, _ string, listeners []*networkextensionv1.Listener) error {
	tasks := make([]listenerTask, 0, len(listeners))
	for _, listener := range listeners {
		tasks = append(tasks, a.deleteListenerTask(region, listener))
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
