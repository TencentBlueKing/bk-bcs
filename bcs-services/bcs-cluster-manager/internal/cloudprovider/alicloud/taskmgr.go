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

package alicloud

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	component "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/common"
)

const (
	importClusterNodesStep = "alicloud-ImportClusterNodesTask"
	registerKubeConfigStep = "alicloud-RegisterClusterKubeConfigTask"
)

// TaskManager builds the ACK import task and registers its workers.
type TaskManager struct{}

var _ cloudprovider.TaskManager = (*TaskManager)(nil)

func init() {
	cloudprovider.InitTaskManager(cloudName, &TaskManager{})
}

// Name returns the cloud provider name.
func (*TaskManager) Name() string { return cloudName }

// GetAllTask returns ACK import workers; Watch uses the registered common worker.
func (*TaskManager) GetAllTask() map[string]interface{} {
	return map[string]interface{}{
		importClusterNodesStep: importClusterNodesTask,
		registerKubeConfigStep: registerClusterKubeConfigTask,
	}
}

// BuildImportClusterTask follows the existing cloud import flow.
func (*TaskManager) BuildImportClusterTask(cls *proto.Cluster,
	opt *cloudprovider.ImportClusterOption) (*proto.Task, error) {
	if cls == nil || cls.ClusterID == "" || cls.SystemID == "" || opt == nil || opt.Cloud == nil {
		return nil, errors.New("alicloud cluster import options are required")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID: uuid.New().String(), TaskType: cloudprovider.GetTaskType(cloudName, cloudprovider.ImportCluster),
		TaskName: cloudprovider.ImportClusterTask.String(), Status: cloudprovider.TaskStatusInit,
		Message: "task initializing", Start: now, LastUpdate: now,
		ClusterID: cls.ClusterID, ProjectID: cls.ProjectID, Creator: opt.Operator, Updater: opt.Operator,
		Steps: make(map[string]*proto.Step), StepSequence: make([]string, 0),
		CommonParams: map[string]string{
			cloudprovider.TaskNameKey.String(): fmt.Sprintf("alicloud-import cluster: %s", cls.ClusterID),
			cloudprovider.OperatorKey.String(): opt.Operator,
			cloudprovider.JobTypeKey.String():  cloudprovider.ImportClusterJob.String(),
		},
	}
	for _, info := range []cloudprovider.StepInfo{
		{StepMethod: importClusterNodesStep, StepName: "导入集群节点"},
		{StepMethod: registerKubeConfigStep, StepName: "注册集群认证"},
	} {
		step := cloudprovider.InitTaskStep(info)
		step.Params[cloudprovider.ClusterIDKey.String()] = cls.ClusterID
		step.Params[cloudprovider.CloudIDKey.String()] = cls.Provider
		task.Steps[info.StepMethod] = step
		task.StepSequence = append(task.StepSequence, info.StepMethod)
	}
	component.BuildWatchComponentTaskStep(task, cls, "")
	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

func (*TaskManager) BuildCreateNodeGroupTask(*proto.NodeGroup,
	*cloudprovider.CreateNodeGroupOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildDeleteNodeGroupTask(*proto.NodeGroup, []*proto.Node,
	*cloudprovider.DeleteNodeGroupOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildMoveNodesToGroupTask([]*proto.Node, *proto.NodeGroup,
	*cloudprovider.MoveNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildCleanNodesInGroupTask([]*proto.Node, *proto.NodeGroup,
	*cloudprovider.CleanNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildUpdateDesiredNodesTask(uint32, *proto.NodeGroup,
	*cloudprovider.UpdateDesiredNodeOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildSwitchNodeGroupAutoScalingTask(*proto.NodeGroup, bool,
	*cloudprovider.SwitchNodeGroupAutoScalingOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildUpdateAutoScalingOptionTask(*proto.ClusterAutoScalingOption,
	*cloudprovider.UpdateScalingOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildSwitchAsOptionStatusTask(*proto.ClusterAutoScalingOption, bool,
	*cloudprovider.CommonOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildUpdateNodeGroupTask(*proto.NodeGroup, *cloudprovider.CommonOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildCreateVirtualClusterTask(*proto.Cluster,
	*cloudprovider.CreateVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildDeleteVirtualClusterTask(*proto.Cluster,
	*cloudprovider.DeleteVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildCreateClusterTask(*proto.Cluster, *cloudprovider.CreateClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildDeleteClusterTask(*proto.Cluster, *cloudprovider.DeleteClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildAddNodesToClusterTask(*proto.Cluster, []*proto.Node,
	*cloudprovider.AddNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildRemoveNodesFromClusterTask(*proto.Cluster, []*proto.Node,
	*cloudprovider.DeleteNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildSwitchClusterNetworkTask(*proto.Cluster, *proto.SubnetSource,
	*cloudprovider.SwitchClusterNetworkOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildAddExternalNodeToCluster(*proto.NodeGroup, []*proto.Node,
	*cloudprovider.AddExternalNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

func (*TaskManager) BuildDeleteExternalNodeFromCluster(*proto.NodeGroup, []*proto.Node,
	*cloudprovider.DeleteExternalNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}
