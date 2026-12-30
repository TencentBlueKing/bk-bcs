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
	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/drivers"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	icommon "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/encrypt"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	zksCloudNodeGroupIDKey    = "CloudNodeGroupID"
	zksNodePoolTaskIDParamKey = "zksNodePoolTaskID"
	zksNodePoolPollTimeout    = 25 * time.Minute
	zksNodePoolPollInterval   = 10 * time.Second
)

// CreateZKSNodeGroupTask submits a ZKS CreateNodePool request and persists CloudNodeGroupID.
func CreateZKSNodeGroupTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CreateZKSNodeGroupTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	nodeGroupID := step.Params[cloudprovider.NodeGroupIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("start create Zenlayer ZKS node pool [%s]", nodeGroupID))

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID:   clusterID,
		CloudID:     cloudID,
		NodeGroupID: nodeGroupID,
	})
	if err != nil {
		blog.Errorf("CreateZKSNodeGroupTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	if state.Task.CommonParams == nil {
		state.Task.CommonParams = make(map[string]string)
	}

	group := basicInfo.NodeGroup
	if group.CloudNodeGroupID != "" {
		state.Task.CommonParams[zksCloudNodeGroupIDKey] = group.CloudNodeGroupID
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("ZKS node pool [%s] already created, skip duplicate submission", group.CloudNodeGroupID))
		return state.UpdateStepSucc(start, stepName)
	}

	plainPassword, err := decryptNodeGroupPassword(group)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			"decrypt node login password failed")
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cli, err := api.NewZKSClient(basicInfo.CmOption)
	if err != nil {
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	if err = resolveDefaultOfficialWorkerImage(cli, basicInfo.Cluster.SystemID, group); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("resolve ZKS official worker image failed [%s]", err))
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	initScriptBase64 := group.GetNodeTemplate().GetPreStartUserScript()
	if initScriptBase64 == "" {
		initScriptBase64 = group.GetNodeTemplate().GetUserScript()
	}

	req, err := api.BuildCreateNodePoolRequest(
		basicInfo.Cluster.SystemID, group, plainPassword, initScriptBase64, buildClientToken(taskID, nodeGroupID),
	)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("build create ZKS node pool request failed [%s]", err))
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	resp, err := cli.CreateNodePool(req)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("create ZKS node pool failed [%s]", err))
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cloudNodePoolID := utils.StringPtrToString(resp.NodePoolId)
	if cloudNodePoolID == "" {
		retErr := errors.New("zenlayer CreateNodePool returned empty nodePoolId")
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}
	cloudTaskID := utils.StringPtrToString(resp.TaskId)

	group.CloudNodeGroupID = cloudNodePoolID
	if group.AutoScaling != nil && group.AutoScaling.VpcID == "" && basicInfo.Cluster.VpcID != "" {
		group.AutoScaling.VpcID = basicInfo.Cluster.VpcID
	}
	if err = cloudprovider.GetStorageModel().UpdateNodeGroup(context.Background(), group); err != nil {
		retErr := fmt.Errorf("persist ZKS cloudNodeGroupID[%s] failed: %w", cloudNodePoolID, err)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	state.Task.CommonParams[zksCloudNodeGroupIDKey] = cloudNodePoolID
	state.Task.CommonParams[zksNodePoolTaskIDParamKey] = cloudTaskID

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("ZKS node pool submitted: nodePoolId=%s taskId=%s", cloudNodePoolID, cloudTaskID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CreateZKSNodeGroupTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

// CheckZKSNodeGroupStatusTask waits for the ZKS node pool to become ACTIVE and syncs any initial nodes to BCS DB.
func CheckZKSNodeGroupStatusTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CheckZKSNodeGroupStatusTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	nodeGroupID := step.Params[cloudprovider.NodeGroupIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	cloudTaskID := state.Task.CommonParams[zksNodePoolTaskIDParamKey]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID:   clusterID,
		CloudID:     cloudID,
		NodeGroupID: nodeGroupID,
	})
	if err != nil {
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	cloudNodePoolID := basicInfo.NodeGroup.CloudNodeGroupID
	if cloudNodePoolID == "" {
		cloudNodePoolID = state.Task.CommonParams[zksCloudNodeGroupIDKey]
	}
	if cloudNodePoolID == "" {
		retErr := errors.New("ZKS cloudNodeGroupID is empty")
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	cli, err := api.NewZKSClient(basicInfo.CmOption)
	if err != nil {
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
	if err = waitZKSNodePoolReady(ctx, cli, basicInfo.Cluster.SystemID, cloudNodePoolID, cloudTaskID); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("wait ZKS node pool[%s] active failed [%s]", cloudNodePoolID, err))
		_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	if basicInfo.NodeGroup.GetAutoScaling().GetDesiredSize() > 0 {
		items, listErr := cli.ListNodePoolNodes(basicInfo.Cluster.SystemID, cloudNodePoolID)
		if listErr != nil {
			retErr := fmt.Errorf("list ZKS node pool[%s] nodes failed: %w", cloudNodePoolID, listErr)
			_ = cloudprovider.UpdateNodeGroupStatus(nodeGroupID, icommon.StatusCreateNodeGroupFailed)
			_ = state.UpdateStepFailure(start, stepName, retErr)
			return retErr
		}
		nodeIPs, nodeIDs := syncZKSNodePoolNodesToDB(
			context.Background(), cloudprovider.GetStorageModel(), basicInfo.Cluster, basicInfo.NodeGroup, items, nil,
		)
		if len(nodeIPs) > 0 {
			state.Task.NodeIPList = nodeIPs
			state.Task.CommonParams[cloudprovider.NodeIPsKey.String()] = strings.Join(nodeIPs, ",")
			state.Task.CommonParams[cloudprovider.DynamicNodeIPListKey.String()] = strings.Join(nodeIPs, ",")
		}
		if len(nodeIDs) > 0 {
			state.Task.CommonParams[cloudprovider.NodeIDsKey.String()] = strings.Join(nodeIDs, ",")
		}
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("synced %d initial ZKS node(s) to BCS DB", len(nodeIPs)))
	}

	basicInfo.NodeGroup.Status = icommon.StatusRunning
	if err = cloudprovider.GetStorageModel().UpdateNodeGroup(context.Background(), basicInfo.NodeGroup); err != nil {
		blog.Warnf("CheckZKSNodeGroupStatusTask[%s] mark node group[%s] RUNNING failed: %v",
			taskID, nodeGroupID, err)
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("ZKS node pool [%s] is ACTIVE", cloudNodePoolID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CheckZKSNodeGroupStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

func resolveDefaultOfficialWorkerImage(cli *api.ZKSClient, clusterSystemID string, group *proto.NodeGroup) error {
	if group == nil {
		return errors.New("node group is nil")
	}
	imageSource := api.ResolveNodePoolImageSource(
		group.GetLaunchTemplate().GetImageInfo(), group.GetNodeTemplate().GetImage(),
	)
	imageID := api.ResolveNodePoolImageID(
		group.GetLaunchTemplate().GetImageInfo(), group.GetNodeTemplate().GetImage(), group.GetNodeOS(),
	)
	if imageID != "" || imageSource != api.ImageSourceOfficial {
		return nil
	}

	resp, err := cli.ListWorkerImages(clusterSystemID)
	if err != nil {
		return fmt.Errorf("list ZKS worker images for cluster[%s] failed: %w", clusterSystemID, err)
	}
	return applyDefaultOfficialWorkerImage(group, resp.Images)
}

func applyDefaultOfficialWorkerImage(group *proto.NodeGroup, images []*zks.WorkerImageInfo) error {
	var selected *zks.WorkerImageInfo
	for _, img := range images {
		if img != nil && api.ValidResourceID(utils.StringPtrToString(img.ImageId)) {
			selected = img
			break
		}
	}
	if selected == nil {
		return errors.New("no official ZKS worker images available for this cluster")
	}

	imgID := utils.StringPtrToString(selected.ImageId)
	imgName := utils.StringPtrToString(selected.ImageName)
	if imgName == "" {
		imgName = imgID
	}

	group.NodeOS = imgID
	if group.LaunchTemplate == nil {
		group.LaunchTemplate = &proto.LaunchConfiguration{}
	}
	group.LaunchTemplate.ImageInfo = &proto.ImageInfo{
		ImageID:   imgID,
		ImageName: imgName,
		ImageType: api.ImageSourceOfficial,
	}
	if group.NodeTemplate == nil {
		group.NodeTemplate = &proto.NodeTemplate{}
	}
	group.NodeTemplate.Image = &proto.ImageInfo{
		ImageID:   imgID,
		ImageName: imgName,
		ImageType: api.ImageSourceOfficial,
	}

	if minDisk := intPtrVal(selected.MinSystemDiskSize); minDisk > 0 && group.LaunchTemplate.SystemDisk != nil {
		if curSize, err := strconv.Atoi(strings.TrimSpace(group.LaunchTemplate.SystemDisk.GetDiskSize())); err != nil || curSize < minDisk {
			group.LaunchTemplate.SystemDisk.DiskSize = strconv.Itoa(minDisk)
		}
	}
	return nil
}

func decryptNodeGroupPassword(group *proto.NodeGroup) (string, error) {
	raw := group.GetLaunchTemplate().GetInitLoginPassword()
	if raw == "" {
		return "", nil
	}
	if raw == "<masked>" {
		return "", errors.New("node login password was masked before encryption")
	}
	plain, err := encrypt.Decrypt(nil, raw)
	if err != nil {
		return "", fmt.Errorf("decrypt node login password failed: %w", err)
	}
	return plain, nil
}

func waitZKSNodePoolReady(ctx context.Context, cli *api.ZKSClient, systemID, nodePoolID, cloudTaskID string) error {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)
	pollCtx, cancel := context.WithTimeout(ctx, zksNodePoolPollTimeout)
	defer cancel()

	var terminalErr error
	err := loop.LoopDoFunc(pollCtx, func() error {
		taskDone := cloudTaskID == ""
		taskStatus := ""
		if cloudTaskID != "" {
			detail, errTask := cli.GetClusterTaskDetail(cloudTaskID)
			if errTask != nil {
				blog.Warnf("waitZKSNodePoolReady[%s] GetClusterTaskDetail[%s] failed: %v",
					taskID, cloudTaskID, errTask)
			} else if detail.Task != nil {
				taskStatus = strings.ToUpper(utils.StringPtrToString(detail.Task.TaskStatus))
				switch taskStatus {
				case api.TaskStatusSuccess:
					taskDone = true
				case api.TaskStatusFailed, api.TaskStatusPartiallySucceeded:
					terminalErr = formatZKSTaskFailure(cloudTaskID, detail.Task)
					return loop.EndLoop
				}
			}
		}

		pool, errPool := cli.GetNodePool(systemID, nodePoolID)
		if errors.Is(errPool, api.ErrNodePoolNotFound) {
			terminalErr = fmt.Errorf("ZKS node pool[%s] not found during wait", nodePoolID)
			return loop.EndLoop
		}
		if errPool != nil {
			blog.Warnf("waitZKSNodePoolReady[%s] GetNodePool[%s] failed: %v", taskID, nodePoolID, errPool)
			return nil
		}

		status := strings.ToUpper(utils.StringPtrToString(pool.NodePoolStatus))
		blog.Infof("waitZKSNodePoolReady[%s] cluster[%s] nodePool[%s] taskStatus[%s] status[%s] ready[%d] failed[%d]",
			taskID, systemID, nodePoolID, taskStatus, status,
			intPtrVal(pool.ReadyNodeCount), intPtrVal(pool.FailedNodeCount))
		if status == api.NodePoolStatusFailed {
			terminalErr = fmt.Errorf("ZKS node pool[%s] entered FAILED status", nodePoolID)
			return loop.EndLoop
		}
		if taskDone && status == api.NodePoolStatusActive {
			return loop.EndLoop
		}
		return nil
	}, loop.LoopInterval(zksNodePoolPollInterval))
	if err != nil {
		return err
	}
	return terminalErr
}

// syncZKSNodePoolNodesToDB persists running ZKS node pool nodes into BCS storage.
// When excludeIDs is non-nil, nodes whose ID/instanceID/IP appear in excludeIDs are skipped.
func syncZKSNodePoolNodesToDB(ctx context.Context, model nodeStore,
	cls *proto.Cluster, group *proto.NodeGroup, items []*zks.NodeInfo,
	excludeIDs map[string]struct{}) ([]string, []string) {
	nodeIPs := make([]string, 0)
	nodeIDs := make([]string, 0)

	for _, item := range items {
		if item == nil || !strings.EqualFold(utils.StringPtrToString(item.NodeStatus), api.NodeStatusRunning) {
			continue
		}
		if isExcludedZKSNode(item, excludeIDs) {
			continue
		}
		node, ok := buildClusterNode(cls, item)
		if !ok {
			blog.Warnf("syncZKSNodePoolNodesToDB[%s] skip node[%s]: missing nodeID or innerIP",
				cls.ClusterID, utils.StringPtrToString(item.NodeName))
			continue
		}
		if group != nil {
			node.NodeGroupID = group.NodeGroupID
		}
		if node.InnerIP != "" {
			nodeIPs = append(nodeIPs, node.InnerIP)
		}
		if node.NodeID != "" {
			nodeIDs = append(nodeIDs, node.NodeID)
		}
		if node.InnerIP == "" || model == nil {
			continue
		}

		existing, err := model.GetNodeByIP(ctx, node.InnerIP)
		if err != nil && !errors.Is(err, drivers.ErrTableRecordNotFound) {
			blog.Errorf("syncZKSNodePoolNodesToDB[%s] GetNodeByIP[%s] failed: %v",
				cls.ClusterID, node.InnerIP, err)
			continue
		}
		if existing == nil {
			if err = model.CreateNode(ctx, node); err != nil {
				blog.Errorf("syncZKSNodePoolNodesToDB[%s] CreateNode[%s] failed: %v",
					cls.ClusterID, node.InnerIP, err)
			}
			continue
		}
		if err = model.UpdateNode(ctx, node); err != nil {
			blog.Errorf("syncZKSNodePoolNodesToDB[%s] UpdateNode[%s] failed: %v",
				cls.ClusterID, node.InnerIP, err)
		}
	}
	return nodeIPs, nodeIDs
}

func isExcludedZKSNode(item *zks.NodeInfo, exclude map[string]struct{}) bool {
	if len(exclude) == 0 || item == nil {
		return false
	}
	if id := utils.StringPtrToString(item.NodeId); id != "" {
		if _, ok := exclude[id]; ok {
			return true
		}
	}
	if id := utils.StringPtrToString(item.InstanceId); id != "" {
		if _, ok := exclude[id]; ok {
			return true
		}
	}
	for _, ip := range item.IpAddresses {
		if _, ok := exclude[ip]; ok {
			return true
		}
	}
	return false
}

func intPtrVal(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}
