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

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	"github.com/pkg/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	ingresscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/pkg/common"
)

// PortPoolHandler reconciles the pool status, its bindings and the allocation cache.
type PortPoolHandler struct {
	cloud       string
	namespace   string
	region      string
	k8sClient   client.Client
	lbClient    cloud.LoadBalance
	poolCache   *portpoolcache.Cache
	lbIDCache   *gocache.Cache
	lbNameCache *gocache.Cache
}

// The ID and name caches are shared with other reconcilers.
// An IBM pool also receives a target resolver from the reconciler.
func newPortPoolHandler(ns, region, cloud string,
	lbClient cloud.LoadBalance, k8sClient client.Client, poolCache *portpoolcache.Cache,
	lbIDCache *gocache.Cache, lbNameCache *gocache.Cache) *PortPoolHandler {
	return &PortPoolHandler{
		cloud:       cloud,
		namespace:   ns,
		region:      region,
		k8sClient:   k8sClient,
		lbClient:    lbClient,
		poolCache:   poolCache,
		lbIDCache:   lbIDCache,
		lbNameCache: lbNameCache,
	}
}

// ensurePortPool reports whether any item still needs reconciliation.
// Persist item outcomes before publishing them to bindings and the allocation cache.
// nolint  funlen
func (pph *PortPoolHandler) ensurePortPool(ctx context.Context, pool *networkextensionv1.PortPool) (bool, error) {
	defItemMap, activeItemMap := indexPoolItems(pool)
	poolItemHandler := pph.newPoolItemHandler(pool)
	if err := verifyPoolLBs(pph.cloud, pool, poolItemHandler); err != nil {
		return true, err
	}

	successDeletedKeyMap, failedDeletedKeyMap := processDeletedPoolItems(activeItemMap, defItemMap, poolItemHandler)
	// Keep a separate slice because the cache update needs the original entries, including removed ones.
	tmpItemsStatus := pool.Status.PoolItemStatuses
	applyItemDeletions(pool, successDeletedKeyMap, failedDeletedKeyMap)

	newItemStatusList, updateItemStatusMap, shouldRetry := reconcilePoolItems(pool, activeItemMap, poolItemHandler)
	// Derive the overall state from the complete set of retained and newly reconciled items.
	pool.Status.Status = getPortPoolStatus(pool)

	if err := pph.k8sClient.Status().Update(context.Background(), pool, &client.UpdateOptions{}); err != nil {
		return true, fmt.Errorf("update %s/%s status failed, err %s", pool.GetNamespace(), pool.GetName(), err.Error())
	}

	publishCache := func() {
		poolKey := ingresscommon.GetNamespacedNameKey(pool.GetName(), pool.GetNamespace())
		pph.ensureCache(poolKey, pool.GetAllocatePolicy(), tmpItemsStatus, successDeletedKeyMap, failedDeletedKeyMap,
			newItemStatusList, updateItemStatusMap, poolItemHandler.slotNotes)
	}
	trackReadiness := pph.cloud == constant.CloudIBM || pph.cloud == constant.CloudAliyun
	if trackReadiness {
		// Withdraw unready slots before attempting to synchronize bindings.
		publishCache()
	}

	// Bindings use the persisted item status, including resolved load balancers.
	if err := pph.ensurePortBinding(ctx, pool); err != nil {
		return true, errors.Wrapf(err, "pool[%s/%s] ensurePortBinding failed", pool.GetNamespace(), pool.GetName())
	}

	if !trackReadiness {
		publishCache()
	}

	return len(failedDeletedKeyMap) != 0 || shouldRetry, nil
}

func indexPoolItems(pool *networkextensionv1.PortPool) (
	map[string]*networkextensionv1.PortPoolItem, map[string]*networkextensionv1.PortPoolItemStatus) {
	defItemMap := make(map[string]*networkextensionv1.PortPoolItem, len(pool.Spec.PoolItems))
	for _, poolItem := range pool.Spec.PoolItems {
		defItemMap[poolItem.GetKey()] = poolItem
	}
	// Both deletion and creation use the status captured at the start of this pass.
	activeItemMap := make(map[string]*networkextensionv1.PortPoolItemStatus, len(pool.Status.PoolItemStatuses))
	for _, poolItemStatus := range pool.Status.PoolItemStatuses {
		activeItemMap[poolItemStatus.GetKey()] = poolItemStatus
	}
	return defItemMap, activeItemMap
}

func (pph *PortPoolHandler) newPoolItemHandler(pool *networkextensionv1.PortPool) *PortPoolItemHandler {
	return &PortPoolItemHandler{
		Cloud:            pph.cloud,
		requireSlotReady: pph.cloud == constant.CloudAliyun,
		PortPoolName:     pool.Name,
		Namespace:        pph.namespace,
		DefaultRegion:    pph.region,
		LbClient:         pph.lbClient,
		K8sClient:        pph.k8sClient,
		ListenerAttr:     pool.Spec.ListenerAttribute,
		lbIDCache:        pph.lbIDCache,
		lbNameCache:      pph.lbNameCache,
	}
}

func verifyPoolLBs(cloudName string, pool *networkextensionv1.PortPool, handler *PortPoolItemHandler) error {
	if cloudName != constant.CloudIBM {
		return nil
	}
	established := make(map[string]bool)
	for _, st := range pool.Status.PoolItemStatuses {
		for _, lb := range st.PoolItemLoadBalancers {
			established[lb.LoadbalancerID] = true
		}
	}
	var toVerify []string
	for _, item := range pool.Spec.PoolItems {
		for _, lbID := range item.LoadBalancerIDs {
			_, bareID, _ := ingresscommon.GetLbRegionAndName(lbID)
			if bareID == "" {
				bareID = lbID
			}
			if !established[bareID] {
				toVerify = append(toVerify, lbID)
			}
		}
	}
	if len(toVerify) == 0 {
		return nil
	}
	if _, err := handler.getCloudListenersByRegionIDs(toVerify, true); err != nil {
		return fmt.Errorf("PortPool %s/%s: %w", pool.Namespace, pool.Name, err)
	}
	return nil
}

func processDeletedPoolItems(activeItemMap map[string]*networkextensionv1.PortPoolItemStatus,
	defItemMap map[string]*networkextensionv1.PortPoolItem, handler *PortPoolItemHandler) (
	map[string]struct{}, map[string]struct{}) {
	// The first pass marks an item as deleting. Later passes wait for bindings and listeners to disappear.
	successDeletedKeyMap := make(map[string]struct{})
	failedDeletedKeyMap := make(map[string]struct{})
	for k, delItemStatus := range activeItemMap {
		if _, ok := defItemMap[k]; ok {
			continue
		}
		if err := handler.checkPortPoolItemDeletion(delItemStatus); err != nil {
			blog.Warnf("cannot delete active item %s, err %s", delItemStatus.ItemName, err.Error())
			failedDeletedKeyMap[delItemStatus.GetKey()] = struct{}{}
		} else {
			successDeletedKeyMap[delItemStatus.GetKey()] = struct{}{}
		}
	}
	return successDeletedKeyMap, failedDeletedKeyMap
}

func reconcilePoolItems(pool *networkextensionv1.PortPool, activeItemMap map[string]*networkextensionv1.PortPoolItemStatus,
	handler *PortPoolItemHandler) ([]*networkextensionv1.PortPoolItemStatus, map[string]*networkextensionv1.PortPoolItemStatus, bool) {
	shouldRetry := false
	newItemStatusList := make([]*networkextensionv1.PortPoolItemStatus, 0)
	updateItemStatusMap := make(map[string]*networkextensionv1.PortPoolItemStatus)
	for _, tmpItem := range pool.Spec.PoolItems {
		tmpItemStatus := activeItemMap[tmpItem.GetKey()]
		updateItemStatus, retry := handler.ensurePortPoolItem(tmpItem, tmpItemStatus)
		if tmpItemStatus == nil {
			newItemStatusList = append(newItemStatusList, updateItemStatus)
		} else {
			updateItemStatusMap[updateItemStatus.GetKey()] = updateItemStatus
		}
		// Continue reconciling the remaining items when a listener is still becoming ready.
		if retry {
			shouldRetry = true
		}
	}
	// Refresh existing entries in place and append new ones in spec order.
	for i, ts := range pool.Status.PoolItemStatuses {
		if updated, ok := updateItemStatusMap[ts.GetKey()]; ok {
			pool.Status.PoolItemStatuses[i] = updated
		}
	}
	pool.Status.PoolItemStatuses = append(pool.Status.PoolItemStatuses, newItemStatusList...)
	return newItemStatusList, updateItemStatusMap, shouldRetry
}

// applyItemDeletions keeps pending items visible and preserves the order of surviving statuses.
func applyItemDeletions(pool *networkextensionv1.PortPool, deleted, failed map[string]struct{}) {
	remaining := make([]*networkextensionv1.PortPoolItemStatus, 0)
	for _, status := range pool.Status.PoolItemStatuses {
		if _, ok := deleted[status.GetKey()]; ok {
			continue
		}
		if _, ok := failed[status.GetKey()]; ok {
			status.Status = constant.PortPoolItemStatusDeleting
		}
		remaining = append(remaining, status)
	}
	pool.Status.PoolItemStatuses = remaining
}

// deletePortPool retains the finalizer until a later pass sees an empty status list.
// Each pass persists partial progress so cleanup can continue after a controller restart.
func (pph *PortPoolHandler) deletePortPool(pool *networkextensionv1.PortPool) (bool, error) {
	if len(pool.Status.PoolItemStatuses) == 0 {
		pool.Finalizers = common.RemoveString(pool.Finalizers, constant.FinalizerNameBcsIngressController)
		if err := pph.k8sClient.Update(context.Background(), pool, &client.UpdateOptions{}); err != nil {
			return true, fmt.Errorf("removing finalizer from pool %s/%s failed, err %s",
				pool.GetNamespace(), pool.GetName(), err.Error())
		}
		return false, nil
	}

	poolItemHandler := &PortPoolItemHandler{
		Cloud:         pph.cloud,
		PortPoolName:  pool.Name,
		Namespace:     pph.namespace,
		DefaultRegion: pph.region,
		LbClient:      pph.lbClient,
		K8sClient:     pph.k8sClient,
		ListenerAttr:  pool.Spec.ListenerAttribute,
		lbIDCache:     pph.lbIDCache,
		lbNameCache:   pph.lbNameCache}

	pph.poolCache.Lock()
	defer pph.poolCache.Unlock()

	// The lock spans deletion checks and cache updates so allocations see their outcomes together.
	// Check every item even when another item still has bindings.
	successDeletedKeyMap := make(map[string]struct{})
	failedDeletedKeyMap := make(map[string]struct{})
	for _, itemStatus := range pool.Status.PoolItemStatuses {
		blog.V(3).Infof("check port pool item %s", itemStatus.ItemName)
		err := poolItemHandler.checkPortPoolItemDeletion(itemStatus)
		if err != nil {
			blog.Warnf("cannot delete active item %s, err %s", itemStatus.ItemName, err.Error())
			failedDeletedKeyMap[itemStatus.GetKey()] = struct{}{}
		} else {
			successDeletedKeyMap[itemStatus.GetKey()] = struct{}{}
		}
	}

	// Record pending deletions in Kubernetes before changing the allocator.
	tmpItemsStatus := pool.Status.PoolItemStatuses
	applyItemDeletions(pool, successDeletedKeyMap, failedDeletedKeyMap)
	if err := pph.k8sClient.Status().Update(context.Background(), pool, &client.UpdateOptions{}); err != nil {
		return true, fmt.Errorf("update pool %s/%s failed when port pool was deleted, err %s",
			pool.GetNamespace(), pool.GetName(), err.Error())
	}

	// Evict successfully removed items by their original keys.
	// Pending items remain in the cache with their deleting status.
	poolKey := ingresscommon.GetNamespacedNameKey(pool.GetName(), pool.GetNamespace())
	for _, itemStatus := range tmpItemsStatus {
		itemKey := itemStatus.GetKey()
		if _, ok := successDeletedKeyMap[itemKey]; !ok {
			if _, inOk := failedDeletedKeyMap[itemKey]; inOk {
				pph.poolCache.SetPortPoolItemStatus(poolKey, itemStatus) // nolint
			}
		} else {
			pph.poolCache.DeletePortPoolItem(poolKey, itemKey)
		}
	}

	return true, nil
}

// ensurePortBinding propagates per-item settings and resolved targets to existing allocations.
// Each binding can contain assignments from more than one pool.
func (pph *PortPoolHandler) ensurePortBinding(ctx context.Context, pool *networkextensionv1.PortPool) error {
	statuses := make(map[string]*networkextensionv1.PortPoolItemStatus)
	for _, status := range pool.Status.PoolItemStatuses {
		statuses[status.ItemName] = status
	}
	labelKey := utils.GenPortBindingLabel(pool.Name, pool.Namespace)
	for _, poolItem := range pool.Spec.PoolItems {
		poolStatus, ok := statuses[poolItem.ItemName]
		if !ok {
			return fmt.Errorf("pool %s/%s item %s has no status", pool.Namespace, pool.Name, poolItem.ItemName)
		}
		bindings := &networkextensionv1.PortBindingList{}
		if err := pph.k8sClient.List(ctx, bindings, client.MatchingLabels{labelKey: poolItem.ItemName}); err != nil {
			return errors.Wrapf(err, "list portBinding with label['%s'='%s'] failed", labelKey, poolItem.ItemName)
		}
		for _, binding := range bindings.Items {
			updated := binding.DeepCopy()
			if !applyPoolItemToBinding(pool, poolItem, poolStatus, updated) {
				continue
			}

			// Write all changed assignments together to avoid updating the same binding repeatedly.
			blog.Infof("pool[%s/%s].poolItem[%s] changed, update related portBinding", pool.Namespace,
				pool.Name, poolItem.ItemName)
			if err := pph.k8sClient.Update(ctx, updated, &client.UpdateOptions{}); err != nil {
				return errors.Wrapf(err, "update portBinding[%s/%s] failed", updated.Namespace, updated.Name)
			}
		}
	}
	return nil
}

func applyPoolItemToBinding(pool *networkextensionv1.PortPool, poolItem *networkextensionv1.PortPoolItem,
	poolStatus *networkextensionv1.PortPoolItemStatus, binding *networkextensionv1.PortBinding) bool {
	changed := false
	for _, item := range binding.Spec.PortBindingList {
		// The label selects candidate binding objects. Match each assignment to its pool and item.
		if item.GetKey() != poolItem.GetKey() || item.PoolName != pool.Name || item.PoolNamespace != pool.Namespace {
			continue
		}
		// Copy allocation settings directly from the desired item.
		if item.External != poolItem.External {
			item.External = poolItem.External
			changed = true
		}
		// A pool may gain load balancer IDs after a port was bound.
		if !reflect.DeepEqual(item.LoadBalancerIDs, poolItem.LoadBalancerIDs) {
			item.LoadBalancerIDs = poolItem.LoadBalancerIDs
			changed = true
		}
		// Resolved load balancers come from item status and can change independently of the requested IDs.
		if !reflect.DeepEqual(item.PoolItemLoadBalancers, poolStatus.PoolItemLoadBalancers) {
			item.PoolItemLoadBalancers = poolStatus.PoolItemLoadBalancers
			changed = true
		}
		// Propagate uptime checks to the listeners managed through this binding.
		if !reflect.DeepEqual(item.UptimeCheck, poolItem.UptimeCheck) {
			item.UptimeCheck = poolItem.UptimeCheck
			changed = true
		}
	}
	return changed
}

// ensureCache applies persisted additions, updates and deletion outcomes under one lock.
func (pph *PortPoolHandler) ensureCache(poolKey string, allocatePolicy string, tmpItemsStatus []*networkextensionv1.
	PortPoolItemStatus,
	successDeletedKeyMap, failedDeletedKeyMap map[string]struct{}, newItemStatusList []*networkextensionv1.
		PortPoolItemStatus, updateItemStatusMap map[string]*networkextensionv1.PortPoolItemStatus,
	slotNotes map[string][]lbSlot) {

	pph.poolCache.Lock()
	defer pph.poolCache.Unlock()

	for _, itemStatus := range tmpItemsStatus {
		itemKey := itemStatus.GetKey()
		if _, ok := successDeletedKeyMap[itemKey]; !ok {
			if _, inOk := failedDeletedKeyMap[itemKey]; inOk {
				pph.poolCache.SetPortPoolItemStatus(poolKey, itemStatus) // nolint
				blog.Infof("set port pool %s item %s status to %s",
					poolKey, itemStatus.ItemName, constant.PortPoolItemStatusDeleting)
			}
		} else {
			pph.poolCache.DeletePortPoolItem(poolKey, itemKey)
			blog.Infof("delete port pool %s item %s", poolKey, itemStatus.ItemName)
		}
	}
	// New items need their allocation range initialized with the pool policy.
	// A cache insertion error is logged while the other items still receive their updates.
	for _, itemStatus := range newItemStatusList {
		if err := pph.poolCache.AddPortPoolItem(poolKey, allocatePolicy, itemStatus); err != nil {
			blog.Warnf("failed to add port pool %s item %v to cache, err %s", poolKey, itemStatus, err.Error())
		} else {
			blog.Infof("add port pool %s item %v to cache", poolKey, itemStatus)
			pph.applyItemSlots(poolKey, itemStatus.ItemName, slotNotes)
		}
	}
	// Existing items retain their allocated ports when their status is refreshed.
	for _, itemStatus := range updateItemStatusMap {
		pph.poolCache.SetPortPoolItemStatus(poolKey, itemStatus) // nolint
		blog.Infof("set port pool %s item %s status to %s", poolKey, itemStatus.ItemName, itemStatus.Status)
		pph.applyItemSlots(poolKey, itemStatus.ItemName, slotNotes)
	}
}

// applyItemSlots writes supply bits after cache ports exist. Caller already holds the lock.
func (pph *PortPoolHandler) applyItemSlots(poolKey, itemName string, notes map[string][]lbSlot) {
	if pph.cloud != constant.CloudAliyun {
		return
	}
	for _, slot := range notes[itemName] {
		pph.poolCache.SetSlotReady(poolKey, itemName, slot.protocol, slot.startPort, slot.endPort, slot.ready)
	}
}
