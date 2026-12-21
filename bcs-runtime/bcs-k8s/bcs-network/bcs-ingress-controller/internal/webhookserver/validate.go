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

package webhookserver

import (
	"context"
	"fmt"
	"reflect"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
	v1 "k8s.io/api/admission/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	k8sselection "k8s.io/apimachinery/pkg/selection"
	k8stypes "k8s.io/apimachinery/pkg/types"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (s *Server) checkPortPoolTargetsOnAdmit(newPool, oldPool *networkextensionv1.PortPool,
	found bool, operation v1.Operation) error {
	if s.ingressConverter == nil || s.ingressConverter.GetCloud() != constant.CloudIBM {
		return nil
	}
	if operation == v1.Update && found && finalizerRemoval(oldPool, newPool) &&
		reflect.DeepEqual(oldPool.Spec, newPool.Spec) {
		return nil
	}
	return s.ingressConverter.CheckPortPoolTargets(newPool)
}

func (s *Server) validatePortPool(newPool *networkextensionv1.PortPool, operation v1.Operation) error {
	if err := s.checkPortPool(newPool); err != nil {
		return err
	}
	oldPool := &networkextensionv1.PortPool{}
	found := true
	if err := s.k8sClient.Get(context.Background(), k8stypes.NamespacedName{
		Name:      newPool.GetName(),
		Namespace: newPool.GetNamespace(),
	}, oldPool); err != nil {
		if !k8serrors.IsNotFound(err) {
			return fmt.Errorf("get port pool failed by %s/%s, err %s",
				newPool.GetName(), newPool.GetNamespace(), err.Error())
		}
		found = false
	}
	if found {
		if err := s.checkPortPoolChanges(newPool, oldPool); err != nil {
			return err
		}
	}
	if err := s.checkPortPoolTargetsOnAdmit(newPool, oldPool, found, operation); err != nil {
		return err
	}
	return s.conflictHandler.IsPortPoolConflict(newPool)
}

func (s *Server) checkPortPool(newPool *networkextensionv1.PortPool) error {
	switch newPool.GetAllocatePolicy() {
	case networkextensionv1.PortPoolAllocatePolicyAverage, networkextensionv1.PortPoolAllocatePolicyDefault:
	default:
		return fmt.Errorf("only support allocate policy in ['default', 'average', ''], " +
			"empty policy is regarded as default")
	}
	// key: lbID-port, value: itemName
	lbPortMap := make(map[string]string)
	itemNameMap := make(map[string]struct{})
	for _, item := range newPool.Spec.PoolItems {
		if err := item.Validate(); err != nil {
			return err
		}
		if (item.EndPort-item.StartPort)/item.GetSegmentLength() > constant.MaxPortQuantityForEachLoadbalancer {
			if item.GetSegmentLength() == 1 {
				return fmt.Errorf("too many port for item %s", item.ItemName)
			}
			return fmt.Errorf("too many port segment for item %s", item.ItemName)
		}
		isARN, err := checkPoolItemLBs(s.ingressValidater, newPool, item, lbPortMap, itemNameMap)
		if err != nil {
			return err
		}
		if err := checkPoolItemProtocol(item, isARN); err != nil {
			return err
		}
	}
	if len(newPool.Spec.PoolItems) == 0 {
		if validator, ok := s.ingressValidater.(cloud.PortPoolItemValidater); ok {
			if ok, msg := validator.IsPortPoolItemValid(newPool, nil, ""); !ok {
				return fmt.Errorf("%s", msg)
			}
		}
	}
	if pv, ok := s.ingressValidater.(cloud.PortPoolValidater); ok {
		if err := pv.ValidatePortPool(newPool); err != nil {
			return err
		}
	}
	return nil
}

func checkPoolItemLBs(validater cloud.Validater, newPool *networkextensionv1.PortPool,
	item *networkextensionv1.PortPoolItem, lbPortMap map[string]string,
	itemNameMap map[string]struct{}) (bool, error) {
	if _, ok := itemNameMap[item.ItemName]; ok {
		return false, fmt.Errorf("duplicated item name %s", item.ItemName)
	}
	itemNameMap[item.ItemName] = struct{}{}
	validator, hasProviderValidation := validater.(cloud.PortPoolItemValidater)
	isARN := false
	for _, lbIDStr := range item.LoadBalancerIDs {
		lbID, err := getLbIDFromRegionID(lbIDStr)
		if err != nil {
			return false, fmt.Errorf("lbIDStr %s of item %s is invalid", lbIDStr, item.ItemName)
		}
		if hasProviderValidation {
			if ok, msg := validator.IsPortPoolItemValid(newPool, item, lbIDStr); !ok {
				return false, fmt.Errorf("%s", msg)
			}
		}
		for port := item.StartPort; port < item.EndPort; port++ {
			lbPort := common.GetListenerName(lbID, int(port))
			if itemName, ok := lbPortMap[lbPort]; ok {
				return false, fmt.Errorf("lbID %s of item %s conflicts with id of item %s", lbID, item.ItemName, itemName)
			}
			if arn.IsARN(lbID) {
				isARN = true
			}
			lbPortMap[lbPort] = item.ItemName
		}
	}
	return isARN, nil
}

func checkPoolItemProtocol(item *networkextensionv1.PortPoolItem, isARN bool) error {
	if isARN && item.Protocol != constant.ProtocolTCP && item.Protocol != constant.ProtocolUDP {
		return fmt.Errorf("protocol %s of item %s invalid", item.Protocol, item.ItemName)
	}
	return nil
}

func (s *Server) checkPortPoolChanges(newPool, oldPool *networkextensionv1.PortPool) error {
	oldItemByName := make(map[string]*networkextensionv1.PortPoolItem)
	for _, oldItem := range oldPool.Spec.PoolItems {
		oldItemByName[oldItem.ItemName] = oldItem
	}

	for _, newItem := range newPool.Spec.PoolItems {
		if oldItem, found := oldItemByName[newItem.ItemName]; found {
			if newItem.SegmentLength != oldItem.SegmentLength {
				return fmt.Errorf("segmentLength of item %s cannot be changed", newItem.ItemName)
			}
			if newItem.StartPort != oldItem.StartPort {
				return fmt.Errorf("startPort of item %s cannot be changed", newItem.ItemName)
			}
			if newItem.EndPort < oldItem.EndPort {
				return fmt.Errorf("endPort of item %s can only be increased", newItem.ItemName)
			}
		}
	}
	return nil
}

func (s *Server) checkPortPoolConflicts(newPool *networkextensionv1.PortPool) error {
	portPoolList := &networkextensionv1.PortPoolList{}
	if err := s.k8sClient.List(context.Background(), portPoolList, &client.ListOptions{}); err != nil {
		return fmt.Errorf("list port pool list failed, err %s", err.Error())
	}

	// key: lb-port, value: existedPoolNamespaceName
	lbPortMap := make(map[string]string)
	for _, existedPool := range portPoolList.Items {
		if newPool.GetName() == existedPool.GetName() && newPool.GetNamespace() == existedPool.GetNamespace() {
			continue
		}
		for _, item := range existedPool.Spec.PoolItems {
			for _, lbIDStr := range item.LoadBalancerIDs {
				lbID, err := getLbIDFromRegionID(lbIDStr)
				if err != nil {
					return fmt.Errorf("lbIDStr %s of existed item %s is invalid", item.ItemName, lbIDStr)
				}
				for port := item.StartPort; port < item.EndPort; port++ {
					lbPort := common.GetListenerName(lbID, int(port))
					lbPortMap[lbPort] = existedPool.GetName() + "/" + existedPool.GetNamespace()
				}
			}
		}
	}

	for _, newItem := range newPool.Spec.PoolItems {
		for _, lbIDStr := range newItem.LoadBalancerIDs {
			lbID, err := getLbIDFromRegionID(lbIDStr)
			if err != nil {
				return fmt.Errorf("lbIDStr %s of new item %s is invalid", newItem.ItemName, lbIDStr)
			}
			for port := newItem.StartPort; port < newItem.EndPort; port++ {
				lbPort := common.GetListenerName(lbID, int(port))
				if existedPoolKey, ok := lbPortMap[lbPort]; ok {
					return fmt.Errorf("lbID %s of new item %s is conflict with pool %s",
						lbID, newItem.ItemName, existedPoolKey)
				}
			}
		}
	}
	return nil
}

// There is a time difference between the update of the remote api and the update of the local cache
// when conflicting ingress and portpool are created at the same time, there will be some unexpected behavior
func (s *Server) checkPortPoolConflictWithIngress(newPool *networkextensionv1.PortPool) error {
	existedListenerList := &networkextensionv1.ListenerList{}
	selector := k8slabels.NewSelector()
	requirement, err := k8slabels.NewRequirement(
		networkextensionv1.LabelKeyForPortPoolListener, k8sselection.NotIn, []string{networkextensionv1.LabelValueTrue})
	if err != nil {
		return fmt.Errorf("create new requirement failed, err %s", err.Error())
	}
	selector = selector.Add(*requirement)
	err = s.k8sClient.List(context.Background(), existedListenerList, &client.ListOptions{LabelSelector: selector})
	if err != nil {
		return fmt.Errorf("list existed listener by selector %s failed, err %s", selector.String(), err.Error())
	}
	lbIDMap := make(map[string]struct{})
	for _, listener := range existedListenerList.Items {
		lbIDMap[listener.Spec.LoadbalancerID] = struct{}{}
	}
	for _, newItem := range newPool.Spec.PoolItems {
		for _, lbIDStr := range newItem.LoadBalancerIDs {
			lbID, err := getLbIDFromRegionID(lbIDStr)
			if err != nil {
				return fmt.Errorf("lbIDStr %s of new item %s is invalid", newItem.ItemName, lbIDStr)
			}
			if _, ok := lbIDMap[lbID]; ok {
				return fmt.Errorf("lbIDStr %s of new item %s conflicts with existed ingress listener",
					lbIDStr, newItem.ItemName)
			}
		}
	}
	return nil
}

// this function is used to check portpool's port conflicts with ingress or other portpool
func (s *Server) checkPortPoolConflictWithPort(newPool *networkextensionv1.PortPool) error {
	existedListeners := &networkextensionv1.ListenerList{}
	err := s.k8sClient.List(context.Background(), existedListeners, &client.ListOptions{})
	if err != nil {
		blog.Errorf("list existed listener failed, err %s", err.Error())
		return fmt.Errorf("list existed listener failed, err %s", err.Error())
	}

	// use lbid-port as key of map for check conflicts
	existedListenerMap := make(map[string]networkextensionv1.Listener)
	for index, listener := range existedListeners.Items {
		// listener for port segment
		if listener.Spec.EndPort > 0 {
			for i := listener.Spec.Port; i <= listener.Spec.EndPort; i++ {
				tmpKey := common.GetListenerName(listener.Spec.LoadbalancerID, i)
				existedListenerMap[tmpKey] = existedListeners.Items[index]
			}
			continue
		}
		tmpKey := common.GetListenerName(listener.Spec.LoadbalancerID, listener.Spec.Port)
		existedListenerMap[tmpKey] = existedListeners.Items[index]
	}

	// check port pool every port
	for _, v := range newPool.Spec.PoolItems {
		for i := v.StartPort; i < v.EndPort; i++ {
			for _, lb := range v.LoadBalancerIDs {
				tmpKey := common.GetListenerName(lb, int(i))
				existedListener, ok := existedListenerMap[tmpKey]
				if !ok {
					continue
				}

				// check self
				poolNameValue, okListenerLabel := existedListener.Labels[common.GetPortPoolListenerLabelKey(newPool.Name, v.ItemName)]
				if !okListenerLabel || poolNameValue != networkextensionv1.LabelValueForPortPoolItemName ||
					newPool.Namespace != existedListener.GetNamespace() {
					return fmt.Errorf("lbID %s port %d of item %s is conflict", lb, i, v.ItemName)
				}
			}
		}
	}

	return nil
}
