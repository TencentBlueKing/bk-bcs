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
	"testing"

	"github.com/stretchr/testify/assert"
)

var kvValidateManifest = map[string]interface{}{
	"metadata": map[string]interface{}{
		"labels":      map[string]interface{}{"app": "busybox"},
		"annotations": map[string]interface{}{"demo.bcs/keep-me": "1"},
	},
	"spec": map[string]interface{}{
		"template": map[string]interface{}{
			"metadata": map[string]interface{}{
				"labels":      map[string]interface{}{"app": "busybox"},
				"annotations": map[string]interface{}{"prometheus.io/scrape": "true"},
			},
		},
	},
}

// 字段缺失是合法场景，不应报错
func TestValidateKVSliceFieldsMissing(t *testing.T) {
	assert.Nil(t, ValidateKVSliceFields(context.TODO(), map[string]interface{}{"kind": "Deployment"}))
}

// 正常的 map 字段（含非字符串标量）应通过
func TestValidateKVSliceFieldsPass(t *testing.T) {
	assert.Nil(t, ValidateKVSliceFields(context.TODO(), kvValidateManifest))
}

// 字段存在但类型不匹配（变量占位符导致整组注解变成字符串），应报错并提示字段路径
func TestValidateKVSliceFieldsTypeMismatch(t *testing.T) {
	manifest := map[string]interface{}{
		"metadata": map[string]interface{}{
			"annotations": "{{POD_ANNOTATIONS}}",
		},
	}
	err := ValidateKVSliceFields(context.TODO(), manifest)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "metadata.annotations")
}

// 字段存在但值为对象（会被 %v 写成 map[foo:bar]），应报错并提示完整字段路径
func TestValidateKVSliceFieldsObjectValue(t *testing.T) {
	manifest := map[string]interface{}{
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{
					"annotations": map[string]interface{}{
						"demo.bcs/obj": map[string]interface{}{"foo": "bar"},
					},
				},
			},
		},
	}
	err := ValidateKVSliceFields(context.TODO(), manifest)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "spec.template.metadata.annotations.demo.bcs/obj")
}
