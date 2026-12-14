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
	"github.com/mitchellh/mapstructure"

	resCsts "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/constants"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/model"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/form/parser/util"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/mapx"
)

// ParseContainerGroup xxx
func ParseContainerGroup(manifest map[string]interface{}, cGroup *model.ContainerGroup) {
	prefix := "spec.template.spec."
	switch mapx.GetStr(manifest, "kind") {
	case resCsts.CJ:
		prefix = "spec.jobTemplate.spec.template.spec."
	case resCsts.Po:
		prefix = "spec."
	}
	// 初始容器
	for _, c := range mapx.GetList(manifest, prefix+"initContainers") {
		if cMap, ok := c.(map[string]interface{}); ok {
			cGroup.InitContainers = append(cGroup.InitContainers, parseContainer(cMap))
		}
	}
	// 标准容器
	for _, c := range mapx.GetList(manifest, prefix+"containers") {
		if cMap, ok := c.(map[string]interface{}); ok {
			cGroup.Containers = append(cGroup.Containers, parseContainer(cMap))
		}
	}
}

func parseContainer(raw map[string]interface{}) model.Container {
	c := model.Container{}
	parseContainerBasic(raw, &c.Basic)
	parseContainerCommand(raw, &c.Command)
	parseContainerService(raw, &c.Service)
	parseContainerEnvs(raw, &c.Envs)
	parseContainerHealthz(raw, &c.Healthz)
	parseContainerLifeCycle(raw, &c.LifeCycle)
	parseContainerRes(raw, &c.Resource)
	parseContainerSecurity(raw, &c.Security)
	parseContainerMount(raw, &c.Mount)
	return c
}

func parseContainerBasic(raw map[string]interface{}, basic *model.ContainerBasic) {
	basic.Name = mapx.GetStr(raw, "name")
	basic.Image = mapx.GetStr(raw, "image")
	basic.PullPolicy = mapx.GetStr(raw, "imagePullPolicy")
}

func parseContainerCommand(raw map[string]interface{}, command *model.ContainerCommand) {
	_ = mapstructure.Decode(raw, command)
}

func parseContainerService(raw map[string]interface{}, service *model.ContainerService) {
	_ = mapstructure.Decode(raw["ports"], &service.Ports)
}

func parseContainerEnvs(raw map[string]interface{}, cEnvs *model.ContainerEnvs) {
	// container.env
	for _, env := range mapx.GetList(raw, "env") {
		if e, ok := env.(map[string]interface{}); ok {
			if _, ok := e["value"]; ok {
				envVar := model.EnvVar{Name: mapx.GetStr(e, "name"), Type: resCsts.EnvVarTypeKeyVal, Value: mapx.GetStr(e, "value")}
				cEnvs.Vars = append(cEnvs.Vars, envVar)
			} else if valFrom, ok := e["valueFrom"].(map[string]interface{}); ok {
				envVar := genValueFormEnvVar(valFrom, mapx.GetStr(e, "name"))
				cEnvs.Vars = append(cEnvs.Vars, envVar)
			}
		}
	}

	// container.envFrom
	for _, envFrom := range mapx.GetList(raw, "envFrom") {
		if envFromMap, ok := envFrom.(map[string]interface{}); ok {
			envVar := genEnvFromEnvVar(envFromMap)
			cEnvs.Vars = append(cEnvs.Vars, envVar)
		}
	}
}

func genValueFormEnvVar(valFrom map[string]interface{}, name string) model.EnvVar {
	var varType, value, source string
	if fieldRef, ok := valFrom["fieldRef"]; ok {
		// 来源于 Pod 本身字段信息
		varType = resCsts.EnvVarTypePodField
		if fieldPath, ok := fieldRef.(map[string]interface{}); ok {
			value = mapx.GetStr(fieldPath, "fieldPath")
		}
	} else if resFieldRef, ok := valFrom["resourceFieldRef"]; ok {
		// 来源于资源配额信息
		varType = resCsts.EnvVarTypeResource
		if resFieldRefMap, ok := resFieldRef.(map[string]interface{}); ok {
			source = mapx.GetStr(resFieldRefMap, "containerName")
			value = mapx.GetStr(resFieldRefMap, "resource")
		}
	} else if cmKeyRef, ok := valFrom["configMapKeyRef"]; ok {
		// 来源于 ConfigMap 键
		varType = resCsts.EnvVarTypeCMKey
		if cmKeyRefMap, ok := cmKeyRef.(map[string]interface{}); ok {
			source = mapx.GetStr(cmKeyRefMap, "name")
			value = mapx.GetStr(cmKeyRefMap, "key")
		}
	} else if secRef, ok := valFrom["secretKeyRef"]; ok {
		// 来源于 Secret 键
		varType = resCsts.EnvVarTypeSecretKey
		if secRefMap, ok := secRef.(map[string]interface{}); ok {
			source = mapx.GetStr(secRefMap, "name")
			value = mapx.GetStr(secRefMap, "key")
		}
	}
	return model.EnvVar{Name: name, Type: varType, Source: source, Value: value}
}

func genEnvFromEnvVar(envFrom map[string]interface{}) model.EnvVar {
	envVar := model.EnvVar{Name: mapx.GetStr(envFrom, "prefix")}
	if cmRef, ok := envFrom["configMapRef"].(map[string]interface{}); ok {
		// 来源于 ConfigMap
		envVar.Type = resCsts.EnvVarTypeCM
		envVar.Source = mapx.GetStr(cmRef, "name")
	} else if secRef, ok := envFrom["secretRef"].(map[string]interface{}); ok {
		// 来源于 Secret
		envVar.Type = resCsts.EnvVarTypeSecret
		envVar.Source = mapx.GetStr(secRef, "name")
	}
	return envVar
}

func parseContainerHealthz(raw map[string]interface{}, healthz *model.ContainerHealthz) {
	if readinessProbe, ok := raw["readinessProbe"]; ok {
		parseProbe(readinessProbe.(map[string]interface{}), &healthz.ReadinessProbe)
	} else {
		// 默认不启用探针，会预设初始的延时，成功失败阈值等
		setDefaultProbe(&healthz.ReadinessProbe)
	}
	if livenessProbe, ok := raw["livenessProbe"].(map[string]interface{}); ok {
		parseProbe(livenessProbe, &healthz.LivenessProbe)
	} else {
		setDefaultProbe(&healthz.LivenessProbe)
	}
}

func parseProbe(raw map[string]interface{}, probe *model.Probe) {
	// 端口预设默认值，避免exec探针无端口时空串触发校验误报
	probe.Port = "80"
	probe.PeriodSecs = mapx.GetInt64(raw, "periodSeconds")
	probe.InitialDelaySecs = mapx.GetInt64(raw, "initialDelaySeconds")
	probe.TimeoutSecs = mapx.GetInt64(raw, "timeoutSeconds")
	probe.SuccessThreshold = mapx.GetInt64(raw, "successThreshold")
	probe.FailureThreshold = mapx.GetInt64(raw, "failureThreshold")
	if httpGet, ok := raw["httpGet"].(map[string]interface{}); ok {
		probe.Enabled = true
		probe.Type = resCsts.ProbeTypeHTTPGet
		probe.Path = mapx.GetStr(httpGet, "path")
		probe.Port = mapx.GetIntStr(httpGet, "port")
	} else if tcpSocket, ok := raw["tcpSocket"].(map[string]interface{}); ok {
		probe.Enabled = true
		probe.Type = resCsts.ProbeTypeTCPSocket
		probe.Port = mapx.GetIntStr(tcpSocket, "port")
	} else if exec, ok := raw["exec"].(map[string]interface{}); ok {
		probe.Enabled = true
		probe.Type = resCsts.ProbeTypeExec
		for _, command := range mapx.GetList(exec, "command") {
			if commandStr, ok := command.(string); ok {
				probe.Command = append(probe.Command, commandStr)
			}
		}
	}
}

// setDefaultProbe 预设探针默认值，但是不会启用
func setDefaultProbe(probe *model.Probe) {
	probe.Enabled = false
	probe.Type = resCsts.ProbeTypeHTTPGet
	probe.PeriodSecs = 10
	probe.InitialDelaySecs = 0
	probe.TimeoutSecs = 1
	probe.SuccessThreshold = 1
	probe.FailureThreshold = 3
	// 端口预设默认值，避免探针未启用时端口为空串触发校验误报
	probe.Port = "80"
}

// parseContainerLifeCycle 解析容器生命周期钩子（postStart / preStop）
// 参考 https://kubernetes.io/docs/concepts/containers/container-lifecycle-hooks/
// 说明：初始容器不支持生命周期钩子，解析后仅在标准容器表单中展示
func parseContainerLifeCycle(raw map[string]interface{}, lifeCycle *model.ContainerLifeCycle) {
	setDefaultLifeCycleHandler(&lifeCycle.PostStart)
	setDefaultLifeCycleHandler(&lifeCycle.PreStop)
	if lc, ok := raw["lifecycle"].(map[string]interface{}); ok {
		if postStart, ok := lc["postStart"].(map[string]interface{}); ok {
			parseLifeCycleHandler(postStart, &lifeCycle.PostStart)
		}
		if preStop, ok := lc["preStop"].(map[string]interface{}); ok {
			parseLifeCycleHandler(preStop, &lifeCycle.PreStop)
		}
	}
}

func parseLifeCycleHandler(raw map[string]interface{}, handler *model.LifeCycleHandler) {
	// 说明：Enabled 只在识别出具体 handler 类型时置为 true，
	// 未知类型保持未启用，避免静默改写用户配置
	if httpGet, ok := raw["httpGet"].(map[string]interface{}); ok {
		handler.Enabled = true
		handler.Type = resCsts.HookTypeHTTPGet
		handler.Path = mapx.GetStr(httpGet, "path")
		handler.Port = mapx.GetIntStr(httpGet, "port")
		handler.Host = mapx.GetStr(httpGet, "host")
		handler.Scheme = mapx.GetStr(httpGet, "scheme")
		for _, h := range mapx.GetList(httpGet, "httpHeaders") {
			header, ok := h.(map[string]interface{})
			if !ok {
				continue
			}
			handler.HTTPHeaders = append(handler.HTTPHeaders, model.HTTPHeader{
				Name:  mapx.GetStr(header, "name"),
				Value: mapx.GetStr(header, "value"),
			})
		}
	} else if exec, ok := raw["exec"].(map[string]interface{}); ok {
		handler.Enabled = true
		handler.Type = resCsts.HookTypeExec
		for _, command := range mapx.GetList(exec, "command") {
			if commandStr, ok := command.(string); ok {
				handler.Command = append(handler.Command, commandStr)
			}
		}
	} else if sleep, ok := raw["sleep"].(map[string]interface{}); ok {
		handler.Enabled = true
		handler.Type = resCsts.HookTypeSleep
		handler.Seconds = mapx.GetInt64(sleep, "seconds")
	} else if tcpSocket, ok := raw["tcpSocket"].(map[string]interface{}); ok {
		handler.Enabled = true
		handler.Type = resCsts.HookTypeTCPSocket
		handler.Port = mapx.GetIntStr(tcpSocket, "port")
		handler.Host = mapx.GetStr(tcpSocket, "host")
	}
}

// setDefaultLifeCycleHandler 预设生命周期钩子默认值，但是不会启用
func setDefaultLifeCycleHandler(handler *model.LifeCycleHandler) {
	handler.Enabled = false
	handler.Type = resCsts.HookTypeHTTPGet
	handler.Path = ""
	handler.Port = "80"
	handler.Host = ""
	handler.Scheme = "HTTP"
	handler.HTTPHeaders = nil
	handler.Seconds = 5
	handler.Command = nil
}

func parseContainerRes(raw map[string]interface{}, res *model.ContainerRes) {
	res.Requests.CPU = util.ConvertCPUUnit(mapx.GetStr(raw, "resources.requests.cpu"))
	res.Requests.Memory = util.ConvertMemoryUnit(mapx.GetStr(raw, "resources.requests.memory"))
	res.Requests.EphemeralStorage = util.ConvertStorageUnit(mapx.GetStr(raw, "resources.requests.ephemeral-storage"))
	res.Requests.Extra = genResExtra(mapx.GetMap(raw, "resources.requests"))
	res.Limits.CPU = util.ConvertCPUUnit(mapx.GetStr(raw, "resources.limits.cpu"))
	res.Limits.Memory = util.ConvertMemoryUnit(mapx.GetStr(raw, "resources.limits.memory"))
	res.Limits.EphemeralStorage = util.ConvertStorageUnit(mapx.GetStr(raw, "resources.limits.ephemeral-storage"))
	res.Limits.Extra = genResExtra(mapx.GetMap(raw, "resources.limits"))
}

func genResExtra(requirement map[string]interface{}) []model.ResExtra {
	extra := []model.ResExtra{}
	for key := range requirement {
		// cpu, memory 作为固定的指标，不会加入到 extra
		if key == resCsts.MetricResCPU || key == resCsts.MetricResMem || key == resCsts.MetricResEphemeralStorage {
			continue
		}
		extra = append(extra, model.ResExtra{
			Key: key, Value: mapx.GetStr(requirement, key),
		})
	}
	return extra
}

func parseContainerSecurity(raw map[string]interface{}, security *model.SecurityCtx) {
	_ = mapstructure.Decode(raw["securityContext"], security)
}

func parseContainerMount(raw map[string]interface{}, mount *model.ContainerMount) {
	_ = mapstructure.Decode(raw["volumeMounts"], &mount.Volumes)
}
