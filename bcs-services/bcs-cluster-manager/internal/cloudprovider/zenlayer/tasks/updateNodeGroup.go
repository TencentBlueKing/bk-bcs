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
	"fmt"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
)

// UpdateZKSNodeGroupTask applies modifiable attribute changes to an existing ZKS node pool.
func UpdateZKSNodeGroupTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("UpdateZKSNodeGroupTask[%s]: current step[%s] successful and skip", taskID, stepName)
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

	group := basicInfo.NodeGroup
	if basicInfo.Cluster.SystemID == "" || group == nil || group.CloudNodeGroupID == "" {
		blog.Infof("UpdateZKSNodeGroupTask[%s]: skip because cluster or cloud node pool ID is empty", taskID)
		return state.UpdateStepSucc(start, stepName)
	}

	req, err := api.BuildModifyNodePoolAttributeRequest(group)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("build ZKS ModifyNodePoolAttribute request failed [%s]", err))
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cli, err := api.NewZKSClient(basicInfo.CmOption)
	if err != nil {
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("updating ZKS node pool [%s]", group.CloudNodeGroupID))

	if err = cli.ModifyNodePoolAttribute(req); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("modify ZKS node pool[%s] failed [%s]", group.CloudNodeGroupID, err))
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("ZKS node pool [%s] attributes updated", group.CloudNodeGroupID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("UpdateZKSNodeGroupTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}
