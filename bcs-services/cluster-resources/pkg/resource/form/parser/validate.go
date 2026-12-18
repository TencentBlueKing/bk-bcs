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

package parser

import (
	"context"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/errcode"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/i18n"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/errorx"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/mapx"
)

// kvLabelFieldPaths 会被 ParseLabels 转换为标签的字段路径
var kvLabelFieldPaths = []string{
	"metadata.labels",
	"spec.selector.matchLabels",
	"spec.template.metadata.labels",
	"spec.jobTemplate.metadata.labels",
	"spec.jobTemplate.spec.template.metadata.labels",
}

// kvAnnotationFieldPaths 会被 ParseAnnotationsByPath 转换为注解列表的字段路径。
var kvAnnotationFieldPaths = []string{
	"metadata.annotations",
	"spec.template.metadata.annotations",
	"spec.jobTemplate.metadata.annotations",
	"spec.jobTemplate.spec.template.metadata.annotations",
}

// ValidateKVSliceFields 校验标签/注解字段能否无损转换为表单，类型不匹配时返回带路径的错误。
// 字段缺失属合法场景，跳过。
func ValidateKVSliceFields(ctx context.Context, manifest map[string]interface{}) error {
	for _, path := range kvLabelFieldPaths {
		if err := validateKVField(ctx, manifest, path, false); err != nil {
			return err
		}
	}
	for _, path := range kvAnnotationFieldPaths {
		if err := validateKVField(ctx, manifest, path, true); err != nil {
			return err
		}
	}
	return nil
}

// validateKVField 校验单个字段：须为 map，值须为标量（注解标量会转字符串，标签只接受字符串）
func validateKVField(ctx context.Context, manifest map[string]interface{}, path string, isAnnotation bool) error {
	value, err := mapx.GetItems(manifest, path)
	if err != nil || value == nil {
		return nil
	}
	kvMap, ok := value.(map[string]interface{})
	if !ok {
		return newTypeMismatchErr(ctx, path)
	}
	for key, val := range kvMap {
		supported := isSupportedKVValue(val)
		if !isAnnotation {
			_, isString := val.(string)
			supported = isString
		}
		if !supported {
			return newTypeMismatchErr(ctx, path+"."+key)
		}
	}
	return nil
}

// isSupportedKVValue 仅接受标量；对象/数组无法无损保留
func isSupportedKVValue(v interface{}) bool {
	switch v.(type) {
	case string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return true
	default:
		return false
	}
}

func newTypeMismatchErr(ctx context.Context, path string) error {
	return errorx.New(errcode.ValidateErr, i18n.GetMsg(ctx, "字段 %s 类型不匹配，无法转换为表单"), path)
}
