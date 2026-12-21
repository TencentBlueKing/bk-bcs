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

//go:generate mockgen -package mock -destination mock/mockcloud.go github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud LoadBalance

package cloud

import (
	"errors"
	"fmt"
	"time"

	k8scorev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/prometheus/client_golang/prometheus"
)

// CertificateExpiryReader lists expiration times for certificates visible to the namespace's cloud identity.
type CertificateExpiryReader interface {
	DescribeCertificateExpiry(namespace string, ids []string) (map[string]int64, error)
}

// LBCacheKey scopes metadata to the credential identity when the client declares one.
func LBCacheKey(lb LoadBalance, namespace, region, target string) string {
	key := region + ":" + target
	if scoped, ok := lb.(interface{ LBCacheNamespace(string) string }); ok {
		if identity := scoped.LBCacheNamespace(namespace); identity != "" {
			return identity + "/" + key
		}
	}
	return key
}

var (
	reqCounter = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bcs_network",
			Subsystem: "ingress_controller",
			Name:      "cloud_request_total",
			Help:      "request total counter",
		},
		[]string{"rpc", "errcode"},
	)

	respTimeSummary = prometheus.NewSummaryVec(
		prometheus.SummaryOpts{
			Namespace: "bcs_network",
			Subsystem: "ingress_controller",
			Name:      "cloud_response_time",
			Help:      "response time(ms) summary.",
		},
		[]string{"rpc"},
	)
)

const (
	// MetricAPISuccess api call is successful
	MetricAPISuccess = "success"
	// MetricAPIFailed api call is failed
	MetricAPIFailed = "failed"
	// BackendHealthStatusHealthy healthy status for backend health
	BackendHealthStatusHealthy = "Healthy"
	// BackendHealthStatusUnhealthy unhealthy status for backend health
	BackendHealthStatusUnhealthy = "Unhealthy"
	// BackendHealthStatusUnknown unknown status for backend health
	BackendHealthStatusUnknown = "Unknown"
)

var (
	// ErrLoadbalancerNotFound error that loadbalancer not found
	ErrLoadbalancerNotFound = fmt.Errorf("loadbalancer not found")
	// ErrLoadbalancerUnsupportedType indicates an unsupported load balancer family.
	ErrLoadbalancerUnsupportedType = errors.New("loadbalancer type unsupported")
	// ErrListenerNotFound error that listener not found
	ErrListenerNotFound = fmt.Errorf("listener not found")
)

func init() {
	metrics.Registry.MustRegister(reqCounter, respTimeSummary)
}

// StatRequest report metrics for rpc requests
func StatRequest(rpc string, errcode string, inTime, outTime time.Time) int64 {
	reqCounter.With(prometheus.Labels{
		"rpc":     rpc,
		"errcode": errcode,
	}).Inc()

	cost := toMSTimestamp(outTime) - toMSTimestamp(inTime)
	respTimeSummary.With(prometheus.Labels{"rpc": rpc}).Observe(float64(cost))

	return cost
}

// toMSTimestamp converts time.Time to millisecond timestamp.
func toMSTimestamp(t time.Time) int64 {
	return t.UnixNano() / 1e6
}

// LoadBalanceObject lb object
type LoadBalanceObject struct {
	LbID   string   `json:"lbID"`
	Region string   `json:"region"`
	Name   string   `json:"name"`
	IPs    []string `json:"ips"`
	// VPCID is the VPC identifier for the load balancer.
	VPCID string `json:"vpcID,omitempty"`
	// LoadBalancerType OPEN or INTERNAL https://cloud.tencent.com/document/api/214/30694#LoadBalancer
	Type string `json:"type,omitempty"`
	// dns for lb
	DNSName string   `json:"dnsName,omitempty"`
	VIPs    []string `json:"vips,omitempty"`
	// LoadBalancerScheme define Internet-facing or Internal. An internet-facing load balancer routes
	// requests from clients to targets over the internet.
	// An internal load balancer routes requests to targets using private IP addresses.
	Scheme string `json:"scheme,omitempty"`
	// AWSLBType define aws lb type, application, network, or gateway
	AWSLBType string `json:"awsLBType,omitempty"`
	// AzureLBType define azure lb type, e.g. loadbalancer, applicationgateway
	AzureLBType string `json:"azureLBType,omitempty"`
}

// BackendHealthStatus health status of cloud loadbalancer backend
type BackendHealthStatus struct {
	ListenerID   string
	ListenerPort int
	Namespace    string
	IP           string
	Port         int
	Protocol     string
	Host         string
	Path         string
	Status       string
}

const (
	// MsgSniDisableUnsupported is returned when the cloud listener has SNI enabled
	// but the desired spec disables it. Tencent Cloud CLB cannot disable SNI online.
	MsgSniDisableUnsupported = "SNI is enabled on the CLB listener but sniSwitch is off in spec; " +
		"Tencent Cloud CLB does not support disabling SNI online; " +
		"delete the rule/listener and recreate with sniSwitch:0"
)

// PendingError marks an operation that is still in progress.
type PendingError struct {
	Message string
	Cause   error
}

// Error returns the pending progress message.
func (e *PendingError) Error() string {
	return e.Message
}

// Unwrap returns the underlying provider error, when present.
func (e *PendingError) Unwrap() error {
	return e.Cause
}

// ListenerEnsureWarning indicates EnsureListener succeeded but a non-fatal
// configuration drift should be surfaced via warning event and listener status.
type ListenerEnsureWarning struct {
	ListenerID string
	Message    string
}

func (e *ListenerEnsureWarning) Error() string {
	return e.Message
}

// IsPending reports whether an error represents normal asynchronous progress.
func IsPending(err error) bool {
	var pending *PendingError
	return errors.As(err, &pending)
}

// Result work failed if isError == true
type Result struct {
	IsError bool
	Err     error
	Res     string
	// Warning carries a non-fatal message (e.g. an SNI change that cannot be applied
	// online). The listener is still considered synced; the message is surfaced to the
	// user via a warning event and the listener status.
	Warning string
}

// LoadBalance interface for clb loadbalancer
type LoadBalance interface {
	// DescribeLoadBalancer get loadbalancer object by id or name
	DescribeLoadBalancer(region, lbID, name, protocolLayer string) (*LoadBalanceObject, error)

	// DescribeLoadBalancerWithNs get loadbalancer object by id or name with namespace specified
	DescribeLoadBalancerWithNs(ns, region, lbID, name, protocolLayer string) (*LoadBalanceObject, error)

	// IsNamespaced if client is namespaced
	IsNamespaced() bool

	// EnsureListener ensure listener to cloud, and get listener info
	EnsureListener(region string, listener *networkextensionv1.Listener) (string, error)

	// DeleteListener delete listener by name
	DeleteListener(region string, listener *networkextensionv1.Listener) error

	// EnsureMultiListeners ensure multiple listeners to cloud
	// 当返回error不为空时，意味着这批listener ensure过程全部失败，
	// 否则， 根据map确认listener ensure是否成功。返回map的key值为listener.name，当map中未包含listener或返回Result中IsError=true
	// 时，说明该listener ensure过程中出现错误。
	EnsureMultiListeners(region, lbID string, listeners []*networkextensionv1.Listener) (map[string]Result, error)

	// DeleteMultiListeners delete multiple listeners
	DeleteMultiListeners(region, lbID string, listeners []*networkextensionv1.Listener) error

	// EnsureSegmentListener ensure segment listener
	EnsureSegmentListener(region string, listener *networkextensionv1.Listener) (string, error)

	// EnsureMultiSegmentListeners ensure multi segment listener
	EnsureMultiSegmentListeners(
		region, lbID string, listeners []*networkextensionv1.Listener) (map[string]Result, error)

	// DeleteSegmentListener delete segment listener
	DeleteSegmentListener(region string, listener *networkextensionv1.Listener) error

	// DescribeBackendStatus describe backend status
	DescribeBackendStatus(region, ns string, lbIDs []string) (map[string][]*BackendHealthStatus, error)
}

// BackendHealthNamespaceScope reports whether backend health results are scoped to the requested namespace.
type BackendHealthNamespaceScope interface {
	BackendHealthScopedByNamespace() bool
}

// Validater validate parameter for cloud loadbalancer
type Validater interface {
	// IsIngressValid check bcs ingress parameter
	IsIngressValid(ingress *networkextensionv1.Ingress) (isValid bool, msg string)

	// CheckNoConflictsInIngress return true, if there is no conflicts in ingress itself
	CheckNoConflictsInIngress(ingress *networkextensionv1.Ingress) (isConflicts bool, msg string)
}

// PortRange represents a half-open [StartPort, EndPort) port range and protocol projected from an Ingress.
type PortRange struct {
	// StartPort is the inclusive lower bound of the port range.
	StartPort int
	// EndPort is the exclusive upper bound of the port range.
	EndPort int
	// Protocol is the listener protocol associated with this port range.
	Protocol string
}

// CleanupDescriber is an optional interface for load balancer clients that can resolve
// target load balancers during resource cleanup without strict VPC ownership checks.
type CleanupDescriber interface {
	// DescribeCleanupLB retrieves a load balancer object by ID or name for cleanup operations.
	DescribeCleanupLB(region, lbID, name, protocolLayer string) (*LoadBalanceObject, error)
}

// PortPoolValidater is an optional interface for cloud-specific PortPool validation.
type PortPoolValidater interface {
	// ValidatePortPool validates cloud-specific constraints on a PortPool declaration.
	ValidatePortPool(pool *networkextensionv1.PortPool) error
}

// IngressPortProjector is an optional interface for projecting effective port ranges from an Ingress.
type IngressPortProjector interface {
	// ProjectIngressPorts projects effective half-open port ranges declared by an Ingress.
	ProjectIngressPorts(ingress *networkextensionv1.Ingress) ([]PortRange, error)
}

// PodPortValidater is an optional interface for validating Pod hostPort requirements for PortPool binding.
type PodPortValidater interface {
	// ValidatePodPortEntry validates a single Pod port entry against cloud-specific requirements.
	ValidatePodPortEntry(pod *k8scorev1.Pod, protocol string, containerPort int, hostPort bool, portLabel string) error

	// ValidatePodHostPortRange validates that Pod exposes a contiguous positive hostPort range.
	ValidatePodHostPortRange(pod *k8scorev1.Pod, startPort, segmentLen int, protocol string, hostPort bool) error
}

// LoadBalancerIDMatcher validates a provider-specific load balancer ID.
type LoadBalancerIDMatcher interface {
	MatchLBID(lbID string) bool
}

// IngressLayerSelector selects the load balancer protocol layer for an Ingress.
type IngressLayerSelector interface {
	IngressProtocolLayer(ingress *networkextensionv1.Ingress) string
}

// MissingLBUpdatePolicy uses the lookup error cause to decide whether an Ingress update can proceed.
type MissingLBUpdatePolicy interface {
	AllowUpdateWithMissingLB(oldIngress, newIngress *networkextensionv1.Ingress, lookupErr error) bool
}

// ListenerDeletionHandler declares that the provider handles missing load balancers during listener deletion.
type ListenerDeletionHandler interface {
	HandlesListenerDeletion() bool
}

// UptimeProbeTargets selects a default protocol and load balancer targets for probes.
type UptimeProbeTargets interface {
	DefaultProbeProtocol(frontend string) string
	UseLBProbeIPs(protocol string) bool
}
