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
	"slices"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	cleanNodesPollTimeout  = 15 * time.Minute
	cleanNodesPollInterval = 10 * time.Second
)

// CleanZKSNodeGroupNodesTask removes specified worker nodes from a ZKS node pool and releases instances.
func CleanZKSNodeGroupNodesTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CleanZKSNodeGroupNodesTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	nodeGroupID := step.Params[cloudprovider.NodeGroupIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	nodeIDs := splitNonEmptyCSV(step.Params[cloudprovider.NodeIDsKey.String()])
	if len(nodeIDs) == 0 {
		nodeIDs = splitNonEmptyCSV(state.Task.CommonParams[cloudprovider.NodeIDsKey.String()])
	}
	nodeIPs := splitNonEmptyCSV(step.Params[cloudprovider.NodeIPsKey.String()])
	if len(nodeIPs) == 0 {
		nodeIPs = splitNonEmptyCSV(state.Task.CommonParams[cloudprovider.NodeIPsKey.String()])
	}

	if clusterID == "" || nodeGroupID == "" || cloudID == "" || (len(nodeIDs) == 0 && len(nodeIPs) == 0) {
		retErr := errors.New("zenlayer clean node group nodes parameters are required")
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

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
	if systemID == "" || cloudNodePoolID == "" {
		blog.Infof("CleanZKSNodeGroupNodesTask[%s]: cluster or cloud node pool ID is empty, skip", taskID)
		return state.UpdateStepSucc(start, stepName)
	}

	cli, err := api.NewZKSClient(basicInfo.CmOption)
	if err != nil {
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cloudNodes, err := cli.ListNodePoolNodes(systemID, cloudNodePoolID)
	if err != nil {
		if errors.Is(err, api.ErrClusterNotFound) || errors.Is(err, api.ErrNodePoolNotFound) {
			cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
				"ZKS cluster or node pool already gone, skip node removal")
			return state.UpdateStepSucc(start, stepName)
		}
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	targetZKSNodeIDs := resolveZKSNodeIDsForRemoval(cloudNodes, nodeIDs, nodeIPs)
	if len(targetZKSNodeIDs) == 0 {
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			"requested nodes are already absent from ZKS node pool, skip removal")
		return state.UpdateStepSucc(start, stepName)
	}

	cloudTaskIDs, err := cli.RemoveNodePoolNodes(
		systemID, cloudNodePoolID, targetZKSNodeIDs, true, buildClientToken(taskID, nodeGroupID),
	)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("remove ZKS node pool[%s] nodes failed [%s]", cloudNodePoolID, err))
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
	if err = waitZKSTasksCompletion(ctx, cli, cloudTaskIDs, cleanNodesPollTimeout); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("wait ZKS remove nodes task failed [%s]", err))
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("removed %d node(s) from ZKS node pool [%s]", len(targetZKSNodeIDs), cloudNodePoolID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CleanZKSNodeGroupNodesTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

// resolveZKSNodeIDsForRemoval maps BCS node IDs / inner IPs to ZKS nodeId values eligible for RemoveNodePoolNodes.
func resolveZKSNodeIDsForRemoval(cloudNodes []*zks.NodeInfo, bcsNodeIDs, bcsNodeIPs []string) []string {
	idSet := make(map[string]struct{}, len(bcsNodeIDs))
	for _, id := range bcsNodeIDs {
		idSet[id] = struct{}{}
	}
	ipSet := make(map[string]struct{}, len(bcsNodeIPs))
	for _, ip := range bcsNodeIPs {
		ipSet[ip] = struct{}{}
	}

	result := make([]string, 0, len(bcsNodeIDs))
	for _, item := range cloudNodes {
		if item == nil {
			continue
		}
		zksNodeID := utils.StringPtrToString(item.NodeId)
		if zksNodeID == "" {
			continue
		}
		// Only RUNNING / FAILED nodes can be removed via RemoveNodePoolNodes.
		status := strings.ToUpper(utils.StringPtrToString(item.NodeStatus))
		if status != api.NodeStatusRunning && status != "FAILED" {
			continue
		}
		matched := false
		if _, ok := idSet[zksNodeID]; ok {
			matched = true
		}
		if !matched {
			if instID := utils.StringPtrToString(item.InstanceId); instID != "" {
				if _, ok := idSet[instID]; ok {
					matched = true
				}
			}
		}
		if !matched {
			for _, ip := range item.IpAddresses {
				if _, ok := ipSet[ip]; ok {
					matched = true
					break
				}
			}
		}
		if matched && !slices.Contains(result, zksNodeID) {
			result = append(result, zksNodeID)
		}
	}
	return result
}

func waitZKSTasksCompletion(ctx context.Context, cli *api.ZKSClient, cloudTaskIDs []string, timeout time.Duration) error {
	pending := make([]string, 0, len(cloudTaskIDs))
	for _, id := range cloudTaskIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" && !slices.Contains(pending, trimmed) {
			pending = append(pending, trimmed)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	taskID := cloudprovider.GetTaskIDFromContext(ctx)
	pollCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	done := make(map[string]struct{}, len(pending))
	var terminalErr error
	err := loop.LoopDoFunc(pollCtx, func() error {
		for _, id := range pending {
			if _, ok := done[id]; ok {
				continue
			}
			detail, errTask := cli.GetClusterTaskDetail(id)
			if errTask != nil {
				blog.Warnf("waitZKSTasksCompletion[%s] GetClusterTaskDetail[%s] failed: %v", taskID, id, errTask)
				continue
			}
			if detail.Task == nil {
				continue
			}
			taskStatus := strings.ToUpper(utils.StringPtrToString(detail.Task.TaskStatus))
			blog.Infof("waitZKSTasksCompletion[%s] cloudTask[%s] status[%s]", taskID, id, taskStatus)
			switch taskStatus {
			case api.TaskStatusSuccess:
				done[id] = struct{}{}
			case api.TaskStatusFailed, api.TaskStatusPartiallySucceeded:
				terminalErr = formatZKSTaskFailure(id, detail.Task)
				return loop.EndLoop
			}
		}
		if len(done) == len(pending) {
			return loop.EndLoop
		}
		return nil
	}, loop.LoopInterval(cleanNodesPollInterval))
	if err != nil {
		return err
	}
	return terminalErr
}

func splitNonEmptyCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
