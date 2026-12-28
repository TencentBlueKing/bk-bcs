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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/actions"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/tasks"
	icommon "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
)

var taskMgr sync.Once

func init() {
	taskMgr.Do(func() {
		cloudprovider.InitTaskManager(cloudName, newtask())
	})
}

func newtask() *Task {
	task := &Task{
		works: make(map[string]interface{}),
	}

	// create cluster task
	task.works[createZKSClusterStep.StepMethod] = tasks.CreateZKSClusterTask
	task.works[checkZKSClusterStatusStep.StepMethod] = tasks.CheckZKSClusterStatusTask
	task.works[registerZKSClusterKubeConfigStep.StepMethod] = tasks.RegisterZKSClusterKubeConfigTask

	// delete cluster task
	task.works[deleteZKSClusterStep.StepMethod] = tasks.DeleteZKSClusterTask
	task.works[cleanClusterDBInfoStep.StepMethod] = tasks.CleanClusterDBInfoTask

	// import cluster task
	task.works[registerClusterKubeConfigStep.StepMethod] = tasks.RegisterClusterKubeConfigTask
	task.works[importClusterNodesStep.StepMethod] = tasks.ImportClusterNodesTask

	// node group tasks
	task.works[createZKSNodeGroupStep.StepMethod] = tasks.CreateZKSNodeGroupTask
	task.works[checkZKSNodeGroupStatusStep.StepMethod] = tasks.CheckZKSNodeGroupStatusTask
	task.works[updateZKSNodeGroupStep.StepMethod] = tasks.UpdateZKSNodeGroupTask
	task.works[scaleZKSNodeGroupStep.StepMethod] = tasks.ScaleZKSNodeGroupTask
	task.works[checkZKSScaleNodesStep.StepMethod] = tasks.CheckZKSScaleNodesTask
	task.works[cleanZKSNodeGroupNodesStep.StepMethod] = tasks.CleanZKSNodeGroupNodesTask
	task.works[deleteZKSNodeGroupStep.StepMethod] = tasks.DeleteZKSNodeGroupTask

	return task
}

// Task implements cloudprovider.TaskManager for Zenlayer ZKS.
type Task struct {
	works map[string]interface{}
}

// Name returns the cloud provider name.
func (t *Task) Name() string {
	return cloudName
}

// GetAllTask returns all background task handlers registered for worker execution.
func (t *Task) GetAllTask() map[string]interface{} {
	return t.works
}

// BuildImportClusterTask builds the async task for importing an existing ZKS cluster.
func (t *Task) BuildImportClusterTask(cls *proto.Cluster,
	opt *cloudprovider.ImportClusterOption) (*proto.Task, error) {
	if cls == nil || cls.GetClusterID() == "" || cls.GetSystemID() == "" {
		return nil, fmt.Errorf("BuildImportClusterTask cluster info empty")
	}
	if opt == nil || opt.Cloud == nil {
		return nil, fmt.Errorf("BuildImportClusterTask TaskOptions is lost")
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.ImportCluster),
		TaskName:       cloudprovider.ImportClusterTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      cls.ClusterID,
		ProjectID:      cls.ProjectID,
		Creator:        opt.Operator,
		Updater:        opt.Operator,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	taskName := fmt.Sprintf(importClusterTaskTemplate, cls.ClusterID)
	task.CommonParams[cloudprovider.TaskNameKey.String()] = taskName

	// setting all steps details
	importTask := &ImportClusterTaskOption{Cluster: cls}
	// step1: register cluster kubeConfig and credential
	importTask.BuildRegisterKubeConfigStep(task)
	// step2: import cluster nodes from ZKS
	importTask.BuildImportClusterNodesStep(task)
	// step3: install cluster watch component
	common.BuildWatchComponentTaskStep(task, cls, "")
	// step4: install image pull secret addon if configured
	common.BuildInstallImageSecretAddonTaskStep(task, cls)

	if len(task.StepSequence) == 0 {
		return nil, fmt.Errorf("BuildImportClusterTask task StepSequence empty")
	}
	task.CurrentStep = task.StepSequence[0]
	task.CommonParams[cloudprovider.OperatorKey.String()] = opt.Operator
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.ImportClusterJob.String()

	return task, nil
}

// BuildCreateNodeGroupTask builds the async task for creating a ZKS node pool.
func (t *Task) BuildCreateNodeGroupTask(group *proto.NodeGroup,
	opt *cloudprovider.CreateNodeGroupOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || group.ClusterID == "" {
		return nil, fmt.Errorf("BuildCreateNodeGroupTask group info empty")
	}
	if opt == nil || opt.Cluster == nil {
		return nil, fmt.Errorf("BuildCreateNodeGroupTask TaskOptions is lost")
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.CreateNodeGroup),
		TaskName:       cloudprovider.CreateNodeGroupTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      group.ClusterID,
		NodeGroupID:    group.NodeGroupID,
		ProjectID:      group.ProjectID,
		Creator:        group.Creator,
		Updater:        group.Updater,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = fmt.Sprintf(
		createNodeGroupTaskTemplate, group.ClusterID, group.Name)
	task.CommonParams[cloudprovider.OperatorKey.String()] = group.Creator
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.CreateNodeGroupJob.String()

	appendNodeGroupStep(task, createZKSNodeGroupStep, group, nil)
	appendNodeGroupStep(task, checkZKSNodeGroupStatusStep, group, nil)
	if group.GetAutoScaling().GetDesiredSize() > 0 {
		if passwd := group.GetLaunchTemplate().GetInitLoginPassword(); passwd != "" {
			task.CommonParams[cloudprovider.PasswordKey.String()] = passwd
		}
		common.BuildInstallGseAgentTaskStep(task, buildZKSGseInstallInfo(opt.Cluster, group),
			cloudprovider.WithStepAllowSkip(true))
		if moduleID := cloudprovider.GetTransModuleInfo(opt.Cluster, nil, group); moduleID != "" {
			common.BuildTransferHostModuleStep(task, opt.Cluster.BusinessID, moduleID, "")
		}
		if annotations := cloudprovider.GetAnnotationsByNg(group); len(annotations) > 0 {
			common.BuildNodeAnnotationsTaskStep(task, opt.Cluster.ClusterID, nil, annotations)
		}
	}
	common.BuildEnsureAutoScalerTaskStep(task, group.ClusterID, group.Provider)

	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

// BuildDeleteNodeGroupTask builds the async task for deleting a ZKS node pool.
func (t *Task) BuildDeleteNodeGroupTask(group *proto.NodeGroup, nodes []*proto.Node,
	opt *cloudprovider.DeleteNodeGroupOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || group.ClusterID == "" {
		return nil, fmt.Errorf("BuildDeleteNodeGroupTask group info empty")
	}
	if opt == nil || opt.Cluster == nil {
		return nil, fmt.Errorf("BuildDeleteNodeGroupTask TaskOptions is lost")
	}

	operator := opt.Operator
	if operator == "" {
		operator = group.Updater
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.DeleteNodeGroup),
		TaskName:       cloudprovider.DeleteNodeGroupTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      group.ClusterID,
		NodeGroupID:    group.NodeGroupID,
		ProjectID:      group.ProjectID,
		Creator:        operator,
		Updater:        operator,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = fmt.Sprintf(
		deleteNodeGroupTaskTemplate, group.ClusterID, group.Name)
	task.CommonParams[cloudprovider.OperatorKey.String()] = operator
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.DeleteNodeGroupJob.String()

	appendNodeGroupStep(task, deleteZKSNodeGroupStep, group, nil)
	common.BuildEnsureAutoScalerTaskStep(task, group.ClusterID, group.Provider)

	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

// BuildMoveNodesToGroupTask builds move nodes to group task.
func (t *Task) BuildMoveNodesToGroupTask(nodes []*proto.Node, group *proto.NodeGroup,
	opt *cloudprovider.MoveNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildCleanNodesInGroupTask builds the async task for removing specified nodes from a ZKS node pool.
func (t *Task) BuildCleanNodesInGroupTask(nodes []*proto.Node, group *proto.NodeGroup,
	opt *cloudprovider.CleanNodesOption) (*proto.Task, error) {
	if len(nodes) == 0 || group == nil || group.NodeGroupID == "" || group.ClusterID == "" {
		return nil, fmt.Errorf("BuildCleanNodesInGroupTask nodes or group info empty")
	}
	if opt == nil || opt.Cluster == nil || opt.Operator == "" {
		return nil, fmt.Errorf("BuildCleanNodesInGroupTask TaskOptions is lost")
	}

	nodeIPs := make([]string, 0, len(nodes))
	nodeIDs := make([]string, 0, len(nodes))
	nodeNames := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		if n.InnerIP != "" {
			nodeIPs = append(nodeIPs, n.InnerIP)
		}
		if n.NodeID != "" {
			nodeIDs = append(nodeIDs, n.NodeID)
		}
		if n.NodeName != "" {
			nodeNames = append(nodeNames, n.NodeName)
		}
	}
	if len(nodeIPs) == 0 && len(nodeIDs) == 0 {
		return nil, fmt.Errorf("BuildCleanNodesInGroupTask no valid node IDs or IPs")
	}

	joinedIPs := strings.Join(nodeIPs, ",")
	joinedIDs := strings.Join(nodeIDs, ",")

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.CleanNodeGroupNodes),
		TaskName:       cloudprovider.CleanNodesInGroupTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      group.ClusterID,
		NodeGroupID:    group.NodeGroupID,
		ProjectID:      group.ProjectID,
		Creator:        opt.Operator,
		Updater:        opt.Operator,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
		NodeIPList:     nodeIPs,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = fmt.Sprintf(
		cleanNodeGroupNodesTaskTemplate, group.ClusterID, group.Name)
	task.CommonParams[cloudprovider.OperatorKey.String()] = opt.Operator
	task.CommonParams[cloudprovider.NodeIDsKey.String()] = joinedIDs
	task.CommonParams[cloudprovider.NodeIPsKey.String()] = joinedIPs
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.CleanNodeGroupNodesJob.String()

	if len(nodeIPs) > 0 {
		common.BuildCordonNodesTaskStep(task, opt.Cluster.ClusterID, nodeIPs)
	}
	appendNodeGroupStep(task, cleanZKSNodeGroupNodesStep, group, map[string]string{
		cloudprovider.NodeIDsKey.String(): joinedIDs,
		cloudprovider.NodeIPsKey.String(): joinedIPs,
	})
	common.BuildCheckClusterCleanNodesTaskStep(task, group.Provider, opt.Cluster.ClusterID, nodeNames)
	if len(nodeIPs) > 0 {
		common.BuildRemoveHostStep(task, opt.Cluster.BusinessID, nodeIPs)
	}

	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

// BuildUpdateDesiredNodesTask builds the async task for scaling out a ZKS node pool by desired (delta) nodes.
func (t *Task) BuildUpdateDesiredNodesTask(desired uint32, group *proto.NodeGroup,
	opt *cloudprovider.UpdateDesiredNodeOption) (*proto.Task, error) {
	if desired == 0 || group == nil || group.NodeGroupID == "" || group.ClusterID == "" {
		return nil, fmt.Errorf("BuildUpdateDesiredNodesTask invalid desired or group info")
	}
	if opt == nil || opt.Cluster == nil {
		return nil, fmt.Errorf("BuildUpdateDesiredNodesTask TaskOptions is lost")
	}

	operator := opt.Operator
	if operator == "" {
		operator = group.Updater
	}
	manualStr := icommon.False
	if opt.Manual {
		manualStr = icommon.True
	}
	scalingNum := strconv.FormatUint(uint64(desired), 10)

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.UpdateNodeGroupDesiredNode),
		TaskName:       cloudprovider.UpdateDesiredNodesTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      group.ClusterID,
		NodeGroupID:    group.NodeGroupID,
		ProjectID:      group.ProjectID,
		Creator:        operator,
		Updater:        operator,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = fmt.Sprintf(
		updateDesiredNodesTaskTemplate, group.ClusterID, group.Name, desired)
	task.CommonParams[cloudprovider.OperatorKey.String()] = operator
	task.CommonParams[cloudprovider.ManualKey.String()] = manualStr
	task.CommonParams[cloudprovider.ScalingNodesNumKey.String()] = scalingNum
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.UpdateNodeGroupDesiredNodeJob.String()

	if passwd := group.GetLaunchTemplate().GetInitLoginPassword(); passwd != "" {
		task.CommonParams[cloudprovider.PasswordKey.String()] = passwd
	}

	stepExtra := map[string]string{
		cloudprovider.ScalingNodesNumKey.String(): scalingNum,
		cloudprovider.OperatorKey.String():        operator,
	}
	appendNodeGroupStep(task, scaleZKSNodeGroupStep, group, stepExtra)
	appendNodeGroupStep(task, checkZKSScaleNodesStep, group, stepExtra)
	common.BuildInstallGseAgentTaskStep(task, buildZKSGseInstallInfo(opt.Cluster, group),
		cloudprovider.WithStepAllowSkip(true))
	if moduleID := cloudprovider.GetTransModuleInfo(opt.Cluster, opt.AsOption, group); moduleID != "" {
		common.BuildTransferHostModuleStep(task, opt.Cluster.BusinessID, moduleID, "")
	}
	if annotations := cloudprovider.GetAnnotationsByNg(group); len(annotations) > 0 {
		common.BuildNodeAnnotationsTaskStep(task, opt.Cluster.ClusterID, nil, annotations)
	}

	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

// BuildSwitchNodeGroupAutoScalingTask reconciles BCS cluster autoscaler after toggling a node pool's autoscale flag.
func (t *Task) BuildSwitchNodeGroupAutoScalingTask(group *proto.NodeGroup, enable bool,
	opt *cloudprovider.SwitchNodeGroupAutoScalingOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || group.ClusterID == "" {
		return nil, fmt.Errorf("BuildSwitchNodeGroupAutoScalingTask group info empty")
	}
	if opt == nil {
		return nil, fmt.Errorf("BuildSwitchNodeGroupAutoScalingTask TaskOptions is lost")
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.SwitchNodeGroupAutoScaling),
		TaskName:       cloudprovider.SwitchNodeGroupAutoScalingTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      group.ClusterID,
		NodeGroupID:    group.NodeGroupID,
		ProjectID:      group.ProjectID,
		Creator:        group.Updater,
		Updater:        group.Updater,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = fmt.Sprintf(
		switchNodeGroupAutoScalingTaskTemplate, group.ClusterID, group.Name)
	task.CommonParams[cloudprovider.OperatorKey.String()] = group.Updater
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.SwitchNodeGroupAutoScalingJob.String()

	common.BuildEnsureAutoScalerTaskStep(task, group.ClusterID, group.Provider)
	if len(task.StepSequence) == 0 {
		return nil, fmt.Errorf("BuildSwitchNodeGroupAutoScalingTask task StepSequence empty")
	}
	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

// BuildUpdateAutoScalingOptionTask builds the async task to reconcile cluster autoscaler configuration.
func (t *Task) BuildUpdateAutoScalingOptionTask(scalingOption *proto.ClusterAutoScalingOption,
	opt *cloudprovider.UpdateScalingOption) (*proto.Task, error) {
	if scalingOption == nil || scalingOption.ClusterID == "" || opt == nil {
		return nil, fmt.Errorf("BuildUpdateAutoScalingOptionTask scaling option or options empty")
	}
	return buildAutoScalingOptionTask(scalingOption,
		cloudprovider.UpdateAutoScalingOption,
		cloudprovider.UpdateAutoScalingOptionTask,
		cloudprovider.UpdateAutoScalingOptionJob,
		fmt.Sprintf(updateAutoScalingOptionTaskTemplate, scalingOption.ClusterID),
	)
}

// BuildSwitchAsOptionStatusTask builds the async task to enable or disable cluster autoscaler.
func (t *Task) BuildSwitchAsOptionStatusTask(scalingOption *proto.ClusterAutoScalingOption, enable bool,
	opt *cloudprovider.CommonOption) (*proto.Task, error) {
	if scalingOption == nil || scalingOption.ClusterID == "" || opt == nil {
		return nil, fmt.Errorf("BuildSwitchAsOptionStatusTask scaling option or options empty")
	}
	return buildAutoScalingOptionTask(scalingOption,
		cloudprovider.SwitchAutoScalingOptionStatus,
		cloudprovider.SwitchAutoScalingOptionStatusTask,
		cloudprovider.SwitchAutoScalingOptionStatusJob,
		fmt.Sprintf(switchAutoScalingOptionStatusTaskTemplate, scalingOption.ClusterID),
	)
}

func buildAutoScalingOptionTask(option *proto.ClusterAutoScalingOption, taskType cloudprovider.TaskType,
	taskName cloudprovider.TaskName, jobType cloudprovider.JobType, displayName string) (*proto.Task, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, taskType),
		TaskName:       taskName.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      option.ClusterID,
		ProjectID:      option.ProjectID,
		Creator:        option.Creator,
		Updater:        option.Updater,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = displayName
	task.CommonParams[cloudprovider.OperatorKey.String()] = option.Updater
	task.CommonParams[cloudprovider.JobTypeKey.String()] = jobType.String()

	common.BuildEnsureAutoScalerTaskStep(task, option.ClusterID, option.Provider)
	if len(task.StepSequence) == 0 {
		return nil, fmt.Errorf("buildAutoScalingOptionTask task StepSequence empty")
	}
	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

// BuildUpdateNodeGroupTask builds the async task for modifying ZKS node pool attributes.
func (t *Task) BuildUpdateNodeGroupTask(group *proto.NodeGroup,
	opt *cloudprovider.CommonOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || group.ClusterID == "" {
		return nil, fmt.Errorf("BuildUpdateNodeGroupTask group info empty")
	}
	if opt == nil {
		return nil, fmt.Errorf("BuildUpdateNodeGroupTask TaskOptions is lost")
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.UpdateNodeGroup),
		TaskName:       cloudprovider.UpdateNodeGroupTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      group.ClusterID,
		NodeGroupID:    group.NodeGroupID,
		ProjectID:      group.ProjectID,
		Creator:        group.Updater,
		Updater:        group.Updater,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	task.CommonParams[cloudprovider.TaskNameKey.String()] = fmt.Sprintf(
		updateNodeGroupTaskTemplate, group.ClusterID, group.Name)
	task.CommonParams[cloudprovider.OperatorKey.String()] = group.Updater
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.UpdateNodeGroupJob.String()

	appendNodeGroupStep(task, updateZKSNodeGroupStep, group, nil)
	common.BuildEnsureAutoScalerTaskStep(task, group.ClusterID, group.Provider)

	task.CurrentStep = task.StepSequence[0]
	return task, nil
}

func buildZKSGseInstallInfo(cls *proto.Cluster, group *proto.NodeGroup) *common.GseInstallInfo {
	cloudArea := group.GetArea()
	if cloudArea == nil {
		cloudArea = cls.GetClusterBasicSettings().GetArea()
	}
	return &common.GseInstallInfo{
		ClusterId:   cls.GetClusterID(),
		NodeGroupId: group.GetNodeGroupID(),
		BusinessId:  cls.GetBusinessID(),
		CloudArea:   cloudArea,
		User:        group.GetLaunchTemplate().GetInitLoginUsername(),
		Passwd:      group.GetLaunchTemplate().GetInitLoginPassword(),
		KeyInfo:     group.GetLaunchTemplate().GetKeyPair(),
		Port:        "",
	}
}

// BuildCreateVirtualClusterTask builds create virtual cluster task.
func (t *Task) BuildCreateVirtualClusterTask(cls *proto.Cluster,
	opt *cloudprovider.CreateVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildDeleteVirtualClusterTask builds delete virtual cluster task.
func (t *Task) BuildDeleteVirtualClusterTask(cls *proto.Cluster,
	opt *cloudprovider.DeleteVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildCreateClusterTask builds the async task for creating a managed ZKS cluster.
func (t *Task) BuildCreateClusterTask(cls *proto.Cluster,
	opt *cloudprovider.CreateClusterOption) (*proto.Task, error) {
	if cls == nil || cls.GetClusterID() == "" {
		return nil, fmt.Errorf("BuildCreateClusterTask cluster info empty")
	}
	if opt == nil || opt.Cloud == nil {
		return nil, fmt.Errorf("BuildCreateClusterTask TaskOptions is lost")
	}
	if len(opt.NodeGroupIDs) > 1 {
		return nil, fmt.Errorf("BuildCreateClusterTask Zenlayer ZKS supports at most 1 initial node pool")
	}

	var initGroup *proto.NodeGroup
	if len(opt.NodeGroupIDs) == 1 {
		ng, errGet := actions.GetNodeGroupByGroupID(cloudprovider.GetStorageModel(), opt.NodeGroupIDs[0])
		if errGet != nil {
			return nil, fmt.Errorf("BuildCreateClusterTask GetNodeGroupByGroupID[%s] failed: %w",
				opt.NodeGroupIDs[0], errGet)
		}
		initGroup = ng
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.CreateCluster),
		TaskName:       cloudprovider.CreateClusterTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      cls.ClusterID,
		ProjectID:      cls.ProjectID,
		Creator:        opt.Operator,
		Updater:        opt.Operator,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	taskName := fmt.Sprintf(createClusterTaskTemplate, cls.ClusterID)
	task.CommonParams[cloudprovider.TaskNameKey.String()] = taskName

	createTask := &CreateClusterTaskOption{Cluster: cls}
	// step1: submit CreateCluster request to Zenlayer ZKS
	createTask.BuildCreateClusterStep(task)
	// step2: poll task and cluster status until RUNNING
	createTask.BuildCheckClusterStatusStep(task)
	// step3: register managed cluster kubeConfig and credential
	createTask.BuildRegisterClsKubeConfigStep(task)
	// optional step4: create initial ZKS node pool and onboard initial worker nodes
	if initGroup != nil {
		appendNodeGroupStep(task, createZKSNodeGroupStep, initGroup, nil)
		appendNodeGroupStep(task, checkZKSNodeGroupStatusStep, initGroup, nil)
		if initGroup.GetAutoScaling().GetDesiredSize() > 0 {
			if passwd := initGroup.GetLaunchTemplate().GetInitLoginPassword(); passwd != "" {
				task.CommonParams[cloudprovider.PasswordKey.String()] = passwd
			}
			common.BuildInstallGseAgentTaskStep(task, buildZKSGseInstallInfo(cls, initGroup),
				cloudprovider.WithStepAllowSkip(true))
			if moduleID := cloudprovider.GetTransModuleInfo(cls, nil, initGroup); moduleID != "" {
				common.BuildTransferHostModuleStep(task, cls.BusinessID, moduleID, "")
			}
			if annotations := cloudprovider.GetAnnotationsByNg(initGroup); len(annotations) > 0 {
				common.BuildNodeAnnotationsTaskStep(task, cls.ClusterID, nil, annotations)
			}
		}
	}
	// step5: install cluster watch component
	common.BuildWatchComponentTaskStep(task, cls, "")
	// step6: install image pull secret addon if configured
	common.BuildInstallImageSecretAddonTaskStep(task, cls)
	if initGroup != nil {
		common.BuildEnsureAutoScalerTaskStep(task, cls.ClusterID, cls.Provider)
	}

	if len(task.StepSequence) == 0 {
		return nil, fmt.Errorf("BuildCreateClusterTask task StepSequence empty")
	}
	task.CurrentStep = task.StepSequence[0]
	task.CommonParams[cloudprovider.OperatorKey.String()] = opt.Operator
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.CreateClusterJob.String()

	return task, nil
}

// BuildDeleteClusterTask builds the async task for deleting a managed ZKS cluster.
func (t *Task) BuildDeleteClusterTask(cls *proto.Cluster,
	opt *cloudprovider.DeleteClusterOption) (*proto.Task, error) {
	if cls == nil || cls.GetClusterID() == "" {
		return nil, fmt.Errorf("BuildDeleteClusterTask cluster info empty")
	}
	if opt == nil || opt.Cloud == nil {
		return nil, fmt.Errorf("BuildDeleteClusterTask TaskOptions is lost")
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	task := &proto.Task{
		TaskID:         uuid.New().String(),
		TaskType:       cloudprovider.GetTaskType(cloudName, cloudprovider.DeleteCluster),
		TaskName:       cloudprovider.DeleteClusterTask.String(),
		Status:         cloudprovider.TaskStatusInit,
		Message:        "task initializing",
		Start:          nowStr,
		Steps:          make(map[string]*proto.Step),
		StepSequence:   make([]string, 0),
		ClusterID:      cls.ClusterID,
		ProjectID:      cls.ProjectID,
		Creator:        opt.Operator,
		Updater:        opt.Operator,
		LastUpdate:     nowStr,
		CommonParams:   make(map[string]string),
		ForceTerminate: false,
	}
	taskName := fmt.Sprintf(deleteClusterTaskTemplate, cls.ClusterID)
	task.CommonParams[cloudprovider.TaskNameKey.String()] = taskName
	task.CommonParams[cloudprovider.UserKey.String()] = opt.Operator

	deleteTask := &DeleteClusterTaskOption{
		Cluster:           cls,
		DeleteMode:        opt.DeleteMode.String(),
		LastClusterStatus: opt.LatsClusterStatus,
	}
	// step1: delete cluster on Zenlayer ZKS and wait for completion
	deleteTask.BuildDeleteClusterStep(task)
	// step2: clean cluster nodes, node groups, and cluster DB status
	deleteTask.BuildCleanClusterDBInfoStep(task)

	if len(task.StepSequence) == 0 {
		return nil, fmt.Errorf("BuildDeleteClusterTask task StepSequence empty")
	}
	task.CurrentStep = task.StepSequence[0]
	task.CommonParams[cloudprovider.OperatorKey.String()] = opt.Operator
	task.CommonParams[cloudprovider.JobTypeKey.String()] = cloudprovider.DeleteClusterJob.String()

	return task, nil
}

// BuildAddNodesToClusterTask builds add nodes to cluster task.
func (t *Task) BuildAddNodesToClusterTask(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.AddNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildRemoveNodesFromClusterTask builds remove nodes from cluster task.
func (t *Task) BuildRemoveNodesFromClusterTask(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.DeleteNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildSwitchClusterNetworkTask builds switch cluster network task.
func (t *Task) BuildSwitchClusterNetworkTask(cls *proto.Cluster, subnet *proto.SubnetSource,
	opt *cloudprovider.SwitchClusterNetworkOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildAddExternalNodeToCluster builds add external node to cluster task.
func (t *Task) BuildAddExternalNodeToCluster(group *proto.NodeGroup, nodes []*proto.Node,
	opt *cloudprovider.AddExternalNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// BuildDeleteExternalNodeFromCluster builds delete external node from cluster task.
func (t *Task) BuildDeleteExternalNodeFromCluster(group *proto.NodeGroup, nodes []*proto.Node,
	opt *cloudprovider.DeleteExternalNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}
