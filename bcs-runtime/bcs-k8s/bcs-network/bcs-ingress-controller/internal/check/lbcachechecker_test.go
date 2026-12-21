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
	"fmt"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	gocache "github.com/patrickmn/go-cache"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/aliyun"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/mock"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud/tencentcloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

// TestCheckerRefreshesCache verifies that a rename refreshes both scoped cache indexes.
func TestCheckerRefreshesCache(t *testing.T) {
	refreshed := &cloud.LoadBalanceObject{LbID: "nlb-123", Name: "refreshed-nlb", Region: "region"}
	checker, idCache, nameCache, _ := newCheckerCacheFixture(t, refreshed, nil)
	checker.Run()
	if got, ok := idCache.Get("test/region:nlb-123"); !ok || got != refreshed {
		t.Fatalf("ID cache = %v, found %v; want refreshed result", got, ok)
	}
	_, exp, ok := idCache.GetWithExpiration("test/region:nlb-123")
	if !ok || time.Until(exp) < 59*time.Minute || time.Until(exp) > time.Hour {
		t.Fatalf("cache expiry = %v (found=%v), want configured one-hour TTL", exp, ok)
	}
	if got, ok := nameCache.Get("test/region:refreshed-nlb"); !ok || got != refreshed {
		t.Fatalf("name cache = %v, found %v; want the current cloud name", got, ok)
	}
	if _, ok := nameCache.Get("test/region:example-nlb"); ok {
		t.Error("previous name remains cached after rename")
	}
}

// TestCheckerEvictsWrappedNotFound verifies scoped eviction when a load balancer is gone.
func TestCheckerEvictsWrappedNotFound(t *testing.T) {
	wrapped := fmt.Errorf("describe failed: %w", cloud.ErrLoadbalancerNotFound)
	checker, idCache, nameCache, oldLB := newCheckerCacheFixture(t, nil, wrapped)
	nameCache.SetDefault("peer/region:example-nlb", oldLB)
	checker.Run()

	if _, ok := idCache.Get("test/region:nlb-123"); ok {
		t.Error("ID cache entry remains after NotFound")
	}
	if _, ok := nameCache.Get("test/region:example-nlb"); ok {
		t.Error("name cache entry remains after NotFound")
	}
	if got, ok := nameCache.Get("peer/region:example-nlb"); !ok || got != oldLB {
		t.Error("refresh modified another namespace's name cache")
	}
}

func newCheckerCacheFixture(t *testing.T, result *cloud.LoadBalanceObject, describeErr error) (
	*IngressChecker, *gocache.Cache, *gocache.Cache, *cloud.LoadBalanceObject) {
	t.Helper()
	ctrl := gomock.NewController(t)

	scheme := runtime.NewScheme()
	if err := networkextensionv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	ingress := &networkextensionv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "ingress", Namespace: "test"},
		Spec:       networkextensionv1.IngressSpec{Rules: []networkextensionv1.IngressRule{{Protocol: constant.ProtocolTCP}}},
		Status: networkextensionv1.IngressStatus{Loadbalancers: []networkextensionv1.IngressLoadBalancer{{
			LoadbalancerID:   "nlb-123",
			LoadbalancerName: "example-nlb",
			Region:           "region",
		}}},
	}
	cli := k8sfake.NewFakeClientWithScheme(scheme, ingress)
	idCache := gocache.New(time.Hour, time.Hour)
	nameCache := gocache.New(time.Hour, time.Hour)
	oldLB := &cloud.LoadBalanceObject{LbID: "nlb-123", Name: "example-nlb", Region: "region"}
	idCache.Set("test/region:nlb-123", oldLB, 10*time.Second)
	nameCache.Set("test/region:example-nlb", oldLB, 10*time.Second)
	lbClient := mock.NewMockLoadBalance(ctrl)
	lbClient.EXPECT().IsNamespaced().Return(true).AnyTimes()
	lbClient.EXPECT().DescribeLoadBalancerWithNs("test", "region", "nlb-123", "", constant.ProtocolLayerTransport).
		Return(result, describeErr).Times(1)

	checker := NewIngressChecker(cli, scopedCacheClient{lbClient}, idCache, nameCache, 60, aliyun.NewAliyunValidater(false))
	return checker, idCache, nameCache, oldLB
}

// TestTencentCheckerStillRefreshes verifies that Tencent retains the existing global cache layout.
func TestTencentCheckerStillRefreshes(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	scheme := runtime.NewScheme()
	if err := networkextensionv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	ingress := &networkextensionv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "ingress", Namespace: "test"},
		Status: networkextensionv1.IngressStatus{Loadbalancers: []networkextensionv1.IngressLoadBalancer{{
			LoadbalancerID:   "lb-123",
			LoadbalancerName: "example-clb",
			Region:           "region",
		}}},
	}
	cli := k8sfake.NewFakeClientWithScheme(scheme, ingress)
	idCache := gocache.New(time.Hour, time.Hour)
	oldLB := &cloud.LoadBalanceObject{LbID: "lb-123", Name: "example-clb", Region: "region"}
	idCache.Set("region:lb-123", oldLB, time.Minute)
	lbClient := mock.NewMockLoadBalance(ctrl)
	lbClient.EXPECT().IsNamespaced().Return(false).AnyTimes()
	newLB := &cloud.LoadBalanceObject{LbID: "lb-123", Name: "refreshed-clb", Region: "region"}
	lbClient.EXPECT().DescribeLoadBalancer("region", "lb-123", "", constant.ProtocolLayerApplication).
		Return(newLB, nil).Times(1)

	checker := NewIngressChecker(cli, lbClient, idCache, gocache.New(time.Hour, time.Hour), 60, tencentcloud.NewClbValidater())
	checker.Run()
	if got, ok := idCache.Get("region:lb-123"); !ok || got != newLB {
		t.Fatalf("ID cache = %v, found %v; want refreshed result", got, ok)
	}
}

type scopedCacheClient struct{ cloud.LoadBalance }

func (scopedCacheClient) LBCacheNamespace(ns string) string { return ns }
