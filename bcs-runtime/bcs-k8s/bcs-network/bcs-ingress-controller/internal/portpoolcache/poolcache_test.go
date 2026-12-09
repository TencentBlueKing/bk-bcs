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

package portpoolcache

import (
	"fmt"
	"reflect"
	"testing"

	ingresscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

func getNewCache() (*Cache, error) {
	cache := NewCache("")
	if err := cache.AddPortPoolItem(ingresscommon.GetNamespacedNameKey("test1", "ns1"), networkextensionv1.PortPoolAllocatePolicyDefault, &networkextensionv1.PortPoolItemStatus{
		ItemName:        "item1",
		LoadBalancerIDs: []string{"lb1", "lb2"},
		StartPort:       30000,
		EndPort:         31000,
		Protocol:        []string{"TCP", "UDP"},
		Status:          constant.PortBindingStatusReady,
	}); err != nil {
		return nil, err
	}
	if err := cache.AddPortPoolItem(ingresscommon.GetNamespacedNameKey("test1", "ns1"), networkextensionv1.PortPoolAllocatePolicyDefault, &networkextensionv1.PortPoolItemStatus{
		ItemName:        "item2",
		LoadBalancerIDs: []string{"lb3", "lb4"},
		StartPort:       30000,
		EndPort:         31000,
		Protocol:        []string{"TCP", "UDP"},
		Status:          constant.PortBindingStatusReady,
	}); err != nil {
		return nil, err
	}
	return cache, nil
}

func TestSetItemStatus(t *testing.T) {
	poolKey := ingresscommon.GetNamespacedNameKey("test1", "ns1")
	newStatus := &networkextensionv1.PortPoolItemStatus{
		ItemName:        "item2",
		LoadBalancerIDs: []string{"lb3", "lb4"},
		StartPort:       30000,
		EndPort:         32000,
		Protocol:        []string{"TCP", "UDP"},
		Status:          constant.PortBindingStatusReady,
	}
	cache, err := getNewCache()
	if err != nil {
		t.Fatalf("fail, %s", err.Error())
	}
	cache.SetPortPoolItemStatus(poolKey, newStatus)
	for poolKey, pool := range cache.portPoolMap {
		for _, item := range pool.ItemList {
			for protocol, list := range item.PortListMap {
				fmt.Printf("%s/%s :%d/%d", poolKey, protocol, list.GetAvailabePortNum(), list.GetAvailabePortNum())
			}
		}
	}
}

// TestCache tests cache functions
func TestCacheAllocate(t *testing.T) {
	cache, err := getNewCache()
	if err != nil {
		t.Fatalf("failed to get new cache")
	}

	_, cachePortItem, err := cache.AllocatePortBinding(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "TCP", "")
	if err != nil {
		t.Fatalf("allocate port binding failed, err %s", err.Error())
	}
	expectItem := AllocatedPortItem{
		PoolKey:     ingresscommon.GetNamespacedNameKey("test1", "ns1"),
		PoolItemKey: "item1",
		Protocol:    "TCP",
		StartPort:   30000,
		EndPort:     0,
		IsUsed:      true,
	}
	if !reflect.DeepEqual(cachePortItem, expectItem) {
		t.Fatalf("expect %v, but get %v", expectItem, cachePortItem)
	}

	_, cachePortItem, err = cache.AllocatePortBinding(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "TCP", "")
	if err != nil {
		t.Fatalf("allocate port binding failed, err %s", err.Error())
	}
	expectItem = AllocatedPortItem{
		PoolKey:     ingresscommon.GetNamespacedNameKey("test1", "ns1"),
		PoolItemKey: "item1",
		Protocol:    "TCP",
		StartPort:   30001,
		EndPort:     0,
		IsUsed:      true,
	}
	if !reflect.DeepEqual(cachePortItem, expectItem) {
		t.Fatalf("expect %v, but get %v", expectItem, cachePortItem)
	}

	cache.ReleasePortBinding(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "item1", "TCP", 30001, 0)

	if cache.portPoolMap[ingresscommon.GetNamespacedNameKey("test1", "ns1")].ItemList[0].PortListMap["TCP"].AllocatedPortNum != 1 {
		t.Fatalf("allocated port number %d is not 1",
			cache.portPoolMap[ingresscommon.GetNamespacedNameKey("test1", "ns1")].ItemList[0].PortListMap["TCP"].AllocatedPortNum)
	}
}

// TestDeletePortPoolItem test delete port pool item
func TestDeletePortPoolItem(t *testing.T) {
	cache, err := getNewCache()
	if err != nil {
		t.Fatalf("failed to get new cache")
	}

	testItem := &networkextensionv1.PortPoolItemStatus{
		ItemName:        "item2",
		LoadBalancerIDs: []string{"lb3", "lb4"},
		StartPort:       30000,
		EndPort:         31000,
		Protocol:        []string{"TCP", "UDP"},
		Status:          constant.PortBindingStatusReady,
	}
	cache.DeletePortPoolItem(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "item1")
	if !reflect.DeepEqual(cache.portPoolMap[ingresscommon.GetNamespacedNameKey("test1", "ns1")].ItemList[0].ItemStatus, testItem) {
		t.Fatalf("expect %v but get %v", testItem, cache.portPoolMap[ingresscommon.GetNamespacedNameKey("test1", "ns1")].ItemList[0].ItemStatus)
	}
}

// TestSetPortBindingUsed test set port binding used
func TestSetPortBindingUsed(t *testing.T) {
	cache, err := getNewCache()
	if err != nil {
		t.Fatalf("failed to get new cache")
	}

	cache.SetPortBindingUsed(&networkextensionv1.PortBindingItem{
		PoolName: "test1", PoolNamespace: "ns1", PoolItemName: "item1",
		LoadBalancerIDs: []string{"lb1", "lb2"}, Protocol: "TCP", StartPort: 30000,
	}, networkextensionv1.PortBindingTypePod, "ns1", "pod1")
	_, cachePortItem, err := cache.AllocatePortBinding(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "TCP", "")
	if err != nil {
		t.Fatalf("allocate port binding failed, err %s", err.Error())
	}
	expectItem := AllocatedPortItem{
		PoolKey:     ingresscommon.GetNamespacedNameKey("test1", "ns1"),
		PoolItemKey: "item1",
		Protocol:    "TCP",
		StartPort:   30001,
		EndPort:     0,
		IsUsed:      true,
	}
	if !reflect.DeepEqual(cachePortItem, expectItem) {
		t.Fatalf("expect %v, but get %v", expectItem, cachePortItem)
	}
}

// TestIsItemExisted test IsItemExisted function
func TestIsItemExisted(t *testing.T) {
	cache, err := getNewCache()
	if err != nil {
		t.Fatalf("failed to get new cache")
	}
	if !cache.IsItemExisted(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "item1") {
		t.Fatalf("pool test1.ns1, item item1-lb1,lb2 should be existed")
	}
	if cache.IsItemExisted(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "item1-lb1,lb22") {
		t.Fatalf("pool test1.ns1, item item1-lb1,lb2 should not be existed")
	}
}

// TestAllocateAllProtocolPortBinding test AllocateAllProtocolPortBinding function
func TestAllocateAllProtocolPortBinding(t *testing.T) {
	cache, err := getNewCache()
	if err != nil {
		t.Fatalf("failed to get new cache")
	}

	cache.SetPortBindingUsed(&networkextensionv1.PortBindingItem{
		PoolName: "test1", PoolNamespace: "ns1", PoolItemName: "item1",
		LoadBalancerIDs: []string{"lb1", "lb2"}, Protocol: "TCP", StartPort: 30000,
	}, networkextensionv1.PortBindingTypePod, "ns1", "pod1")
	_, mapItem, err := cache.AllocateAllProtocolPortBinding(ingresscommon.GetNamespacedNameKey("test1", "ns1"), "")
	if err != nil {
		t.Fatalf("allocate port binding failed, err %s", err.Error())
	}
	expectMap := map[string]AllocatedPortItem{
		"TCP": {
			PoolKey:     ingresscommon.GetNamespacedNameKey("test1", "ns1"),
			PoolItemKey: "item1",
			Protocol:    "TCP",
			StartPort:   30001,
			EndPort:     0,
			IsUsed:      true,
		},
		"UDP": {
			PoolKey:     ingresscommon.GetNamespacedNameKey("test1", "ns1"),
			PoolItemKey: "item1",
			Protocol:    "UDP",
			StartPort:   30001,
			EndPort:     0,
			IsUsed:      true,
		},
	}
	if !reflect.DeepEqual(mapItem, expectMap) {
		t.Fatalf("expect %v, but get %v", mapItem, expectMap)
	}
}
