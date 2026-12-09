/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Package ibm encapsulates IBM Cloud VPC SDK initialization, regional client caching,
// process-wide token bucket rate limiting, structured call logging, and read/write helpers.
package ibm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/throttle"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/metrics"
)

// Default configuration values and IBM VPC SDK operation names used for rate limiting,
// Prometheus telemetry labels, structured call logging, and error classification.
const (
	// EnvNameAPIKey is the required env holding the IBM Cloud API key.
	EnvNameAPIKey = "IBMCLOUD_API_KEY"
	// EnvNameVPCURL is the optional env holding the VPC endpoint; "{region}" is substituted.
	EnvNameVPCURL = "IBMCLOUD_VPC_URL"
	// EnvNameIAMURL is the optional env holding the IAM endpoint.
	EnvNameIAMURL = "IBMCLOUD_IAM_URL"
	// EnvNameRateLimitQPS is the optional IBM VPC API rate limit.
	EnvNameRateLimitQPS = "IBMCLOUD_RATELIMIT_QPS"
	// EnvNameRateLimitBucketSize is the optional IBM VPC API burst budget.
	EnvNameRateLimitBucketSize = "IBMCLOUD_RATELIMIT_BUCKET_SIZE"
	defaultThrottleQPS         = 50
	defaultBucketSize          = 50

	// DefaultVPCEndpointTemplate is used when EnvNameVPCURL is empty.
	DefaultVPCEndpointTemplate = "https://{region}.iaas.cloud.ibm.com/v1"
	regionPlaceholder          = "{region}"

	// VPC ALB SDK read and write operation identifiers.
	opGetLoadBalancer   = "GetLoadBalancer"
	opListLoadBalancers = "ListLoadBalancers"
	opGetSubnet         = "GetSubnet"
	opListPools         = "ListLoadBalancerPools"
	opListMembers       = "ListLoadBalancerPoolMembers"
	opListListeners     = "ListLoadBalancerListeners"
	opListPolicies      = "ListLoadBalancerListenerPolicies"
	opListRules         = "ListLoadBalancerListenerPolicyRules"
	opGetListener       = "GetLoadBalancerListener"
	opCreatePool        = "CreateLoadBalancerPool"
	opUpdatePool        = "UpdateLoadBalancerPool"
	opDeletePool        = "DeleteLoadBalancerPool"
	opCreateMember      = "CreateLoadBalancerPoolMember"
	opUpdateMember      = "UpdateLoadBalancerPoolMember"
	opDeleteMember      = "DeleteLoadBalancerPoolMember"
	opCreateListener    = "CreateLoadBalancerListener"
	opUpdateListener    = "UpdateLoadBalancerListener"
	opDeleteListener    = "DeleteLoadBalancerListener"
	opCreatePolicy      = "CreateLoadBalancerListenerPolicy"
	opUpdatePolicy      = "UpdateLoadBalancerListenerPolicy"
	opDeletePolicy      = "DeleteLoadBalancerListenerPolicy"
	opCreateRule        = "CreateLoadBalancerListenerPolicyRule"
	opUpdateRule        = "UpdateLoadBalancerListenerPolicyRule"
	opDeleteRule        = "DeleteLoadBalancerListenerPolicyRule"
)

// Process-wide shared rate limiter state and DNS-label validation regex for IBM regions.
var (
	sharedRateLimiterOnce sync.Once
	sharedRateLimiter     throttle.RateLimiter
	// regionPattern accepts a single DNS label and prevents host name injection.
	regionPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// getSharedRateLimiter initializes and returns the process-wide token bucket limiter for IBM VPC calls.
func getSharedRateLimiter() throttle.RateLimiter {
	sharedRateLimiterOnce.Do(func() {
		qps, bucket := parseRateLimitConfig()
		sharedRateLimiter = throttle.NewTokenBucket(qps, bucket)
	})
	return sharedRateLimiter
}

// parseRateLimitConfig reads optional QPS and bucket size overrides from environment variables.
// Invalid or non-positive values log a warning and fall back to defaultThrottleQPS / defaultBucketSize.
func parseRateLimitConfig() (int64, int64) {
	qps, bucket := int64(defaultThrottleQPS), int64(defaultBucketSize)
	if raw := os.Getenv(EnvNameRateLimitQPS); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err != nil || parsed <= 0 {
			blog.Warnf("invalid %s=%q, using default %d", EnvNameRateLimitQPS, raw, defaultThrottleQPS)
		} else {
			qps = parsed
		}
	}
	if raw := os.Getenv(EnvNameRateLimitBucketSize); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err != nil || parsed <= 0 {
			blog.Warnf("invalid %s=%q, using default %d", EnvNameRateLimitBucketSize, raw, defaultBucketSize)
		} else {
			bucket = parsed
		}
	}
	return qps, bucket
}

// newIAMAuthenticator creates an IBM Cloud IAM token authenticator for the given API key and IAM URL.
func newIAMAuthenticator(apiKey, iamURL string) (*core.IamAuthenticator, error) {
	return core.NewIamAuthenticatorBuilder().SetApiKey(apiKey).SetURL(iamURL).Build()
}

// regionClients lazily constructs and caches one vpcv1.VpcV1 SDK client per IBM Cloud region.
// Regional URLs substitute "{region}" into the configured endpoint template.
type regionClients struct {
	auth    core.Authenticator
	tmpl    string
	mu      sync.Mutex
	clients map[string]*vpcv1.VpcV1
}

// newRegionClients initializes a regional VPC client cache using the default template when none is provided.
// Each region client is created on demand on its first call to get(region).
func newRegionClients(auth core.Authenticator, vpcURLTemplate string) *regionClients {
	if vpcURLTemplate == "" {
		vpcURLTemplate = DefaultVPCEndpointTemplate
	}
	return &regionClients{auth: auth, tmpl: vpcURLTemplate, clients: make(map[string]*vpcv1.VpcV1)}
}

// get validates region syntax and returns the cached or newly configured VpcV1 client for that region.
// Rejecting malformed region names blocks DNS/hostname injection in endpoint substitution.
func (c *regionClients) get(region string) (*vpcv1.VpcV1, error) {
	if !regionPattern.MatchString(region) {
		return nil, fmt.Errorf("%w: invalid region %q", errRegion, region)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cli, ok := c.clients[region]; ok {
		return cli, nil
	}
	cli, err := vpcv1.NewVpcV1(&vpcv1.VpcV1Options{
		Authenticator: c.auth,
		URL:           strings.ReplaceAll(c.tmpl, regionPlaceholder, region),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: build client for region %s failed: %v", errRegion, region, err)
	}
	// Apply a bounded 60s HTTP timeout so stalled VPC calls cannot block a worker indefinitely.
	httpClient := core.DefaultHTTPClient()
	httpClient.Timeout = 60 * time.Second
	cli.Service.SetHTTPClient(httpClient)
	c.clients[region] = cli
	return cli, nil
}

// vpcHost extracts the target hostname from the VPC SDK service URL for diagnostics and metrics.
func vpcHost(vpc *vpcv1.VpcV1) string {
	if u, err := url.Parse(vpc.GetServiceURL()); err == nil {
		return u.Host
	}
	return ""
}

// logSDKCall records Prometheus SDK request metrics and emits structured V(3) diagnostic logs.
func logSDKCall(op, region, host, target string, items, status int, start time.Time, lb *vpcv1.LoadBalancer,
	err, sdkErr error) {
	var hp *core.HTTPProblem
	if status == 0 && errors.As(sdkErr, &hp) && hp.Response != nil {
		status = hp.Response.StatusCode
	}
	metrics.ReportLibRequestMetric("ibm", "sdk", op, sdkMetricStatus(err, sdkErr), start)
	family, lbStatus, errText := "-", "-/-", "-"
	if lb != nil {
		family = lbFamily(lb)
		lbStatus = core.StringNilMapper(lb.ProvisioningStatus) + "/" + core.StringNilMapper(lb.OperatingStatus)
	}
	if err != nil {
		errText = err.Error()
	}
	blog.V(3).Infof("ibm sdk op=%s region=%s host=%s target=%s items=%d family=%s lbstatus=%s status=%d cost=%s err=%s",
		op, region, host, target, items, family, lbStatus, status, time.Since(start), errText)
}

// sdkMetricStatus maps SDK errors into standard Prometheus status labels (ok, conflict, ratelimit, timeout, err).
func sdkMetricStatus(err, sdkErr error) string {
	if sdkErr == nil {
		return metrics.LibCallStatusOK
	}
	var netErr net.Error
	switch {
	case errors.Is(err, errConflict):
		return metrics.LibCallStatusConflict
	case errors.Is(err, errRateLimited):
		return metrics.LibCallStatusRateLimited
	case errors.Is(sdkErr, context.DeadlineExceeded) || errors.As(sdkErr, &netErr) && netErr.Timeout():
		return metrics.LibCallStatusTimeout
	}
	return metrics.LibCallStatusErr
}

// finishCall classifies an SDK response, records quota context if present, and logs the call outcome.
func finishCall(op, region, host, target string, items int, start time.Time, resp *core.DetailedResponse,
	err, sdkErr error) (vpcNotFound bool, classifiedErr error) {
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	vpcNotFound, classifiedErr = classifySDKResponse(op, region, host, status, err)
	if classifiedErr != nil {
		logQuotaRef(op, region, target)
	}
	logSDKCall(op, region, host, target, items, status, start, nil, classifiedErr, sdkErr)
	return vpcNotFound, classifiedErr
}

// finishWrite classifies write SDK responses and translates HTTP 409 conflicts into errPending when the parent ALB is busy.
// IBM VPC returns 409 when the ALB or a child resource is concurrently updating, so checking ALB status avoids false failures.
func finishWrite(vpc *vpcv1.VpcV1, op, region, lb, target string, items int, start time.Time,
	resp *core.DetailedResponse, sdkErr error) (vpcNotFound bool, err error) {
	vpcNotFound, err = finishCall(op, region, vpcHost(vpc), target, items, start, resp, sdkErr, sdkErr)
	if err != nil && resp != nil && resp.StatusCode == http.StatusConflict {
		if pErr := parentWritable(vpc, region, lb); errors.Is(pErr, errPending) {
			return vpcNotFound, pErr
		}
	}
	return vpcNotFound, err
}

// callWrite rate-limits and executes a mutating IBM VPC API call with standardized conflict/pending classification.
// The callback executes once the token bucket permits and returns the raw DetailedResponse and SDK error.
func callWrite(vpc *vpcv1.VpcV1, op, region, lb, target string,
	fn func() (*core.DetailedResponse, error)) (bool, error) {
	getSharedRateLimiter().Accept()
	start := time.Now()
	resp, sdkErr := fn()
	items := 0
	if sdkErr == nil {
		items = 1
	}
	return finishWrite(vpc, op, region, lb, target, items, start, resp, sdkErr)
}

// doList rate-limits and executes a collection read API call, guarding against nil collection responses.
// Ensures empty collections return a non-nil slice or explicit error before returning to callers.
func doList[T any](vpc *vpcv1.VpcV1, op, region, target string,
	fn func() ([]T, *core.DetailedResponse, error)) ([]T, error) {
	getSharedRateLimiter().Accept()
	start := time.Now()
	itemsSlice, resp, sdkErr := fn()
	err := sdkErr
	items := 0
	if err == nil && itemsSlice == nil {
		err = fmt.Errorf("incomplete %s collection", op)
	}
	if itemsSlice != nil {
		items = len(itemsSlice)
	}
	if _, classifiedErr := finishCall(op, region, vpcHost(vpc), target, items, start, resp, err, sdkErr); classifiedErr != nil {
		return nil, classifiedErr
	}
	return itemsSlice, nil
}

// listPools lists all backend pools configured on the target IBM VPC load balancer.
func listPools(vpc *vpcv1.VpcV1, region, lbID string) ([]vpcv1.LoadBalancerPool, error) {
	return doList(vpc, opListPools, region, "lb/"+lbID+"/pools", func() ([]vpcv1.LoadBalancerPool, *core.DetailedResponse, error) {
		col, resp, err := vpc.ListLoadBalancerPoolsWithContext(context.Background(), vpc.NewListLoadBalancerPoolsOptions(lbID))
		if col == nil {
			return nil, resp, err
		}
		return col.Pools, resp, err
	})
}

// listMembers lists all pool members currently registered in a specific pool.
func listMembers(vpc *vpcv1.VpcV1, region, lbID, poolID string) ([]vpcv1.LoadBalancerPoolMember, error) {
	target := "lb/" + lbID + "/pools/" + poolID + "/members"
	return doList(vpc, opListMembers, region, target, func() ([]vpcv1.LoadBalancerPoolMember, *core.DetailedResponse, error) {
		col, resp, err := vpc.ListLoadBalancerPoolMembersWithContext(context.Background(),
			vpc.NewListLoadBalancerPoolMembersOptions(lbID, poolID))
		if col == nil {
			return nil, resp, err
		}
		return col.Members, resp, err
	})
}

// listListeners lists all listeners on the ALB and checks that required ID, protocol, and port fields are populated.
// Rejects incomplete SDK entries early with errRead before listener matching or patching runs.
func listListeners(vpc *vpcv1.VpcV1, region, lbID string) ([]vpcv1.LoadBalancerListener, error) {
	all, err := doList(vpc, opListListeners, region, "lb/"+lbID+"/listeners", func() ([]vpcv1.LoadBalancerListener, *core.DetailedResponse, error) {
		col, resp, err := vpc.ListLoadBalancerListenersWithContext(context.Background(),
			vpc.NewListLoadBalancerListenersOptions(lbID))
		if col == nil {
			return nil, resp, err
		}
		return col.Listeners, resp, err
	})
	if err != nil {
		return nil, err
	}
	// Sanity-check every returned listener object before callers dereference PortMin/PortMax.
	for _, l := range all {
		if core.StringNilMapper(l.ID) == "" || core.StringNilMapper(l.Protocol) == "" || !validListenerRange(l) {
			return nil, fmt.Errorf("%w: listener %s has incomplete identity or invalid port range",
				errRead, core.StringNilMapper(l.ID))
		}
	}
	return all, nil
}

// listPolicies lists all forwarding policies on a listener and validates required identity and priority fields.
// Policies missing ID, Name, or Priority indicate malformed API payloads and abort reconciliation.
func listPolicies(vpc *vpcv1.VpcV1, region, lb, listener string) ([]vpcv1.LoadBalancerListenerPolicy, error) {
	target := "lb/" + lb + "/listeners/" + listener + "/policies"
	all, err := doList(vpc, opListPolicies, region, target, func() ([]vpcv1.LoadBalancerListenerPolicy, *core.DetailedResponse, error) {
		col, resp, err := vpc.ListLoadBalancerListenerPoliciesWithContext(context.Background(),
			vpc.NewListLoadBalancerListenerPoliciesOptions(lb, listener))
		if col == nil {
			return nil, resp, err
		}
		return col.Policies, resp, err
	})
	if err != nil {
		return nil, err
	}
	// Ensure priority pointer is present before policy slot tracking runs.
	for _, v := range all {
		if core.StringNilMapper(v.ID) == "" || core.StringNilMapper(v.Name) == "" || v.Priority == nil {
			return nil, fmt.Errorf("%w: incomplete policy %s", errRead, core.StringNilMapper(v.ID))
		}
	}
	return all, nil
}

// listRules lists all matching rules under one listener policy and validates their type, condition, and value fields.
// Ensures subsequent rule diffing never dereferences nil Value pointers.
func listRules(vpc *vpcv1.VpcV1, region, lb, listener, policy string) ([]vpcv1.LoadBalancerListenerPolicyRule, error) {
	target := "lb/" + lb + "/listeners/" + listener + "/policies/" + policy + "/rules"
	all, err := doList(vpc, opListRules, region, target, func() ([]vpcv1.LoadBalancerListenerPolicyRule, *core.DetailedResponse, error) {
		col, resp, err := vpc.ListLoadBalancerListenerPolicyRulesWithContext(context.Background(),
			vpc.NewListLoadBalancerListenerPolicyRulesOptions(lb, listener, policy))
		if col == nil {
			return nil, resp, err
		}
		return col.Rules, resp, err
	})
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if core.StringNilMapper(r.ID) == "" || core.StringNilMapper(r.Type) == "" ||
			core.StringNilMapper(r.Condition) == "" || r.Value == nil {
			return nil, fmt.Errorf("%w: rule %q has incomplete identity", errRead, core.StringNilMapper(r.ID))
		}
	}
	return all, nil
}

// listLoadBalancers paginates through all IBM VPC load balancers in the target region under the shared rate limiter.
// Each page fetch consumes one token before calling the VPC SDK pager.
func listLoadBalancers(vpc *vpcv1.VpcV1) ([]vpcv1.LoadBalancer, error) {
	pager, err := vpc.NewLoadBalancersPager(&vpcv1.ListLoadBalancersOptions{})
	if err != nil {
		return nil, err
	}
	var all []vpcv1.LoadBalancer
	for pager.HasNext() {
		getSharedRateLimiter().Accept()
		page, err := pager.GetNextWithContext(context.Background())
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
	}
	return all, nil
}

// writableLB verifies the ALB is active, converting transient pending states into errPending for delayed requeue.
// Terminal states (such as failed or maintenance_pending) surface as errWrite.
func writableLB(lb *vpcv1.LoadBalancer) error {
	status := core.StringNilMapper(lb.ProvisioningStatus)
	switch status {
	case statusActive:
		return nil
	case "create_pending", "update_pending", "migrate_pending", statusDeletePending:
		return pending("read lb %s provisioning_status=%s", core.StringNilMapper(lb.ID), status)
	default:
		return fmt.Errorf("%w: lb %s provisioning_status=%q", errWrite, core.StringNilMapper(lb.ID), status)
	}
}

// parentWritable re-reads the parent ALB after a write conflict to detect ongoing asynchronous transitions.
// Returns errPending if the ALB is busy, or ErrLoadbalancerNotFound if it was deleted concurrently.
func parentWritable(vpc *vpcv1.VpcV1, region, lb string) error {
	getSharedRateLimiter().Accept()
	start := time.Now()
	live, resp, err := vpc.GetLoadBalancerWithContext(context.Background(), vpc.NewGetLoadBalancerOptions(lb))
	vpcNotFound, err := finishCall(opGetLoadBalancer, region, vpcHost(vpc), "lb/"+lb, 1, start, resp, err, err)
	if vpcNotFound {
		return cloud.ErrLoadbalancerNotFound
	}
	if err != nil {
		return err
	}
	if live == nil {
		return fmt.Errorf("%w: lb %s empty response", errRead, lb)
	}
	return writableLB(live)
}

// readListener retrieves one listener by ID, returning (nil, nil) on confirmed VPC 404.
// Also validates that the returned listener matches the requested ID and carries a valid port range.
func readListener(vpc *vpcv1.VpcV1, region, lb, id string) (*vpcv1.LoadBalancerListener, error) {
	getSharedRateLimiter().Accept()
	start := time.Now()
	live, resp, err := vpc.GetLoadBalancerListenerWithContext(context.Background(),
		vpc.NewGetLoadBalancerListenerOptions(lb, id))
	sdkErr := err
	items := 0
	if live != nil {
		items = 1
	}
	if err == nil && (live == nil || core.StringNilMapper(live.ID) != id ||
		core.StringNilMapper(live.Protocol) == "" || !validListenerRange(*live)) {
		err = fmt.Errorf("%w: listener %s has incomplete or different identity", errRead, id)
	}
	vpcNotFound, err := finishCall(opGetListener, region, vpcHost(vpc), "lb/"+lb+"/listeners/"+id,
		items, start, resp, err, sdkErr)
	if vpcNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return live, nil
}

// deleteResource waits for an asynchronous deletion to disappear from subsequent reads.
func deleteResource(vpc *vpcv1.VpcV1, op, region, lb, target string,
	status *string,
	fn func() (*core.DetailedResponse, error)) error {
	if core.StringNilMapper(status) == statusDeletePending {
		return pending("%s %s delete in progress", op, target)
	}
	var response *core.DetailedResponse
	vpcNotFound, err := callWrite(vpc, op, region, lb, target, func() (*core.DetailedResponse, error) {
		var sdkErr error
		response, sdkErr = fn()
		return response, sdkErr
	})
	if vpcNotFound {
		return nil
	}
	if err == nil && response != nil && response.StatusCode == http.StatusAccepted {
		return pending("%s %s delete accepted", op, target)
	}
	return err
}
