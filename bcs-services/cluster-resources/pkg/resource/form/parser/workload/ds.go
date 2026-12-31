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

package workload

import (
	"github.com/fatih/structs"

	resCsts "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/constants"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/model"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/parser/common"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/parser/util"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/mapx"
)

// ParseDS xxx
func ParseDS(manifest map[string]interface{}) map[string]interface{} {
	ds := model.DS{}
	common.ParseMetadata(manifest, &ds.Metadata)
	ParseDSSpec(manifest, &ds.Spec)
	ParseWorkloadVolume(manifest, &ds.Volume)
	ParseContainerGroup(manifest, &ds.ContainerGroup)
	return structs.Map(ds)
}

// ParseDSSpec xxx
func ParseDSSpec(manifest map[string]interface{}, spec *model.DSSpec) {
	selectorLables, _ := mapx.GetItems(manifest, "spec.selector.matchLabels")
	common.ParseLabels(selectorLables, &spec.Labels.SelectorLabels)
	templateLables, _ := mapx.GetItems(manifest, "spec.template.metadata.labels")
	common.ParseLabels(templateLables, &spec.Labels.TemplateLabels)
	common.ParseAnnotationsByPath(manifest, "spec.template.metadata.annotations", &spec.Labels.TemplateAnnotations)
	ParseDSReplicas(manifest, &spec.Replicas)
	tmplSpec, _ := mapx.GetItems(manifest, "spec.template.spec")
	if podSpec, ok := tmplSpec.(map[string]interface{}); ok {
		ParseNodeSelect(podSpec, &spec.NodeSelect)
		ParseAffinity(podSpec, &spec.Affinity)
		ParseToleration(podSpec, &spec.Toleration)
		ParseNetworking(podSpec, &spec.Networking)
		ParsePodSecurityCtx(podSpec, &spec.Security)
		ParseSpecOther(podSpec, &spec.Other)
	}
}

// ParseDSReplicas xxx
func ParseDSReplicas(manifest map[string]interface{}, replicas *model.DSReplicas) {
	if updateStrategy, ok := mapx.Get(manifest, "spec.updateStrategy.type",
		resCsts.DefaultUpdateStrategy).(string); ok {
		replicas.UpdateStrategy = updateStrategy
	}
	replicas.MaxUnavailable, replicas.MUAUnit = resCsts.DefaultMaxUnavailable, util.UnitPercent
	if maxUnavailable, err := mapx.GetItems(
		manifest, "spec.updateStrategy.rollingUpdate.maxUnavailable",
	); err == nil {
		replicas.MaxUnavailable, replicas.MUAUnit = util.AnalyzeIntStr(maxUnavailable)
	}
	replicas.MinReadySecs = mapx.GetInt64(manifest, "spec.minReadySeconds")
}
