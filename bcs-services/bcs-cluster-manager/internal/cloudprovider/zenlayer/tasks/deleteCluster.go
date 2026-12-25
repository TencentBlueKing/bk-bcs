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

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	providerutils "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/utils"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	icommon "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	deleteClusterPollTimeout  = 20 * time.Minute
	deleteClusterPollInterval = 10 * time.Second
)

// DeleteZKSClusterTask deletes a managed ZKS cluster on Zenlayer and waits until deletion completes.
func DeleteZKSClusterTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("DeleteZKSClusterTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("DeleteZKSClusterTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start delete Zenlayer ZKS cluster")

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("DeleteZKSClusterTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	if basicInfo.Cluster.SystemID == "" {
		blog.Infof("DeleteZKSClusterTask[%s]: skip cloud deletion because SystemID is empty", taskID)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			"skip ZKS cloud deletion because cloud cluster ID is empty")
		return state.UpdateStepSucc(start, stepName)
	}

	ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
	if err = deleteZKSCluster(ctx, basicInfo); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("delete ZKS cluster failed [%s]", err))
		blog.Errorf("DeleteZKSClusterTask[%s]: deleteZKSCluster failed: %v", taskID, err)
		retErr := fmt.Errorf("deleteZKSCluster failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		_ = cloudprovider.UpdateClusterErrMessage(clusterID, fmt.Sprintf("delete cluster[%s] failed: %v",
			clusterID, err.Error()))
		return retErr
	}

	_ = cloudprovider.UpdateClusterSystemID(clusterID, "")
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("Zenlayer ZKS cluster [%s] deleted", basicInfo.Cluster.SystemID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("DeleteZKSClusterTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

func deleteZKSCluster(ctx context.Context, data *cloudprovider.CloudDependBasicInfo) error {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)
	systemID := data.Cluster.SystemID

	cli, err := api.NewZKSClient(data.CmOption)
	if err != nil {
		return err
	}

	cloudTaskID, err := cli.DeleteCluster(systemID)
	if errors.Is(err, api.ErrClusterNotFound) {
		blog.Infof("deleteZKSCluster[%s] cluster[%s] already not found on Zenlayer, skip", taskID, systemID)
		return nil
	}
	if err != nil {
		return err
	}

	pollCtx, cancel := context.WithTimeout(ctx, deleteClusterPollTimeout)
	defer cancel()

	var terminalErr error
	err = loop.LoopDoFunc(pollCtx, func() error {
		if cloudTaskID != "" {
			taskDetail, errTask := cli.GetClusterTaskDetail(cloudTaskID)
			if errTask != nil {
				blog.Warnf("deleteZKSCluster[%s] GetClusterTaskDetail[%s] failed: %v",
					taskID, cloudTaskID, errTask)
			} else if taskDetail.Task != nil {
				status := strings.ToUpper(utils.StringPtrToString(taskDetail.Task.TaskStatus))
				switch status {
				case api.TaskStatusSuccess:
					return loop.EndLoop
				case api.TaskStatusFailed, api.TaskStatusPartiallySucceeded:
					terminalErr = formatZKSTaskFailure(cloudTaskID, taskDetail.Task)
					return loop.EndLoop
				}
			}
		}

		info, errDetail := cli.GetClusterDetail(systemID)
		if errors.Is(errDetail, api.ErrClusterNotFound) {
			return loop.EndLoop
		}
		if errDetail != nil {
			blog.Warnf("deleteZKSCluster[%s] GetClusterDetail[%s] failed: %v", taskID, systemID, errDetail)
			return nil
		}

		status := strings.ToUpper(utils.StringPtrToString(info.ClusterStatus))
		blog.Infof("deleteZKSCluster[%s] cluster[%s] cloudID[%s] status[%s]",
			taskID, data.Cluster.ClusterID, systemID, status)
		if status == api.ClusterStatusDeleted || status == api.ClusterStatusRecycle {
			return loop.EndLoop
		}
		return nil
	}, loop.LoopInterval(deleteClusterPollInterval))
	if err != nil {
		return err
	}
	return terminalErr
}

// CleanClusterDBInfoTask cleans cluster nodes, node groups, and cluster DB records after cloud deletion.
func CleanClusterDBInfoTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CleanClusterDBInfoTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("CleanClusterDBInfoTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cluster, err := cloudprovider.GetStorageModel().GetCluster(context.Background(), clusterID)
	if err != nil {
		blog.Errorf("CleanClusterDBInfoTask[%s]: get cluster for %s failed: %v", taskID, clusterID, err)
		retErr := fmt.Errorf("get cluster information failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	if err = cloudprovider.GetStorageModel().DeleteNodesByClusterID(context.Background(), cluster.ClusterID); err != nil {
		blog.Errorf("CleanClusterDBInfoTask[%s]: delete nodes for %s failed: %v", taskID, clusterID, err)
		retErr := fmt.Errorf("delete nodes for %s failed, %s", clusterID, err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}
	blog.Infof("CleanClusterDBInfoTask[%s]: delete nodes for cluster[%s] in DB successful", taskID, clusterID)

	if err = cloudprovider.GetStorageModel().DeleteNodeGroupByClusterID(
		context.Background(), cluster.ClusterID); err != nil {
		blog.Errorf("CleanClusterDBInfoTask[%s]: delete nodeGroups for %s failed: %v", taskID, clusterID, err)
		retErr := fmt.Errorf("delete nodeGroups for %s failed, %s", clusterID, err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}
	blog.Infof("CleanClusterDBInfoTask[%s]: delete nodeGroups for cluster[%s] in DB successful", taskID, clusterID)

	cluster.Status = icommon.StatusDeleting
	if err = cloudprovider.GetStorageModel().UpdateCluster(context.Background(), cluster); err != nil {
		blog.Errorf("CleanClusterDBInfoTask[%s]: update cluster for %s failed: %v", taskID, clusterID, err)
		retErr := fmt.Errorf("update cluster for %s failed, %s", clusterID, err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}
	blog.Infof("CleanClusterDBInfoTask[%s]: update cluster[%s] in DB successful", taskID, clusterID)

	providerutils.SyncDeletePassCCCluster(taskID, cluster)
	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CleanClusterDBInfoTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}
