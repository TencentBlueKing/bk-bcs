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

package generator

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	federationv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/federation/v1"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	k8scorev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/metrics"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
)

// RuleConverter rule converter
type RuleConverter struct {
	// k8s crd client
	cli client.Client
	// loadbalances for rule conveter
	lbs []*cloud.LoadBalanceObject
	// the name of ingress that rule belongs to
	ingressName string
	// the namespace of ingress that rule belongs to
	ingressNamespace string
	// rule info
	rule *networkextensionv1.IngressRule
	// if true, ingress can only select service, endpoint and workload in the same namespace
	isNamespaced bool
	// exemptNamespaces namespaces exempt from namespace scope restriction.
	// Ingresses in these namespaces can bind services and workloads across namespaces
	// even when isNamespaced is true.
	exemptNamespaces map[string]struct{}
	// if true, allow tcp listener and udp listener use same port
	isTCPUDPPortReuse bool
	// eventer send event
	eventer record.EventRecorder

	ingress              *networkextensionv1.Ingress
	cloud                string
	tcpSNIRoutes         bool
	protocolListenerName bool
	requiresHostPort     bool
}

// NewRuleConverter create rule converter
func NewRuleConverter(
	cli client.Client,
	lbs []*cloud.LoadBalanceObject,
	ingress *networkextensionv1.Ingress,
	ingressName string,
	ingressNamespace string,
	rule *networkextensionv1.IngressRule,
	eventer record.EventRecorder) *RuleConverter {

	return &RuleConverter{
		cli:               cli,
		lbs:               lbs,
		ingressName:       ingressName,
		ingressNamespace:  ingressNamespace,
		rule:              rule,
		isNamespaced:      false,
		isTCPUDPPortReuse: false,
		eventer:           eventer,
		ingress:           ingress,
	}
}

// SetNamespaced set namespaced flag
func (rc *RuleConverter) SetNamespaced(isNamespaced bool) {
	rc.isNamespaced = isNamespaced
}

// SetExemptNamespaces set namespaces exempt from namespace scope restriction
func (rc *RuleConverter) SetExemptNamespaces(namespaces map[string]struct{}) {
	rc.exemptNamespaces = namespaces
}

// isIngressNamespaceExempt returns true if the ingress namespace is in the exempt list
func (rc *RuleConverter) isIngressNamespaceExempt() bool {
	if rc == nil || rc.exemptNamespaces == nil {
		return false
	}
	_, ok := rc.exemptNamespaces[rc.ingressNamespace]
	return ok
}

// SetTCPUDPPortReuse set isTCPUDPPortReuse flag
func (rc *RuleConverter) SetTCPUDPPortReuse(isTCPUDPPortReuse bool) {
	rc.isTCPUDPPortReuse = isTCPUDPPortReuse
}

// SetCloud sets the cloud provider used by conversion.
func (rc *RuleConverter) SetCloud(cloud string) {
	rc.cloud = cloud
}

// DoConvert do convert action
func (rc *RuleConverter) DoConvert() ([]networkextensionv1.Listener, error) {
	var retListeners []networkextensionv1.Listener
	protocol := rc.rule.Protocol
	if common.InLayer7Protocol(protocol) {
		for _, lb := range rc.lbs {
			listener, err := rc.generate7LayerListener(lb.Region, lb.LbID)
			if err != nil {
				return nil, err
			}
			retListeners = append(retListeners, *listener)
		}
	} else if common.InLayer4Protocol(protocol) {
		for _, lb := range rc.lbs {
			listener, err := rc.generate4LayerListener(lb.Region, lb.LbID)
			if err != nil {
				return nil, err
			}
			retListeners = append(retListeners, *listener)
		}
	} else {
		blog.Errorf("invalid protocol %s", rc.rule.Protocol)
		return nil, fmt.Errorf("invalid protocol %s", rc.rule.Protocol)
	}
	return retListeners, nil
}

// generate 7 layer listener by rule info
func (rc *RuleConverter) generate7LayerListener(region, lbID string) (*networkextensionv1.Listener, error) {
	li := &networkextensionv1.Listener{}
	li.SetName(common.GetListenerName(lbID, rc.rule.Port))
	li.SetNamespace(rc.ingressNamespace)
	// set ingress name in labels
	// the ingress name in labels is used for checking conficts
	// GenIngressLabelKey keeps key/value within k8s 63-char limit
	ingressLabelKey := utils.GenIngressLabelKey(rc.ingressName)
	li.SetLabels(map[string]string{
		ingressLabelKey: networkextensionv1.LabelValueForIngressName,
		networkextensionv1.LabelKeyForIsSegmentListener: networkextensionv1.LabelValueFalse,
		networkextensionv1.LabelKeyForLoadbalanceID:     GetLabelLBId(lbID),
		networkextensionv1.LabelKeyForLoadbalanceRegion: region,
		networkextensionv1.LabelKeyForOwnerKind:         constant.KindIngress,
		networkextensionv1.LabelKeyForOwnerName:         ingressLabelKey,
	})
	li.Status.Ingress = rc.ingressName
	li.Finalizers = append(li.Finalizers, constant.FinalizerNameBcsIngressController)
	li.Spec.Port = rc.rule.Port
	li.Spec.Protocol = rc.rule.Protocol
	li.Spec.LoadbalancerID = lbID
	li.Spec.Certificate = rc.rule.Certificate
	if rc.rule.ListenerAttribute != nil {
		li.Spec.ListenerAttribute = &networkextensionv1.IngressListenerAttribute{}
		if rc.rule.ListenerAttribute.SniSwitch != 0 {
			li.Spec.ListenerAttribute.SniSwitch = rc.rule.ListenerAttribute.SniSwitch
		}
		if rc.rule.ListenerAttribute.KeepAliveEnable != 0 {
			li.Spec.ListenerAttribute.KeepAliveEnable = rc.rule.ListenerAttribute.KeepAliveEnable
		}
		if rc.rule.ListenerAttribute.UptimeCheck != nil {
			li.Spec.ListenerAttribute.UptimeCheck = rc.rule.ListenerAttribute.UptimeCheck
			if li.IsUptimeCheckEnable() {
				li.Finalizers = append(li.Finalizers, constant.FinalizerNameUptimeCheck)
				li.Labels[networkextensionv1.LabelKeyForUptimeCheckListener] = networkextensionv1.LabelValueTrue
			}
		}
	}

	listenerRules, err := rc.generateListenerRule(rc.rule.Routes)
	if err != nil {
		return nil, err
	}
	li.Spec.Rules = listenerRules
	return li, nil
}

// generate rule of 7 layer listener by rule info
func (rc *RuleConverter) generateListenerRule(l7Routes []networkextensionv1.Layer7Route) (
	[]networkextensionv1.ListenerRule, error) {

	var retListenerRules []networkextensionv1.ListenerRule
	for _, l7Route := range l7Routes {
		liRule := networkextensionv1.ListenerRule{}
		liRule.Domain = l7Route.Domain
		liRule.Path = l7Route.Path
		liRule.ListenerAttribute = l7Route.ListenerAttribute
		liRule.Certificate = l7Route.Certificate
		protocol := rc.rule.Protocol
		if len(l7Route.ForwardType) != 0 {
			protocol = l7Route.ForwardType
		}
		targetGroup, err := rc.generateTargetGroup(protocol, l7Route.Services)
		if err != nil {
			return nil, err
		}
		liRule.TargetGroup = targetGroup
		retListenerRules = append(retListenerRules, liRule)
	}
	return retListenerRules, nil
}

// generate 4 layer listener by rule info
func (rc *RuleConverter) generate4LayerListener(region, lbID string) (*networkextensionv1.Listener, error) {
	li := &networkextensionv1.Listener{}

	li.SetName(rc.layer4ListenerName(lbID))
	li.SetNamespace(rc.ingressNamespace)
	// set ingress name in labels
	// the ingress name in labels is used for checking conficts
	// GenIngressLabelKey keeps key/value within k8s 63-char limit
	ingressLabelKey := utils.GenIngressLabelKey(rc.ingressName)
	li.SetLabels(map[string]string{
		ingressLabelKey: networkextensionv1.LabelValueForIngressName,
		networkextensionv1.LabelKeyForIsSegmentListener: networkextensionv1.LabelValueFalse,
		networkextensionv1.LabelKeyForLoadbalanceID:     GetLabelLBId(lbID),
		networkextensionv1.LabelKeyForLoadbalanceRegion: region,
		networkextensionv1.LabelKeyForOwnerKind:         constant.KindIngress,
		networkextensionv1.LabelKeyForOwnerName:         ingressLabelKey,
	})
	li.Status.Ingress = rc.ingressName
	li.Finalizers = append(li.Finalizers, constant.FinalizerNameBcsIngressController)
	li.Spec.Port = rc.rule.Port
	li.Spec.Protocol = rc.rule.Protocol
	li.Spec.LoadbalancerID = lbID
	if rc.rule.ListenerAttribute != nil {
		li.Spec.ListenerAttribute = rc.rule.ListenerAttribute
		if li.IsUptimeCheckEnable() {
			li.Finalizers = append(li.Finalizers, constant.FinalizerNameUptimeCheck)
			li.Labels[networkextensionv1.LabelKeyForUptimeCheckListener] = networkextensionv1.LabelValueTrue
		}
	}
	if rc.rule.Certificate != nil {
		li.Spec.Certificate = rc.rule.Certificate
	}

	if rc.tcpSNIRoutes {
		rules, err := rc.generateListenerRule(rc.rule.Routes)
		if err != nil {
			return nil, err
		}
		li.Spec.Rules = rules
		if len(rc.rule.Services) == 0 {
			return li, nil
		}
	}

	targetGroup, err := rc.generateTargetGroup(rc.rule.Protocol, rc.rule.Services)
	if err != nil {
		return nil, err
	}
	li.Spec.TargetGroup = targetGroup
	return li, nil
}

func (rc *RuleConverter) layer4ListenerName(lbID string) string {
	if rc.isTCPUDPPortReuse ||
		rc.protocolListenerName {
		return common.GetListenerNameWithProtocol(lbID, rc.rule.Protocol, rc.rule.Port, 0)
	}
	return common.GetListenerName(lbID, rc.rule.Port)
}

// generate target group info
func (rc *RuleConverter) generateTargetGroup(protocol string, routes []networkextensionv1.ServiceRoute) (
	*networkextensionv1.ListenerTargetGroup, error) {

	var retBackends []networkextensionv1.ListenerBackend
	for _, route := range routes {
		switch strings.ToLower(route.GetServiceKind()) {
		case networkextensionv1.ServiceKindNativeService:
			backends, err := rc.generateServiceBackendList(&route)
			if err != nil {
				return nil, err
			}
			retBackends = mergeBackendList(retBackends, backends)
		case networkextensionv1.ServiceKindMultiClusterService:
			backends, err := rc.generateMcsBackendList(&route)
			if err != nil {
				return nil, err
			}
			retBackends = mergeBackendList(retBackends, backends)
		}
	}
	sort.Sort(networkextensionv1.ListenerBackendList(retBackends))
	return &networkextensionv1.ListenerTargetGroup{
		TargetGroupProtocol: protocol,
		Backends:            retBackends,
	}, nil
}

// generate service backend list
func (rc *RuleConverter) generateServiceBackendList(svcRoute *networkextensionv1.ServiceRoute) (
	[]networkextensionv1.ListenerBackend, error) {
	// set namespace when namespaced flag is set
	svcNamespace := svcRoute.ServiceNamespace
	// use ingressNS as default
	if svcNamespace == "" {
		svcNamespace = rc.ingressNamespace
	} else if rc.isNamespaced && !rc.isIngressNamespaceExempt() {
		svcNamespace = rc.ingressNamespace
	}

	// get service
	svc := &k8scorev1.Service{}
	err := rc.cli.Get(context.TODO(), k8stypes.NamespacedName{
		Namespace: svcNamespace,
		Name:      svcRoute.ServiceName,
	}, svc)

	if err != nil {
		if k8serrors.IsNotFound(err) {
			metrics.IncreaseFailMetric(metrics.ObjectIngress, metrics.FailTypeConfigError, rc.ingress.Namespace, rc.ingress.Name)
			rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
				fmt.Sprintf("service '%s/%s' not found", svcNamespace, svcRoute.ServiceName))
			return nil, nil
		}
		return nil, fmt.Errorf("get Service %s/%s failed, err %s",
			svcRoute.ServiceName, svcNamespace, err.Error())
	}
	var svcPort *k8scorev1.ServicePort
	for _, port := range svc.Spec.Ports {
		if port.Port == int32(svcRoute.ServicePort) {
			svcPort = &port
			break
		}
	}
	if svcPort == nil {
		blog.Warnf("port %d is not found in service %s/%s",
			svcRoute.ServicePort, svcRoute.ServiceName, svcNamespace)
		rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
			fmt.Sprintf("port %d is not found in service %s/%s, please add port definition on service",
				svcRoute.ServicePort, svcRoute.ServiceName, svcNamespace))
		metrics.IncreaseFailMetric(metrics.ObjectIngress, metrics.FailTypeConfigError, rc.ingress.Namespace, rc.ingress.Name)
		return nil, nil
	}

	// subset subset only takes effect when directly connected
	// when directly connected
	// * if no subset, use pod list as backends
	// * if there are subsets, use pod from subset, and do merge
	if svcRoute.IsDirectConnect {
		// to pod directly and no subset
		if len(svcRoute.Subsets) == 0 {
			backends, err := rc.getServiceBackendsFromPods(
				svcNamespace, svc.Spec.Selector, svcPort, svcRoute.GetWeight(), svcRoute)
			if err != nil {
				return nil, err
			}
			return backends, nil
		}
		var retBackends []networkextensionv1.ListenerBackend
		// to pod directly and have subset
		for _, subset := range svcRoute.Subsets {
			subsetBackends, err := rc.getSubsetBackends(svc, svcPort, subset, svcRoute)
			if err != nil {
				return nil, err
			}
			retBackends = mergeBackendList(retBackends, subsetBackends)
		}
		return retBackends, nil
	}
	// to node port
	retBackends, err := rc.getNodePortBackends(svc, svcPort, svcRoute.GetWeight())
	if err != nil {
		return nil, err
	}
	return retBackends, nil
}

func (rc *RuleConverter) generateMcsBackendList(svcRoute *networkextensionv1.ServiceRoute) (
	[]networkextensionv1.ListenerBackend, error) {
	if svcRoute.IsDirectConnect == false {
		return nil, fmt.Errorf("serviceKind MultiClusterService can only support DirectConnect")
	}

	// set namespace when namespaced flag is set
	svcNamespace := rc.getServiceNamespace(svcRoute)

	multiClusterService := &federationv1.MultiClusterService{}
	if err := rc.cli.Get(context.TODO(), k8stypes.NamespacedName{
		Namespace: svcNamespace,
		Name:      svcRoute.ServiceName,
	}, multiClusterService); err != nil {
		if k8serrors.IsNotFound(err) {
			rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
				fmt.Sprintf("multiClusterService '%s/%s' not found", svcNamespace, svcRoute.ServiceName))
			return nil, nil
		}
		return nil, fmt.Errorf("get multiClusterService %s/%s failed, err %s",
			svcNamespace, svcRoute.ServiceName, err.Error())
	}

	var svcPort *k8scorev1.ServicePort
	for _, port := range multiClusterService.Spec.Ports {
		if port.Port == int32(svcRoute.ServicePort) {
			svcPort = &port
			break
		}
	}
	if svcPort == nil {
		rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
			fmt.Sprintf("port %d is not found in multiClusterService %s/%s, please add port definition on multiClusterService",
				svcRoute.ServicePort, svcNamespace, svcRoute.ServiceName))
		return nil, nil
	}

	// 遍历所有mEps找到和service对应的eps（MultiClusterService和MultiClusterEndpoints可能不在一个命名空间）
	multiClusterEndpointsList := &federationv1.MultiClusterEndpointSliceList{}
	matchedMultiClusterEpsList := make([]federationv1.MultiClusterEndpointSlice, 0)
	if err := rc.cli.List(context.TODO(), multiClusterEndpointsList); err != nil {
		return nil, fmt.Errorf("list multiClusterEndpoints failed, err %s", err.Error())
	}
	for _, mEps := range multiClusterEndpointsList.Items {
		if mEps.GetRelatedServiceNameSpace() == svcNamespace && mEps.GetRelatedServiceName() == svcRoute.ServiceName {
			matchedMultiClusterEpsList = append(matchedMultiClusterEpsList, mEps)
		}
	}

	if len(matchedMultiClusterEpsList) == 0 {
		blog.Warnf("multiClusterService %s/%s not found related multiClusterEndpoints",
			svcNamespace, svcRoute.ServiceName)
		rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
			fmt.Sprintf("multiClusterService %s/%s not found related multiClusterEndpoints",
				svcNamespace, svcRoute.ServiceName))
		return nil, nil
	}

	retBackends := rc.generateBackends(matchedMultiClusterEpsList, svcPort, svcRoute)

	return retBackends, nil
}

func (rc *RuleConverter) isPortMatch(port federationv1.EndpointPort, svcPort *k8scorev1.ServicePort) bool {
	portMatch := (port.Name != nil && (*port.Name == svcPort.TargetPort.String())) ||
		(port.Port != nil && int(*port.Port) == svcPort.TargetPort.IntValue())
	protocolMatch := port.Protocol != nil && *port.Protocol == svcPort.Protocol
	return portMatch && protocolMatch
}

type backendKey struct {
	ip   string
	port int
}

func (rc *RuleConverter) generateBackends(matchedEps []federationv1.MultiClusterEndpointSlice, svcPort *k8scorev1.ServicePort, svcRoute *networkextensionv1.ServiceRoute) []networkextensionv1.ListenerBackend {
	var backends []networkextensionv1.ListenerBackend
	// Deduplicate by IP+Port across MultiClusterEndpointSlices from different sub-clusters.
	backendMap := make(map[backendKey]struct{})
	for _, mEps := range matchedEps {
		for _, ep := range mEps.Spec.Endpoints {
			for _, port := range ep.Ports {
				if !rc.isPortMatch(port, svcPort) {
					continue
				}
				var newBackend networkextensionv1.ListenerBackend
				if svcRoute.HostPort {
					if port.HostPort == nil || (rc.requiresHostPort && *port.HostPort == 0) {
						blog.Warnf("hostPort is true, but not found related definition in port [%s]",
							svcPort.TargetPort.String())
						rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
							fmt.Sprintf("hostPort is true, but not found related definition in port [%s]",
								svcPort.TargetPort.String()))
						continue
					}
					newBackend = networkextensionv1.ListenerBackend{
						IP:     ep.NodeAddresses[0],
						Port:   int(*port.HostPort),
						Weight: svcRoute.GetWeight(),
					}
				} else {
					newBackend = networkextensionv1.ListenerBackend{
						IP:     ep.Addresses[0],
						Port:   int(*port.Port),
						Weight: svcRoute.GetWeight(),
					}
				}
				key := backendKey{newBackend.IP, newBackend.Port}
				if _, ok := backendMap[key]; ok {
					continue
				}
				backendMap[key] = struct{}{}
				backends = append(backends, newBackend)
			}
		}
	}
	return backends
}

func (rc *RuleConverter) getServiceNamespace(svcRoute *networkextensionv1.ServiceRoute) string {
	if svcRoute.ServiceNamespace == "" {
		return rc.ingressNamespace
	}
	if rc.isNamespaced && !rc.isIngressNamespaceExempt() {
		return rc.ingressNamespace
	}
	return svcRoute.ServiceNamespace
}

func mergeBackendList(
	existedList, newList []networkextensionv1.ListenerBackend) []networkextensionv1.ListenerBackend {

	seen := make(map[backendKey]struct{}, len(existedList)+len(newList))
	for _, backend := range existedList {
		seen[backendKey{backend.IP, backend.Port}] = struct{}{}
	}
	for _, backend := range newList {
		key := backendKey{backend.IP, backend.Port}
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			existedList = append(existedList, backend)
		}
	}
	return existedList
}

// get backends from subset
func (rc *RuleConverter) getSubsetBackends(
	svc *k8scorev1.Service, svcPort *k8scorev1.ServicePort,
	subset networkextensionv1.IngressSubset,
	svcRoute *networkextensionv1.ServiceRoute) (
	[]networkextensionv1.ListenerBackend, error) {
	labels := make(map[string]string)
	for k, v := range svc.Spec.Selector {
		labels[k] = v
	}
	for k, v := range subset.LabelSelector {
		labels[k] = v
	}
	return rc.getServiceBackendsFromPods(svc.GetNamespace(), labels, svcPort,
		subset.GetWeight(), svcRoute)
}

func (rc *RuleConverter) matchPodBackend(pod *k8scorev1.Pod, svcPort *k8scorev1.ServicePort, weight int,
	hostPortMode bool) (networkextensionv1.ListenerBackend, bool) {
	targetInt := int32(svcPort.TargetPort.IntValue())
	targetStr := svcPort.TargetPort.String()
	for _, container := range pod.Spec.Containers {
		for _, port := range container.Ports {
			if port.Protocol != svcPort.Protocol || (port.ContainerPort != targetInt && port.Name != targetStr) {
				continue
			}
			backend := networkextensionv1.ListenerBackend{
				IP:     pod.Status.PodIP,
				Port:   int(port.ContainerPort),
				Weight: weight,
			}
			if hostPortMode {
				backend.IP = pod.Status.HostIP
				backend.Port = int(port.HostPort)
			}
			return backend, true
		}
	}
	return networkextensionv1.ListenerBackend{}, false
}

func (rc *RuleConverter) emitMissingPodPort(pod *k8scorev1.Pod, svcPort *k8scorev1.ServicePort, requireHostPort bool) {
	message := fmt.Sprintf("port %s is not found in pod %s/%s, please add port definition on pod(containerPort)",
		svcPort.TargetPort.String(), pod.Namespace, pod.Name)
	if requireHostPort {
		message = fmt.Sprintf("pod %s/%s has no matching positive hostPort for port %s",
			pod.Namespace, pod.Name, svcPort.TargetPort.String())
	}
	metrics.IncreaseFailMetric(metrics.ObjectIngress, metrics.FailTypeConfigError, rc.ingress.Namespace, rc.ingress.Name)
	rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed, message)
}

func (rc *RuleConverter) appendPodPortBackend(backends []networkextensionv1.ListenerBackend, pod *k8scorev1.Pod,
	svcPort *k8scorev1.ServicePort, backendWeight int, hostPortMode, requireHostPort bool) []networkextensionv1.ListenerBackend {
	if requireHostPort {
		var hostPort int32
		// The shared lookup treats non-UDP protocols as TCP.
		if !rc.requiresHostPort || svcPort.Protocol != k8scorev1.ProtocolSCTP {
			hostPort = common.FindPodHostPort(pod, svcPort.TargetPort, string(svcPort.Protocol))
		}
		if hostPort == 0 {
			rc.emitMissingPodPort(pod, svcPort, true)
			return backends
		}
		return append(backends, networkextensionv1.ListenerBackend{
			IP:     pod.Status.HostIP,
			Port:   int(hostPort),
			Weight: backendWeight,
		})
	}
	// hostPort模式 or 仅指定port名称时，pod上必须定义对应containerPort才能找到对应端口号
	if !hostPortMode && svcPort.TargetPort.IntValue() != 0 {
		return append(backends, networkextensionv1.ListenerBackend{
			IP:     pod.Status.PodIP,
			Port:   int(svcPort.TargetPort.IntValue()),
			Weight: backendWeight,
		})
	}
	if backend, ok := rc.matchPodBackend(pod, svcPort, backendWeight, hostPortMode); ok {
		return append(backends, backend)
	}
	rc.emitMissingPodPort(pod, svcPort, false)
	return backends
}

// get backends from pods
func (rc *RuleConverter) getServiceBackendsFromPods(
	ns string, selectorMap map[string]string,
	svcPort *k8scorev1.ServicePort, weight int,
	svcRoute *networkextensionv1.ServiceRoute) (
	[]networkextensionv1.ListenerBackend, error) {

	podList, err := rc.getPodsByLabels(ns, selectorMap)
	if err != nil {
		return nil, err
	}

	var retBackends []networkextensionv1.ListenerBackend
	isIBM := rc.cloud == constant.CloudIBM
	requireHostPort := (isIBM || rc.requiresHostPort) && svcRoute.HostPort
	for _, pod := range podList {
		if (isIBM && !svcRoute.HostPort) || (requireHostPort && pod.Status.HostIP == "") {
			continue
		}
		if !rc.checkPodNeedHandle(pod) {
			continue
		}
		backendWeight := rc.getPodWeight(pod, weight)
		retBackends = rc.appendPodPortBackend(retBackends, pod, svcPort, backendWeight,
			svcRoute.HostPort, requireHostPort)
	}
	return retBackends, nil
}

// use node port as clb backends
func (rc *RuleConverter) getNodePortBackends(
	svc *k8scorev1.Service, svcPort *k8scorev1.ServicePort, weight int) (
	[]networkextensionv1.ListenerBackend, error) {

	if svcPort.NodePort <= 0 {
		blog.Warnf("get no node port of service %s/%s 's port %+v",
			svc.GetNamespace(), svc.GetName(), svcPort)
		rc.eventf(rc.ingress, k8scorev1.EventTypeWarning, constant.EventIngressBindFailed,
			fmt.Sprintf("get no node port of service %s/%s 's port %+v, "+
				"please check if service type is NodePort or LoadBalancer",
				svc.GetNamespace(), svc.GetName(), svcPort))
		metrics.IncreaseFailMetric(metrics.ObjectIngress, metrics.FailTypeConfigError, rc.ingress.Namespace, rc.ingress.Name)
		return nil, nil
	}

	pods, err := rc.getPodsByLabels(svc.GetNamespace(), svc.Spec.Selector)
	if err != nil {
		return nil, err
	}

	var retBackends []networkextensionv1.ListenerBackend
	backendMap := make(map[backendKey]struct{})
	for _, pod := range pods {
		if len(pod.Status.HostIP) == 0 {
			continue
		}
		key := backendKey{pod.Status.HostIP, int(svcPort.NodePort)}
		if _, ok := backendMap[key]; ok {
			continue
		}
		newBackend := networkextensionv1.ListenerBackend{
			IP:     pod.Status.HostIP,
			Port:   int(svcPort.NodePort),
			Weight: weight,
		}
		backendMap[key] = struct{}{}
		retBackends = append(retBackends, newBackend)
	}
	return retBackends, nil
}

// get pod by labels
func (rc *RuleConverter) getPodsByLabels(ns string, labels map[string]string) ([]*k8scorev1.Pod, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	if rc.isNamespaced && !rc.isIngressNamespaceExempt() {
		ns = rc.ingressNamespace
	}
	podList := &k8scorev1.PodList{}
	err := rc.cli.List(context.Background(), podList, client.MatchingLabels(labels), &client.ListOptions{Namespace: ns})
	if err != nil {
		blog.Errorf("list pod list failed by labels %+v and ns %s, err %s", labels, ns, err.Error())
		return nil, fmt.Errorf("list pod list failed by labels %+v and ns %s, err %s", labels, ns, err.Error())
	}
	var retPods []*k8scorev1.Pod
	for i := 0; i < len(podList.Items); i++ {
		retPods = append(retPods, &podList.Items[i])
	}
	return retPods, nil
}

// get pod clb-weight from annotations
func (rc *RuleConverter) getPodWeight(pod *k8scorev1.Pod, weight int) int {
	backendWeight := rc.getPodAnnotationWeight(pod, weight)
	if pod.DeletionTimestamp != nil {
		backendWeight = 0
	}
	// if container is unready, client should not visit this pod
	if pod.Status.Phase == k8scorev1.PodRunning {
		ready := true
		for _, c := range pod.Status.Conditions {
			if c.Type == k8scorev1.ContainersReady && c.Status != k8scorev1.ConditionTrue {
				ready = false
				break
			}
		}
		if !ready {
			backendWeight = 0
		}
		blog.Infof("pod name %s namespace %s is running, backendWeight: %d", pod.Name, pod.Namespace, backendWeight)
	}
	return backendWeight
}

// get pod clb-weight from annotations
func (rc *RuleConverter) getPodAnnotationWeight(pod *k8scorev1.Pod, weight int) int {
	if clbWeightValue, ok := pod.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceWeight]; ok {
		clbWeight, err := strconv.Atoi(clbWeightValue)
		if err != nil {
			blog.Warnf("get pod %s/%s's clb-weight error: %s", pod.Namespace, pod.Name, err.Error())
			return weight
		}
		err = rc.patchPodLBWeightReady(pod)
		if err != nil {
			blog.Warnf("patch pod %s/%s's clb-weight error: %s", pod.Namespace, pod.Name, err.Error())
			return weight
		}
		return clbWeight
	}
	return weight
}

// patch pod annotations for clb weight, if pod lb weight be set, then switch annotation ready to true
func (rc *RuleConverter) patchPodLBWeightReady(pod *k8scorev1.Pod) error {
	if pod.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceWeightReady] == "true" {
		return nil
	}
	patchStruct := map[string]interface{}{
		"metadata": map[string]interface{}{
			"annotations": map[string]string{
				networkextensionv1.AnnotationKeyForLoadbalanceWeightReady: "true",
			},
		},
	}
	patchData, err := json.Marshal(patchStruct)
	if err != nil {
		return err
	}
	updatePod := &k8scorev1.Pod{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name:      pod.GetName(),
			Namespace: pod.GetNamespace(),
		},
	}
	return rc.cli.Patch(context.TODO(), updatePod, client.RawPatch(k8stypes.MergePatchType, patchData))
}

// return true if pod need to be handled
func (rc *RuleConverter) checkPodNeedHandle(pod *k8scorev1.Pod) bool {
	if pod.Status.Phase != k8scorev1.PodRunning || (rc.cloud != constant.CloudIBM && pod.Status.PodIP == "") {
		return false
	}

	containerAllDown := true
	for _, containerStatus := range pod.Status.ContainerStatuses {
		// if terminated is nil, means container is running or waiting
		if containerStatus.State.Terminated == nil {
			containerAllDown = false
			break
		}
	}
	// if all of pod's containers all down, no need to handle the pod
	if containerAllDown {
		blog.Infof("pod[%s/%s] containers all down, skip...", pod.GetNamespace(), pod.GetName())
		return false
	}
	return true
}

func (rc *RuleConverter) eventf(object runtime.Object, eventtype, reason, messageFmt string, args ...interface{}) {
	if rc.eventer == nil {
		return
	}
	rc.eventer.Eventf(object, eventtype, reason, messageFmt, args...)
}
