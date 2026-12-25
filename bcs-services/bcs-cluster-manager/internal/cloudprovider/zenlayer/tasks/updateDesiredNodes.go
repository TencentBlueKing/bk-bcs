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
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	icommon "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const zksScaleExistingNodesKey = "zksScaleExistingNodes"

// ScaleZKSNodeGroupTask triggers incremental scale-out via ZKS ScaleNodePool.
func ScaleZKSNodeGroupTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("ScaleZKSNodeGroupTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	nodeGroupID := step.Params[cloudprovider.NodeGroupIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	scaleNum, _ := strconv.Atoi(step.Params[cloudprovider.ScalingNodesNumKey.String()])
	manual := state.Task.CommonParams[cloudprovider.ManualKey.String()]

	if clusterID == "" || nodeGroupID == "" || cloudID == "" || scaleNum <= 0 {
		retErr := errors.New("zenlayer scale node group parameters are invalid")
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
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
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	cloudNodePoolID := basicInfo.NodeGroup.CloudNodeGroupID
	if cloudNodePoolID == "" {
		retErr := errors.New("ZKS cloudNodeGroupID is empty")
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	cli, err := api.NewZKSClient(basicInfo.CmOption)
	if err != nil {
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	if state.Task.CommonParams == nil {
		state.Task.CommonParams = make(map[string]string)
	}

	// Snapshot existing nodes so the check step can identify newly added nodes.
	if _, recorded := state.Task.CommonParams[zksScaleExistingNodesKey]; !recorded {
		existingNodes, listErr := cli.ListNodePoolNodes(basicInfo.Cluster.SystemID, cloudNodePoolID)
		if listErr != nil {
			blog.Warnf("ScaleZKSNodeGroupTask[%s] snapshot existing nodes failed: %v", taskID, listErr)
		} else {
			state.Task.CommonParams[zksScaleExistingNodesKey] = encodeExistingZKSNodeKeys(existingNodes)
		}
	}

	cloudTaskID, err := cli.ScaleNodePool(cloudNodePoolID, scaleNum, buildClientToken(taskID, nodeGroupID))
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("scale ZKS node pool[%s] by +%d failed [%s]", cloudNodePoolID, scaleNum, err))
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	if cloudTaskID != "" {
		state.Task.CommonParams[zksTaskIDParamKey] = cloudTaskID
	}
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("submitted ZKS ScaleNodePool[%s] +%d, taskId=%s", cloudNodePoolID, scaleNum, cloudTaskID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("ScaleZKSNodeGroupTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

// CheckZKSScaleNodesTask waits for ZKS scale-out completion and syncs newly provisioned nodes into BCS DB.
func CheckZKSScaleNodesTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CheckZKSScaleNodesTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	nodeGroupID := step.Params[cloudprovider.NodeGroupIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	scaleNum, _ := strconv.Atoi(step.Params[cloudprovider.ScalingNodesNumKey.String()])
	manual := state.Task.CommonParams[cloudprovider.ManualKey.String()]
	cloudTaskID := state.Task.CommonParams[zksTaskIDParamKey]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID:   clusterID,
		CloudID:     cloudID,
		NodeGroupID: nodeGroupID,
	})
	if err != nil {
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	cloudNodePoolID := basicInfo.NodeGroup.CloudNodeGroupID
	cli, err := api.NewZKSClient(basicInfo.CmOption)
	if err != nil {
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
	if err = waitZKSNodePoolReady(ctx, cli, basicInfo.Cluster.SystemID, cloudNodePoolID, cloudTaskID); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("wait ZKS scale-out[%s] failed [%s]", cloudNodePoolID, err))
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	items, err := cli.ListNodePoolNodes(basicInfo.Cluster.SystemID, cloudNodePoolID)
	if err != nil {
		handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual, scaleNum)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	exclude := decodeExistingZKSNodeKeys(state.Task.CommonParams[zksScaleExistingNodesKey])
	nodeIPs, nodeIDs := syncZKSNodePoolNodesToDB(
		context.Background(), cloudprovider.GetStorageModel(), basicInfo.Cluster, basicInfo.NodeGroup, items, exclude,
	)
	if len(nodeIPs) > 0 {
		state.Task.NodeIPList = nodeIPs
		state.Task.CommonParams[cloudprovider.NodeIPsKey.String()] = strings.Join(nodeIPs, ",")
		state.Task.CommonParams[cloudprovider.DynamicNodeIPListKey.String()] = strings.Join(nodeIPs, ",")
	}
	if len(nodeIDs) > 0 {
		state.Task.CommonParams[cloudprovider.NodeIDsKey.String()] = strings.Join(nodeIDs, ",")
	}

	if manual == icommon.True {
		_ = cloudprovider.DeleteVirtualNodes(clusterID, nodeGroupID, taskID)
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("ZKS scale-out completed, synced %d new node(s) to BCS DB", len(nodeIPs)))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CheckZKSScaleNodesTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

func handleZKSScaleFailure(clusterID, nodeGroupID, taskID, manual string, scaleNum int) {
	if manual == icommon.True {
		_ = cloudprovider.UpdateVirtualNodeStatus(clusterID, nodeGroupID, taskID)
		return
	}
	if nodeGroupID != "" && scaleNum > 0 {
		_ = cloudprovider.UpdateNodeGroupDesiredSize(nodeGroupID, scaleNum, true)
	}
}

func encodeExistingZKSNodeKeys(items []*zks.NodeInfo) string {
	keys := make([]string, 0, len(items)*2)
	for _, item := range items {
		if item == nil {
			continue
		}
		if id := utils.StringPtrToString(item.NodeId); id != "" {
			keys = append(keys, id)
		}
		if id := utils.StringPtrToString(item.InstanceId); id != "" {
			keys = append(keys, id)
		}
		for _, ip := range item.IpAddresses {
			if ip != "" {
				keys = append(keys, ip)
			}
		}
	}
	return strings.Join(keys, ",")
}

func decodeExistingZKSNodeKeys(raw string) map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}
