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

package portbindingcontroller

import (
	"context"
	"errors"
	"reflect"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	k8sapitypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/common"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
)

var errListenerOwner = errors.New("listener belongs to another pool or item")

type portBindingItemHandler struct {
	ctx       context.Context
	k8sClient client.Client
}

func newPortBindingItemHandler(ctx context.Context, k8sClient client.Client) *portBindingItemHandler {
	return &portBindingItemHandler{
		ctx:       ctx,
		k8sClient: k8sClient,
	}
}

// ensureItem reconciles the binding item and reports its current readiness.
func (pbih *portBindingItemHandler) ensureItem(
	portBinding *networkextensionv1.PortBinding, tmpTargetGroup *networkextensionv1.ListenerTargetGroup,
	item *networkextensionv1.PortBindingItem, itemStatus *networkextensionv1.PortBindingStatusItem,
	waitForReplacement bool) *networkextensionv1.PortBindingStatusItem {
	if tmpTargetGroup == nil {
		return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusNotReady)
	}
	// when status is empty, just return initializing status
	if itemStatus == nil {
		return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusInitializing)
	}
	// update listener
	portPool := &networkextensionv1.PortPool{}
	if err := pbih.k8sClient.Get(pbih.ctx, k8sapitypes.NamespacedName{
		Name:      item.PoolName,
		Namespace: item.PoolNamespace,
	}, portPool); err != nil {
		blog.Warnf("failed to get port pool %s/%s failed, err %s", item.PoolName, item.PoolNamespace, err.Error())
		return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusInitializing)
	}

	status := pbih.ensureItemListeners(portBinding, portPool, tmpTargetGroup, item, waitForReplacement)
	return pbih.generateStatus(item, itemStatus, status)
}

// ensureItemListeners reports Ready only after all bound listeners have synced their target group.
func (pbih *portBindingItemHandler) ensureItemListeners(portBinding *networkextensionv1.PortBinding,
	portPool *networkextensionv1.PortPool, targetGroup *networkextensionv1.ListenerTargetGroup,
	item *networkextensionv1.PortBindingItem, waitForReplacement bool) string {
	allReady := len(item.PoolItemLoadBalancers) > 0
	for _, lbObj := range item.PoolItemLoadBalancers {
		key := k8sapitypes.NamespacedName{
			Name:      common.GetListenerNameWithProtocol(lbObj.LoadbalancerID, item.Protocol, item.StartPort, item.EndPort),
			Namespace: item.PoolNamespace,
		}
		listener, err := pbih.getItemListener(key, item)
		if err != nil {
			blog.Warnf("failed to get listener %s, err %s", key, err.Error())
			return constant.PortBindingItemStatusInitializing
		}

		// A terminating Listener can still report its old target as synced.
		if waitForReplacement && !listener.DeletionTimestamp.IsZero() {
			return constant.PortBindingItemStatusNotReady
		}

		// Generated targets contain one backend; equality also excludes empty listener targets.
		if reflect.DeepEqual(listener.Spec.TargetGroup, targetGroup) {
			if listener.Status.Status != networkextensionv1.ListenerStatusSynced {
				blog.V(4).Infof("listener %s changes not synced", key)
				return constant.PortBindingItemStatusNotReady
			}
			continue
		}

		if err := pbih.updateItemListener(key, item, portBinding, portPool, targetGroup); err != nil {
			blog.Warnf("failed to update listener %s, err %s", key, err.Error())
			return constant.PortBindingItemStatusInitializing
		}
		allReady = false
		blog.V(3).Infof("update listener %s successfully", key)
	}
	if allReady {
		return constant.PortBindingItemStatusReady
	}
	return constant.PortBindingItemStatusNotReady
}

func (pbih *portBindingItemHandler) getItemListener(
	key k8sapitypes.NamespacedName, item *networkextensionv1.PortBindingItem) (*networkextensionv1.Listener, error) {
	listener := &networkextensionv1.Listener{}
	if err := pbih.k8sClient.Get(pbih.ctx, key, listener); err != nil {
		return nil, err
	}
	ownerKind := listener.Labels[networkextensionv1.LabelKeyForOwnerKind]
	ownerName := listener.Labels[networkextensionv1.LabelKeyForOwnerName]
	if (ownerKind != "" && ownerKind != constant.KindPortPool) || (ownerName != "" && ownerName != item.PoolName) {
		return nil, errListenerOwner
	}
	itemKey := common.GetPortPoolListenerLabelKey(item.PoolName, item.PoolItemName)
	for key, value := range listener.Labels {
		if value == networkextensionv1.LabelValueForPortPoolItemName && key != itemKey {
			return nil, errListenerOwner
		}
	}
	return listener, nil
}

func (pbih *portBindingItemHandler) updateItemListener(key k8sapitypes.NamespacedName,
	item *networkextensionv1.PortBindingItem, portBinding *networkextensionv1.PortBinding,
	portPool *networkextensionv1.PortPool, targetGroup *networkextensionv1.ListenerTargetGroup) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		listener, err := pbih.getItemListener(key, item)
		if err != nil {
			return err
		}
		cpListener := listener.DeepCopy()
		cpListener.Spec.ListenerAttribute = portPool.Spec.ListenerAttribute
		if item.ListenerAttribute != nil {
			cpListener.Spec.ListenerAttribute = item.ListenerAttribute
		}
		cpListener.Status.Status = networkextensionv1.ListenerStatusNotSynced
		cpListener.Spec.TargetGroup = targetGroup
		if cpListener.Labels == nil {
			cpListener.Labels = make(map[string]string)
		}
		cpListener.Labels[networkextensionv1.LabelKeyForSourceNamespace] = portBinding.GetNamespace()
		cpListener.Labels[networkextensionv1.LabelKeyForSourceName] = portBinding.GetName()
		return pbih.k8sClient.Update(pbih.ctx, cpListener, &client.UpdateOptions{})
	})
}

func (pbih *portBindingItemHandler) generateStatus(
	item *networkextensionv1.PortBindingItem, itemStatus *networkextensionv1.PortBindingStatusItem,
	status string) *networkextensionv1.PortBindingStatusItem {
	uptimeCheckStatus := &networkextensionv1.UptimeCheckTaskStatus{}
	if itemStatus != nil {
		uptimeCheckStatus = itemStatus.UptimeCheckStatus
	}
	return &networkextensionv1.PortBindingStatusItem{
		PoolName:          item.PoolName,
		PoolNamespace:     item.PoolNamespace,
		PoolItemName:      item.PoolItemName,
		StartPort:         item.StartPort,
		EndPort:           item.EndPort,
		Status:            status,
		UptimeCheckStatus: uptimeCheckStatus,
	}
}

func (pbih *portBindingItemHandler) deleteItem(
	cloudName string, item *networkextensionv1.PortBindingItem, itemStatus *networkextensionv1.PortBindingStatusItem) *networkextensionv1.PortBindingStatusItem {
	for _, lbObj := range item.PoolItemLoadBalancers {
		listenerName := common.GetListenerNameWithProtocol(
			lbObj.LoadbalancerID, item.Protocol, item.StartPort, item.EndPort)
		rawListener, err := pbih.getItemListener(k8sapitypes.NamespacedName{
			Name:      listenerName,
			Namespace: item.PoolNamespace,
		}, item)
		if err != nil {
			if k8serrors.IsNotFound(err) || errors.Is(err, errListenerOwner) {
				blog.Warnf("no need to clean listener %s/%s, err %s", listenerName, item.PoolNamespace, err.Error())
				continue
			}
			blog.Warnf("get listener %s/%s failed, err %s", listenerName, item.PoolNamespace, err.Error())
			return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusDeleting)
		}
		// do not update informer cache directly
		cpListener := rawListener.DeepCopy()
		if cpListener.Spec.TargetGroup == nil || len(cpListener.Spec.TargetGroup.Backends) == 0 {
			if cpListener.Status.Status == networkextensionv1.ListenerStatusSynced {
				blog.Infof("listener %s/%s backend cleaned and synced", listenerName, item.PoolNamespace)
				continue
			}
			blog.Warnf("listener %s/%s backend cleaned, but not synced", listenerName, item.PoolNamespace)
			return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusDeleting)
		}
		cpListener.Spec.TargetGroup = nil
		// Listener has no status subresource, so an older Synced state cannot survive this update.
		cpListener.Status.Status = networkextensionv1.ListenerStatusNotSynced
		delete(cpListener.Labels, networkextensionv1.LabelKeyForSourceNamespace)
		delete(cpListener.Labels, networkextensionv1.LabelKeyForSourceName)
		if err := pbih.k8sClient.Update(pbih.ctx, cpListener, &client.UpdateOptions{}); err != nil {
			blog.Warnf("failed to update listener %s/%s, err %s", listenerName, item.PoolNamespace, err.Error())
			return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusDeleting)
		}
		blog.Infof("update listener %s/%s successfully", listenerName, item.PoolNamespace)
		switch cloudName {
		case constant.CloudIBM, constant.CloudAliyun:
			return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusDeleting)
		}
	}
	return pbih.generateStatus(item, itemStatus, constant.PortBindingItemStatusCleaned)
}
