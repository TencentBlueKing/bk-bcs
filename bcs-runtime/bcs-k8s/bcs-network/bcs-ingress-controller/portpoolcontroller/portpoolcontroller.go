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

// Package portpoolcontroller controller for portpool
package portpoolcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	gocache "github.com/patrickmn/go-cache"
	k8scorev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	ingresscommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/metrics"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/option"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/portpoolcache"
	pkgcommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/pkg/common"
)

// PortPoolReconciler reconciler for bcs port pool
type PortPoolReconciler struct {
	opts        *option.ControllerOption
	ctx         context.Context
	k8sClient   client.Client
	eventer     record.EventRecorder
	lbClient    cloud.LoadBalance
	poolCache   *portpoolcache.Cache
	lbIDCache   *gocache.Cache
	lbNameCache *gocache.Cache
	isCacheSync bool
}

// NewPortPoolReconciler create port pool reconciler
func NewPortPoolReconciler(
	ctx context.Context,
	opts *option.ControllerOption,
	lbClient cloud.LoadBalance,
	k8sClient client.Client,
	eventer record.EventRecorder,
	poolCache *portpoolcache.Cache, lbIDCache *gocache.Cache, lbNameCache *gocache.Cache) *PortPoolReconciler {
	return &PortPoolReconciler{
		ctx:         ctx,
		opts:        opts,
		lbClient:    lbClient,
		k8sClient:   k8sClient,
		eventer:     eventer,
		poolCache:   poolCache,
		lbIDCache:   lbIDCache,
		lbNameCache: lbNameCache,
	}
}

// Reconcile reconcile port pool
func (ppr *PortPoolReconciler) Reconcile(req ctrl.Request) (res ctrl.Result, lastErr error) {
	defer func() {
		if err := recover(); err != nil {
			blog.Errorf("port pool reconcile panic: %v", err)
			res = ctrl.Result{
				Requeue:      true,
				RequeueAfter: 3 * time.Second,
			}
		}
	}()

	blog.V(3).Infof("PortPool %+v triggered", req.NamespacedName)
	if !ppr.isCacheSync {
		if err := ppr.initPortPoolCache(); err != nil {
			return ctrl.Result{}, fmt.Errorf("restore PortPool cache during reconciliation of %s: %w",
				req.NamespacedName, err)
		}
		ppr.isCacheSync = true
	}
	portPool := &networkextensionv1.PortPool{}
	if err := ppr.k8sClient.Get(ppr.ctx, req.NamespacedName, portPool); err != nil {
		if k8serrors.IsNotFound(err) {
			// we will add finalizer for port pool, so when get delete event, do nothing
			return ctrl.Result{}, nil
		}
	}

	handler := newPortPoolHandler(req.NamespacedName.Namespace, ppr.opts.Region, ppr.opts.Cloud,
		ppr.lbClient, ppr.k8sClient, ppr.poolCache, ppr.lbIDCache, ppr.lbNameCache)
	if portPool.DeletionTimestamp != nil {
		retry, err := handler.deletePortPool(portPool)
		if err != nil {
			blog.Warnf("delete port pool '%s/%s' failed, err: %s", portPool.GetNamespace(), portPool.GetName(),
				err.Error())
			metrics.IncreaseFailMetric(metrics.ObjectPortPool, metrics.FailTypeDeleteFailed, portPool.Namespace,
				portPool.Name)
			ppr.recordListenerEvent(portPool, k8scorev1.EventTypeWarning, "delete port pool failed", err.Error())
			return ctrl.Result{
				Requeue:      true,
				RequeueAfter: 5 * time.Second,
			}, nil
		}
		if retry {
			return ctrl.Result{
				Requeue:      true,
				RequeueAfter: 5 * time.Second,
			}, nil
		}
		return ctrl.Result{}, nil
	}

	if !pkgcommon.ContainsString(portPool.Finalizers, constant.FinalizerNameBcsIngressController) {
		portPool.Finalizers = append(portPool.Finalizers, constant.FinalizerNameBcsIngressController)
		if err := ppr.k8sClient.Update(context.Background(), portPool, &client.UpdateOptions{}); err != nil {
			blog.Warnf("add finalizer for port pool %s/%s failed, err %s",
				portPool.GetNamespace(), portPool.GetName(), err.Error())
			return ctrl.Result{Requeue: true, RequeueAfter: 5 * time.Second}, nil
		}
		return ctrl.Result{}, nil
	}

	// do update
	retry, err := handler.ensurePortPool(ppr.ctx, portPool)
	if err != nil {
		blog.Errorf("ensure portPool '%s/%s' failed, err: %s", portPool.GetNamespace(), portPool.GetName(),
			err.Error())
		metrics.IncreaseFailMetric(metrics.ObjectPortPool, metrics.FailTypeReconcileError, portPool.Namespace,
			portPool.Name)
		ppr.recordListenerEvent(portPool, k8scorev1.EventTypeWarning, "update port pool failed", err.Error())
		return ctrl.Result{
			Requeue:      true,
			RequeueAfter: 5 * time.Second,
		}, nil
	}
	if retry {
		return ctrl.Result{
			Requeue:      true,
			RequeueAfter: 5 * time.Second,
		}, nil
	}

	return ctrl.Result{Requeue: true,
		RequeueAfter: 20 * time.Minute}, nil
}

// when the first reconcile comes, there are all the data in the cache of controller manager
func (ppr *PortPoolReconciler) initPortPoolCache() error {
	ppr.poolCache.Lock()
	defer ppr.poolCache.Unlock()
	poolList := &networkextensionv1.PortPoolList{}
	if err := ppr.k8sClient.List(ppr.ctx, poolList); err != nil {
		return fmt.Errorf("list port pool failed when do init cache; err %w", err)
	}
	bindings, err := ppr.loadPortBindings()
	if err != nil {
		return err
	}
	// Publish only after all persistent declarations have been read and parsed.
	for _, pool := range poolList.Items {
		// when bcs-ingress-controller start, need to recover cache
		poolKey := ingresscommon.GetNamespacedNameKey(pool.GetName(), pool.GetNamespace())
		for _, itemStatus := range pool.Status.PoolItemStatuses {
			if !ppr.poolCache.IsItemExisted(poolKey, itemStatus.GetKey()) {
				// 适配旧版本升级（1.28.0-alpha.55以下）
				if len(itemStatus.Protocol) == 0 {
					var protocol string
					for _, item := range pool.Spec.PoolItems {
						if item.ItemName == itemStatus.ItemName {
							protocol = item.Protocol
							break
						}
					}
					protocol = ingresscommon.NormalizePortPoolItemProtocol(protocol, ppr.opts.Cloud)
					itemStatus.Protocol = ingresscommon.GetPortPoolItemProtocols(protocol)
				}
				if err := ppr.poolCache.AddPortPoolItem(poolKey, pool.GetAllocatePolicy(), itemStatus); err != nil {
					blog.Warnf("failed to add port pool %s item %v to cache, err %s",
						poolKey, itemStatus, err.Error())
				} else {
					blog.Infof("add port pool %s item %v to cache", poolKey, itemStatus)
				}
			}
		}
	}
	for _, portBinding := range bindings.Items {
		for _, bindingItem := range portBinding.Spec.PortBindingList {
			ppr.poolCache.SetPortBindingUsed(bindingItem, portBinding.GetPortBindingType(),
				portBinding.GetNamespace(), portBinding.GetName())
		}
	}
	return nil
}

type bindingDeclaration struct {
	object          metav1.Object
	namespace, kind string
}

func (ppr *PortPoolReconciler) loadPortBindings() (*networkextensionv1.PortBindingList, error) {
	portBindingMap := make(map[string]struct{})
	bindingItemList := &networkextensionv1.PortBindingList{}
	if err := ppr.k8sClient.List(ppr.ctx, bindingItemList); err != nil {
		return nil, fmt.Errorf("list port binding list failed, err %w", err)
	}
	for _, binding := range bindingItemList.Items {
		portBindingMap[fmt.Sprintf("%s/%s", binding.Namespace, binding.Name)] = struct{}{}
	}
	podList := &k8scorev1.PodList{}
	if err := ppr.k8sClient.List(ppr.ctx, podList); err != nil {
		return nil, fmt.Errorf("list pod list failed, err %w", err)
	}
	declarations := make([]bindingDeclaration, 0, len(podList.Items))
	for i := range podList.Items {
		declarations = append(declarations, bindingDeclaration{
			&podList.Items[i], podList.Items[i].Namespace, networkextensionv1.PortBindingTypePod})
	}
	if err := appendPortBindings(declarations, portBindingMap, bindingItemList); err != nil {
		return nil, err
	}
	nodeList := &k8scorev1.NodeList{}
	if err := ppr.k8sClient.List(ppr.ctx, nodeList); err != nil {
		return nil, fmt.Errorf("list node list failed, err %w", err)
	}
	declarations = make([]bindingDeclaration, 0, len(nodeList.Items))
	for i := range nodeList.Items {
		declarations = append(declarations, bindingDeclaration{
			&nodeList.Items[i], ppr.opts.NodePortBindingNs, networkextensionv1.PortBindingTypeNode})
	}
	if err := appendPortBindings(declarations, portBindingMap, bindingItemList); err != nil {
		return nil, err
	}
	return bindingItemList, nil
}

func appendPortBindings(declarations []bindingDeclaration, portBindingMap map[string]struct{},
	bindingItemList *networkextensionv1.PortBindingList) error {
	for _, declaration := range declarations {
		bindingText, declared := declaration.object.GetAnnotations()[constant.AnnotationForPortPoolBindings]
		_, exists := portBindingMap[fmt.Sprintf("%s/%s", declaration.namespace, declaration.object.GetName())]
		if !declared || exists {
			continue
		}
		var items []*networkextensionv1.PortBindingItem
		if err := json.Unmarshal([]byte(bindingText), &items); err != nil {
			return fmt.Errorf("unmarshal %s port binding %s/%s failed, err %s", declaration.kind,
				declaration.namespace, declaration.object.GetName(), err.Error())
		}
		bindingItemList.Items = append(bindingItemList.Items, networkextensionv1.PortBinding{
			ObjectMeta: metav1.ObjectMeta{Name: declaration.object.GetName(), Namespace: declaration.namespace,
				Labels: map[string]string{networkextensionv1.PortBindingTypeLabelKey: declaration.kind}},
			Spec: networkextensionv1.PortBindingSpec{PortBindingList: items},
		})
	}
	return nil
}

// SetupWithManager set reconciler
func (ppr *PortPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&networkextensionv1.PortPool{}).
		WithEventFilter(getPortPoolPredicate()).
		WithOptions(controller.Options{MaxConcurrentReconciles: 20}).
		Complete(ppr)
}

func (ppr *PortPoolReconciler) recordListenerEvent(pool *networkextensionv1.PortPool, eType, reason, msg string) {
	if ppr.eventer == nil {
		return
	}
	ppr.eventer.Event(pool, eType, reason, msg)
}

func getPortPoolPredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			newPool, okNew := e.ObjectNew.(*networkextensionv1.PortPool)
			oldPool, okOld := e.ObjectOld.(*networkextensionv1.PortPool)
			if !okNew || !okOld {
				return true
			}
			if reflect.DeepEqual(newPool.Spec, oldPool.Spec) &&
				reflect.DeepEqual(newPool.DeletionTimestamp, oldPool.DeletionTimestamp) &&
				reflect.DeepEqual(newPool.Finalizers, oldPool.Finalizers) {
				blog.V(5).Infof("port pool %+v updated, but spec not change", newPool)
				return false
			}
			return true
		},
	}
}
