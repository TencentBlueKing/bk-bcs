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

package resource

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v3"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/ctxkey"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/envs"
	res "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource"
	resCsts "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/constants"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/example"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/parser/workload"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/mapx"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/pbstruct"
	clusterRes "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/proto/cluster-resources"
)

func TestFormDataRenderPreview(t *testing.T) {
	hdlr := New()
	ctx := context.WithValue(context.TODO(), ctxkey.UsernameKey, envs.AnonymousUsername)

	manifest, _ := example.LoadDemoManifest(ctx, "workload/simple_deployment", "", "", resCsts.Deploy)
	// 类型强制转换，确保解析器正确解析
	res.ConvertInt2Int64(manifest)
	formData, _ := pbstruct.Map2pbStruct(workload.ParseDeploy(manifest))
	req, resp := clusterRes.FormRenderPreviewReq{Kind: resCsts.Deploy, FormData: formData}, clusterRes.CommonResp{}
	err := hdlr.FormDataRenderPreview(ctx, &req, &resp)
	assert.Nil(t, err)
}

func TestFormToYAML(t *testing.T) {
	hdlr := New()
	ctx := context.WithValue(context.TODO(), ctxkey.UsernameKey, envs.AnonymousUsername)

	manifest, _ := example.LoadDemoManifest(ctx, "workload/simple_deployment", "", "", resCsts.Deploy)
	// 类型强制转换，确保解析器正确解析
	res.ConvertInt2Int64(manifest)
	formData, _ := pbstruct.Map2pbStruct(workload.ParseDeploy(manifest))
	resources := []*clusterRes.FormData{{Kind: resCsts.Deploy, FormData: formData}}
	req, resp := clusterRes.FormToYAMLReq{Resources: resources}, clusterRes.CommonResp{}
	err := hdlr.FormToYAML(ctx, &req, &resp)
	assert.Nil(t, err)
}

func TestYAMLToForm(t *testing.T) {
	hdlr := New()
	ctx := context.WithValue(context.TODO(), ctxkey.UsernameKey, envs.AnonymousUsername)

	manifest, _ := example.LoadDemoManifestString(ctx, "workload/simple_deployment", "", "", resCsts.Deploy)
	req, resp := clusterRes.YAMLToFormReq{Yaml: manifest}, clusterRes.CommonResp{}
	err := hdlr.YAMLToForm(ctx, &req, &resp)
	assert.Nil(t, err)
	assert.Equal(t, true, resp.Data.AsMap()["canTransform"])
}

// 整组 annotations 是变量占位符时，无法无损转换为表单，应返回 canTransform=false 并提示字段路径，
// 避免静默丢弃后用户保存丢失配置
func TestYAMLToFormKVFieldTypeMismatch(t *testing.T) {
	hdlr := New()
	ctx := context.WithValue(context.TODO(), ctxkey.UsernameKey, envs.AnonymousUsername)

	yamlStr := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
spec:
  template:
    metadata:
      annotations: {{POD_ANNOTATIONS}}
    spec:
      containers:
      - name: main
        image: busybox
`
	req, resp := clusterRes.YAMLToFormReq{Yaml: yamlStr}, clusterRes.CommonResp{}
	err := hdlr.YAMLToForm(ctx, &req, &resp)
	assert.Nil(t, err)
	data := resp.Data.AsMap()
	assert.Equal(t, false, data["canTransform"])
	assert.Contains(t, data["message"], "spec.template.metadata.annotations")
}

// CronJob 两层注解同名不同值，往返后各层值不应丢失或混淆
func TestYAMLToFormToYAMLCronJobAnnotations(t *testing.T) {
	hdlr := New()
	ctx := context.WithValue(context.TODO(), ctxkey.UsernameKey, envs.AnonymousUsername)

	yamlStr := `apiVersion: batch/v1
kind: CronJob
metadata:
  name: cronjob-anno-test
spec:
  schedule: "*/5 * * * *"
  jobTemplate:
    metadata:
      annotations:
        demo.bcs/same: job
    spec:
      template:
        metadata:
          annotations:
            demo.bcs/same: pod
        spec:
          containers:
          - name: main
            image: busybox
          restartPolicy: Never
`
	toFormReq := clusterRes.YAMLToFormReq{Yaml: yamlStr}
	toFormResp := clusterRes.CommonResp{}
	assert.Nil(t, hdlr.YAMLToForm(ctx, &toFormReq, &toFormResp))
	formData := toFormResp.Data.AsMap()
	assert.Equal(t, true, formData["canTransform"])

	resources := formData["resources"].([]interface{})
	formRes := resources[0].(map[string]interface{})
	formStruct, err := pbstruct.Map2pbStruct(formRes["formData"].(map[string]interface{}))
	assert.Nil(t, err)
	toYAMLReq := clusterRes.FormToYAMLReq{
		Resources: []*clusterRes.FormData{{
			ApiVersion: formRes["apiVersion"].(string),
			Kind:       formRes["kind"].(string),
			FormData:   formStruct,
		}},
	}
	toYAMLResp := clusterRes.CommonResp{}
	assert.Nil(t, hdlr.FormToYAML(ctx, &toYAMLReq, &toYAMLResp))

	manifestStr := toYAMLResp.Data.AsMap()["manifest"].(string)
	manifestStr = strings.TrimPrefix(manifestStr, "\n---\n")
	manifest := map[string]interface{}{}
	assert.Nil(t, yaml.Unmarshal([]byte(manifestStr), &manifest))

	jobAnno := mapx.Get(manifest, "spec.jobTemplate.metadata.annotations", map[string]interface{}{}).(map[string]interface{})
	podAnno := mapx.Get(
		manifest, "spec.jobTemplate.spec.template.metadata.annotations", map[string]interface{}{},
	).(map[string]interface{})
	assert.Equal(t, "job", jobAnno["demo.bcs/same"])
	assert.Equal(t, "pod", podAnno["demo.bcs/same"])
}
