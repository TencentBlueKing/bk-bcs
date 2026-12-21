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

// Package conflicthandler 判断新增ingress/portpool是否和集群内现有ingress/portpool产生端口冲突
package conflicthandler

import (
	"context"
	"fmt"

	"github.com/pkg/errors"
	"golang.org/x/sync/errgroup"
	k8scorev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

const (
	// 限制并发检查的ingress数量
	concurrentIngressCheckLimit = 5
	poolListenerLBField         = "poolListener.regionLB"
)

// ConflictHandler handle ingress/portPool conflict
type ConflictHandler struct {
	conflictCheckOpen bool // if false, skip all conflict checking
	defaultRegion     string
	IsTCPUDPPortReuse bool

	k8sClient        client.Client
	ingressConverter *generator.IngressConverter

	eventer record.EventRecorder
}

// NewConflictHandler return new conflictHandler
func NewConflictHandler(conflictCheckOpen bool, isTCPUDPPortReuse bool, defaultRegion string, k8sCli client.Client,
	igc *generator.IngressConverter, eventer record.EventRecorder) *ConflictHandler {
	return &ConflictHandler{
		conflictCheckOpen: conflictCheckOpen,
		defaultRegion:     defaultRegion,
		IsTCPUDPPortReuse: isTCPUDPPortReuse,
		k8sClient:         k8sCli,
		ingressConverter:  igc,
		eventer:           eventer,
	}
}

// IndexPoolListeners registers the cache lookup used by PortPool admission.
func (h *ConflictHandler) IndexPoolListeners(ctx context.Context, indexer client.FieldIndexer) error {
	if !h.conflictCheckOpen {
		return nil
	}
	return indexer.IndexField(ctx, &networkextensionv1.Listener{}, poolListenerLBField, poolListenerLBKeys)
}

func poolListenerLBKeys(obj runtime.Object) []string {
	listener := obj.(*networkextensionv1.Listener)
	if listener.Labels[networkextensionv1.LabelKeyForPortPoolListener] != networkextensionv1.LabelValueTrue {
		return nil
	}
	return []string{common.BuildRegionName(listener.GetRegion(), listener.Spec.LoadbalancerID)}
}

// IsIngressConflict return true if new ingress conflict with existed ingress/portpool
func (h *ConflictHandler) IsIngressConflict(ingress *networkextensionv1.Ingress) error {
	if !h.conflictCheckOpen {
		return nil
	}
	lbObjs, err := h.ingressConverter.GetIngressLoadBalancers(ingress)
	if err != nil {
		return err
	}
	return h.IsIngressConflictWithTargets(ingress, lbObjs)
}

// IsIngressConflictWithTargets checks conflicts using already resolved declaration targets.
func (h *ConflictHandler) IsIngressConflictWithTargets(ingress *networkextensionv1.Ingress,
	lbObjs []*cloud.LoadBalanceObject) error {
	if !h.conflictCheckOpen {
		return nil
	}
	res, err := h.getIngressResourceMap(ingress, lbObjs)
	if err != nil {
		return err
	}
	return h.checkConflict(res, constant.KindIngress, ingress.GetNamespace(), ingress.GetName())
}

// IsPortPoolConflict reports conflicts between a PortPool declaration and existing resources.
func (h *ConflictHandler) IsPortPoolConflict(pool *networkextensionv1.PortPool) error {
	if !h.conflictCheckOpen {
		return nil
	}
	res, err := h.getPortPoolResourceMap(pool)
	if err != nil {
		return err
	}
	if err := h.checkConflict(res, constant.KindPortPool, pool.GetNamespace(), pool.GetName()); err != nil {
		return err
	}
	return h.checkConflictWithPoolListeners(res, pool.GetNamespace(), pool.GetName())
}

func (h *ConflictHandler) getIngressResourceMap(ingress *networkextensionv1.Ingress,
	lbObjs []*cloud.LoadBalanceObject) (map[string]*resource, error) {
	// region:lbID => resource
	usedResource := make(map[string]*resource)

	res := h.newResource()
	if projector, ok := h.ingressConverter.GetValidater().(cloud.IngressPortProjector); ok {
		ports, err := projector.ProjectIngressPorts(ingress)
		if err != nil {
			return nil, err
		}
		for _, port := range ports {
			if port.EndPort == port.StartPort+1 {
				res.addPort(port.StartPort, port.Protocol)
			} else {
				res.usedPortSegment = append(res.usedPortSegment, portSegment{
					Start: port.StartPort, End: port.EndPort, Protocols: []string{port.Protocol}})
			}
		}
	} else {
		for _, rule := range ingress.Spec.Rules {
			res.addPort(rule.Port, rule.Protocol)
		}
		for _, mapping := range ingress.Spec.PortMappings {
			istart, iend := common.GetIngressPortMappingRange(mapping)
			res.usedPortSegment = append(res.usedPortSegment, portSegment{
				Start:     istart,
				End:       iend,
				Protocols: []string{mapping.Protocol},
			})
		}
	}
	for _, lbObj := range lbObjs {
		usedResource[common.BuildRegionName(lbObj.Region, lbObj.LbID)] = res
	}
	return usedResource, nil
}

func (h *ConflictHandler) getPortPoolResourceMap(pool *networkextensionv1.PortPool) (map[string]*resource, error) {
	// region:lbID => resource
	usedResource := make(map[string]*resource)

	for _, item := range pool.Spec.PoolItems {
		protocol := common.NormalizePortPoolItemProtocol(item.Protocol, h.ingressConverter.GetCloud())
		seg := portSegment{
			Start:     int(item.StartPort),
			End:       int(item.EndPort),
			Protocols: common.GetPortPoolItemProtocols(protocol),
		}
		for _, lbID := range item.LoadBalancerIDs {
			regionID, err := getRegionLBID(lbID, h.defaultRegion)
			if err != nil {
				return nil, err
			}

			res, ok := usedResource[regionID]
			if !ok {
				res = h.newResource()
			}
			res.usedPortSegment = append(res.usedPortSegment, seg)
			usedResource[regionID] = res
		}
	}

	return usedResource, nil
}

func (h *ConflictHandler) checkConflict(newRes map[string]*resource, newKind, newNamespace, newName string) error {
	err := h.checkConflictWithIngress(newRes, newKind, newNamespace, newName)
	if err != nil {
		return err
	}

	err = h.checkConflictWithPortPool(newRes, newKind, newNamespace, newName)
	if err != nil {
		return err
	}

	return nil
}

// checkConflictWithIngress check if newRes conflict with current ingress
func (h *ConflictHandler) checkConflictWithIngress(requiredResMap map[string]*resource, newKind, newNamespace,
	newName string) error {
	ingressList := &networkextensionv1.IngressList{}
	if err := h.k8sClient.List(context.TODO(), ingressList); err != nil {
		err = errors.Wrapf(err, "k8s api server list failed")
		return err
	}

	// 可能存在问题： 当缓存失效时，遍历所有ingress上的lbID，可能导致对腾讯云API的访问高峰，触发qps限制。
	// 但如果不在GetIngressLoadBalancer方法下加多协程，可能导致一个lb上挂多个clb id时查询超时。
	workGroup := errgroup.Group{}
	// 设置limit避免同时检查多个ingress导致缓存失效时describeLoadBalancer请求过多
	workGroup.SetLimit(concurrentIngressCheckLimit)
	for _, ingress := range ingressList.Items {
		ingress := ingress
		workGroup.Go(func() error {
			if newKind == constant.KindIngress && newNamespace == ingress.GetNamespace() && newName == ingress.GetName() {
				return nil
			}

			// 如果集群中某个ingress的clb失效，可能导致整个集群无法继续工作。 优先跳过检查
			lbObjs, err := h.ingressConverter.GetIngressLoadBalancers(&ingress)
			if err != nil {
				errMsg := fmt.Sprintf("get LoadBalancers for ingress '%s/%s failed, "+
					"please check ingress and its load balancer', err : %s", ingress.GetNamespace(),
					ingress.GetName(), err.Error())
				blog.Errorf(errMsg)
				h.eventer.Event(&ingress, k8scorev1.EventTypeWarning, "ingress get lb failed", errMsg)
				return nil
			}

			var ingressResMap map[string]*resource
			for _, lbObj := range lbObjs {
				regionID := common.BuildRegionName(lbObj.Region, lbObj.LbID)
				requiredRes, ok := requiredResMap[regionID]
				if !ok {
					continue
				}

				// load resource only when need
				if ingressResMap == nil {
					if h.ingressConverter.GetCloud() != constant.CloudIBM {
						lbObjs, err = h.ingressConverter.GetIngressLoadBalancers(&ingress)
						if err != nil {
							return err
						}
					}
					ingressResMap, err = h.getIngressResourceMap(&ingress, lbObjs)
					if err != nil {
						return err
					}
				}
				ingressRes := ingressResMap[regionID]
				if requiredRes.IsConflict(h.IsTCPUDPPortReuse, ingressRes) {
					return errors.Errorf(constant.PortConflictMsg, constant.KindIngress,
						ingress.GetNamespace(), ingress.GetName(), regionID)
				}

			}
			return nil
		})
	}

	return workGroup.Wait()
}

func (h *ConflictHandler) checkConflictWithPortPool(requireResourceMap map[string]*resource, newKind, newNamespace,
	newName string) error {
	portPoolList := &networkextensionv1.PortPoolList{}
	if err := h.k8sClient.List(context.TODO(), portPoolList); err != nil {
		err = errors.Wrapf(err, "k8s api server list failed")
		return err
	}

	for _, portPool := range portPoolList.Items {
		if newKind == constant.KindPortPool && newNamespace == portPool.GetNamespace() && newName == portPool.
			GetName() {
			continue
		}

		poolResourceMap, err := h.getPortPoolResourceMap(&portPool)
		if err != nil {
			return err
		}

		for regionID, res := range poolResourceMap {
			if requireRes, ok := requireResourceMap[regionID]; ok {
				if requireRes.IsConflict(h.IsTCPUDPPortReuse, res) {
					return errors.Errorf(constant.PortConflictMsg, constant.KindPortPool,
						portPool.GetNamespace(), portPool.GetName(), regionID)
				}
			}
		}
	}
	return nil
}

func (h *ConflictHandler) checkConflictWithPoolListeners(required map[string]*resource, namespace, name string) error {
	for regionID, requiredRes := range required {
		listeners := &networkextensionv1.ListenerList{}
		if err := h.k8sClient.List(context.TODO(), listeners, client.MatchingFields{poolListenerLBField: regionID}); err != nil {
			return errors.Wrapf(err, "list PortPool Listeners for %s failed", regionID)
		}
		if err := h.checkPoolListenerClaims(listeners.Items, requiredRes, regionID, namespace, name); err != nil {
			return err
		}
	}
	return nil
}

// checkPoolListenerClaims includes claims still present while their old pool spec drains.
func (h *ConflictHandler) checkPoolListenerClaims(listeners []networkextensionv1.Listener, required *resource,
	regionID, namespace, name string) error {
	for i := range listeners {
		listener := &listeners[i]
		owner := listener.Labels[networkextensionv1.LabelKeyForOwnerName]
		if owner == "" || (listener.Namespace == namespace && owner == name) {
			continue
		}
		segment := portSegment{Start: listener.Spec.Port, End: listener.Spec.EndPort + 1,
			Protocols: []string{listener.Spec.Protocol}}
		if listener.Spec.EndPort == 0 {
			segment.End = segment.Start + 1
		}
		if required.IsConflict(h.IsTCPUDPPortReuse, &resource{usedPortSegment: []portSegment{segment}}) {
			return errors.Errorf(constant.PortConflictMsg, constant.KindPortPool, listener.Namespace, owner, regionID)
		}
	}
	return nil
}
