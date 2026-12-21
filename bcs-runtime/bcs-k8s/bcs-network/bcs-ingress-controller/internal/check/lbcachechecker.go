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

package check

import (
	"container/heap"
	"context"
	"errors"
	"time"

	gocache "github.com/patrickmn/go-cache"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// IngressChecker do ingress related check
type IngressChecker struct {
	cli              client.Client
	lbClient         cloud.LoadBalance
	ingressValidater cloud.Validater
	provider         string

	// cache for cloud loadbalance id
	lbIDCache *gocache.Cache
	// cache for cloud loadbalance name
	lbNameCache *gocache.Cache
	// expiration of lb cache, unit: minute
	lbCacheExpiration int
}

// NewIngressChecker return new ingress checker
func NewIngressChecker(cli client.Client, lbClient cloud.LoadBalance, lbIDCache, lbNameCache *gocache.Cache,
	lbCacheExpiration int, validater cloud.Validater) *IngressChecker {
	var provider string
	if identified, ok := validater.(interface{ CloudName() string }); ok {
		provider = identified.CloudName()
	}
	return &IngressChecker{
		cli:               cli,
		lbClient:          lbClient,
		ingressValidater:  validater,
		provider:          provider,
		lbIDCache:         lbIDCache,
		lbNameCache:       lbNameCache,
		lbCacheExpiration: lbCacheExpiration,
	}
}

// Run start check
func (ic *IngressChecker) Run() {
	blog.Infof("ingress checker begin")

	ingressList := &networkextensionv1.IngressList{}
	if err := ic.cli.List(context.TODO(), ingressList); err != nil {
		blog.Errorf("list ingress failed, err: %s", err.Error())
		return
	}

	// 初始化堆， 小顶堆顺序保存lb
	lbHeap := &minHeap{}
	heap.Init(lbHeap)
	viewedLB := sets.NewString()
	renewCnt := 0

	queue := func(target networkextensionv1.IngressLoadBalancer, namespace, name, protocolLayer string) {
		info := lbInfo{
			LoadBalancerID:  target.LoadbalancerID,
			Region:          target.Region,
			EntityNamespace: namespace,
			EntityName:      name,
			ProtocolLayer:   protocolLayer,
		}
		renewCnt += ic.queueRefresh(lbHeap, viewedLB, info)
	}

	for _, ingress := range ingressList.Items {
		protocolLayer := ic.ingressProtocolLayer(&ingress)
		for _, lb := range ingress.Status.Loadbalancers {
			queue(lb, ingress.Namespace, ingress.Name, protocolLayer)
		}
	}

	portpoolList := &networkextensionv1.PortPoolList{}
	if err := ic.cli.List(context.TODO(), portpoolList); err != nil {
		blog.Errorf("list portpool failed, err: %s", err.Error())
		return
	}
	for _, portpool := range portpoolList.Items {
		for _, item := range portpool.Status.PoolItemStatuses {
			for _, lb := range item.PoolItemLoadBalancers {
				queue(*lb, portpool.Namespace, portpool.Name, constant.ProtocolLayerTransport)
			}
		}
	}

	for remaining := min(15-renewCnt, lbHeap.Len()); remaining > 0; remaining-- {
		ic.renewCache(heap.Pop(lbHeap).(lbInfo))
	}

	blog.Infof("ingress checker done")
}

// queueRefresh schedules a near-expiry target once and counts immediate refreshes.
func (ic *IngressChecker) queueRefresh(queue *minHeap, seen sets.String, info lbInfo) int {
	key := cloud.LBCacheKey(ic.provider, ic.lbClient, info.EntityNamespace, info.Region, info.LoadBalancerID)
	cached, expiration, exist := ic.lbIDCache.GetWithExpiration(key)
	if !exist || seen.Has(key) {
		return 0
	}
	seen.Insert(key)
	info.ExpireTime = int(time.Until(expiration).Minutes())
	// Use the cached name to identify the old Aliyun name key even for ID-only references.
	if lb, ok := cached.(*cloud.LoadBalanceObject); ok && ic.provider == constant.CloudAliyun {
		info.LoadBalancerName = lb.Name
	}
	if info.ExpireTime < 5 {
		ic.renewCache(info)
		return 1
	}
	if info.ExpireTime < 30 {
		heap.Push(queue, info)
	}
	return 0
}

// ingressProtocolLayer resolves the protocol layer for the given Ingress, using the cloud selector when supported.
func (ic *IngressChecker) ingressProtocolLayer(ingress *networkextensionv1.Ingress) string {
	if selector, ok := ic.ingressValidater.(cloud.IngressLayerSelector); ok {
		return selector.IngressProtocolLayer(ingress)
	}
	return common.GetIngressProtocolLayer(ingress)
}

func (ic *IngressChecker) renewCache(info lbInfo) {
	var lbObj *cloud.LoadBalanceObject
	var err error

	if ic.lbClient.IsNamespaced() {
		lbObj, err = ic.lbClient.DescribeLoadBalancerWithNs(info.EntityNamespace, info.Region,
			info.LoadBalancerID, "", info.ProtocolLayer)
	} else {
		lbObj, err = ic.lbClient.DescribeLoadBalancer(info.Region, info.LoadBalancerID, "",
			info.ProtocolLayer)
	}

	idKey := cloud.LBCacheKey(ic.provider, ic.lbClient, info.EntityNamespace, info.Region, info.LoadBalancerID)
	oldNameKey := cloud.LBCacheKey(ic.provider, ic.lbClient, info.EntityNamespace, info.Region, info.LoadBalancerName)
	if err != nil {
		if errors.Is(err, cloud.ErrLoadbalancerNotFound) {
			blog.Warnf("%s/%s lb '%s' not found", info.EntityNamespace, info.EntityName, info.LoadBalancerID)
			ic.lbIDCache.Delete(idKey)
			if ic.provider != constant.CloudAliyun || info.LoadBalancerName != "" {
				ic.lbNameCache.Delete(oldNameKey)
			}
		} else {
			blog.Errorf("describe loadbalancer '%s' from cloud failed, ingress: %s/%s, err: %s",
				info.LoadBalancerID, info.EntityNamespace, info.EntityName, err.Error())
		}
		return
	}

	ic.lbIDCache.SetDefault(idKey, lbObj)
	if ic.provider != constant.CloudAliyun {
		ic.lbNameCache.SetDefault(oldNameKey, lbObj)
		return
	}
	// Evict the previous name after a rename so it cannot resolve to the same load balancer.
	if info.LoadBalancerName != lbObj.Name && info.LoadBalancerName != "" {
		ic.lbNameCache.Delete(oldNameKey)
	}
	if lbObj.Name != "" {
		nameKey := cloud.LBCacheKey(ic.provider, ic.lbClient, info.EntityNamespace, lbObj.Region, lbObj.Name)
		ic.lbNameCache.SetDefault(nameKey, lbObj)
	}
}

type lbInfo struct {
	LoadBalancerID   string
	LoadBalancerName string
	Region           string
	EntityNamespace  string
	EntityName       string
	ProtocolLayer    string

	ExpireTime int // 过期剩余时间，单位分钟
}

type minHeap []lbInfo

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].ExpireTime < h[j].ExpireTime }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *minHeap) Push(x interface{}) {
	*h = append(*h, x.(lbInfo))
}

func (h *minHeap) Pop() interface{} {
	old := *h
	n := len(old)
	if n <= 0 {
		return nil
	}
	x := old[n-1]
	*h = old[0 : n-1]
	return x
}
