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
	"errors"
	"fmt"
	"strings"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	gocache "github.com/patrickmn/go-cache"
	"golang.org/x/sync/errgroup"
	k8sappsv1 "k8s.io/api/apps/v1"
	k8scorev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sunstruct "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/listenercontroller"
)

const (
	// 查询loadBalancer并发数限制
	concurrentLBGetLimit = 5
)

// IngressConverterOpt option of listener generator
type IngressConverterOpt struct {
	// DefaultRegion default cloud region for ingress converter
	DefaultRegion string
	// IsTCPUDPPortReuse if true, allow tcp listener and udp listener use same port
	IsTCPUDPPortReuse bool
	// Cloud cloud mod, e.g. tencentcloud aws gcp
	Cloud string
	// ExemptNamespaces namespaces exempt from namespace scope restriction.
	// Ingresses in these namespaces can bind services and workloads across namespaces
	// even when namespace scope is enabled.
	ExemptNamespaces map[string]struct{}
}

// IngressConverter listener generator
type IngressConverter struct {
	// default cloud region for ingress converter
	defaultRegion string
	// crd client
	cli client.Client
	// ingress validater
	ingressValidater cloud.Validater
	// cloud interface for controlling cloud loadbalance
	lbClient cloud.LoadBalance
	// cache for cloud loadbalance id
	lbIDCache *gocache.Cache
	// cache for cloud loadbalance name
	lbNameCache *gocache.Cache
	// if true, allow tcp listener and udp listener use same port
	isTCPUDPPortReuse bool
	// cloud e.g. tencentcloud aws gcp
	cloud string
	// eventer send event
	eventer record.EventRecorder

	listenerHelper *listenercontroller.ListenerHelper
	liConverter    *IngressListenerConverter
}

// NewIngressConverter create ingress generator
func NewIngressConverter(opt *IngressConverterOpt,
	cli client.Client, ingressValidater cloud.Validater, lbClient cloud.LoadBalance,
	listenerHelper *listenercontroller.ListenerHelper, lbIDCache, lbNameCache *gocache.Cache,
	eventer record.EventRecorder) (*IngressConverter,
	error) {
	if opt == nil {
		return nil, fmt.Errorf("option cannot be empty")
	}
	return &IngressConverter{
		defaultRegion:     opt.DefaultRegion,
		isTCPUDPPortReuse: opt.IsTCPUDPPortReuse,
		cloud:             opt.Cloud,
		cli:               cli,
		ingressValidater:  ingressValidater,
		lbClient:          lbClient,
		// set cache expire time
		lbIDCache:      lbIDCache,
		lbNameCache:    lbNameCache,
		listenerHelper: listenerHelper,
		eventer:        eventer,

		liConverter: &IngressListenerConverter{
			Cli:               cli,
			IsNamespaced:      lbClient.IsNamespaced(),
			IsTCPUDPPortReuse: opt.IsTCPUDPPortReuse,
			Eventer:           eventer,
			ExemptNamespaces:  opt.ExemptNamespaces,
			Cloud:             opt.Cloud,
		},
	}, nil
}

// GetCloud returns the configured cloud provider.
func (g *IngressConverter) GetCloud() string {
	return g.cloud
}

// GetValidater returns the configured cloud Validater.
func (g *IngressConverter) GetValidater() cloud.Validater {
	return g.ingressValidater
}

type cleanupDescriberWithNs interface {
	DescribeCleanupLBWithNs(ns, region, lbID, name, protocolLayer string) (*cloud.LoadBalanceObject, error)
}

func (g *IngressConverter) describeLB(ns, region, lbID, name, protocolLayer string, forCleanup bool) (
	*cloud.LoadBalanceObject, error) {
	if g.lbClient.IsNamespaced() {
		if forCleanup {
			if c, ok := g.lbClient.(cleanupDescriberWithNs); ok {
				return c.DescribeCleanupLBWithNs(ns, region, lbID, name, protocolLayer)
			}
		}
		return g.lbClient.DescribeLoadBalancerWithNs(ns, region, lbID, name, protocolLayer)
	}
	if forCleanup {
		if c, ok := g.lbClient.(cloud.CleanupDescriber); ok {
			return c.DescribeCleanupLB(region, lbID, name, protocolLayer)
		}
	}
	return g.lbClient.DescribeLoadBalancer(region, lbID, name, protocolLayer)
}

// get cloud loadbalance info by cloud loadbalance id pair
// regionIDPair "ap-xxxxx:lb-xxxxxx" "arn:aws:elasticloadbalancing:xxx:xxx:xxx"
func (g *IngressConverter) getLoadBalancerByID(ns, regionIDPair, protocolLayer string,
	cleanup bool) (*cloud.LoadBalanceObject, error) {
	bypassCache := g.cloud == constant.CloudIBM
	var lbObj *cloud.LoadBalanceObject
	var err error
	strs := g.splitRegionIDPair(regionIDPair)
	// only has id
	if len(strs) == 1 {
		if !bypassCache && g.lbIDCache != nil {
			if obj, ok := g.lbIDCache.Get(g.defaultRegion + ":" + strs[0]); ok {
				if lbObj, ok = obj.(*cloud.LoadBalanceObject); !ok {
					return nil, fmt.Errorf("get obj from lb id cache is not LoadBalanceObject")
				}
				return lbObj, nil
			}
		}
		lbObj, err = g.describeLB(ns, g.defaultRegion, strs[0], "", protocolLayer, cleanup)
	} else if len(strs) == 2 {
		// region and id
		if !bypassCache && g.lbIDCache != nil {
			if obj, ok := g.lbIDCache.Get(strs[0] + ":" + strs[1]); ok {
				if lbObj, ok = obj.(*cloud.LoadBalanceObject); !ok {
					return nil, fmt.Errorf("get obj from lb id cache is not LoadBalanceObject")
				}
				return lbObj, nil
			}
		}
		lbObj, err = g.describeLB(ns, strs[0], strs[1], "", protocolLayer, cleanup)
	} else {
		// invalid format
		blog.Warnf("lbid %s invalid", regionIDPair)
		return nil, fmt.Errorf("lbid %s invalid", regionIDPair)
	}
	if err != nil {
		return nil, g.targetLookupError(regionIDPair, err)
	}
	if !cleanup {
		g.cacheLoadBalancer(lbObj)
	}
	return lbObj, nil
}

// split regionIDPair
// regionIDPair "ap-xxxxx:lb-xxxxxx" "arn:aws:elasticloadbalancing:xxx:xxx:xxx"
// if regionIDPair has region and id, return 2 string
// else return 1 string
func (g *IngressConverter) splitRegionIDPair(regionIDPair string) []string {
	if a, err := arn.Parse(regionIDPair); err == nil {
		return []string{a.Region, regionIDPair}
	}
	return strings.Split(regionIDPair, ":")
}

// get cloud loadbalance info by cloud loadbalance name pair
// regionNamePair "ap-xxxxx:lbname"
func (g *IngressConverter) getLoadBalancerByName(ns, regionNamePair, protocolLayer string,
	cleanup bool) (*cloud.LoadBalanceObject, error) {
	bypassCache := g.cloud == constant.CloudIBM
	var lbObj *cloud.LoadBalanceObject
	var err error
	strs := strings.Split(regionNamePair, ":")
	// only has name
	if len(strs) == 1 {
		if !bypassCache && g.lbNameCache != nil {
			if obj, ok := g.lbNameCache.Get(g.defaultRegion + ":" + strs[0]); ok {
				if lbObj, ok = obj.(*cloud.LoadBalanceObject); !ok {
					return nil, fmt.Errorf("get obj from lb name cache is not LoadBalanceObject")
				}
				return lbObj, nil
			}
		}
		lbObj, err = g.describeLB(ns, g.defaultRegion, "", strs[0], protocolLayer, cleanup)
	} else if len(strs) == 2 {
		// region and name
		if !bypassCache && g.lbNameCache != nil {
			if obj, ok := g.lbNameCache.Get(regionNamePair); ok {
				if lbObj, ok = obj.(*cloud.LoadBalanceObject); !ok {
					return nil, fmt.Errorf("get obj from lb id cache is not LoadBalanceObject")
				}
				return lbObj, nil
			}
		}
		lbObj, err = g.describeLB(ns, strs[0], "", strs[1], protocolLayer, cleanup)
	} else {
		// invalid format
		blog.Warnf("lbname %s invalid", regionNamePair)
		return nil, fmt.Errorf("lbname %s invalid", regionNamePair)
	}
	if err != nil {
		return nil, g.targetLookupError(regionNamePair, err)
	}
	if !cleanup {
		g.cacheLoadBalancer(lbObj)
	}
	return lbObj, nil
}

func (g *IngressConverter) targetLookupError(target string, err error) error {
	if _, ok := g.ingressValidater.(cloud.MissingLBUpdatePolicy); ok || g.cloud == constant.CloudIBM {
		return fmt.Errorf("found lb %s failed: %w", target, err)
	}
	return fmt.Errorf("found lb %s failed: %s", target, err.Error())
}

func (g *IngressConverter) cacheLoadBalancer(lb *cloud.LoadBalanceObject) {
	if g.lbIDCache != nil {
		g.lbIDCache.SetDefault(lb.Region+":"+lb.LbID, lb)
	}
	if g.lbNameCache != nil {
		g.lbNameCache.SetDefault(lb.Region+":"+lb.Name, lb)
	}
}

// CheckPortPoolTargets verifies load balancer targets for a PortPool declaration.
func (g *IngressConverter) CheckPortPoolTargets(pool *networkextensionv1.PortPool) error {
	for _, item := range pool.Spec.PoolItems {
		for _, lbID := range item.LoadBalancerIDs {
			if _, err := g.getLoadBalancerByID(pool.Namespace, lbID, constant.ProtocolLayerTransport, false); err != nil {
				return fmt.Errorf("PortPool item %q: %w", item.ItemName, err)
			}
		}
	}
	return nil
}

// GetIngressLoadBalancers resolves the declared load balancer targets for an Ingress.
func (g *IngressConverter) GetIngressLoadBalancers(ingress *networkextensionv1.Ingress) ([]*cloud.LoadBalanceObject, error) {
	return g.getIngressTargets(ingress, false)
}

// GetIngressCleanupTargets returns existing targets for cleanup, ignoring only confirmed missing LBs.
func (g *IngressConverter) GetIngressCleanupTargets(ingress *networkextensionv1.Ingress) (
	[]*cloud.LoadBalanceObject, error) {
	return g.getIngressTargets(ingress, g.cloud == constant.CloudIBM)
}

func (g *IngressConverter) getIngressTargets(ingress *networkextensionv1.Ingress,
	cleanup bool) ([]*cloud.LoadBalanceObject, error) {
	ids, byID := ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceIDs]
	names, byName := ingress.Annotations[networkextensionv1.AnnotationKeyForLoadbalanceNames]
	if g.cloud == constant.CloudIBM {
		ids, names = strings.TrimSpace(ids), strings.TrimSpace(names)
		byID, byName = ids != "", names != ""
	}
	if !byID && !byName {
		blog.Errorf("ingress %+v is not associated with lb instance", ingress)
		return nil, fmt.Errorf("ingress %+v is not associated with lb instance", ingress)
	}
	declaration, targetType := names, "lbname"
	read, match := g.getLoadBalancerByName, MatchLbStrWithName
	if byID {
		declaration, targetType = ids, "lbid"
		read = g.getLoadBalancerByID
		match = func(target string) bool { return MatchLbStrWithID(g.cloud, target) }
		if matcher, ok := g.ingressValidater.(cloud.LoadBalancerIDMatcher); ok {
			match = matcher.MatchLBID
		}
	}
	targets := strings.Split(declaration, ",")
	for i, target := range targets {
		if g.cloud == constant.CloudIBM {
			target = strings.TrimSpace(target)
			targets[i] = target
		}
		if !match(target) {
			blog.Warnf("%s %s invalid", targetType, target)
			return nil, fmt.Errorf("%s %s invalid", targetType, target)
		}
	}

	layer := common.GetIngressProtocolLayer(ingress)
	if selector, ok := g.ingressValidater.(cloud.IngressLayerSelector); ok {
		layer = selector.IngressProtocolLayer(ingress)
	}
	return readIngressTargets(targets, cleanup, func(target string) (*cloud.LoadBalanceObject, error) {
		return read(ingress.Namespace, target, layer, cleanup)
	})
}

func readIngressTargets(targets []string, ignoreMissing bool, read func(string) (*cloud.LoadBalanceObject, error)) (
	[]*cloud.LoadBalanceObject, error) {
	lbCh := make(chan *cloud.LoadBalanceObject, len(targets))
	workGroup := &errgroup.Group{}
	workGroup.SetLimit(concurrentLBGetLimit)
	for _, target := range targets {
		workGroup.Go(func() error {
			lb, err := read(target)
			if ignoreMissing && errors.Is(err, cloud.ErrLoadbalancerNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			lbCh <- lb
			return nil
		})
	}

	err := workGroup.Wait()
	close(lbCh)
	if err != nil {
		return nil, err
	}
	var lbs []*cloud.LoadBalanceObject
	for lb := range lbCh {
		lbs = append(lbs, lb)
	}
	return lbs, nil
}

// ProcessUpdateIngress process newly added or updated ingress, return warnings([]string) and error
func (g *IngressConverter) ProcessUpdateIngress(ingress *networkextensionv1.Ingress) ([]string, error) {
	var warnings []string
	warnings = append(warnings, g.CheckIngressServiceAvailable(ingress)...)

	lbObjs, err := g.GetIngressLoadBalancers(ingress)
	if err != nil {
		return warnings, err
	}

	generatedListeners, generatedSegListeners, err := g.liConverter.GenerateListeners(ingress, lbObjs)
	if err != nil {
		return warnings, err
	}

	existedListeners, existedSegListeners, err := g.liConverter.GetExistedListeners(ingress.GetName(),
		ingress.GetNamespace())
	if err != nil {
		return warnings, err
	}
	err = g.syncListeners(ingress.GetName(), ingress.GetNamespace(),
		existedListeners, generatedListeners, existedSegListeners, generatedSegListeners)
	if err != nil {
		blog.Errorf("syncListeners listener of ingress %s/%s failed, err %s",
			ingress.GetName(), ingress.GetNamespace(), err.Error())
		return warnings, fmt.Errorf("syncListeners listener ingress %s/%s failed, err %s",
			ingress.GetName(), ingress.GetNamespace(), err.Error())
	}

	if err = g.patchIngressStatus(ingress, lbObjs); err != nil {
		blog.Errorf("update ingress vips failed, err %s", err.Error())
		return warnings, fmt.Errorf("update ingress vips failed, err %s", err.Error())
	}
	return warnings, nil
}

// update ingress loadbalancers fields
func (g *IngressConverter) patchIngressStatus(ingress *networkextensionv1.Ingress,
	lbs []*cloud.LoadBalanceObject) error {
	newStatus := networkextensionv1.IngressStatus{}
	for _, lb := range lbs {
		newStatus.Loadbalancers = append(newStatus.Loadbalancers, networkextensionv1.IngressLoadBalancer{
			LoadbalancerName: lb.Name,
			LoadbalancerID:   lb.LbID,
			Region:           lb.Region,
			Type:             lb.Type,
			IPs:              lb.IPs,
			DNSName:          lb.DNSName,
			Scheme:           lb.Scheme,
			AWSLBType:        lb.AWSLBType,
		})
	}
	patchStruct := map[string]interface{}{
		"status": newStatus,
	}
	newStatusBytes, err := json.Marshal(patchStruct)
	if err != nil {
		return fmt.Errorf("encoding ingress status to json bytes failed, err %s", err.Error())
	}

	rawPatch := client.RawPatch(k8stypes.MergePatchType, newStatusBytes)
	updatedIngress := &networkextensionv1.Ingress{
		ObjectMeta: k8smetav1.ObjectMeta{
			Name:      ingress.GetName(),
			Namespace: ingress.GetNamespace(),
		},
	}
	err = g.cli.Patch(context.TODO(), updatedIngress, rawPatch, &client.PatchOptions{})
	if err != nil {
		return fmt.Errorf("pactch ingress %s/%s status to k8s apiserver failed, err %s",
			ingress.GetName(), ingress.GetNamespace(), err.Error())
	}
	return nil
}

// ProcessDeleteIngress  process deleted ingress
func (g *IngressConverter) ProcessDeleteIngress(ingressName, ingressNamespace string) (bool, error) {
	// get existed listeners
	listenerList, segListenerList, err := g.liConverter.GetExistedListeners(ingressName, ingressNamespace)
	if err != nil {
		return true, fmt.Errorf("get listeners of ingress %s/%s failed, err %s", ingressName, ingressNamespace,
			err.Error())
	}
	if len(listenerList) == 0 && len(segListenerList) == 0 {
		blog.Infof("listeners of ingress %s/%s, ingress can be deleted", ingressName, ingressNamespace)
		return false, nil
	}

	g.listenerHelper.SetDeleteListeners(append(listenerList, segListenerList...))

	return true, nil
}

func (g *IngressConverter) deleteListeners(ingressName, ingressNamespace string) error {
	listener := &networkextensionv1.Listener{}
	selector, err := k8smetav1.LabelSelectorAsSelector(k8smetav1.SetAsLabelSelector(k8slabels.Set(map[string]string{
		utils.GenIngressLabelKey(ingressName): networkextensionv1.LabelValueForIngressName,
	})))
	if err != nil {
		blog.Errorf("get selector for deleted ingress %s/%s failed, err %s",
			ingressName, ingressNamespace, err.Error())
		return fmt.Errorf("get selector for deleted ingress %s/%s failed, err %s",
			ingressName, ingressNamespace, err.Error())
	}
	err = g.cli.DeleteAllOf(context.TODO(), listener,
		&client.DeleteAllOfOptions{
			ListOptions: client.ListOptions{
				LabelSelector: selector,
				Namespace:     ingressNamespace,
			},
		})
	if err != nil {
		blog.Errorf("delete listener by label selector %s, err %s", selector.String(), err.Error())
		return fmt.Errorf("delete listener by label selector %s, err %s", selector.String(), err.Error())
	}
	return nil
}

func (g *IngressConverter) syncListeners(ingressName, ingressNamespace string,
	existedListeners, listeners []networkextensionv1.Listener,
	existedSegListeners, segListeners []networkextensionv1.Listener) error {

	adds, dels, olds, news := GetDiffListeners(existedListeners, listeners)
	sadds, sdels, solds, snews := GetDiffListeners(existedSegListeners, segListeners)
	adds = append(adds, sadds...)
	dels = append(dels, sdels...)
	olds = append(olds, solds...)
	news = append(news, snews...)
	for _, del := range dels {
		blog.V(3).Infof("[generator] delete listener %s/%s", del.GetNamespace(), del.GetName())
		err := g.cli.Delete(context.TODO(), &del, &client.DeleteOptions{})
		if err != nil {
			blog.Errorf("delete listener %+v failed, err %s", del, err.Error())
			return fmt.Errorf("delete listener %+v failed, err %s", del, err.Error())
		}
	}
	for _, add := range adds {
		blog.V(3).Infof("[generator] create listener %s/%s", add.GetNamespace(), add.GetName())
		err := g.cli.Create(context.TODO(), &add, &client.CreateOptions{})
		if err != nil {
			blog.Errorf("create listener %+v failed, err %s", add, err.Error())
			return fmt.Errorf("create listener %+v failed, err %s", add, err.Error())
		}
	}
	for index, new := range news {
		blog.V(3).Infof("[generator] update listener %s/%s", new.GetNamespace(), new.GetName())
		new.ResourceVersion = olds[index].ResourceVersion
		new.Status.UptimeCheckStatus = olds[index].Status.UptimeCheckStatus
		err := g.cli.Update(context.TODO(), &new, &client.UpdateOptions{})
		if err != nil {
			blog.Errorf("update listener %+v failed, err %s", new, err.Error())
			return fmt.Errorf("update listener %+v failed, err %s", new, err.Error())
		}
	}
	return nil
}

// CheckIngressServiceAvailable ingress service is unavailable if len([]string) != 0
func (g *IngressConverter) CheckIngressServiceAvailable(ingress *networkextensionv1.Ingress) []string {
	// use set to avoid repeat message
	msgSet := make(map[string]struct{})
	for i, rule := range ingress.Spec.Rules {
		protocol := strings.ToLower(rule.Protocol)
		if common.InLayer4Protocol(protocol) {
			if len(rule.Services) == 0 {
				msgSet[fmt.Sprintf(constant.ValidateMsgEmptySvc, i+1)] = struct{}{}
				continue
			}
			for _, service := range rule.Services {
				svc := &k8scorev1.Service{}
				err := g.cli.Get(context.TODO(), k8stypes.NamespacedName{Namespace: service.ServiceNamespace,
					Name: service.ServiceName}, svc)
				if err != nil {
					if k8serrors.IsNotFound(err) {
						msgSet[fmt.Sprintf(constant.ValidateMsgNotFoundSvc, i+1, service.ServiceNamespace,
							service.ServiceName)] = struct{}{}
					} else {
						blog.Errorf("k8s get resource failed, err: %+v", err)
						msgSet[fmt.Sprintf(constant.ValidateMsgUnknownErr, err)] = struct{}{}
					}
				}
			}
		}

		if common.InLayer7Protocol(protocol) {
			for j, route := range rule.Routes {
				if len(route.Services) == 0 {
					msgSet[fmt.Sprintf(constant.ValidateRouteMsgEmptySvc, i+1, j+1)] = struct{}{}
					continue
				}
				for _, service := range route.Services {
					svc := &k8scorev1.Service{}
					err := g.cli.Get(context.TODO(), k8stypes.NamespacedName{Namespace: service.ServiceNamespace,
						Name: service.ServiceName}, svc)
					if err != nil {
						if k8serrors.IsNotFound(err) {
							msgSet[fmt.Sprintf(constant.ValidateRouteMsgNotFoundSvc, i+1, j+1, service.ServiceNamespace,
								service.ServiceName)] = struct{}{}
						} else {
							blog.Errorf("k8s get resource failed, err: %+v", err)
							msgSet[fmt.Sprintf(constant.ValidateMsgUnknownErr, err)] = struct{}{}
						}
					}
				}
			}
		}
	}

	for i, portMapping := range ingress.Spec.PortMappings {
		if portMapping.WorkloadKind == "" || portMapping.WorkloadName == "" || portMapping.WorkloadNamespace == "" {
			msgSet[fmt.Sprintf(constant.ValidateMsgInvalidWorkload, i+1)] = struct{}{}
			continue
		}

		switch portMapping.WorkloadKind {
		case "GameStatefulSet":
			gsts := &k8sunstruct.Unstructured{}
			gsts.SetGroupVersionKind(schema.GroupVersionKind{
				Group:   "tkex.tencent.com",
				Version: "v1alpha1",
				Kind:    "GameStatefulSet",
			})
			err := g.cli.Get(context.TODO(), k8stypes.NamespacedName{
				Namespace: portMapping.WorkloadNamespace,
				Name:      portMapping.WorkloadName,
			}, gsts)

			if err != nil {
				if k8serrors.IsNotFound(err) {
					msgSet[fmt.Sprintf(constant.ValidateMsgEmptyWorkload, i+1)] = struct{}{}
				} else {
					blog.Errorf("k8s get resource failed, err: %+v", err)
					msgSet[fmt.Sprintf(constant.ValidateMsgUnknownErr, err)] = struct{}{}
				}
			}
		case "StatefulSet":
			sts := &k8sappsv1.StatefulSet{}
			err := g.cli.Get(context.TODO(), k8stypes.NamespacedName{
				Namespace: portMapping.WorkloadNamespace,
				Name:      portMapping.WorkloadName,
			}, sts)
			if err != nil {
				if k8serrors.IsNotFound(err) {
					msgSet[fmt.Sprintf(constant.ValidateMsgEmptyWorkload, i+1)] = struct{}{}
				} else {
					blog.Errorf("k8s get resource failed, err: %+v", err)
					msgSet[fmt.Sprintf(constant.ValidateMsgUnknownErr, err)] = struct{}{}
				}
			}
		default:
			msgSet[fmt.Sprintf("port mapping[%d] has invalid workload kind", i+1)] = struct{}{}
		}
	}

	var msgList []string
	for msg := range msgSet {
		msgList = append(msgList, msg)
	}

	return msgList
}
