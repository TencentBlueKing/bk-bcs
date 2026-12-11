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

// Package portpoolcache 维护端口池中端口的使用情况, 新增Pod时从该缓存中分配端口使用
package portpoolcache

import (
	"container/heap"
	"fmt"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// CachePool pool of ports
type CachePool struct {
	PoolKey        string
	ItemList       []*CachePoolItem
	AllocatePolicy string
	cloud          string
}

// NewCachePool create cache pool
func NewCachePool(key, allocatePolicy, cloud string) *CachePool {
	return &CachePool{
		PoolKey:        key,
		AllocatePolicy: allocatePolicy,
		cloud:          cloud,
	}
}

// GetKey get key of caced pool
func (cp *CachePool) GetKey() string {
	return cp.PoolKey
}

// HasItem see if a item with certain key exists in pool cache
func (cp *CachePool) HasItem(poolItemKey string) bool {
	for _, item := range cp.ItemList {
		if item.GetKey() == poolItemKey {
			return true
		}
	}
	return false
}

// AddPoolItem add pool item into port pool cache
func (cp *CachePool) AddPoolItem(itemStatus *networkextensionv1.PortPoolItemStatus) error {
	if itemStatus == nil {
		return fmt.Errorf("item status cannot be empty")
	}
	if cp.HasItem(itemStatus.GetKey()) {
		return fmt.Errorf("item %s of pool %s already exists", itemStatus.GetKey(), cp.GetKey())
	}
	poolItem, err := NewCachePoolItem(cp.GetKey(), cp.cloud, itemStatus)
	if err != nil {
		return fmt.Errorf("new cache pool item failed, err %s", err.Error())
	}
	cp.ItemList = append(cp.ItemList, poolItem)
	return nil
}

// DeletePoolItem delete item from cache
func (cp *CachePool) DeletePoolItem(poolItemKey string) {
	for index, item := range cp.ItemList {
		if item.GetKey() == poolItemKey {
			cp.ItemList = append(cp.ItemList[0:index], cp.ItemList[index+1:]...)
			break
		}
	}
}

// SetItemStatus update item status in port pool cache
func (cp *CachePool) SetItemStatus(itemStatus *networkextensionv1.PortPoolItemStatus) error {
	poolItemKey := itemStatus.GetKey()
	for _, item := range cp.ItemList {
		if item.GetKey() == poolItemKey {
			if item.Status != itemStatus.Status {
				item.SetStatus(itemStatus.Status)
			}
			if item.ItemStatus == nil {
				item.SetItemsStatus(itemStatus)
				return nil
			}
			if itemStatus.EndPort > item.ItemStatus.EndPort {
				if err := item.IncreaseEndPort(int(itemStatus.EndPort)); err != nil {
					return err
				}
			}
			item.SetItemsStatus(itemStatus)
			return nil
		}
	}
	return fmt.Errorf("item %s in pool %s not found", poolItemKey, cp.PoolKey)
}

func (cp *CachePool) getItem(poolItemKey string) *CachePoolItem {
	for _, item := range cp.ItemList {
		if item.GetKey() == poolItemKey {
			return item
		}
	}
	return nil
}

// AllocatePortBinding allocate port by protocol
func (cp *CachePool) AllocatePortBinding(protocol, itemName string) (
	*networkextensionv1.PortPoolItemStatus, AllocatedPortItem, error) {
	var itemList []*CachePoolItem
	blog.Infof("allocate policy: %s", cp.AllocatePolicy)
	switch cp.AllocatePolicy {
	case networkextensionv1.PortPoolAllocatePolicyAverage:
		itemHeap := &maxHeap{}
		heap.Init(itemHeap)
		for _, item := range cp.ItemList {
			heap.Push(itemHeap, poolItemStat{
				PoolItem:         item,
				AvailablePortNum: item.GetAllocatablePortNum(protocol),
			})
		}
		for itemHeap.Len() != 0 {
			itemList = append(itemList, heap.Pop(itemHeap).(poolItemStat).PoolItem)
		}
	default:
		itemList = cp.ItemList
	}

	for _, item := range itemList {
		if itemName != "" && item.ItemStatus.ItemName != itemName {
			continue
		}
		retPort := item.Allocate(protocol)
		if retPort != nil {
			return item.ItemStatus, AllocatedPortItem{
				PoolKey:     cp.PoolKey,
				PoolItemKey: item.ItemStatus.GetKey(),
				Protocol:    protocol,
				StartPort:   retPort.StartPort,
				EndPort:     retPort.EndPort,
				IsUsed:      retPort.Used,
			}, nil
		}
	}
	return nil, AllocatedPortItem{}, cp.allocationError(protocol, itemName,
		fmt.Errorf("no available port in pool %s for protocol %s", cp.PoolKey, protocol))
}

// AllocateAllProtocolPortBinding allocate ports with all protocols, if itemName is set,
// only allocate port from the specified item
func (cp *CachePool) AllocateAllProtocolPortBinding(itemName string) (
	*networkextensionv1.PortPoolItemStatus, map[string]AllocatedPortItem, error) {
	var itemList []*CachePoolItem
	switch cp.AllocatePolicy {
	case networkextensionv1.PortPoolAllocatePolicyAverage:
		itemHeap := &maxHeap{}
		heap.Init(itemHeap)
		for _, item := range cp.ItemList {
			heap.Push(itemHeap, poolItemStat{
				PoolItem:         item,
				AvailablePortNum: item.GetAllocatablePortNum(""), // empty protocol means allocate all protocols
			})
		}
		for itemHeap.Len() != 0 {
			itemList = append(itemList, heap.Pop(itemHeap).(poolItemStat).PoolItem)
		}
	default:
		itemList = cp.ItemList
	}

	for _, item := range itemList {
		if itemName != "" && item.ItemStatus.ItemName != itemName {
			continue
		}
		retPortMap := item.AllocateAllProtocolPort()
		if retPortMap == nil {
			continue
		}
		retMap := make(map[string]AllocatedPortItem)
		for protocol, retPort := range retPortMap {
			retMap[protocol] = AllocatedPortItem{
				PoolKey:     cp.PoolKey,
				PoolItemKey: item.ItemStatus.GetKey(),
				Protocol:    protocol,
				StartPort:   retPort.StartPort,
				EndPort:     retPort.EndPort,
				IsUsed:      retPort.Used,
			}
		}
		return item.ItemStatus, retMap, nil
	}
	return nil, nil, cp.allocationError("", itemName, fmt.Errorf("no suitable item in pool %s", cp.PoolKey))
}

func (cp *CachePool) allocationError(protocol, itemName string, err error) error {
	if cp.cloud != constant.CloudIBM {
		return err
	}
	for _, item := range cp.ItemList {
		if (itemName != "" && item.ItemStatus.ItemName != itemName) || !item.allocationBlocked() {
			continue
		}
		if protocol != "" {
			if _, ok := item.PortListMap[protocol]; !ok {
				continue
			}
		} else if len(item.ProtocolList) < 2 {
			continue
		}
		return fmt.Errorf("%w; IBM item %s is not Ready (status=%q): %s",
			err, item.ItemStatus.ItemName, item.Status, item.ItemStatus.Message)
	}
	return err
}

// ReleasePortBinding release port to port pool cache
func (cp *CachePool) ReleasePortBinding(poolItemKey, protocol string, startPort, endPort int) {
	for _, item := range cp.ItemList {
		if item.GetKey() == poolItemKey {
			item.Release(protocol, startPort, endPort)
		}
	}
}

// SetPortBindingUsed occupy port item
func (cp *CachePool) SetPortBindingUsed(poolItemKey, protocol string, startPort, endPort int, refType, refNs,
	refName string) {
	for _, item := range cp.ItemList {
		if item.GetKey() == poolItemKey {
			item.SetPortUsed(protocol, startPort, endPort, refType, refNs, refName)
		}
	}
}

// SetSlotReady stores the combined ready state on one existing item slot.
// A missing item is logged and ignored. The caller holds the cache lock.
func (cp *CachePool) SetSlotReady(itemName, protocol string, startPort, endPort int, ready bool) {
	for _, item := range cp.ItemList {
		if item.GetKey() == itemName {
			item.SetSlotReady(protocol, startPort, endPort, ready)
			return
		}
	}
	blog.V(4).Infof("port pool item %s not found in pool %s", itemName, cp.PoolKey)
}
