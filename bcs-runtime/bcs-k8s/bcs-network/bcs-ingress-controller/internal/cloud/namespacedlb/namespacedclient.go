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

package namespacedlb

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/eventer"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"

	k8scorev1 "k8s.io/api/core/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// IDKeySecretName secret name to store secret id and secret key
	IDKeySecretName = "ingress-secret.networkextension.bkbcs.tencent.com"
	// IDKeyConfigName config name to store controller config, include cloud secret
	IDKeyConfigName = "ingress-config.networkextension.bkbcs.tencent.com"
)

// NamespacedLB client for cloud which is aware of listener namespace
type NamespacedLB struct {
	ctx context.Context

	k8sClient client.Client

	eventWatcher eventer.WatchEventInterface

	// map for (namespace, cloud.LoadBalance)
	nsClientSet map[string]cloud.LoadBalance

	// map for (namespace, resource version)
	ncClientResourceVersionMap map[string]string

	// func for create cloud.LoadBalance
	newLBFunc func(map[string][]byte, client.Client, eventer.WatchEventInterface) (cloud.LoadBalance, error)

	// defaultClient is the load balance client built from the controller's global credentials
	// (e.g. env-var based TENCENTCLOUD_ACCESS_KEY_ID/TENCENTCLOUD_ACESS_KEY). It is used as the
	// cloud client for ingresses whose namespace is listed in exemptNamespaces, so that those
	// ingresses bypass per-namespace secret/controllerconfig lookup. When defaultClient is nil
	// the exemption is disabled and the original per-namespace behavior applies to every ns.
	defaultClient cloud.LoadBalance

	// exemptNamespaces is the set of namespaces that should use defaultClient instead of the
	// per-namespace secret/controllerconfig. A nil or empty set disables the exemption.
	exemptNamespaces map[string]struct{}

	clientLock sync.Mutex
}

// NewNamespacedLB create namespaced lb client.
// defaultClient and exemptNamespaces are optional; when both are provided, ingresses whose
// namespace is in exemptNamespaces will reuse defaultClient directly (built from the controller's
// global credentials) and skip the per-namespace secret/controllerconfig lookup. Passing a nil
// defaultClient OR a nil/empty exemptNamespaces keeps the original per-namespace behavior.
func NewNamespacedLB(ctx context.Context, k8sClient client.Client, eventWatcher eventer.WatchEventInterface,
	newLBFunc func(data map[string][]byte, cli client.Client, eventWatcher eventer.WatchEventInterface) (cloud.
		LoadBalance, error), defaultClient cloud.LoadBalance, exemptNamespaces map[string]struct{}) *NamespacedLB {
	lb := &NamespacedLB{
		k8sClient:                  k8sClient,
		eventWatcher:               eventWatcher,
		nsClientSet:                make(map[string]cloud.LoadBalance),
		ncClientResourceVersionMap: make(map[string]string),
		newLBFunc:                  newLBFunc,
		defaultClient:              defaultClient,
		exemptNamespaces:           exemptNamespaces,
	}

	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				lb.reloadNsClient()
			case <-ctx.Done():
				return
			}
		}
	}()

	return lb
}

// isExempt reports whether the namespace is whitelisted to use defaultClient.
// Returns false when either defaultClient is nil or the namespace is not in the set,
// so callers fall back to the per-namespace credential lookup in both cases.
func (nc *NamespacedLB) isExempt(ns string) bool {
	if nc.defaultClient == nil || len(nc.exemptNamespaces) == 0 {
		return false
	}
	_, ok := nc.exemptNamespaces[ns]
	return ok
}

// ScopedMetadataLB provides credential-scoped metadata and UID-based cleanup.
type ScopedMetadataLB struct {
	*NamespacedLB
	cloud.UptimeProbeTargets
}

// HandlesListenerDeletion reports that listener deletion handles missing load balancers.
func (*ScopedMetadataLB) HandlesListenerDeletion() bool { return true }

// BackendHealthScopedByNamespace reports that each namespace contributes its own listener health.
func (*ScopedMetadataLB) BackendHealthScopedByNamespace() bool { return true }

// LBCacheNamespace returns the namespace identity of the client serving the request.
func (nc *ScopedMetadataLB) LBCacheNamespace(ns string) string {
	if nc.isExempt(ns) {
		return ""
	}
	return ns
}

func (nc *NamespacedLB) reloadNsClient() {
	nc.clientLock.Lock()
	versions := maps.Clone(nc.ncClientResourceVersionMap)
	nc.clientLock.Unlock()
	for ns, previous := range versions {
		// exempt namespaces reuse defaultClient so there is no per-ns secret to reload
		if nc.isExempt(ns) {
			continue
		}
		cloudSecret, resourceVersion, err := nc.getNsSecret(ns)
		if err != nil {
			blog.Errorf("get namespace[%s] cloud secret failed, err: %s", ns, err.Error())
			continue
		}

		// 如果secret发生变化， 需要重新重新初始化client
		if resourceVersion != previous {
			newClient, err1 := nc.newLBFunc(cloudSecret, nc.k8sClient, nc.eventWatcher)
			if err1 != nil {
				blog.Errorf("create client for namespace [%s] failed, err %s", ns, err1.Error())
				continue
			}

			nc.clientLock.Lock()
			nc.nsClientSet[ns] = newClient
			nc.ncClientResourceVersionMap[ns] = resourceVersion
			nc.clientLock.Unlock()
			blog.Infof("namespace[%s] cloud secret changed, reload client", ns)
		}
	}
}

func (nc *NamespacedLB) getNsSecret(ns string) (map[string][]byte, string, error) {
	var err error
	var foundSecret, foundConfig = true, true
	tmpSecret := &k8scorev1.Secret{}
	err = nc.k8sClient.Get(context.TODO(), k8stypes.NamespacedName{
		Name:      IDKeySecretName,
		Namespace: ns,
	}, tmpSecret)
	if err != nil {
		foundSecret = false
		if !k8serrors.IsNotFound(err) {
			return nil, "", fmt.Errorf("get secret %s/%s failed, err %s", IDKeySecretName, ns, err.Error())
		}
	}

	controllerConfig := &networkextensionv1.ControllerConfig{}
	err = nc.k8sClient.Get(context.TODO(), k8stypes.NamespacedName{
		Name:      IDKeyConfigName,
		Namespace: ns,
	}, controllerConfig)
	if err != nil {
		foundConfig = false
		if !k8serrors.IsNotFound(err) {
			return nil, "", fmt.Errorf("get controller config %s/%s failed, err %s", IDKeyConfigName, ns, err.Error())
		}
	}

	var cloudSecret map[string][]byte
	var resourceVersion string
	if foundSecret {
		cloudSecret = tmpSecret.Data
		resourceVersion = tmpSecret.GetResourceVersion()
	} else if foundConfig {
		cloudSecret = controllerConfig.Spec.Secret
		resourceVersion = controllerConfig.GetResourceVersion()
	} else {
		return nil, "", fmt.Errorf("not found secret or controllerConfig in namespace %s, "+
			"please create secret '%s' or controllerConfig %s in namespace", ns, IDKeySecretName, IDKeyConfigName)
	}
	return cloudSecret, resourceVersion, nil
}

// init client for namespace
func (nc *NamespacedLB) initNsClient(ns string) (cloud.LoadBalance, string, error) {
	cloudSecret, resourceVersion, err := nc.getNsSecret(ns)
	if err != nil {
		return nil, "", err
	}

	newClient, err := nc.newLBFunc(cloudSecret, nc.k8sClient, nc.eventWatcher)
	if err != nil {
		return nil, "", fmt.Errorf("create client for ns %s failed, err %s", ns, err.Error())
	}
	return newClient, resourceVersion, nil
}

// get client for certain namespace, if it is not existed, try to create one
func (nc *NamespacedLB) getNsClient(ns string) (cloud.LoadBalance, error) {
	// exempt namespaces bypass per-ns secret/controllerconfig lookup and reuse
	// the controller's global-credentials client directly.
	if nc.isExempt(ns) {
		return nc.defaultClient, nil
	}
	nc.clientLock.Lock()
	tmpClient, ok := nc.nsClientSet[ns]
	nc.clientLock.Unlock()
	if ok {
		return tmpClient, nil
	}
	newClient, resourceVersion, err := nc.initNsClient(ns)
	if err != nil {
		return nil, err
	}
	nc.clientLock.Lock()
	defer nc.clientLock.Unlock()
	if existing, ok := nc.nsClientSet[ns]; ok {
		return existing, nil
	}
	nc.nsClientSet[ns] = newClient
	nc.ncClientResourceVersionMap[ns] = resourceVersion
	return newClient, nil
}

// DescribeCertificateExpiry uses the same scoped cloud identity as the namespace's load balancer.
func (nc *ScopedMetadataLB) DescribeCertificateExpiry(ns string, ids []string) (map[string]int64, error) {
	lb, err := nc.getNsClient(ns)
	if err != nil {
		return nil, err
	}
	reader, ok := lb.(cloud.CertificateExpiryReader)
	if !ok {
		return nil, fmt.Errorf("namespace %s does not support cloud certificate expiry checks", ns)
	}
	return reader.DescribeCertificateExpiry(ns, ids)
}

// DescribeLoadBalancerWithNs describe loadbalances with ns
func (nc *NamespacedLB) DescribeLoadBalancerWithNs(ns, region, lbID, name,
	loadBalanceType string) (*cloud.LoadBalanceObject,
	error) {
	tmpClient, err := nc.getNsClient(ns)
	if err != nil {
		return nil, err
	}
	return tmpClient.DescribeLoadBalancer(region, lbID, name, loadBalanceType)
}

// DescribeCleanupLBWithNs delegates cleanup reads so finalizer removal skips VPC ConfigMap checks when supported.
func (nc *NamespacedLB) DescribeCleanupLBWithNs(ns, region, lbID, name,
	loadBalanceType string) (*cloud.LoadBalanceObject, error) {
	tmpClient, err := nc.getNsClient(ns)
	if err != nil {
		return nil, err
	}
	if c, ok := tmpClient.(cloud.CleanupDescriber); ok {
		return c.DescribeCleanupLB(region, lbID, name, loadBalanceType)
	}
	blog.V(4).Infof("namespaced client for ns %s does not implement CleanupDescriber, falling back to DescribeLoadBalancer", ns)
	return tmpClient.DescribeLoadBalancer(region, lbID, name, loadBalanceType)
}

// DescribeLoadBalancer describe loadbalances with id or name
func (nc *NamespacedLB) DescribeLoadBalancer(region, lbID, name, loadBalanceType string) (*cloud.LoadBalanceObject,
	error) {
	return nil, fmt.Errorf("please use DescribeLoadBalancerWithNs for namespaced clb client")
}

// IsNamespaced if client is namespaced
func (nc *NamespacedLB) IsNamespaced() bool {
	return true
}

// EnsureListener implements LoadBalance interface
func (nc *NamespacedLB) EnsureListener(region string, listener *networkextensionv1.Listener) (string, error) {
	tmpClient, err := nc.getNsClient(listener.GetNamespace())
	if err != nil {
		return "", err
	}
	return tmpClient.EnsureListener(region, listener)
}

// EnsureMultiListeners ensure multiple listeners to cloud
func (nc *NamespacedLB) EnsureMultiListeners(region, lbID string, listeners []*networkextensionv1.Listener) (
	map[string]cloud.Result, error) {
	if len(listeners) == 0 {
		blog.Warnf("no listeners to be ensured")
		return nil, nil
	}
	tmpClient, err := nc.getNsClient(listeners[0].GetNamespace())
	if err != nil {
		return nil, err
	}
	return tmpClient.EnsureMultiListeners(region, lbID, listeners)
}

// DeleteListener implements LoadBalance interface
func (nc *NamespacedLB) DeleteListener(region string, listener *networkextensionv1.Listener) error {
	tmpClient, err := nc.getNsClient(listener.GetNamespace())
	if err != nil {
		return err
	}
	return tmpClient.DeleteListener(region, listener)
}

// DeleteMultiListeners delete multi listeners
func (nc *NamespacedLB) DeleteMultiListeners(
	region, lbID string, listeners []*networkextensionv1.Listener) error {
	if len(listeners) == 0 {
		blog.Warnf("no listeners to be delete")
		return nil
	}
	tmpClient, err := nc.getNsClient(listeners[0].GetNamespace())
	if err != nil {
		return err
	}
	return tmpClient.DeleteMultiListeners(region, lbID, listeners)
}

// EnsureSegmentListener implements LoadBalance interface
func (nc *NamespacedLB) EnsureSegmentListener(region string, listener *networkextensionv1.Listener) (string, error) {
	tmpClient, err := nc.getNsClient(listener.GetNamespace())
	if err != nil {
		return "", err
	}
	return tmpClient.EnsureSegmentListener(region, listener)
}

// EnsureMultiSegmentListeners ensure multi segment listener
func (nc *NamespacedLB) EnsureMultiSegmentListeners(
	region, lbID string, listeners []*networkextensionv1.Listener) (map[string]cloud.Result, error) {
	if len(listeners) == 0 {
		blog.Warnf("no segment listeners to be ensured")
		return nil, nil
	}
	tmpClient, err := nc.getNsClient(listeners[0].GetNamespace())
	if err != nil {
		return nil, err
	}
	return tmpClient.EnsureMultiSegmentListeners(region, lbID, listeners)
}

// DeleteSegmentListener implements LoadBalance interface
func (nc *NamespacedLB) DeleteSegmentListener(region string, listener *networkextensionv1.Listener) error {
	tmpClient, err := nc.getNsClient(listener.GetNamespace())
	if err != nil {
		return err
	}
	return tmpClient.DeleteSegmentListener(region, listener)
}

// DescribeBackendStatus describe clb backend status
func (nc *NamespacedLB) DescribeBackendStatus(region, ns string, lbIDs []string) (
	map[string][]*cloud.BackendHealthStatus, error) {
	tmpClient, err := nc.getNsClient(ns)
	if err != nil {
		return nil, err
	}

	return tmpClient.DescribeBackendStatus(region, ns, lbIDs)
}
