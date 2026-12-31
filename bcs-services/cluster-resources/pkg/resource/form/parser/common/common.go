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

// Package common xxx
package common

import (
	"fmt"
	"sort"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/model"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/mapx"
)

// ParseMetadata xxx
func ParseMetadata(manifest map[string]interface{}, metadata *model.Metadata) {
	metadata.APIVersion = mapx.GetStr(manifest, "apiVersion")
	metadata.Kind = mapx.GetStr(manifest, "kind")
	metadata.Name = mapx.GetStr(manifest, "metadata.name")
	metadata.Namespace = mapx.GetStr(manifest, "metadata.namespace")
	lables, _ := mapx.GetItems(manifest, "metadata.labels")
	ParseLabels(lables, &metadata.Labels)
	ParseAnnotations(manifest, &metadata.Annotations)
	metadata.ResVersion = mapx.GetStr(manifest, "metadata.resourceVersion")
}

// ParseLabels xxx
func ParseLabels(manifest interface{}, labels *[]model.Label) {
	if manifest == nil {
		return
	}
	for k, v := range manifest.(map[string]interface{}) {
		*labels = append(*labels, model.Label{Key: k, Value: v.(string)})
	}
	if labels == nil || len(*labels) == 0 {
		return
	}
	sort.Slice(*labels, func(i, j int) bool {
		return (*labels)[i].Key < (*labels)[j].Key
	})
}

// ParseAnnotations 解析 metadata.annotations 注解
func ParseAnnotations(manifest map[string]interface{}, annotations *[]model.Annotation) {
	ParseAnnotationsByPath(manifest, "metadata.annotations", annotations)
}

// ParseAnnotationsByPath 解析指定路径下的注解，如 spec.template.metadata.annotations
func ParseAnnotationsByPath(manifest map[string]interface{}, path string, annotations *[]model.Annotation) {
	if as, _ := mapx.GetItems(manifest, path); as != nil {
		if annoMap, ok := as.(map[string]interface{}); ok {
			for k, v := range annoMap {
				*annotations = append(*annotations, model.Annotation{Key: k, Value: annoValue2Str(v)})
			}
		}
	}
	if annotations == nil || len(*annotations) == 0 {
		return
	}
	sort.Slice(*annotations, func(i, j int) bool {
		return (*annotations)[i].Key < (*annotations)[j].Key
	})
}

// annoValue2Str 标量转字符串；其它类型返回空串（已在 YAMLToForm 阶段拦截）
func annoValue2Str(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return fmt.Sprintf("%v", t)
	default:
		return ""
	}
}
