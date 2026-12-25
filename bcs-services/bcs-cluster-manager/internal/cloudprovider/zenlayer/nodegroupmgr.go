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
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/operator"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	storeopt "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/store/options"
)

var nodeGroupMgr sync.Once

var _ cloudprovider.NodeGroupManager = (*NodeGroup)(nil)

func init() {
	nodeGroupMgr.Do(func() {
		cloudprovider.InitNodeGroupManager(cloudName, &NodeGroup{})
	})
}

// NodeGroup implements cloudprovider.NodeGroupManager for Zenlayer ZKS node pools.
type NodeGroup struct{}

// CreateNodeGroup builds the async task to create a ZKS node pool.
func (ng *NodeGroup) CreateNodeGroup(group *proto.NodeGroup,
	opt *cloudprovider.CreateNodeGroupOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || opt == nil || opt.Cluster == nil {
		return nil, errors.New("zenlayer create node group options are required")
	}
	if opt.OnlyData {
		return nil, nil
	}
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when CreateNodeGroup %s failed, %s",
			cloudName, group.Name, err.Error())
		return nil, err
	}
	return mgr.BuildCreateNodeGroupTask(group, opt)
}

// DeleteNodeGroup builds the async task to delete a ZKS node pool and release its instances.
func (ng *NodeGroup) DeleteNodeGroup(group *proto.NodeGroup, nodes []*proto.Node,
	opt *cloudprovider.DeleteNodeGroupOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || opt == nil || opt.Cluster == nil {
		return nil, errors.New("zenlayer delete node group options are required")
	}
	if opt.OnlyData {
		return nil, nil
	}
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when DeleteNodeGroup %s failed, %s",
			cloudName, group.Name, err.Error())
		return nil, err
	}
	return mgr.BuildDeleteNodeGroupTask(group, nodes, opt)
}

// UpdateNodeGroup validates modifiable ZKS node pool attributes and builds the async update task.
func (ng *NodeGroup) UpdateNodeGroup(group *proto.NodeGroup,
	opt *cloudprovider.UpdateNodeGroupOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || group.ClusterID == "" || opt == nil || opt.Cluster == nil {
		return nil, errors.New("zenlayer update node group options are required")
	}
	if opt.OnlyData || group.CloudNodeGroupID == "" {
		return nil, nil
	}
	if _, err := api.BuildModifyNodePoolAttributeRequest(group); err != nil {
		return nil, err
	}
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when UpdateNodeGroup %s failed, %s",
			cloudName, group.Name, err.Error())
		return nil, err
	}
	return mgr.BuildUpdateNodeGroupTask(group, &opt.CommonOption)
}

// CleanNodesInGroup builds the async task to remove specified worker nodes from a ZKS node pool.
func (ng *NodeGroup) CleanNodesInGroup(nodes []*proto.Node, group *proto.NodeGroup,
	opt *cloudprovider.CleanNodesOption) (*proto.Task, error) {
	if len(nodes) == 0 || group == nil || group.NodeGroupID == "" ||
		opt == nil || opt.Cluster == nil || opt.Cloud == nil || opt.Operator == "" {
		return nil, errors.New("zenlayer clean node group nodes options are required")
	}
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when CleanNodesInGroup %s failed, %s",
			cloudName, group.Name, err.Error())
		return nil, err
	}
	return mgr.BuildCleanNodesInGroupTask(nodes, group, opt)
}

// UpdateDesiredNodes validates a scale-out request and returns the delta number of nodes to add.
func (ng *NodeGroup) UpdateDesiredNodes(desired uint32, group *proto.NodeGroup,
	opt *cloudprovider.UpdateDesiredNodeOption) (*cloudprovider.ScalingResponse, error) {
	if group == nil || group.NodeGroupID == "" || opt == nil || opt.Cluster == nil || opt.Cloud == nil {
		return nil, errors.New("zenlayer update desired nodes options are required")
	}
	if group.CloudNodeGroupID == "" {
		return nil, fmt.Errorf("zenlayer node pool %s has no cloud node pool ID", group.Name)
	}
	if desired > api.MaxNodePoolSize {
		return nil, fmt.Errorf("zenlayer node pool %s desired size %d exceeds max limit %d",
			group.Name, desired, api.MaxNodePoolSize)
	}
	if maxSize := group.GetAutoScaling().GetMaxSize(); maxSize > 0 && desired > maxSize {
		return nil, fmt.Errorf("zenlayer node pool %s desired size %d exceeds configured maxSize %d",
			group.Name, desired, maxSize)
	}

	taskType := cloudprovider.GetTaskType(opt.Cloud.CloudProvider, cloudprovider.UpdateNodeGroupDesiredNode)
	cond := operator.NewLeafCondition(operator.Eq, operator.M{
		"clusterid":   opt.Cluster.ClusterID,
		"tasktype":    taskType,
		"nodegroupid": group.NodeGroupID,
		"status":      cloudprovider.TaskStatusRunning,
	})
	if model := cloudprovider.GetStorageModel(); model != nil {
		taskList, err := model.ListTask(context.Background(), cond, &storeopt.ListOption{})
		if err != nil {
			blog.Errorf("zenlayer UpdateDesiredNodes ListTask failed: %v", err)
			return nil, err
		}
		if len(taskList) != 0 {
			return nil, fmt.Errorf("zenlayer task(%d) %s is still running", len(taskList), taskType)
		}
	}

	current := group.GetAutoScaling().GetDesiredSize()
	if desired <= current {
		return nil, fmt.Errorf("zenlayer node pool %s current nodes %d is already >= desired %d",
			group.Name, current, desired)
	}

	scaleUp := desired - current
	blog.Infof("cluster[%s] nodeGroup[%s] current nodes[%d] desired nodes[%d] scaleUp[%d]",
		group.ClusterID, group.NodeGroupID, current, desired, scaleUp)
	return &cloudprovider.ScalingResponse{
		ScalingUp: scaleUp,
	}, nil
}

// SwitchNodeGroupAutoScaling reconciles BCS cluster autoscaler after toggling a node pool's autoscale flag.
func (ng *NodeGroup) SwitchNodeGroupAutoScaling(group *proto.NodeGroup, enable bool,
	opt *cloudprovider.SwitchNodeGroupAutoScalingOption) (*proto.Task, error) {
	if group == nil || group.NodeGroupID == "" || opt == nil {
		return nil, errors.New("zenlayer switch node group autoscaling options are required")
	}
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		return nil, err
	}
	return mgr.BuildSwitchNodeGroupAutoScalingTask(group, enable, opt)
}

// CreateAutoScalingOption accepts initial cluster autoscaling configuration saved by BCS.
func (ng *NodeGroup) CreateAutoScalingOption(*proto.ClusterAutoScalingOption,
	*cloudprovider.CreateScalingOption) (*proto.Task, error) {
	return nil, nil
}

// DeleteAutoScalingOption accepts cluster autoscaling option deletion without extra cloud-side actions.
func (ng *NodeGroup) DeleteAutoScalingOption(*proto.ClusterAutoScalingOption,
	*cloudprovider.DeleteScalingOption) (*proto.Task, error) {
	return nil, nil
}

// UpdateAutoScalingOption reconciles cluster autoscaler with updated configuration.
func (ng *NodeGroup) UpdateAutoScalingOption(option *proto.ClusterAutoScalingOption,
	opt *cloudprovider.UpdateScalingOption) (*proto.Task, error) {
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		return nil, err
	}
	return mgr.BuildUpdateAutoScalingOptionTask(option, opt)
}

// SwitchAutoScalingOptionStatus starts or stops the cluster autoscaler.
func (ng *NodeGroup) SwitchAutoScalingOptionStatus(option *proto.ClusterAutoScalingOption, enable bool,
	opt *cloudprovider.CommonOption) (*proto.Task, error) {
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		return nil, err
	}
	return mgr.BuildSwitchAsOptionStatusTask(option, enable, opt)
}

// CheckResourcePoolQuota allows Zenlayer public cloud node pool scaling without local resource pool quota checks.
func (ng *NodeGroup) CheckResourcePoolQuota(context.Context, *proto.NodeGroup, string, uint32) error {
	return nil
}

// GetProjectResourceQuota returns empty resource quota for public cloud node pools.
func (ng *NodeGroup) GetProjectResourceQuota([]*proto.NodeGroup, string,
	*cloudprovider.CommonOption) ([]*proto.ProjectAutoscalerQuota, error) {
	return nil, nil
}

// RecommendNodeGroupConf is not supported.
func (ng *NodeGroup) RecommendNodeGroupConf(context.Context,
	*cloudprovider.CommonOption) ([]*proto.RecommendNodeGroupConf, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetNodesInGroup is not supported.
func (ng *NodeGroup) GetNodesInGroup(*proto.NodeGroup, *cloudprovider.CommonOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetNodesInGroupV2 is not supported.
func (ng *NodeGroup) GetNodesInGroupV2(*proto.NodeGroup,
	*cloudprovider.CommonOption) ([]*proto.NodeGroupNode, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// MoveNodesToGroup is not supported.
func (ng *NodeGroup) MoveNodesToGroup([]*proto.Node, *proto.NodeGroup,
	*cloudprovider.MoveNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// RemoveNodesFromGroup is not supported (ZKS node removal releases instances via CleanNodesInGroup).
func (ng *NodeGroup) RemoveNodesFromGroup([]*proto.Node, *proto.NodeGroup,
	*cloudprovider.RemoveNodesOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// AddExternalNodeToCluster is not supported.
func (ng *NodeGroup) AddExternalNodeToCluster(*proto.NodeGroup, []*proto.Node,
	*cloudprovider.AddExternalNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// DeleteExternalNodeFromCluster is not supported.
func (ng *NodeGroup) DeleteExternalNodeFromCluster(*proto.NodeGroup, []*proto.Node,
	*cloudprovider.DeleteExternalNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetExternalNodeScript is not supported.
func (ng *NodeGroup) GetExternalNodeScript(*proto.NodeGroup, bool) (string, error) {
	return "", cloudprovider.ErrCloudNotImplemented
}
