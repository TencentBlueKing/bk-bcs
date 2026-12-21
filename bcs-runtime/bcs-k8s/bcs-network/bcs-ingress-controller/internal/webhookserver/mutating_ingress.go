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

package webhookserver

import (
	stderrors "errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/pkg/errors"
	v1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/cloud"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/constant"
	"github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/bcs-ingress-controller/internal/utils"
	pkgcommon "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/bcs-network/pkg/common"
	networkextensionv1 "github.com/Tencent/bk-bcs/bcs-runtime/bcs-k8s/kubernetes/apis/networkextension/v1"
)

func (s *Server) mutateIngress(ingress, oldIngress *networkextensionv1.Ingress, operation v1.Operation) (
	[]PatchOperation, error) {
	if s.isIBMIngressFinalizerCleanup(ingress, oldIngress, operation) {
		_, err := s.ingressConverter.GetIngressCleanupTargets(ingress)
		return nil, err
	}
	if err := s.checkIngressMutation(ingress, oldIngress, operation); err != nil {
		return nil, err
	}
	if ok, msg := s.ingressValidater.IsIngressValid(ingress); !ok {
		return nil, errors.New(msg)
	}
	if ok, msg := s.ingressValidater.CheckNoConflictsInIngress(ingress); !ok {
		return nil, errors.New(msg)
	}

	if err := s.checkIngressTargets(ingress, oldIngress, operation); err != nil {
		return nil, err
	}
	return s.ingressDefaults(ingress), nil
}

func (s *Server) isIBMIngressFinalizerCleanup(ingress, oldIngress *networkextensionv1.Ingress,
	operation v1.Operation) bool {
	return operation == v1.Update && oldIngress != nil && finalizerRemoval(oldIngress, ingress) &&
		equality.Semantic.DeepEqual(oldIngress.Spec, ingress.Spec) &&
		equality.Semantic.DeepEqual(oldIngress.Status, ingress.Status) &&
		s.ingressConverter.GetCloud() == constant.CloudIBM
}

// checkIngressMutation runs name and provider-specific SNI checks before admission.
func (s *Server) checkIngressMutation(ingress, oldIngress *networkextensionv1.Ingress, operation v1.Operation) error {
	// Existing overlong names can still be updated so operators can patch and delete them.
	if operation == v1.Create {
		if ok, msg := checkIngressNameLength(ingress); !ok {
			return errors.New(msg)
		}
	}
	policy, ok := s.ingressValidater.(interface{ DisallowSNIDisable() bool })
	if operation == v1.Update && ok && policy.DisallowSNIDisable() {
		if ok, msg := checkSNINotDisabledOnUpdate(oldIngress, ingress); !ok {
			return errors.New(msg)
		}
	}
	return nil
}

func (s *Server) checkIngressTargets(ingress, oldIngress *networkextensionv1.Ingress, operation v1.Operation) error {
	strict := s.ingressConverter.GetCloud() == constant.CloudIBM
	targets, err := s.ingressConverter.GetIngressLoadBalancers(ingress)
	if err != nil {
		if operation == v1.Update {
			var allowUpdate bool
			if policy, ok := s.ingressValidater.(cloud.MissingLBUpdatePolicy); ok {
				allowUpdate = policy.AllowUpdateWithMissingLB(oldIngress, ingress, err)
			} else if !strict {
				allowUpdate = stderrors.Is(err, cloud.ErrLoadbalancerNotFound)
			}
			if allowUpdate {
				return nil
			}
		}
		return err
	}
	if validator, ok := s.ingressValidater.(interface {
		ValidateIngressLoadBalancers(*networkextensionv1.Ingress, []*cloud.LoadBalanceObject) error
	}); ok {
		if err := validator.ValidateIngressLoadBalancers(ingress, targets); err != nil {
			return err
		}
		return s.conflictHandler.IsIngressConflictWithTargets(ingress, targets)
	}
	if !strict {
		return s.conflictHandler.IsIngressConflict(ingress)
	}
	return s.conflictHandler.IsIngressConflictWithTargets(ingress, targets)
}

func finalizerRemoval(old, current metav1.Object) bool {
	finalizer := constant.FinalizerNameBcsIngressController
	return !old.GetDeletionTimestamp().IsZero() && slices.Contains(old.GetFinalizers(), finalizer) &&
		slices.Equal(pkgcommon.RemoveString(old.GetFinalizers(), finalizer), current.GetFinalizers()) &&
		maps.Equal(old.GetLabels(), current.GetLabels()) &&
		maps.Equal(old.GetAnnotations(), current.GetAnnotations()) &&
		reflect.DeepEqual(old.GetOwnerReferences(), current.GetOwnerReferences())
}

// ingressDefaults translates provider defaults into the admission server's JSON patches.
func (s *Server) ingressDefaults(ingress *networkextensionv1.Ingress) []PatchOperation {
	var patches []PatchOperation
	if defaults, ok := s.ingressValidater.(interface {
		DefaultIngress(*networkextensionv1.Ingress, func(string, interface{}))
	}); ok {
		defaults.DefaultIngress(ingress, func(path string, value interface{}) {
			patches = append(patches, PatchOperation{Op: "add", Path: path, Value: value})
		})
	}
	return patches
}

// checkIngressNameLength rejects Ingress names longer than the k8s label key limit.
// Listener CRs use the Ingress name as a label key for ownership queries.
func checkIngressNameLength(ingress *networkextensionv1.Ingress) (bool, string) {
	if ingress == nil {
		return true, ""
	}
	name := ingress.GetName()
	if len(name) > utils.MaxK8sLabelLen {
		return false, fmt.Sprintf(
			"ingress name %q length %d exceeds kubernetes label key limit %d; "+
				"Listener uses ingress name as label key, please shorten the name",
			name, len(name), utils.MaxK8sLabelLen)
	}
	return true, ""
}

// checkSNINotDisabledOnUpdate enforces Tencent Cloud CLB's restriction on disabling SNI online.
// This only compares the Ingress spec (old vs new) and cannot detect SNI enabled on the CLB console.
func checkSNINotDisabledOnUpdate(oldIngress, newIngress *networkextensionv1.Ingress) (bool, string) {
	if oldIngress == nil {
		return true, ""
	}
	oldSNIOn := make(map[int]bool)
	for _, rule := range oldIngress.Spec.Rules {
		if rule.ListenerAttribute != nil && rule.ListenerAttribute.SniSwitch != 0 {
			oldSNIOn[rule.Port] = true
		}
	}
	for _, rule := range newIngress.Spec.Rules {
		if !oldSNIOn[rule.Port] {
			continue
		}
		newSNIOn := rule.ListenerAttribute != nil && rule.ListenerAttribute.SniSwitch != 0
		if !newSNIOn {
			return false, fmt.Sprintf("cannot disable SNI on port %d: Tencent Cloud CLB does not support disabling "+
				"SNI once enabled; delete the rule/listener and recreate it with sniSwitch:0", rule.Port)
		}
	}
	return true, ""
}
