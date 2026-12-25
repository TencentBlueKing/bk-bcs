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

package zenlayer

import (
	"fmt"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
)

const (
	// createClusterTaskTemplate create cluster task name template
	createClusterTaskTemplate = "zks-create cluster: %s"
	// deleteClusterTaskTemplate delete cluster task name template
	deleteClusterTaskTemplate = "zks-delete cluster: %s"
	// importClusterTaskTemplate import cluster task name template
	importClusterTaskTemplate = "zks-import cluster: %s"
	// createNodeGroupTaskTemplate create node group task name template
	createNodeGroupTaskTemplate = "zks-create nodegroup: %s/%s"
	// deleteNodeGroupTaskTemplate delete node group task name template
	deleteNodeGroupTaskTemplate = "zks-delete nodegroup: %s/%s"
	// updateNodeGroupTaskTemplate update node group task name template
	updateNodeGroupTaskTemplate = "zks-update nodegroup: %s/%s"
	// updateDesiredNodesTaskTemplate scale node group task name template
	updateDesiredNodesTaskTemplate = "zks-scale nodegroup: %s/%s (+%d)"
	// cleanNodeGroupNodesTaskTemplate clean node group nodes task name template
	cleanNodeGroupNodesTaskTemplate = "zks-clean nodegroup nodes: %s/%s"
	// switchNodeGroupAutoScalingTaskTemplate switch node group autoscaling task name template
	switchNodeGroupAutoScalingTaskTemplate = "zks-switch nodegroup autoscaling: %s/%s"
	// updateAutoScalingOptionTaskTemplate update autoscaling option task name template
	updateAutoScalingOptionTaskTemplate = "zks-update autoscaling option: %s"
	// switchAutoScalingOptionStatusTaskTemplate switch autoscaling option status task name template
	switchAutoScalingOptionStatusTaskTemplate = "zks-switch autoscaling status: %s"
)

var (
	// create cluster task steps
	createZKSClusterStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CreateCloudClusterTask", cloudName),
		StepName:   "创建集群",
	}
	checkZKSClusterStatusStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CheckCloudClusterStatusTask", cloudName),
		StepName:   "检测集群状态",
	}
	registerZKSClusterKubeConfigStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-RegisterManageClusterKubeConfigTask", cloudName),
		StepName:   "注册集群连接信息",
	}

	// delete cluster task steps
	deleteZKSClusterStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-DeleteCloudClusterTask", cloudName),
		StepName:   "删除集群",
	}
	cleanClusterDBInfoStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CleanClusterDBInfoTask", cloudName),
		StepName:   "清理集群数据",
	}

	// import cluster task steps
	registerClusterKubeConfigStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-RegisterClusterKubeConfigTask", cloudName),
		StepName:   "注册集群kubeConfig认证",
	}
	importClusterNodesStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-ImportClusterNodesTask", cloudName),
		StepName:   "导入集群节点",
	}

	// node group task steps
	createZKSNodeGroupStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CreateCloudNodeGroupTask", cloudName),
		StepName:   "创建ZKS节点池",
	}
	checkZKSNodeGroupStatusStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CheckCloudNodeGroupStatusTask", cloudName),
		StepName:   "检测ZKS节点池状态",
	}
	updateZKSNodeGroupStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-UpdateCloudNodeGroupTask", cloudName),
		StepName:   "更新ZKS节点池配置",
	}
	scaleZKSNodeGroupStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-%s", cloudName, cloudprovider.ApplyInstanceMachinesTask),
		StepName:   "扩容ZKS节点池",
	}
	checkZKSScaleNodesStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CheckClusterNodesStatusTask", cloudName),
		StepName:   "检测ZKS节点池扩容状态",
	}
	cleanZKSNodeGroupNodesStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-CleanNodeGroupNodesTask", cloudName),
		StepName:   "移除ZKS节点池节点",
	}
	deleteZKSNodeGroupStep = cloudprovider.StepInfo{
		StepMethod: fmt.Sprintf("%s-DeleteNodeGroupTask", cloudName),
		StepName:   "删除ZKS节点池",
	}
)

// CreateClusterTaskOption builds task steps for creating a ZKS cluster.
type CreateClusterTaskOption struct {
	Cluster *proto.Cluster
}

// BuildCreateClusterStep appends the cluster creation step to the task.
func (cc *CreateClusterTaskOption) BuildCreateClusterStep(task *proto.Task) {
	createStep := cloudprovider.InitTaskStep(createZKSClusterStep)
	createStep.Params[cloudprovider.ClusterIDKey.String()] = cc.Cluster.ClusterID
	createStep.Params[cloudprovider.CloudIDKey.String()] = cc.Cluster.Provider

	task.Steps[createZKSClusterStep.StepMethod] = createStep
	task.StepSequence = append(task.StepSequence, createZKSClusterStep.StepMethod)
}

// BuildCheckClusterStatusStep appends the cluster status polling step to the task.
func (cc *CreateClusterTaskOption) BuildCheckClusterStatusStep(task *proto.Task) {
	checkStep := cloudprovider.InitTaskStep(checkZKSClusterStatusStep)
	checkStep.Params[cloudprovider.ClusterIDKey.String()] = cc.Cluster.ClusterID
	checkStep.Params[cloudprovider.CloudIDKey.String()] = cc.Cluster.Provider

	task.Steps[checkZKSClusterStatusStep.StepMethod] = checkStep
	task.StepSequence = append(task.StepSequence, checkZKSClusterStatusStep.StepMethod)
}

// BuildRegisterClsKubeConfigStep appends the kubeconfig registration step to the task.
func (cc *CreateClusterTaskOption) BuildRegisterClsKubeConfigStep(task *proto.Task) {
	registerStep := cloudprovider.InitTaskStep(registerZKSClusterKubeConfigStep)
	registerStep.Params[cloudprovider.ClusterIDKey.String()] = cc.Cluster.ClusterID
	registerStep.Params[cloudprovider.CloudIDKey.String()] = cc.Cluster.Provider

	task.Steps[registerZKSClusterKubeConfigStep.StepMethod] = registerStep
	task.StepSequence = append(task.StepSequence, registerZKSClusterKubeConfigStep.StepMethod)
}

// DeleteClusterTaskOption builds task steps for deleting a ZKS cluster.
type DeleteClusterTaskOption struct {
	Cluster           *proto.Cluster
	DeleteMode        string
	LastClusterStatus string
}

// BuildDeleteClusterStep appends the cloud cluster deletion step to the task.
func (dc *DeleteClusterTaskOption) BuildDeleteClusterStep(task *proto.Task) {
	deleteStep := cloudprovider.InitTaskStep(deleteZKSClusterStep)
	deleteStep.Params[cloudprovider.ClusterIDKey.String()] = dc.Cluster.ClusterID
	deleteStep.Params[cloudprovider.CloudIDKey.String()] = dc.Cluster.Provider
	deleteStep.Params[cloudprovider.DeleteModeKey.String()] = dc.DeleteMode
	deleteStep.Params[cloudprovider.LastClusterStatus.String()] = dc.LastClusterStatus

	task.Steps[deleteZKSClusterStep.StepMethod] = deleteStep
	task.StepSequence = append(task.StepSequence, deleteZKSClusterStep.StepMethod)
}

// BuildCleanClusterDBInfoStep appends the local cluster DB cleanup step to the task.
func (dc *DeleteClusterTaskOption) BuildCleanClusterDBInfoStep(task *proto.Task) {
	cleanStep := cloudprovider.InitTaskStep(cleanClusterDBInfoStep)
	cleanStep.Params[cloudprovider.ClusterIDKey.String()] = dc.Cluster.ClusterID
	cleanStep.Params[cloudprovider.CloudIDKey.String()] = dc.Cluster.Provider

	task.Steps[cleanClusterDBInfoStep.StepMethod] = cleanStep
	task.StepSequence = append(task.StepSequence, cleanClusterDBInfoStep.StepMethod)
}

// ImportClusterTaskOption builds task steps for importing a ZKS cluster.
type ImportClusterTaskOption struct {
	Cluster *proto.Cluster
}

// BuildRegisterKubeConfigStep appends the kubeconfig registration step to the task.
func (ic *ImportClusterTaskOption) BuildRegisterKubeConfigStep(task *proto.Task) {
	registerStep := cloudprovider.InitTaskStep(registerClusterKubeConfigStep)
	registerStep.Params[cloudprovider.ClusterIDKey.String()] = ic.Cluster.ClusterID
	registerStep.Params[cloudprovider.CloudIDKey.String()] = ic.Cluster.Provider

	task.Steps[registerClusterKubeConfigStep.StepMethod] = registerStep
	task.StepSequence = append(task.StepSequence, registerClusterKubeConfigStep.StepMethod)
}

// BuildImportClusterNodesStep appends the cluster node import step to the task.
func (ic *ImportClusterTaskOption) BuildImportClusterNodesStep(task *proto.Task) {
	importNodesStep := cloudprovider.InitTaskStep(importClusterNodesStep)
	importNodesStep.Params[cloudprovider.ClusterIDKey.String()] = ic.Cluster.ClusterID
	importNodesStep.Params[cloudprovider.CloudIDKey.String()] = ic.Cluster.Provider

	task.Steps[importClusterNodesStep.StepMethod] = importNodesStep
	task.StepSequence = append(task.StepSequence, importClusterNodesStep.StepMethod)
}

func appendNodeGroupStep(task *proto.Task, info cloudprovider.StepInfo, group *proto.NodeGroup,
	extra map[string]string) {
	step := cloudprovider.InitTaskStep(info)
	step.Params[cloudprovider.ClusterIDKey.String()] = group.ClusterID
	step.Params[cloudprovider.CloudIDKey.String()] = group.Provider
	step.Params[cloudprovider.NodeGroupIDKey.String()] = group.NodeGroupID
	for k, v := range extra {
		step.Params[k] = v
	}
	task.Steps[info.StepMethod] = step
	task.StepSequence = append(task.StepSequence, info.StepMethod)
}
