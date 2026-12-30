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

package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/operator"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	storeopt "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/store/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	deleteNodePoolPollTimeout  = 15 * time.Minute
	deleteNodePoolPollInterval = 10 * time.Second
)

// DeleteZKSNodeGroupTask deletes a ZKS node pool on Zenlayer, waits for completion, and cleans its nodes from BCS DB.
func DeleteZKSNodeGroupTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("DeleteZKSNodeGroupTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	nodeGroupID := step.Params[cloudprovider.NodeGroupIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID:   clusterID,
		CloudID:     cloudID,
		NodeGroupID: nodeGroupID,
	})
	if err != nil {
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	systemID := basicInfo.Cluster.SystemID
	cloudNodePoolID := basicInfo.NodeGroup.CloudNodeGroupID
	if systemID != "" && cloudNodePoolID != "" {
		ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
		if err = deleteZKSNodePool(ctx, basicInfo, cloudNodePoolID); err != nil {
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("delete ZKS node pool[%s] failed [%s]", cloudNodePoolID, err))
			_ = state.UpdateStepFailure(start, stepName, err)
			return err
		}
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("ZKS node pool [%s] deleted on Zenlayer", cloudNodePoolID))
	} else {
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			"skip ZKS cloud deletion because cluster or cloud node pool ID is empty")
	}

	cleanNodeGroupNodesFromDB(context.Background(), clusterID, nodeGroupID)

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("DeleteZKSNodeGroupTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

func deleteZKSNodePool(ctx context.Context, data *cloudprovider.CloudDependBasicInfo, cloudNodePoolID string) error {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)
	cli, err := api.NewZKSClient(data.CmOption)
	if err != nil {
		return err
	}

	cloudTaskID, err := cli.DeleteNodePool(cloudNodePoolID)
	if errors.Is(err, api.ErrNodePoolNotFound) {
		blog.Infof("deleteZKSNodePool[%s] nodePool[%s] already not found, skip", taskID, cloudNodePoolID)
		return nil
	}
	if err != nil {
		return err
	}

	pollCtx, cancel := context.WithTimeout(ctx, deleteNodePoolPollTimeout)
	defer cancel()

	var terminalErr error
	err = loop.LoopDoFunc(pollCtx, func() error {
		if cloudTaskID != "" {
			detail, errTask := cli.GetClusterTaskDetail(cloudTaskID)
			if errTask != nil {
				blog.Warnf("deleteZKSNodePool[%s] GetClusterTaskDetail[%s] failed: %v", taskID, cloudTaskID, errTask)
			} else if detail.Task != nil {
				taskStatus := strings.ToUpper(utils.StringPtrToString(detail.Task.TaskStatus))
				blog.Infof("deleteZKSNodePool[%s] nodePool[%s] cloudTask[%s] status[%s]",
					taskID, cloudNodePoolID, cloudTaskID, taskStatus)
				switch taskStatus {
				case api.TaskStatusSuccess:
					return loop.EndLoop
				case api.TaskStatusFailed, api.TaskStatusPartiallySucceeded:
					terminalErr = formatZKSTaskFailure(cloudTaskID, detail.Task)
					return loop.EndLoop
				}
			}
		}

		_, errPool := cli.GetNodePool(data.Cluster.SystemID, cloudNodePoolID)
		if errors.Is(errPool, api.ErrNodePoolNotFound) {
			return loop.EndLoop
		}
		if errPool != nil {
			blog.Warnf("deleteZKSNodePool[%s] GetNodePool[%s] failed: %v", taskID, cloudNodePoolID, errPool)
		}
		return nil
	}, loop.LoopInterval(deleteNodePoolPollInterval))
	if err != nil {
		return err
	}
	return terminalErr
}

func cleanNodeGroupNodesFromDB(ctx context.Context, clusterID, nodeGroupID string) {
	model := cloudprovider.GetStorageModel()
	if model == nil || clusterID == "" || nodeGroupID == "" {
		return
	}
	cond := operator.NewLeafCondition(operator.Eq, operator.M{
		"clusterid":   clusterID,
		"nodegroupid": nodeGroupID,
	})
	nodes, err := model.ListNode(ctx, cond, &storeopt.ListOption{})
	if err != nil {
		blog.Warnf("cleanNodeGroupNodesFromDB cluster[%s] nodeGroup[%s] ListNode failed: %v",
			clusterID, nodeGroupID, err)
		return
	}
	for _, node := range nodes {
		if node == nil {
			continue
		}
		if node.InnerIP != "" {
			if delErr := model.DeleteClusterNodeByIP(ctx, clusterID, node.InnerIP); delErr != nil {
				blog.Warnf("cleanNodeGroupNodesFromDB cluster[%s] node[%s] delete failed: %v",
					clusterID, node.InnerIP, delErr)
			}
			continue
		}
		if node.NodeID != "" {
			if delErr := model.DeleteClusterNode(ctx, clusterID, node.NodeID); delErr != nil {
				blog.Warnf("cleanNodeGroupNodesFromDB cluster[%s] virtual node[%s] delete failed: %v",
					clusterID, node.NodeID, delErr)
			}
		}
	}
}
