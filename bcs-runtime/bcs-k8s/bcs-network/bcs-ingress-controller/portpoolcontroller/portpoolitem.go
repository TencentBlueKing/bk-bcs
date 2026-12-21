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

package portpoolcontroller

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/generator"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
)

// PortPoolItemHandler port pool item
type PortPoolItemHandler struct {
	Cloud        string
	PortPoolName string
	// namespace for port pool item
	Namespace string
	// default region for ingress converter
	DefaultRegion string
	ListenerAttr  *netextv1.IngressListenerAttribute
	// cloud loadbalance client
	LbClient cloud.LoadBalance
	// client for k8s
	K8sClient   client.Client
	lbIDCache   *gocache.Cache
	lbNameCache *gocache.Cache
}

// do something when new port pool item is added
// the returned bool value show that whether it should retry
func (ppih *PortPoolItemHandler) ensurePortPoolItem(
	item *netextv1.PortPoolItem, itemStatus *netextv1.PortPoolItemStatus) (*netextv1.PortPoolItemStatus, bool) {
	protocol := common.NormalizePortPoolItemProtocol(item.Protocol, ppih.Cloud)
	if protocol != item.Protocol {
		normalized := *item
		normalized.Protocol = protocol
		item = &normalized
	}
	if ppih.Cloud == constant.CloudAliyun {
		if waiting := ppih.waitRemovedPoolLBs(item, itemStatus); waiting != nil {
			return waiting, true
		}
	}
	var retItemStatus *netextv1.PortPoolItemStatus
	// New items take their allocation geometry from spec. Existing items preserve the
	// recorded start and segment length when publishing an expanded range.
	if itemStatus == nil {
		retItemStatus = &netextv1.PortPoolItemStatus{
			ItemName:        item.ItemName,
			LoadBalancerIDs: item.LoadBalancerIDs,
			StartPort:       item.StartPort,
			EndPort:         item.EndPort,
			SegmentLength:   item.SegmentLength,
			External:        item.External,
		}
	} else {
		// endport can be increased
		retItemStatus = itemStatus.DeepCopy()
		retItemStatus.EndPort = item.EndPort
		retItemStatus.External = item.External
		retItemStatus.LoadBalancerIDs = item.LoadBalancerIDs
	}
	retItemStatus.Protocol = common.GetPortPoolItemProtocols(item.Protocol)
	lbObjList, err := ppih.getItemLoadBalancers(item)
	if err != nil {
		blog.Warnf("port pool item %s become %s, err %s",
			item.ItemName, constant.PortPoolItemStatusNotReady, err.Error())
		retItemStatus.Status = constant.PortPoolItemStatusNotReady
		retItemStatus.Message = poolItemMessage(err.Error())
		return retItemStatus, true
	}
	retItemStatus.PoolItemLoadBalancers = lbObjList

	return ppih.reconcileAllSlots(item, retItemStatus, lbObjList)
}

func (ppih *PortPoolItemHandler) reconcileAllSlots(item *netextv1.PortPoolItem, retItemStatus *netextv1.PortPoolItemStatus,
	lbObjList []*netextv1.IngressLoadBalancer) (*netextv1.PortPoolItemStatus, bool) {
	var errMsgs []string
	for _, lbObj := range lbObjList {
		if err := ppih.ensureListeners(lbObj.Region, lbObj.LoadbalancerID, item); err != nil {
			blog.Warnf("listeners of loadbalance %s not all ready, err %s", lbObj.LoadbalancerID, err.Error())
			errMsgs = append(errMsgs, fmt.Sprintf("lb %s: %s", lbObj.LoadbalancerID, err.Error()))
		}
	}
	// Report every failing load balancer so readiness covers the entire pool item.
	if len(errMsgs) != 0 {
		retItemStatus.Message = poolItemMessage(strings.Join(errMsgs, ";"))
		retItemStatus.Status = constant.PortPoolItemStatusNotReady
		return retItemStatus, true
	}
	retItemStatus.Message = constant.PortPoolItemMessageReady
	retItemStatus.Status = constant.PortPoolItemStatusReady
	return retItemStatus, false
}

func poolItemMessage(message string) string {
	const limit = 1024
	if len(message) <= limit {
		return message
	}
	end := limit - len("...")
	for end > 0 && !utf8.RuneStart(message[end]) {
		end--
	}
	return message[:end] + "..."
}

// waitRemovedPoolLBs keeps the previous LB locations until their listeners and finalizers are gone.
func (ppih *PortPoolItemHandler) waitRemovedPoolLBs(item *netextv1.PortPoolItem,
	old *netextv1.PortPoolItemStatus) *netextv1.PortPoolItemStatus {
	if old == nil {
		return nil
	}
	type target struct{ region, id string }
	kept := make(map[target]bool, len(item.LoadBalancerIDs))
	for _, address := range item.LoadBalancerIDs {
		region, id, _ := ppih.poolLBRegionID(address)
		kept[target{region, id}] = true
	}
	var wait []string
	for _, lb := range old.PoolItemLoadBalancers {
		if kept[target{lb.Region, lb.LoadbalancerID}] {
			continue
		}
		pending, err := ppih.deletePoolLBListeners(item.ItemName, lb, true)
		if err != nil {
			wait = append(wait, err.Error())
		} else if pending {
			wait = append(wait, fmt.Sprintf("waiting for item %s listeners to detach from %s/%s", item.ItemName, lb.Region, lb.LoadbalancerID))
		}
	}
	if len(wait) == 0 {
		return nil
	}
	previous := old.DeepCopy()
	previous.Status = constant.PortPoolItemStatusNotReady
	previous.Message = poolItemMessage(strings.Join(wait, "; "))
	return previous
}

// deletePoolLBListeners matches a region only when one target is detaching from a live item.
func (ppih *PortPoolItemHandler) deletePoolLBListeners(itemName string, lb *netextv1.IngressLoadBalancer,
	regional bool) (bool, error) {
	listeners, err := ppih.getListenerListWithItemName(lb.LoadbalancerID, ppih.PortPoolName, itemName)
	if err != nil {
		return false, err
	}
	var pending bool
	for i := range listeners.Items {
		l := &listeners.Items[i]
		if regional && l.Labels[netextv1.LabelKeyForLoadbalanceRegion] != lb.Region {
			continue
		}
		pending = true
		if l.DeletionTimestamp != nil {
			continue
		}
		if err := ppih.K8sClient.Delete(context.Background(), l); err != nil {
			if regional {
				if !k8serrors.IsNotFound(err) {
					return true, fmt.Errorf("remove listener %s for %s/%s: %w", l.Name, lb.Region, lb.LoadbalancerID, err)
				}
			} else {
				blog.Warnf("delete listener %s/%s failed, err %s", l.Name, l.Namespace, err.Error())
			}
		}
	}
	return pending, nil
}

// check an port pool item can be deleted from status
// If the returned error is empty, it is considered that it can be deleted normally
func (ppih *PortPoolItemHandler) checkPortPoolItemDeletion(itemStatus *netextv1.PortPoolItemStatus) error {
	if itemStatus.Status != constant.PortPoolItemStatusDeleting {
		return fmt.Errorf("wait item %s of pool %s/%s status becoming %s",
			itemStatus.ItemName, ppih.PortPoolName, ppih.Namespace, constant.PortPoolItemStatusDeleting)
	}
	bound, err := ppih.hasPoolItemBinding(itemStatus.ItemName)
	if err != nil {
		return err
	}
	if bound {
		return fmt.Errorf("port binding object found! cannot delete port pool item %s of pool %s/%s",
			itemStatus.ItemName, ppih.PortPoolName, ppih.Namespace)
	}

	found := false
	// check whether there is listener related to this port pool item
	for _, lbObj := range itemStatus.PoolItemLoadBalancers {
		pending, err := ppih.deletePoolLBListeners(itemStatus.ItemName, lbObj, false)
		if err != nil {
			return err
		}
		found = found || pending
	}
	// Keep the item status until its last Listener disappears, including objects
	// already waiting on a deletion finalizer.
	if found {
		return fmt.Errorf("wait listener of item %s of pool %s/%s to delete",
			itemStatus.ItemName, ppih.PortPoolName, ppih.Namespace)
	}
	return nil
}

func (ppih *PortPoolItemHandler) hasPoolItemBinding(itemName string) (bool, error) {
	labelKey := utils.GenPortBindingLabel(ppih.PortPoolName, ppih.Namespace)
	ctx := context.Background()
	if ppih.Cloud == constant.CloudAliyun {
		// A binding can contain several items even though the pool label stores one.
		bindings, err := listPoolBindings(ctx, ppih.K8sClient, labelKey)
		if err != nil {
			return false, err
		}
		itemKey := ppih.Namespace + "/" + ppih.PortPoolName + "/" + itemName
		for _, binding := range bindings.Items {
			for _, item := range binding.Spec.PortBindingList {
				if item.GetFullKey() == itemKey {
					return true, nil
				}
			}
		}
		return false, nil
	}

	set := k8slabels.Set{labelKey: itemName}
	selector, err := k8smetav1.LabelSelectorAsSelector(k8smetav1.SetAsLabelSelector(set))
	if err != nil {
		return false, fmt.Errorf("get selector from set %v failed, err %s", set, err.Error())
	}
	bindings := &netextv1.PortBindingList{}
	if err := ppih.K8sClient.List(ctx, bindings, &client.ListOptions{LabelSelector: selector}); err != nil {
		return false, fmt.Errorf("failed to list port bind list, err %s", err.Error())
	}
	return len(bindings.Items) != 0, nil
}

// getItemLoadBalancers resolves region-qualified LB IDs for item status.
func (ppih *PortPoolItemHandler) getItemLoadBalancers(item *netextv1.PortPoolItem) ([]*netextv1.IngressLoadBalancer, error) {
	// Sort a copy for stable status ordering without changing the declaration.
	ids := append([]string(nil), item.LoadBalancerIDs...)
	sort.Strings(ids)
	targets, err := ppih.getCloudListenersByRegionIDs(ids, ppih.lbIDCache)
	if err != nil {
		return nil, fmt.Errorf("get loadbalancer info of %v failed, err %s", ids, err.Error())
	}
	return targets, nil
}

// getCloudListenersByRegionIDs resolves region-qualified IDs for item status.
// Unqualified IDs use the configured region for this pool.
func (ppih *PortPoolItemHandler) getCloudListenersByRegionIDs(regionIDs []string,
	cache *gocache.Cache) ([]*netextv1.IngressLoadBalancer, error) {
	var retLbs []*netextv1.IngressLoadBalancer
	var toCache []*cloud.LoadBalanceObject
	for _, lbID := range regionIDs {
		tmpRegion, tmpID, err := ppih.poolLBRegionID(lbID)
		var lbObj *cloud.LoadBalanceObject
		if err != nil {
			return nil, err
		}
		if cache != nil {
			if obj, ok := cache.Get(cloud.LBCacheKey(ppih.LbClient, ppih.Namespace, tmpRegion, tmpID)); ok {
				if lbObj, ok = obj.(*cloud.LoadBalanceObject); !ok {
					return nil, fmt.Errorf("get obj from lb id cache is not LoadBalanceObject")
				}
			}
		}
		if lbObj == nil {
			if ppih.LbClient.IsNamespaced() {
				lbObj, err = ppih.LbClient.DescribeLoadBalancerWithNs(ppih.Namespace, tmpRegion, tmpID, "",
					constant.ProtocolLayerTransport)
			} else {
				lbObj, err = ppih.LbClient.DescribeLoadBalancer(tmpRegion, tmpID, "", constant.ProtocolLayerTransport)
			}
			if err != nil {
				return nil, fmt.Errorf("describe lb '%s/%s' info failed, err %s", tmpRegion, lbID, err.Error())
			}
			if ppih.Cloud == constant.CloudIBM {
				toCache = append(toCache, lbObj)
			} else {
				ppih.cacheLoadBalancers(lbObj)
			}
		}

		retLbs = append(retLbs, projectPoolTarget(tmpID, lbObj))
	}
	ppih.cacheLoadBalancers(toCache...)
	return retLbs, nil
}

func (ppih *PortPoolItemHandler) poolLBRegionID(lbID string) (region, id string, err error) {
	region, id, err = common.GetLbRegionAndName(lbID)
	if err == nil && region == "" {
		region, id = ppih.DefaultRegion, lbID
	}
	return region, id, err
}

func (ppih *PortPoolItemHandler) cacheLoadBalancers(lbs ...*cloud.LoadBalanceObject) {
	for _, lb := range lbs {
		if ppih.lbIDCache != nil {
			ppih.lbIDCache.SetDefault(cloud.LBCacheKey(ppih.LbClient, ppih.Namespace, lb.Region, lb.LbID), lb)
		}
		if ppih.lbNameCache != nil {
			ppih.lbNameCache.SetDefault(cloud.LBCacheKey(ppih.LbClient, ppih.Namespace, lb.Region, lb.Name), lb)
		}
	}
}

// projectPoolTarget preserves the lookup ID alongside the endpoint details from the cloud.
func projectPoolTarget(id string, lb *cloud.LoadBalanceObject) *netextv1.IngressLoadBalancer {
	return &netextv1.IngressLoadBalancer{
		LoadbalancerID:   id,
		LoadbalancerName: lb.Name,
		Region:           lb.Region,
		Type:             lb.Type,
		IPs:              lb.IPs,
		DNSName:          lb.DNSName,
		Scheme:           lb.Scheme,
		AWSLBType:        lb.AWSLBType,
	}
}

// getLBListenerList includes every pool on this load balancer in the namespace.
// An item-specific selector here would miss listeners with incomplete owner labels.
func (ppih *PortPoolItemHandler) getLBListenerList(lbID string) (*netextv1.ListenerList, error) {
	set := k8slabels.Set(map[string]string{
		netextv1.LabelKeyForPortPoolListener: netextv1.LabelValueTrue,
		netextv1.LabelKeyForLoadbalanceID:    generator.GetLabelLBId(lbID),
	})
	return ppih.getListenerList(set)
}

// getListenerListWithItemName restricts deletion to the supplied pool and item.
// Listeners belonging to other items on the same load balancer must survive.
func (ppih *PortPoolItemHandler) getListenerListWithItemName(
	lbID, portpoolName, itemName string) (*netextv1.ListenerList, error) {
	set := k8slabels.Set(map[string]string{
		netextv1.LabelKeyForPortPoolListener:                       netextv1.LabelValueTrue,
		netextv1.LabelKeyForLoadbalanceID:                          generator.GetLabelLBId(lbID),
		common.GetPortPoolListenerLabelKey(portpoolName, itemName): netextv1.LabelValueForPortPoolItemName,
	})
	return ppih.getListenerList(set)
}

// get listener from k8s apiserver by labelSelector
func (ppih *PortPoolItemHandler) getListenerList(set k8slabels.Set) (*netextv1.ListenerList, error) {
	selector, err := k8smetav1.LabelSelectorAsSelector(k8smetav1.SetAsLabelSelector(set))
	if err != nil {
		return nil, fmt.Errorf("get selector from set %v failed, err %s", set, err.Error())
	}
	listenerList := &netextv1.ListenerList{}
	if err := ppih.K8sClient.List(context.Background(), listenerList, &client.ListOptions{
		Namespace:     ppih.Namespace,
		LabelSelector: selector,
	}); err != nil {
		return nil, fmt.Errorf("get listener by labelSelector %s failed, err %s", selector.String(), err.Error())
	}
	return listenerList, nil
}

// ensure listeners about this port pool item
func (ppih *PortPoolItemHandler) ensureListeners(region, lbID string, item *netextv1.PortPoolItem) error {
	listenerList, err := ppih.getLBListenerList(lbID)
	if err != nil {
		return err
	}

	// Index by protocol and port range so an existing Listener can acquire the item label.
	listenerMap := make(map[string]*netextv1.Listener)
	for i, listenerItem := range listenerList.Items {
		tmpKey := common.GetListenerNameWithProtocol(
			lbID, listenerItem.Spec.Protocol, listenerItem.Spec.Port, listenerItem.Spec.EndPort)
		listenerMap[tmpKey] = &listenerList.Items[i]
	}

	boundPorts, err := ppih.boundPorts(item.ItemName)
	if err != nil {
		return err
	}
	notReady, listenerErrors := ppih.ensureListenerRange(region, lbID, item, listenerMap, boundPorts)
	if len(listenerErrors) != 0 {
		return fmt.Errorf("%s", strings.Join(listenerErrors, "; "))
	}
	if notReady {
		return fmt.Errorf("some listener of %s was not ready", lbID)
	}
	return nil
}

func (ppih *PortPoolItemHandler) ensureListenerRange(region, lbID string, item *netextv1.PortPoolItem,
	listenerMap map[string]*netextv1.Listener, boundPorts map[uint32]bool) (bool, []string) {
	notReady := false
	var listenerErrors []string
	protocolList := common.GetPortPoolItemProtocols(item.Protocol)
	// The pool end is exclusive, while a segment Listener stores an inclusive end.
	for p := item.StartPort; p < item.EndPort; p += item.GetSegmentLength() {
		endPort := uint32(0)
		if item.GetSegmentLength() > 1 {
			endPort = p + item.GetSegmentLength() - 1
		}
		for _, protocol := range protocolList {
			name := common.GetListenerNameWithProtocol(lbID, protocol, int(p), int(endPort))
			listener, exists := listenerMap[name]
			if !exists {
				notReady = true
				if err := ppih.K8sClient.Create(context.Background(), ppih.generateListener(
					region, lbID, protocol, item.ItemName, p, endPort, item.Certificate,
				)); err != nil {
					blog.Warnf("create listener %s failed, err %s", name, err.Error())
				}
				continue
			}

			ready, err := ppih.ensurePoolListener(item, listener, boundPorts[p])
			if !ready {
				notReady = true
				blog.V(4).Infof("listener %s is not ready", name)
			}
			if err != nil {
				listenerErrors = append(listenerErrors, err.Error())
			}
		}
	}
	return notReady, listenerErrors
}

func (ppih *PortPoolItemHandler) ensurePoolListener(item *netextv1.PortPoolItem, listener *netextv1.Listener,
	bound bool) (bool, error) {
	if err := ppih.checkAliyunPoolListener(listener, item.ItemName); err != nil {
		return false, err
	}

	isIBM := ppih.Cloud == constant.CloudIBM
	labelsMatch := checkListenerLabels(listener.Labels, ppih.PortPoolName, item.ItemName)
	if !labelsMatch || ppih.listenerSpecChanged(item, listener) {
		needsSync, err := ppih.updatePoolListener(item, listener, isIBM && !bound)
		if err != nil {
			blog.Errorf("update listener %s failed, err %s", listener.Name, err.Error())
			return false, nil
		}
		if needsSync {
			return false, nil
		}
	}

	// IBM checks sync status for available ports. An active binding can change its Listener
	// while the pool continues to offer the remaining ports.
	ready := listener.Status.ListenerID != "" && (!isIBM || listener.Status.Status == netextv1.ListenerStatusSynced)
	return bound || ready, nil
}

func (ppih *PortPoolItemHandler) listenerSpecChanged(item *netextv1.PortPoolItem, listener *netextv1.Listener) bool {
	return !reflect.DeepEqual(listener.Spec.Certificate, item.Certificate) ||
		!reflect.DeepEqual(listener.Spec.ListenerAttribute, ppih.ListenerAttr)
}

func (ppih *PortPoolItemHandler) updatePoolListener(item *netextv1.PortPoolItem, listener *netextv1.Listener,
	requireSync bool) (bool, error) {
	key := k8stypes.NamespacedName{Namespace: listener.Namespace, Name: listener.Name}
	var needsSync bool
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		current := &netextv1.Listener{}
		if err := ppih.K8sClient.Get(context.Background(), key, current); err != nil {
			return err
		}

		changed := ppih.listenerSpecChanged(item, current)
		needsSync = requireSync && changed
		if needsSync || (ppih.Cloud == constant.CloudAliyun && changed) {
			current.Status.Status = netextv1.ListenerStatusNotSynced
			if ppih.Cloud == constant.CloudAliyun {
				current.Status.Msg = ""
			}
		}

		// Repair incomplete labels on Listeners from older versions.
		itemLabel := common.GetPortPoolListenerLabelKey(ppih.PortPoolName, item.ItemName)
		current.Labels[itemLabel] = netextv1.LabelValueForPortPoolItemName
		current.Labels[netextv1.LabelKeyForOwnerKind] = constant.KindPortPool
		current.Labels[netextv1.LabelKeyForOwnerName] = ppih.PortPoolName
		current.Spec.Certificate = item.Certificate
		current.Spec.ListenerAttribute = ppih.ListenerAttr
		return ppih.K8sClient.Update(context.Background(), current)
	})
	return needsSync, err
}

func (ppih *PortPoolItemHandler) checkAliyunPoolListener(li *netextv1.Listener, itemName string) error {
	if ppih.Cloud != constant.CloudAliyun {
		return nil
	}
	// A target can return while its old Listener is still being deleted.
	if !li.DeletionTimestamp.IsZero() {
		return fmt.Errorf("listener %s is being deleted", li.Name)
	}
	if li.Labels[netextv1.LabelKeyForOwnerKind] != constant.KindPortPool ||
		li.Labels[netextv1.LabelKeyForOwnerName] != ppih.PortPoolName {
		if li.Status.Msg != "" {
			return fmt.Errorf("%s", li.Status.Msg)
		}
		return fmt.Errorf("listener %s is owned by another resource", li.Name)
	}
	itemLabel := common.GetPortPoolListenerLabelKey(ppih.PortPoolName, itemName)
	poolLabelPrefix := ppih.PortPoolName + "/"
	for key, value := range li.Labels {
		if value == netextv1.LabelValueForPortPoolItemName && key != itemLabel && strings.HasPrefix(key, poolLabelPrefix) {
			return fmt.Errorf("listener %s is owned by another item in this pool", li.Name)
		}
	}
	return nil
}

// boundPorts collects ports claimed by live IBM bindings for this exact pool item.
func (ppih *PortPoolItemHandler) boundPorts(itemName string) (map[uint32]bool, error) {
	if ppih.Cloud != constant.CloudIBM {
		return nil, nil
	}
	labelKey := utils.GenPortBindingLabel(ppih.PortPoolName, ppih.Namespace)
	bindings, err := listPoolBindings(context.Background(), ppih.K8sClient, labelKey)
	if err != nil {
		return nil, fmt.Errorf("list bindings for pool %s/%s item %s: %w", ppih.Namespace, ppih.PortPoolName, itemName, err)
	}

	ports := make(map[uint32]bool)
	for _, binding := range bindings.Items {
		if binding.Status.Status == constant.PortBindingStatusCleaned {
			continue
		}
		for _, spec := range binding.Spec.PortBindingList {
			if spec.PoolName != ppih.PortPoolName || spec.PoolNamespace != ppih.Namespace || spec.PoolItemName != itemName {
				continue
			}
			addBindingPorts(ports, spec, binding.Status.PortBindingStatusList)
		}
	}
	return ports, nil
}

// addBindingPorts marks a range only when the binding status matches the spec entry.
// Cleaned or stale status for an earlier allocation must not reserve its ports.
func addBindingPorts(ports map[uint32]bool, spec *netextv1.PortBindingItem,
	statuses []*netextv1.PortBindingStatusItem) {
	for _, status := range statuses {
		if status.GetFullKey() != spec.GetFullKey() || status.StartPort != spec.StartPort ||
			status.EndPort != spec.EndPort || status.Status == constant.PortBindingItemStatusCleaned {
			continue
		}
		end := spec.EndPort
		// A zero end denotes one bound port.
		if end == 0 {
			end = spec.StartPort
		}
		for port := spec.StartPort; port <= end; port++ {
			ports[uint32(port)] = true
		}
	}
}

// generateListener supplies the ownership labels used to rediscover this Listener.
// The same naming scheme is used for reconciliation and for creation.
func (ppih *PortPoolItemHandler) generateListener(
	region, lbID, protocol, itemName string, startPort, endPort uint32,
	cert *netextv1.IngressListenerCertificate) *netextv1.Listener {
	li := &netextv1.Listener{}
	segLabelValue := netextv1.LabelValueTrue
	listenerName := common.GetListenerNameWithProtocol(lbID, protocol, int(startPort), int(endPort))
	if endPort == 0 {
		segLabelValue = netextv1.LabelValueFalse
	}
	li.SetName(listenerName)
	li.SetNamespace(ppih.Namespace)
	li.SetLabels(map[string]string{
		netextv1.LabelKeyForUptimeCheckListener:                         netextv1.LabelValueTrue,
		netextv1.LabelKeyForPortPoolListener:                            netextv1.LabelValueTrue,
		netextv1.LabelKeyForIsSegmentListener:                           segLabelValue,
		netextv1.LabelKeyForLoadbalanceID:                               generator.GetLabelLBId(lbID),
		netextv1.LabelKeyForLoadbalanceRegion:                           region,
		common.GetPortPoolListenerLabelKey(ppih.PortPoolName, itemName): netextv1.LabelValueForPortPoolItemName,
		netextv1.LabelKeyForOwnerKind:                                   constant.KindPortPool,
		netextv1.LabelKeyForOwnerName:                                   ppih.PortPoolName,
	})
	li.Status.PortPool = ppih.PortPoolName
	li.Finalizers = append(li.Finalizers, constant.FinalizerNameBcsIngressController)
	li.Spec.Port = int(startPort)
	li.Spec.EndPort = int(endPort)
	li.Spec.Protocol = protocol
	li.Spec.LoadbalancerID = lbID
	li.Spec.ListenerAttribute = ppih.ListenerAttr
	li.Spec.Certificate = cert
	if li.IsUptimeCheckEnable() {
		li.Finalizers = append(li.Finalizers, constant.FinalizerNameUptimeCheck)
	}
	return li
}
