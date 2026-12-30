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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	tcommon "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/qcloud/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/qcloud/business"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// masterUpgradeTimeout master control plane upgrade timeout threshold
const masterUpgradeTimeout = 30 * time.Minute

// UpgradeClusterTask upgrade cluster control plane (master components)
func UpgradeClusterTask(taskID string, stepName string) error {
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start upgrade cluster control plane")
	start := time.Now()

	// get task information and validate
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	// previous step successful when retry task
	if step == nil {
		blog.Infof("UpgradeClusterTask[%s]: current step[%s] successful and skip", taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("current step[%s] successful and skip", stepName))
		return nil
	}

	// extract valid info
	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	targetVersion := step.Params[cloudprovider.TargetVersionKey.String()]
	extraArgs := buildClusterExtraArgs(step.Params[cloudprovider.ExtraArgsKey.String()])

	dependInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("UpgradeClusterTask[%s]: GetClusterDependBasicInfo in task %s step %s failed, %s",
			taskID, taskID, stepName, err.Error())
		retErr := fmt.Errorf("get cloud/cluster information failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	blog.Infof("UpgradeClusterTask[%s] cluster[%s] targetVersion[%s]", taskID, clusterID, targetVersion)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("cluster[%s] targetVersion[%s]", clusterID, targetVersion))

	// upgrade cluster master components to target version
	if err = business.UpgradeClusterVersion(dependInfo.CmOption, dependInfo.Cluster.SystemID,
		targetVersion, extraArgs, false); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("upgrade cluster[%s] to version[%s] failed [%s]", clusterID, targetVersion, err))
		blog.Errorf("UpgradeClusterTask[%s]: call UpgradeClusterVersion[%s] api in task %s step %s failed, %s",
			taskID, clusterID, taskID, stepName, err.Error())
		retErr := fmt.Errorf("call UpgradeClusterVersion[%s] api err, %s", clusterID, err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	blog.Infof("UpgradeClusterTask[%s]: call UpgradeClusterVersion successful", taskID)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("cluster[%s] call UpgradeClusterVersion successful", clusterID))

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("upgrade cluster[%s] to version[%s] successful", clusterID, targetVersion))

	// update step
	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("UpgradeClusterTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] update step[%s] to storage fatal", clusterID, stepName))
		return err
	}
	return nil
}

// CheckUpgradeClusterStatusTask check cluster control plane upgrade status
func CheckUpgradeClusterStatusTask(taskID string, stepName string) error {
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start check cluster control plane upgrade status")
	start := time.Now()

	// get task and task current step
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	// previous step successful when retry task
	if step == nil {
		blog.Infof("CheckUpgradeClusterStatusTask[%s]: current step[%s] successful and skip", taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("current step[%s] successful and skip", stepName))
		return nil
	}

	// extract valid info
	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	targetVersion := step.Params[cloudprovider.TargetVersionKey.String()]

	dependInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("CheckUpgradeClusterStatusTask[%s] GetClusterDependBasicInfo in task %s step %s failed, %s",
			taskID, taskID, stepName, err.Error())
		retErr := fmt.Errorf("get cloud/project information failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	// query current cluster version
	tkeCli, err := api.NewTkeClient(dependInfo.CmOption)
	if err != nil {
		blog.Errorf("CheckUpgradeClusterStatusTask[%s] NewTkeClient failed, %s", taskID, err.Error())
		retErr := fmt.Errorf("init tke client failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	// loop check cluster control plane upgrade status until terminal state (Running & version
	// reached, or Abnormal), same pattern as UpgradeNodeAndCheckStatusTask (add node check)
	var (
		currentVersion string
		clusterStatus  string
		abnormal       = false
	)
	timeCtx, cancel := context.WithTimeout(context.Background(), masterUpgradeTimeout)
	defer cancel()
	loopErr := loop.LoopDoFunc(timeCtx, func() error {
		cluster, errLocal := tkeCli.GetTKECluster(dependInfo.Cluster.SystemID)
		if errLocal != nil {
			blog.Errorf("CheckUpgradeClusterStatusTask[%s] GetTKECluster failed, %s", taskID, errLocal.Error())
			return nil
		}
		currentVersion = utils.StringPtrToString(cluster.ClusterVersion)
		clusterStatus = utils.StringPtrToString(cluster.ClusterStatus)
		blog.Infof("CheckUpgradeClusterStatusTask[%s] cluster[%s] status[%s] currentVersion[%s] targetVersion[%s]",
			taskID, clusterID, clusterStatus, currentVersion, targetVersion)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] status[%s] currentVersion[%s] targetVersion[%s]",
				clusterID, clusterStatus, currentVersion, targetVersion))

		if clusterStatus == "Abnormal" {
			abnormal = true
			return loop.EndLoop
		}

		// upgrade success: status back to Running and cluster version reached target version
		if clusterStatus == "Running" && currentVersion == targetVersion {
			return loop.EndLoop
		}

		// still upgrading or other intermediate status
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] status[%s] currentVersion[%s] not yet targetVersion[%s], waiting",
				clusterID, clusterStatus, currentVersion, targetVersion))
		blog.Infof("CheckUpgradeClusterStatusTask[%s] cluster[%s] upgrading, status[%s] version[%s], waiting",
			taskID, clusterID, clusterStatus, currentVersion)
		return nil
	}, loop.LoopInterval(20*time.Second))

	// abnormal or other fatal query error
	if loopErr != nil && !errors.Is(loopErr, context.DeadlineExceeded) {
		blog.Errorf("CheckUpgradeClusterStatusTask[%s] loop failed, %s", taskID, loopErr.Error())
		retErr := fmt.Errorf("CheckUpgradeClusterStatusTask failed, %s", loopErr.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	if abnormal {
		if uErr := updateClusterUpgradeStatus(clusterID, common.StatusUpgradeFailed); uErr != nil {
			blog.Errorf("CheckUpgradeClusterStatusTask[%s] update cluster[%s] status to UpgradeFailed failed: %v",
				taskID, clusterID, uErr)
		}
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] status[%s], upgrade abnormal", clusterID, clusterStatus))
		blog.Errorf("CheckUpgradeClusterStatusTask[%s] cluster[%s] status[%s], upgrade abnormal",
			taskID, clusterID, clusterStatus)
		retErr := fmt.Errorf("cluster[%s] upgrade abnormal, status[%s]", clusterID, clusterStatus)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	// loop ended (timeout) but not yet upgraded: return error to let task retry
	if errors.Is(loopErr, context.DeadlineExceeded) {
		if uErr := updateClusterUpgradeStatus(clusterID, common.StatusUpgradeFailed); uErr != nil {
			blog.Errorf("CheckUpgradeClusterStatusTask[%s] update cluster[%s] status to UpgradeFailed failed: %v",
				taskID, clusterID, uErr)
		}
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] master upgrade timeout[%s], status[%s] currentVersion[%s] "+
				"not yet targetVersion[%s]",
				clusterID, masterUpgradeTimeout.String(), clusterStatus, currentVersion, targetVersion))
		blog.Errorf("CheckUpgradeClusterStatusTask[%s] cluster[%s] master upgrade timeout[%s], "+
			"status[%s] currentVersion[%s] not yet targetVersion[%s]",
			taskID, clusterID, masterUpgradeTimeout.String(), clusterStatus, currentVersion, targetVersion)
		retErr := fmt.Errorf("cluster[%s] master upgrade timeout[%s], status[%s] version[%s] "+
			"not yet upgraded to [%s]",
			clusterID, masterUpgradeTimeout.String(), clusterStatus, currentVersion, targetVersion)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	// upgrade success: version reached target version and status back to Running
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("check cluster[%s] upgrade to version[%s] successful", clusterID, targetVersion))

	// 集群状态更新（置 Running）下沉到独立 step UpdateUpgradeClusterStatusTask，
	// 该 step 置于标准运维之后执行，确保其他所有步骤成功后统一更新集群状态
	// （abnormal/timeout 等失败路径仍在本步骤直接置 UpgradeFailed 并标红失败，集群无“部分成功”概念）

	// update step
	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CheckUpgradeClusterStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] update step[%s] to storage fatal", clusterID, stepName))
		return err
	}
	return nil
}

// UpdateUpgradeClusterStatusTask 集群控制面升级检查（CheckUpgradeClusterStatusTask）通过后，
// 统一更新集群状态。该 step 置于标准运维之后执行，确保其他所有步骤成功后再更新集群状态。
func UpdateUpgradeClusterStatusTask(taskID string, stepName string) error {
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start update upgrade cluster status")
	start := time.Now()

	// get task and task current step
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	// previous step successful when retry task
	if step == nil {
		blog.Infof("UpdateUpgradeClusterStatusTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	// extract valid info
	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	_ = step.Params[cloudprovider.CloudIDKey.String()]

	// 集群控制面升级成功，状态恢复 Running
	if uErr := updateClusterUpgradeStatus(clusterID, common.StatusRunning); uErr != nil {
		blog.Errorf("UpdateUpgradeClusterStatusTask[%s] update cluster[%s] status to Running failed: %v",
			taskID, clusterID, uErr)
	}

	blog.Infof("UpdateUpgradeClusterStatusTask[%s] cluster[%s] upgrade status to Running successful",
		taskID, clusterID)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("update cluster[%s] upgrade status to Running successful", clusterID))

	// update step
	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("UpdateUpgradeClusterStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] update step[%s] to storage fatal", clusterID, stepName))
		return err
	}
	return nil
}

// updateClusterUpgradeStatus 升级完成后覆盖集群状态
func updateClusterUpgradeStatus(clusterID, status string) error {
	if clusterID == "" {
		return nil
	}

	cluster, err := cloudprovider.GetStorageModel().GetCluster(context.Background(), clusterID)
	if err != nil {
		blog.Errorf("updateClusterUpgradeStatus[%s] GetCluster failed: %v", clusterID, err)
		return err
	}

	cluster.Status = status
	if err = cloudprovider.GetStorageModel().UpdateCluster(context.Background(), cluster); err != nil {
		blog.Errorf("updateClusterUpgradeStatus[%s] update cluster status[%s] failed: %v",
			clusterID, status, err)
		return err
	}

	blog.Infof("updateClusterUpgradeStatus cluster[%s] interfaceStatus[%s] -> status[%s] successful",
		clusterID, status, status)
	return nil
}

// buildClusterExtraArgs 将 step params 中存储的 extraArgs(json string) 转换为 TKE 集群控制面自定义参数
func buildClusterExtraArgs(extraArgsStr string) *api.ClusterExtraArgs {
	if extraArgsStr == "" {
		return nil
	}
	argsMap := make(map[string]string)
	if err := json.Unmarshal([]byte(extraArgsStr), &argsMap); err != nil || len(argsMap) == 0 {
		blog.Warnf("buildClusterExtraArgs failed to parse extraArgs[%s], err: %v", extraArgsStr, err)
		return nil
	}

	splitToPtrs := func(val string) []*string {
		if val == "" {
			return nil
		}
		paras := utils.FilterEmptyString(strings.Split(val, ";"))
		if len(paras) == 0 {
			return nil
		}
		return tcommon.StringPtrs(paras)
	}

	extraArgs := &api.ClusterExtraArgs{
		KubeAPIServer:         splitToPtrs(argsMap[common.KubeAPIServer]),
		KubeControllerManager: splitToPtrs(argsMap[common.KubeController]),
		KubeScheduler:         splitToPtrs(argsMap[common.KubeScheduler]),
	}
	if extraArgs.KubeAPIServer == nil && extraArgs.KubeControllerManager == nil &&
		extraArgs.KubeScheduler == nil {
		return nil
	}
	return extraArgs
}
