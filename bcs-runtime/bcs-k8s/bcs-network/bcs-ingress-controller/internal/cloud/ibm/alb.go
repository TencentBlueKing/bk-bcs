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

// Package ibm implements access to IBM Cloud VPC application load balancers.
// It adapts Kubernetes Ingress, Listener, and PortPool reconciliation to IBM VPC ALB
// listeners, pools, health monitors, forwarding policies, and TLS/SNI routing,
// while enforcing region, CRN, and cluster-VPC ownership boundaries before any write.
package ibm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/IBM/go-sdk-core/v5/core"
	"github.com/IBM/vpc-go-sdk/vpcv1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/eventer"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	// SchemePublic is the Scheme of a public IBM application load balancer.
	SchemePublic = "public"
	// SchemePrivate is the Scheme of a private IBM application load balancer.
	SchemePrivate = "private"
)

// albLocationCRN captures the region segment of a VPC load balancer CRN.
var albLocationCRN = regexp.MustCompile(`^crn:v1:[^:\s]+:[^:\s]+:is:([^:\s]+):a/[^:\s]+:[^:\s]*:load-balancer:[^:\s]+$`)

// ALB is the client of IBM VPC application load balancers.
// It caches per-region VPC SDK clients and optionally uses the Kubernetes client
// to verify that referenced load balancers belong to the same VPC as the IKS cluster.
type ALB struct {
	// ctx is the lifecycle context passed at client initialization.
	ctx context.Context
	// clients caches authenticated VpcV1 SDK clients keyed by region.
	clients *regionClients
	// clusterID scopes deterministic IBM pool and policy names to this BCS cluster.
	clusterID string
	// defaultRegion pins target ALB lookups to the controller's deployment region when non-empty.
	defaultRegion string
	// k8s reads kube-system/ibm-cloud-provider-data for cluster VPC ownership checks.
	k8s client.Client
}

// NewALB creates an ALB client from environment variables.
// It requires IBMCLOUD_API_KEY and honors optional IBMCLOUD_VPC_URL / IBMCLOUD_IAM_URL overrides.
func NewALB(ctx context.Context, cli client.Client, clusterID string) (*ALB, error) {
	apiKey := os.Getenv(EnvNameAPIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("env %s is required", EnvNameAPIKey)
	}
	return newALB(ctx, apiKey, cli, clusterID)
}

// NewALBWithSecret creates an ALB client from the API key stored in a secret.
// Used when credentials are supplied via a Kubernetes Secret rather than process env vars.
func NewALBWithSecret(ctx context.Context, data map[string][]byte, cli client.Client, _ eventer.WatchEventInterface,
	clusterID string) (cloud.LoadBalance, error) {
	v, ok := data[EnvNameAPIKey]
	if !ok {
		return nil, fmt.Errorf("lost %s in secret", EnvNameAPIKey)
	}
	if len(v) == 0 {
		return nil, fmt.Errorf("%s in secret is empty", EnvNameAPIKey)
	}
	alb, err := newALB(ctx, string(v), cli, clusterID)
	if err != nil {
		return nil, err
	}
	return alb, nil
}

// newALB constructs an ALB client using IAM API key authentication and VPC regional endpoints.
func newALB(ctx context.Context, apiKey string, cli client.Client, clusterID string) (*ALB, error) {
	auth, err := newIAMAuthenticator(apiKey, os.Getenv(EnvNameIAMURL))
	if err != nil {
		return nil, err
	}
	return &ALB{ctx: ctx, clients: newRegionClients(auth, os.Getenv(EnvNameVPCURL)), k8s: cli, clusterID: clusterID}, nil
}

// Compile-time assertions ensuring ALB satisfies cloud.LoadBalance and cloud.CleanupDescriber.
var (
	_ cloud.LoadBalance      = (*ALB)(nil)
	_ cloud.CleanupDescriber = (*ALB)(nil)
)

// SetDefaultRegion pins the ALB client to a deployment region and returns the receiver.
func (a *ALB) SetDefaultRegion(region string) *ALB {
	a.defaultRegion = strings.TrimSpace(region)
	return a
}

// IsNamespaced returns false; IBM client uses global or secret-injected credentials.
func (a *ALB) IsNamespaced() bool {
	return false
}

// DescribeLoadBalancer gets an application load balancer by id or name and verifies ownership.
func (a *ALB) DescribeLoadBalancer(region, lbID, name, _ string) (*cloud.LoadBalanceObject, error) {
	return a.describeLB(region, lbID, name, true)
}

// DescribeCleanupLB gets an application load balancer without requiring VPC configmap verification.
func (a *ALB) DescribeCleanupLB(region, lbID, name, _ string) (*cloud.LoadBalanceObject, error) {
	return a.describeLB(region, lbID, name, false)
}

// describeLB fetches the ALB by ID or name, checks CRN/VPC ownership, and maps to LoadBalanceObject.
func (a *ALB) describeLB(region, lbID, name string, checkVPC bool) (*cloud.LoadBalanceObject, error) {
	if a.defaultRegion != "" && region != "" && region != a.defaultRegion {
		return nil, fmt.Errorf("IBM load balancer target region %q does not match deployment region %q",
			region, a.defaultRegion)
	}
	var (
		lb  *vpcv1.LoadBalancer
		err error
	)
	if lbID != "" {
		lb, err = a.loadApplication(region, lbID)
	} else {
		lb, err = a.describeByName(region, name)
	}
	if err != nil {
		return nil, err
	}
	// Ownership verification ensures the ALB resides in the requested region and cluster VPC.
	if err := a.verifyTargetOwnership(region, lb, checkVPC); err != nil {
		return nil, err
	}
	return toLoadBalanceObject(region, lb), nil
}

// DescribeLoadBalancerWithNs ignores namespace and delegates to DescribeLoadBalancer.
func (a *ALB) DescribeLoadBalancerWithNs(_, region, lbID, name, protocolLayer string) (*cloud.LoadBalanceObject, error) {
	return a.DescribeLoadBalancer(region, lbID, name, protocolLayer)
}

// verifyTargetOwnership validates that the ALB CRN region and optional subnet VPC match the cluster.
// Checking CRN and VPC prevents accidental mutations of ALBs outside the cluster scope.
func (a *ALB) verifyTargetOwnership(region string, lb *vpcv1.LoadBalancer, checkVPC bool) error {
	if lb.CRN != nil {
		match := albLocationCRN.FindStringSubmatch(*lb.CRN)
		if match == nil {
			return fmt.Errorf("invalid ALB CRN")
		}
		if match[1] != region {
			return fmt.Errorf("ALB CRN location %q does not match region %q", match[1], region)
		}
	}
	// Cleanup paths and unit stubs without a Kubernetes client skip cluster VPC comparison.
	if !checkVPC || a.k8s == nil {
		return nil
	}
	clusterVPC, err := a.clusterVPC()
	if err != nil {
		return err
	}
	// Pick the first active (non-deleted) subnet attached to the ALB to resolve its VPC.
	var subnetID string
	for _, subnet := range lb.Subnets {
		if id := core.StringNilMapper(subnet.ID); id != "" && subnet.Deleted == nil {
			subnetID = id
			break
		}
	}
	if subnetID == "" {
		return fmt.Errorf("missing ALB subnet reference")
	}
	actualVPC, err := a.readSubnetVPC(region, subnetID)
	if err != nil {
		return err
	}
	// Reject ALBs deployed in another VPC so ingress traffic cannot bind cross-VPC backends.
	if actualVPC != clusterVPC {
		return fmt.Errorf("ALB subnet VPC %q is in a different VPC than cluster VPC %q", actualVPC, clusterVPC)
	}
	return nil
}

// clusterVPC reads the IKS cluster VPC ID from kube-system/ibm-cloud-provider-data.
func (a *ALB) clusterVPC() (string, error) {
	cm := &corev1.ConfigMap{}
	key := client.ObjectKey{Namespace: "kube-system", Name: "ibm-cloud-provider-data"}
	if err := a.k8s.Get(context.Background(), key, cm); err != nil {
		return "", fmt.Errorf("read IBM cluster VPC from ConfigMap %s failed: %w", key, err)
	}
	vpcID := strings.TrimSpace(cm.Data["vpc_id"])
	if vpcID == "" {
		return "", fmt.Errorf("ConfigMap %s has no vpc_id", key)
	}
	return vpcID, nil
}

// readSubnetVPC queries IBM VPC GetSubnet to resolve the owning VPC ID for an ALB subnet.
func (a *ALB) readSubnetVPC(region, subnetID string) (string, error) {
	vpc, err := a.clients.get(region)
	if err != nil {
		return "", err
	}
	getSharedRateLimiter().Accept()
	start := time.Now()
	subnet, resp, sdkErr := vpc.GetSubnetWithContext(context.Background(), vpc.NewGetSubnetOptions(subnetID))
	status, items := 0, 0
	if resp != nil {
		status = resp.StatusCode
	}
	var vpcID string
	if subnet != nil {
		items = 1
		if subnet.VPC != nil {
			vpcID = core.StringNilMapper(subnet.VPC.ID)
		}
	}
	host := vpcHost(vpc)
	diagnostic := classify(opGetSubnet, region, host, sdkErr)
	if sdkErr != nil {
		err = fmt.Errorf("%w: subnet lookup failed", errors.Unwrap(diagnostic))
	} else if vpcID == "" {
		err = fmt.Errorf("%w: subnet has no VPC ID", errRead)
		diagnostic = err
	}
	logSDKCall(opGetSubnet, region, host, subnetID, items, status, start, nil, diagnostic, sdkErr)
	return vpcID, err
}

// loadApplication fetches an ALB by ID and verifies its profile family is application.
// 404 responses from the VPC endpoint (as opposed to IAM token failures) map to ErrLoadbalancerNotFound.
func (a *ALB) loadApplication(region, lbID string) (*vpcv1.LoadBalancer, error) {
	vpc, err := a.clients.get(region)
	if err != nil {
		return nil, err
	}
	host := vpcHost(vpc)
	getSharedRateLimiter().Accept()
	start := time.Now()
	lb, resp, sdkErr := vpc.GetLoadBalancerWithContext(context.Background(), vpc.NewGetLoadBalancerOptions(lbID))
	status, items := 0, 0
	if resp != nil {
		status = resp.StatusCode
	}
	if lb != nil {
		items = 1
	}
	vpcNotFound, err := classifySDKResponse(opGetLoadBalancer, region, host, status, sdkErr)
	if vpcNotFound {
		logSDKCall(opGetLoadBalancer, region, host, lbID, items, status, start, lb, cloud.ErrLoadbalancerNotFound, sdkErr)
		return nil, cloud.ErrLoadbalancerNotFound
	}
	if err == nil && lb == nil {
		err = fmt.Errorf("%w: op=%s region=%s status=%d: empty response", errRead, opGetLoadBalancer, region, status)
	}
	if err == nil {
		err = checkApplicationFamily(lbID, lb)
	}
	logSDKCall(opGetLoadBalancer, region, host, lbID, items, status, start, lb, err, sdkErr)
	if err != nil {
		return nil, err
	}
	return lb, nil
}

// describeByName lists ALBs in the region and requires a unique exact-name match.
func (a *ALB) describeByName(region, name string) (*vpcv1.LoadBalancer, error) {
	vpc, err := a.clients.get(region)
	if err != nil {
		return nil, err
	}
	host := vpcHost(vpc)
	start := time.Now()
	all, sdkErr := listLoadBalancers(vpc)
	if sdkErr != nil {
		err = classify(opListLoadBalancers, region, host, sdkErr)
		logSDKCall(opListLoadBalancers, region, host, name, 0, 0, start, nil, err, sdkErr)
		return nil, err
	}
	// Record matches by exact ALB name; IBM allows duplicate names in one region, so only count == 1 is valid.
	var matched []*vpcv1.LoadBalancer
	for i := range all {
		if all[i].Name != nil && *all[i].Name == name {
			matched = append(matched, &all[i])
		}
	}
	var lb *vpcv1.LoadBalancer
	switch len(matched) {
	case 0:
		// Surface missing target using the standard cross-cloud sentinel.
		err = cloud.ErrLoadbalancerNotFound
	case 1:
		// Ensure the matched ALB is an application load balancer rather than NLB.
		lb = matched[0]
		err = checkApplicationFamily(core.StringNilMapper(lb.ID), lb)
	default:
		// Multiple VPC ALBs can share a name in one region; fail instead of picking arbitrarily.
		err = fmt.Errorf("%w: %d named %q in region %s", errAmbiguousName, len(matched), name, region)
	}
	logSDKCall(opListLoadBalancers, region, host, name, len(all), 0, start, lb, err, nil)
	if err != nil {
		return nil, err
	}
	return lb, nil
}

// checkApplicationFamily rejects NLB or unrecognized load balancer profile families.
func checkApplicationFamily(lbID string, lb *vpcv1.LoadBalancer) error {
	if family := lbFamily(lb); family != vpcv1.LoadBalancerProfileReferenceFamilyApplicationConst {
		return fmt.Errorf("%w: id=%s family=%q", errUnsupportedType, lbID, family)
	}
	return nil
}

// lbFamily safely extracts the profile family string from a LoadBalancer response.
func lbFamily(lb *vpcv1.LoadBalancer) string {
	if lb == nil || lb.Profile == nil {
		return ""
	}
	return core.StringNilMapper(lb.Profile.Family)
}

// toLoadBalanceObject converts an IBM VPC LoadBalancer model into the controller LoadBalanceObject.
// Public ALBs expose public VIPs while private ALBs expose private VIPs, along with DNS hostname.
func toLoadBalanceObject(region string, lb *vpcv1.LoadBalancer) *cloud.LoadBalanceObject {
	obj := &cloud.LoadBalanceObject{
		LbID:    core.StringNilMapper(lb.ID),
		Name:    core.StringNilMapper(lb.Name),
		Region:  region,
		DNSName: core.StringNilMapper(lb.Hostname),
		Scheme:  SchemePrivate,
	}
	if lb.IsPublic != nil && *lb.IsPublic {
		obj.Scheme = SchemePublic
		for _, ip := range lb.PublicIps {
			obj.IPs = append(obj.IPs, core.StringNilMapper(ip.Address))
		}
		return obj
	}
	for _, ip := range lb.PrivateIps {
		obj.IPs = append(obj.IPs, core.StringNilMapper(ip.Address))
	}
	return obj
}

// UptimeCheckURLs returns stable DNS targets for an IBM port binding without an explicit URL list.
func UptimeCheckURLs(item *networkextensionv1.PortBindingItem) ([]string, error) {
	protocol := item.UptimeCheck.Protocol
	if protocol == "" {
		protocol = item.Protocol
	}
	scheme := "http"
	if strings.EqualFold(protocol, constant.ProtocolHTTPS) {
		scheme = "https"
	}
	if len(item.PoolItemLoadBalancers) == 0 {
		return nil, fmt.Errorf("no valid uptime check target for item '%s'", item.GetFullKey())
	}
	urls := make([]string, 0, len(item.PoolItemLoadBalancers))
	for _, lb := range item.PoolItemLoadBalancers {
		if lb.DNSName == "" {
			return nil, fmt.Errorf("IBM load balancer %s has no DNS name for uptime check", lb.LoadbalancerID)
		}
		urls = append(urls, scheme+"://"+lb.DNSName)
	}
	return urls, nil
}

// DescribeBackendStatus reads default and route Pool Member health for every Listener.
// Returns health entries keyed by lbID, deduplicated by listener port, backend endpoint, host, and path.
func (a *ALB) DescribeBackendStatus(region, ns string, lbIDs []string) (
	map[string][]*cloud.BackendHealthStatus, error) {
	vpc, err := a.clients.get(region)
	if err != nil {
		return nil, err
	}
	result := make(map[string][]*cloud.BackendHealthStatus)
	for _, lbID := range lbIDs {
		listeners, err := listListeners(vpc, region, lbID)
		if err != nil {
			return nil, err
		}
		for _, l := range listeners {
			if l.PortMin == nil || l.Protocol == nil {
				continue
			}
			statuses, err := listenerBackendStatus(vpc, region, ns, lbID, l)
			if err != nil {
				return nil, err
			}
			if len(statuses) > 0 {
				result[lbID] = append(result[lbID], statuses...)
			}
		}
	}
	return result, nil
}

// listenerPoolRoutes maps each forward_to_pool policy target pool ID to its matched host/path routes.
// Non-pool actions (such as forward_to_listener on SNI parents) are skipped because health belongs to leaf pools.
func listenerPoolRoutes(vpc *vpcv1.VpcV1, region, lbID string, l vpcv1.LoadBalancerListener) (
	map[string][]cloud.BackendHealthStatus, error) {
	pools := make(map[string][]cloud.BackendHealthStatus)
	policies, err := listPolicies(vpc, region, lbID, core.StringNilMapper(l.ID))
	if err != nil {
		return nil, err
	}
	for _, policy := range policies {
		if core.StringNilMapper(policy.Action) != actionForwardToPool {
			continue
		}
		target, ok := policy.Target.(*vpcv1.LoadBalancerListenerPolicyTarget)
		if !ok || target == nil || core.StringNilMapper(target.ID) == "" {
			continue
		}
		poolID := *target.ID
		rules, err := listRules(vpc, region, lbID, *l.ID, *policy.ID)
		if err != nil {
			return nil, err
		}
		// Aggregate hostname and path conditions attached to this policy into a single route descriptor.
		route := cloud.BackendHealthStatus{}
		for _, rule := range rules {
			switch *rule.Type {
			case ruleHostname:
				route.Host = *rule.Value
			case rulePath:
				route.Path = *rule.Value
			}
		}
		pools[poolID] = append(pools[poolID], route)
	}
	return pools, nil
}

// listenerBackendStatus aggregates member health across default and policy pools on one listener.
// When the same backend appears in multiple pools for a route, the worst health state wins.
// Order of severity: healthy < unknown < unhealthy.
func listenerBackendStatus(vpc *vpcv1.VpcV1, region, ns, lbID string, l vpcv1.LoadBalancerListener) (
	[]*cloud.BackendHealthStatus, error) {
	pools, err := listenerPoolRoutes(vpc, region, lbID, l)
	if err != nil {
		return nil, err
	}
	// Include the listener's default_pool under an empty host/path route when attached.
	if l.DefaultPool != nil && l.DefaultPool.ID != nil {
		pools[*l.DefaultPool.ID] = append(pools[*l.DefaultPool.ID], cloud.BackendHealthStatus{})
	}
	var statuses []*cloud.BackendHealthStatus
	backends := make(map[cloud.BackendHealthStatus]*cloud.BackendHealthStatus)
	// Severity ranking ensures a faulted probe overrides healthy/unknown duplicates for the same key.
	rank := map[string]int{cloud.BackendHealthStatusHealthy: 0,
		cloud.BackendHealthStatusUnknown: 1, cloud.BackendHealthStatusUnhealthy: 2}
	for poolID, routes := range pools {
		members, err := listMembers(vpc, region, lbID, poolID)
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			ip, port := memberTarget(m)
			status := memberHealth(m)
			for _, route := range routes {
				b := cloud.BackendHealthStatus{
					ListenerID: core.StringNilMapper(l.ID), ListenerPort: int(*l.PortMin), Namespace: ns,
					IP: ip, Port: int(port), Protocol: strings.ToUpper(*l.Protocol), Host: route.Host, Path: route.Path,
				}
				if prev := backends[b]; prev != nil {
					if rank[status] > rank[prev.Status] {
						prev.Status = status
					}
					continue
				}
				// Use zero-Status copy as map key so deduplication ignores current status value.
				key := b
				b.Status = status
				backends[key] = &b
				statuses = append(statuses, &b)
			}
		}
	}
	return statuses, nil
}

// memberHealth translates IBM member provisioning and health fields into controller health constants.
// Members not yet in provisioning_status=active always report BackendHealthStatusUnknown.
func memberHealth(m vpcv1.LoadBalancerPoolMember) string {
	if core.StringNilMapper(m.ProvisioningStatus) != statusActive {
		return cloud.BackendHealthStatusUnknown
	}
	switch core.StringNilMapper(m.Health) {
	case vpcv1.LoadBalancerPoolMemberHealthOkConst:
		return cloud.BackendHealthStatusHealthy
	case vpcv1.LoadBalancerPoolMemberHealthFaultedConst:
		return cloud.BackendHealthStatusUnhealthy
	}
	return cloud.BackendHealthStatusUnknown
}
