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

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	netextv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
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
	Cloud            string
	requireSlotReady bool
	PortPoolName     string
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
	slotNotes   map[string][]lbSlot
}

type lbSlot struct {
	protocol  string
	startPort int
	endPort   int
	ready     bool
	msg       string
}

func (ppih *PortPoolItemHandler) tracksReadiness() bool {
	return ppih.requireSlotReady || ppih.Cloud == constant.CloudAliyun
}

func (ppih *PortPoolItemHandler) rememberSlots(itemName string, slots []lbSlot) {
	if ppih.slotNotes == nil {
		ppih.slotNotes = make(map[string][]lbSlot)
	}
	ppih.slotNotes[itemName] = slots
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
	tracksReadiness := ppih.tracksReadiness()
	if err != nil {
		blog.Warnf("port pool item %s become %s, err %s",
			item.ItemName, constant.PortPoolItemStatusNotReady, err.Error())
		retItemStatus.Status = constant.PortPoolItemStatusNotReady
		retItemStatus.Message = err.Error()
		if tracksReadiness {
			ppih.rememberSlots(item.ItemName, newUnreadySlots(item))
		}
		return retItemStatus, true
	}
	retItemStatus.PoolItemLoadBalancers = lbObjList

	if tracksReadiness {
		return ppih.reconcileTrackedItem(item, retItemStatus, lbObjList)
	}

	// check listeners belong to this item
	var errMsgs []string
	for _, lbObj := range lbObjList {
		if err := ppih.ensureListeners(lbObj.Region, lbObj.LoadbalancerID, item); err != nil {
			blog.Warnf("listeners of loadbalance %s not all ready, err %s", lbObj.LoadbalancerID, err.Error())
			errMsgs = append(errMsgs, fmt.Sprintf("lb %s: %s", lbObj.LoadbalancerID, err.Error()))
		}
	}
	// Report every failing load balancer so readiness covers the entire pool item.
	if len(errMsgs) != 0 {
		retItemStatus.Message = strings.Join(errMsgs, ";")
		retItemStatus.Status = constant.PortPoolItemStatusNotReady
		return retItemStatus, true
	}
	retItemStatus.Message = constant.PortPoolItemMessageReady
	retItemStatus.Status = constant.PortPoolItemStatusReady
	return retItemStatus, false
}

// check an port pool item can be deleted from status
// If the returned error is empty, it is considered that it can be deleted normally
func (ppih *PortPoolItemHandler) checkPortPoolItemDeletion(itemStatus *netextv1.PortPoolItemStatus) error {
	if itemStatus.Status != constant.PortPoolItemStatusDeleting {
		return fmt.Errorf("wait item %s of pool %s/%s status becoming %s",
			itemStatus.ItemName, ppih.PortPoolName, ppih.Namespace, constant.PortPoolItemStatusDeleting)
	}
	// check whether there is port bind object related to this port pool item
	set := k8slabels.Set(map[string]string{
		utils.GenPortBindingLabel(ppih.PortPoolName, ppih.Namespace): itemStatus.ItemName,
	})
	selector, err := k8smetav1.LabelSelectorAsSelector(k8smetav1.SetAsLabelSelector(set))
	if err != nil {
		return fmt.Errorf("get selector from set %v failed, err %s", set, err.Error())
	}
	bindingList := &netextv1.PortBindingList{}
	if err := ppih.K8sClient.List(
		context.Background(), bindingList, &client.ListOptions{LabelSelector: selector}); err != nil {
		return fmt.Errorf("failed to list port bind list, err %s", err.Error())
	}
	if len(bindingList.Items) != 0 {
		return fmt.Errorf("port binding object found! cannot delete port pool item %s of pool %s/%s",
			itemStatus.ItemName, ppih.PortPoolName, ppih.Namespace)
	}

	found := false
	// check whether there is listener related to this port pool item
	for _, lbObj := range itemStatus.PoolItemLoadBalancers {
		listenerList, err := ppih.getListenerListWithItemName(lbObj.LoadbalancerID, ppih.PortPoolName, itemStatus.ItemName)
		if err != nil {
			return err
		}
		if len(listenerList.Items) != 0 {
			found = true
			for _, listener := range listenerList.Items {
				if listener.DeletionTimestamp == nil {
					if err := ppih.K8sClient.Delete(
						context.Background(), &listener, &client.DeleteOptions{}); err != nil {
						blog.Warnf("delete listener %s/%s failed, err %s",
							listener.GetName(), listener.GetNamespace(), err.Error())
					}
				}
			}
		}
	}
	// Keep the item status until its last Listener disappears, including objects
	// already waiting on a deletion finalizer.
	if found {
		return fmt.Errorf("wait listener of item %s of pool %s/%s to delete",
			itemStatus.ItemName, ppih.PortPoolName, ppih.Namespace)
	}
	return nil
}

// getItemLoadBalancers resolves region-qualified LB IDs for item status.
func (ppih *PortPoolItemHandler) getItemLoadBalancers(item *netextv1.PortPoolItem) ([]*netextv1.IngressLoadBalancer, error) {
	// Sort a copy for stable status ordering without changing the declaration.
	ids := append([]string(nil), item.LoadBalancerIDs...)
	sort.Strings(ids)
	targets, err := ppih.getCloudListenersByRegionIDs(ids)
	if err != nil {
		return nil, fmt.Errorf("get loadbalancer info of %v failed, err %s", ids, err.Error())
	}
	return targets, nil
}

// getCloudListenersByRegionIDs resolves region-qualified IDs for item status.
// Unqualified IDs use the configured region for this pool.
func (ppih *PortPoolItemHandler) getCloudListenersByRegionIDs(regionIDs []string,
	bypassCacheOpt ...bool) ([]*netextv1.IngressLoadBalancer, error) {
	bypassCache := len(bypassCacheOpt) > 0 && bypassCacheOpt[0]
	var retLbs []*netextv1.IngressLoadBalancer
	var toCache []*cloud.LoadBalanceObject
	for _, lbID := range regionIDs {
		var tmpRegion string
		var tmpID string
		var lbObj *cloud.LoadBalanceObject
		var err error
		tmpRegion, tmpID, err = common.GetLbRegionAndName(lbID)
		if err != nil {
			return nil, err
		}
		if len(tmpRegion) == 0 {
			tmpRegion = ppih.DefaultRegion
			tmpID = lbID
		}
		if !bypassCache && ppih.lbIDCache != nil {
			if obj, ok := ppih.lbIDCache.Get(tmpRegion + ":" + tmpID); ok {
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
				ppih.cacheLoadBalancer(lbObj)
			}
		}

		retLbs = append(retLbs, projectPoolTarget(tmpID, lbObj))
	}
	for _, lbObj := range toCache {
		ppih.cacheLoadBalancer(lbObj)
	}
	return retLbs, nil
}

func (ppih *PortPoolItemHandler) cacheLoadBalancer(lb *cloud.LoadBalanceObject) {
	if ppih.lbIDCache != nil {
		ppih.lbIDCache.SetDefault(lb.Region+":"+lb.LbID, lb)
	}
	if ppih.lbNameCache != nil {
		ppih.lbNameCache.SetDefault(lb.Region+":"+lb.Name, lb)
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

	var boundPorts map[uint32]bool
	isIBM := ppih.Cloud == constant.CloudIBM
	if isIBM {
		// Binding status identifies ports already in use before evaluating pool readiness.
		// The pool label stores one item even when the binding uses multiple items.
		selector, err := k8slabels.Parse(utils.GenPortBindingLabel(ppih.PortPoolName, ppih.Namespace))
		if err != nil {
			return err
		}
		bindings := &netextv1.PortBindingList{}
		if err := ppih.K8sClient.List(context.Background(), bindings, client.MatchingLabelsSelector{Selector: selector}); err != nil {
			return fmt.Errorf("list bindings for pool %s/%s item %s: %w", ppih.Namespace, ppih.PortPoolName, item.ItemName, err)
		}
		boundPorts = ppih.boundPorts(bindings, item.ItemName)
	}
	notReady := false
	protocolList := common.GetPortPoolItemProtocols(item.Protocol)
	// The pool end is exclusive, while a segment Listener stores an inclusive end.
	for p := item.StartPort; p < item.EndPort; p += item.GetSegmentLength() {
		for _, protocol := range protocolList {
			tmpStartPort := p
			tmpEndPort := 0
			if item.GetSegmentLength() > 1 {
				tmpEndPort = int(p + item.GetSegmentLength() - 1)
			}
			tmpName := common.GetListenerNameWithProtocol(lbID, protocol, int(tmpStartPort), tmpEndPort)
			li, ok := listenerMap[tmpName]
			if !ok {
				notReady = true
				if inErr := ppih.K8sClient.Create(context.Background(), ppih.generateListener(
					region, lbID, protocol, item.ItemName, tmpStartPort, uint32(tmpEndPort), item.Certificate,
				), &client.CreateOptions{}); inErr != nil {
					blog.Warnf("create listener %s failed, err %s", tmpName, inErr.Error())
				}
			} else {
				listener := li.DeepCopy()
				if !checkListenerLabels(listener.Labels, ppih.PortPoolName,
					item.ItemName) || !reflect.DeepEqual(listener.Spec.Certificate,
					item.Certificate) || !reflect.DeepEqual(listener.
					Spec.ListenerAttribute, ppih.ListenerAttr) {
					if err = retry.RetryOnConflict(retry.DefaultBackoff, func() error {
						li := &netextv1.Listener{}
						if inErr := ppih.K8sClient.Get(context.Background(), k8stypes.NamespacedName{
							Namespace: listener.GetNamespace(),
							Name:      listener.GetName(),
						}, li); inErr != nil {
							return inErr
						}

						cpListener := li.DeepCopy()
						// 部分旧版本监听器labels不全需要补齐
						poolNameLabel := common.GetPortPoolListenerLabelKey(ppih.PortPoolName, item.ItemName)
						cpListener.Labels[poolNameLabel] = netextv1.LabelValueForPortPoolItemName
						cpListener.Labels[netextv1.LabelKeyForOwnerKind] = constant.KindPortPool
						cpListener.Labels[netextv1.LabelKeyForOwnerName] = ppih.PortPoolName

						if isIBM && !boundPorts[p] &&
							(!reflect.DeepEqual(li.Spec.Certificate, item.Certificate) ||
								!reflect.DeepEqual(li.Spec.ListenerAttribute, ppih.ListenerAttr)) {
							cpListener.Status.Status = netextv1.ListenerStatusNotSynced
							notReady = true
						}
						cpListener.Spec.Certificate = item.Certificate
						cpListener.Spec.ListenerAttribute = ppih.ListenerAttr
						if inErr := ppih.K8sClient.Update(context.Background(), cpListener); inErr != nil {
							return inErr
						}
						return nil
					}); err != nil {
						blog.Errorf("update listener %s failed, err %s", tmpName, err.Error())
						notReady = true
					}
				}

				// Check readiness for available ports. An active binding can change its Listener
				// while the pool continues to offer the remaining ports.
				if !boundPorts[p] && (len(listener.Status.ListenerID) == 0 ||
					(isIBM && listener.Status.Status != netextv1.ListenerStatusSynced)) {
					notReady = true
					blog.V(4).Infof("listener %s is not ready", tmpName)
				}
			}
		}
	}
	if notReady {
		return fmt.Errorf("some listener of %s was not ready", lbID)
	}

	return nil
}

func (ppih *PortPoolItemHandler) reconcileTrackedItem(item *netextv1.PortPoolItem,
	retItemStatus *netextv1.PortPoolItemStatus, lbObjList []*netextv1.IngressLoadBalancer) (
	*netextv1.PortPoolItemStatus, bool) {
	var combined []lbSlot
	var errMsgs []string
	for _, lbObj := range lbObjList {
		slots, err := ppih.ensureTrackedListeners(lbObj.Region, lbObj.LoadbalancerID, item)
		if err != nil {
			blog.Warnf("listeners of loadbalance %s not all ready, err %s", lbObj.LoadbalancerID, err.Error())
			errMsgs = append(errMsgs, fmt.Sprintf("lb %s: %s", lbObj.LoadbalancerID, err.Error()))
			continue
		}
		if combined == nil {
			combined = slots
			continue
		}
		// Every target derives the same slot order from the item spec.
		for i, slot := range slots {
			if !slot.ready && combined[i].msg == "" {
				combined[i] = slot
			}
		}
	}
	if combined == nil || len(errMsgs) != 0 {
		ppih.rememberSlots(item.ItemName, newUnreadySlots(item))
		retItemStatus.Status = constant.PortPoolItemStatusNotReady
		retItemStatus.Message = strings.Join(errMsgs, ";")
		return retItemStatus, true
	}
	ppih.rememberSlots(item.ItemName, combined)
	return trackedItemStatus(retItemStatus, combined)
}

func trackedItemStatus(retItemStatus *netextv1.PortPoolItemStatus, slots []lbSlot) (*netextv1.PortPoolItemStatus, bool) {
	var errMsgs []string
	hasReady := false
	for _, slot := range slots {
		if slot.ready {
			hasReady = true
			continue
		}
		if slot.msg != "" {
			errMsgs = append(errMsgs, slot.msg)
		} else {
			errMsgs = append(errMsgs, fmt.Sprintf("port %d/%s not ready", slot.startPort, slot.protocol))
		}
	}
	if hasReady {
		retItemStatus.Message = constant.PortPoolItemMessageReady
		retItemStatus.Status = constant.PortPoolItemStatusReady
		return retItemStatus, len(errMsgs) != 0
	}
	retItemStatus.Message = strings.Join(errMsgs, ";")
	retItemStatus.Status = constant.PortPoolItemStatusNotReady
	return retItemStatus, true
}

func newUnreadySlots(item *netextv1.PortPoolItem) []lbSlot {
	var slots []lbSlot
	seg := item.GetSegmentLength()
	for p := item.StartPort; p < item.EndPort; p += seg {
		end := 0
		if seg > 1 {
			end = int(p + seg - 1)
		}
		for _, proto := range common.GetPortPoolItemProtocols(item.Protocol) {
			slots = append(slots, lbSlot{protocol: proto, startPort: int(p), endPort: end})
		}
	}
	return slots
}

func (ppih *PortPoolItemHandler) ensureTrackedListeners(region, lbID string, item *netextv1.PortPoolItem) ([]lbSlot, error) {
	listenerList, err := ppih.getLBListenerList(lbID)
	if err != nil {
		return nil, err
	}
	listenerMap := make(map[string]*netextv1.Listener)
	for i, listenerItem := range listenerList.Items {
		tmpKey := common.GetListenerNameWithProtocol(
			lbID, listenerItem.Spec.Protocol, listenerItem.Spec.Port, listenerItem.Spec.EndPort)
		listenerMap[tmpKey] = &listenerList.Items[i]
	}
	slots := newUnreadySlots(item)
	for i := range slots {
		slot := &slots[i]
		name := common.GetListenerNameWithProtocol(lbID, slot.protocol, slot.startPort, slot.endPort)
		li := listenerMap[name]
		if li == nil {
			if err := ppih.K8sClient.Create(context.Background(), ppih.generateListener(
				region, lbID, slot.protocol, item.ItemName, uint32(slot.startPort), uint32(slot.endPort), item.Certificate,
			)); err != nil {
				slot.msg = err.Error()
			}
			continue
		}
		ppih.syncTrackedSlot(item, li, slot)
	}
	return slots, nil
}

func (ppih *PortPoolItemHandler) syncTrackedSlot(item *netextv1.PortPoolItem, li *netextv1.Listener, slot *lbSlot) {
	if li.Labels[netextv1.LabelKeyForOwnerKind] != constant.KindPortPool ||
		li.Labels[netextv1.LabelKeyForOwnerName] != ppih.PortPoolName {
		slot.msg = li.Status.Msg
		if slot.msg == "" {
			slot.msg = fmt.Sprintf("listener %s is owned by another resource", li.Name)
		}
		return
	}
	changed := ppih.trackedSpecChanged(item, li)
	if changed || !checkListenerLabels(li.Labels, ppih.PortPoolName, item.ItemName) {
		if err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			return ppih.updateTrackedListener(item, li)
		}); err != nil {
			slot.msg = err.Error()
			return
		}
	}
	// The List snapshot still describes the old configuration after a Spec update.
	if changed {
		return
	}
	slot.ready = li.Status.ListenerID != "" && li.Status.Status == netextv1.ListenerStatusSynced
	if !slot.ready {
		slot.msg = li.Status.Msg
	}
}

func (ppih *PortPoolItemHandler) trackedSpecChanged(item *netextv1.PortPoolItem, li *netextv1.Listener) bool {
	return !reflect.DeepEqual(li.Spec.Certificate, item.Certificate) ||
		!reflect.DeepEqual(li.Spec.ListenerAttribute, ppih.ListenerAttr)
}

func (ppih *PortPoolItemHandler) updateTrackedListener(item *netextv1.PortPoolItem, li *netextv1.Listener) error {
	cur := &netextv1.Listener{}
	if err := ppih.K8sClient.Get(context.Background(), k8stypes.NamespacedName{Namespace: li.Namespace, Name: li.Name}, cur); err != nil {
		return err
	}
	if ppih.trackedSpecChanged(item, cur) {
		cur.Status.Status = netextv1.ListenerStatusNotSynced
		cur.Status.Msg = ""
	}
	cur.Labels[common.GetPortPoolListenerLabelKey(ppih.PortPoolName, item.ItemName)] = netextv1.LabelValueForPortPoolItemName
	cur.Labels[netextv1.LabelKeyForOwnerKind] = constant.KindPortPool
	cur.Labels[netextv1.LabelKeyForOwnerName] = ppih.PortPoolName
	cur.Spec.Certificate = item.Certificate
	cur.Spec.ListenerAttribute = ppih.ListenerAttr
	return ppih.K8sClient.Update(context.Background(), cur)
}

// boundPorts collects ports claimed by live bindings for this exact pool item.
// A binding can contain entries for multiple items despite matching the list selector.
func (ppih *PortPoolItemHandler) boundPorts(bindings *netextv1.PortBindingList, itemName string) map[uint32]bool {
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
	return ports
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
