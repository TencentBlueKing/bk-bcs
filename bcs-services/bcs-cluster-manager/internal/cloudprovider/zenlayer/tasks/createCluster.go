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
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	zksTaskIDParamKey = "zksTaskID"

	createClusterPollTimeout  = 30 * time.Minute
	createClusterPollInterval = 10 * time.Second
)

// CreateZKSClusterTask submits a cluster creation request to Zenlayer ZKS and persists the cloud cluster ID.
func CreateZKSClusterTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CreateZKSClusterTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("CreateZKSClusterTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start create Zenlayer ZKS cluster")

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("CreateZKSClusterTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	if state.Task.CommonParams == nil {
		state.Task.CommonParams = make(map[string]string)
	}

	// Skip re-submitting if a previous attempt already persisted the cloud cluster ID.
	if basicInfo.Cluster.SystemID != "" {
		state.Task.CommonParams[cloudprovider.CloudSystemID.String()] = basicInfo.Cluster.SystemID
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("ZKS cluster [%s] already created, skip duplicate submission", basicInfo.Cluster.SystemID))
		return state.UpdateStepSucc(start, stepName)
	}

	clientToken := buildClientToken(taskID, clusterID)
	cloudClusterID, cloudTaskID, err := createZKSCluster(basicInfo, clientToken)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("create ZKS cluster failed [%s]", err))
		blog.Errorf("CreateZKSClusterTask[%s]: createZKSCluster failed: %v", taskID, err)
		retErr := fmt.Errorf("createZKSCluster failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		_ = cloudprovider.UpdateClusterErrMessage(clusterID, fmt.Sprintf("submit createCluster[%s] failed: %v",
			clusterID, err.Error()))
		return retErr
	}

	state.Task.CommonParams[cloudprovider.CloudSystemID.String()] = cloudClusterID
	if cloudTaskID != "" {
		state.Task.CommonParams[zksTaskIDParamKey] = cloudTaskID
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("create ZKS cluster submitted, cloudClusterID=%s taskID=%s", cloudClusterID, cloudTaskID))

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CreateZKSClusterTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

// CheckZKSClusterStatusTask polls the ZKS creation task and cluster detail until the cluster is RUNNING.
func CheckZKSClusterStatusTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("CheckZKSClusterStatusTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("CheckZKSClusterStatusTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start polling Zenlayer ZKS cluster status")

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	cloudTaskID := state.Task.CommonParams[zksTaskIDParamKey]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("CheckZKSClusterStatusTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
	if err = checkZKSClusterStatus(ctx, basicInfo, cloudTaskID); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("check ZKS cluster status failed [%s]", err))
		blog.Errorf("CheckZKSClusterStatusTask[%s]: checkZKSClusterStatus failed: %v", taskID, err)
		retErr := fmt.Errorf("checkZKSClusterStatus failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		_ = cloudprovider.UpdateClusterErrMessage(clusterID, fmt.Sprintf("create cluster[%s] failed: %v",
			clusterID, err.Error()))
		return retErr
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"Zenlayer ZKS cluster is RUNNING")

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("CheckZKSClusterStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

// RegisterZKSClusterKubeConfigTask fetches the long-term kubeconfig for a newly created ZKS cluster.
func RegisterZKSClusterKubeConfigTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("RegisterZKSClusterKubeConfigTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("RegisterZKSClusterKubeConfigTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start register created ZKS cluster kubeconfig connection")

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("RegisterZKSClusterKubeConfigTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	isExtranet := basicInfo.Cluster.GetClusterAdvanceSettings().GetClusterConnectSetting().GetIsExtranet()
	if err = importClusterCredentialWithMode(basicInfo, isExtranet); err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("register created ZKS cluster credential failed [%s]", err))
		blog.Errorf("RegisterZKSClusterKubeConfigTask[%s]: importClusterCredentialWithMode failed: %v", taskID, err)
		retErr := fmt.Errorf("register ZKS cluster credential failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		_ = cloudprovider.UpdateClusterErrMessage(clusterID, fmt.Sprintf("register cluster[%s] credential failed: %v",
			clusterID, err.Error()))
		return retErr
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"register created ZKS cluster kubeconfig connection successful")

	if err = state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("RegisterZKSClusterKubeConfigTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

func createZKSCluster(data *cloudprovider.CloudDependBasicInfo, clientToken string) (string, string, error) {
	cli, err := api.NewZKSClient(data.CmOption)
	if err != nil {
		return "", "", err
	}

	req, err := api.BuildCreateClusterRequest(data.Cluster, clientToken, false)
	if err != nil {
		return "", "", err
	}

	resp, err := cli.CreateCluster(req)
	if err != nil {
		return "", "", err
	}

	cloudClusterID := utils.StringPtrToString(resp.ClusterId)
	if !api.ValidResourceID(cloudClusterID) {
		return "", "", fmt.Errorf("ZKS CreateCluster returned invalid clusterId %q", cloudClusterID)
	}
	cloudTaskID := utils.StringPtrToString(resp.TaskId)

	data.Cluster.SystemID = cloudClusterID
	if err = cloudprovider.UpdateCluster(data.Cluster); err != nil {
		return "", "", fmt.Errorf("update cluster[%s] systemID[%s] failed: %w",
			data.Cluster.ClusterID, cloudClusterID, err)
	}

	return cloudClusterID, cloudTaskID, nil
}

func checkZKSClusterStatus(ctx context.Context, data *cloudprovider.CloudDependBasicInfo, cloudTaskID string) error {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)
	cli, err := api.NewZKSClient(data.CmOption)
	if err != nil {
		return err
	}

	pollCtx, cancel := context.WithTimeout(ctx, createClusterPollTimeout)
	defer cancel()

	var (
		terminalErr error
		latestInfo  *zks.ClusterInfo
	)
	err = loop.LoopDoFunc(pollCtx, func() error {
		if cloudTaskID != "" {
			taskDetail, errTask := cli.GetClusterTaskDetail(cloudTaskID)
			if errTask != nil {
				blog.Warnf("checkZKSClusterStatus[%s] GetClusterTaskDetail[%s] failed: %v",
					taskID, cloudTaskID, errTask)
			} else if taskDetail.Task != nil {
				status := strings.ToUpper(utils.StringPtrToString(taskDetail.Task.TaskStatus))
				if status == api.TaskStatusFailed {
					terminalErr = formatZKSTaskFailure(cloudTaskID, taskDetail.Task)
					return loop.EndLoop
				}
			}
		}

		info, errDetail := cli.GetClusterDetail(data.Cluster.SystemID)
		if errDetail != nil {
			blog.Warnf("checkZKSClusterStatus[%s] GetClusterDetail[%s] failed: %v",
				taskID, data.Cluster.SystemID, errDetail)
			return nil
		}

		status := strings.ToUpper(utils.StringPtrToString(info.ClusterStatus))
		blog.Infof("checkZKSClusterStatus[%s] cluster[%s] cloudID[%s] status[%s]",
			taskID, data.Cluster.ClusterID, data.Cluster.SystemID, status)

		switch status {
		case api.ClusterStatusRunning:
			latestInfo = info
			return loop.EndLoop
		case api.ClusterStatusFailed, api.ClusterStatusDeleted, api.ClusterStatusRecycle:
			terminalErr = fmt.Errorf("ZKS cluster[%s] entered terminal status %s", data.Cluster.SystemID, status)
			return loop.EndLoop
		}
		return nil
	}, loop.LoopInterval(createClusterPollInterval))
	if err != nil {
		return err
	}
	if terminalErr != nil {
		return terminalErr
	}

	if latestInfo != nil {
		syncCreatedClusterFromZKS(data.Cluster, latestInfo)
		if err = cloudprovider.UpdateCluster(data.Cluster); err != nil {
			return fmt.Errorf("update created ZKS cluster[%s] metadata failed: %w", data.Cluster.ClusterID, err)
		}
	}
	return nil
}

func syncCreatedClusterFromZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
	if cls == nil || info == nil {
		return
	}
	if vpcID := utils.StringPtrToString(info.VpcId); vpcID != "" {
		cls.VpcID = vpcID
	}
	if cls.ClusterBasicSettings == nil {
		cls.ClusterBasicSettings = &proto.ClusterBasicSetting{}
	}
	if subnetID := utils.StringPtrToString(info.SubnetId); subnetID != "" && cls.ClusterBasicSettings.SubnetID == "" {
		cls.ClusterBasicSettings.SubnetID = subnetID
	}
	if version := utils.StringPtrToString(info.CurrentVersion); version != "" {
		cls.ClusterBasicSettings.Version = version
		cls.ClusterBasicSettings.VersionName = version
	}
	if spec := utils.StringPtrToString(info.ClusterSpec); spec != "" {
		cls.ClusterBasicSettings.ClusterLevel = spec
	}
	if cls.ClusterAdvanceSettings == nil {
		cls.ClusterAdvanceSettings = &proto.ClusterAdvanceSetting{}
	}
	if cls.ClusterAdvanceSettings.ClusterConnectSetting == nil {
		cls.ClusterAdvanceSettings.ClusterConnectSetting = &proto.ClusterConnectSetting{}
	}
	if sgID := utils.StringPtrToString(info.SecurityGroupId); sgID != "" &&
		cls.ClusterAdvanceSettings.ClusterConnectSetting.SecurityGroup == "" {
		cls.ClusterAdvanceSettings.ClusterConnectSetting.SecurityGroup = sgID
	}
	if networkType := utils.StringPtrToString(info.ContainerNetworkType); networkType != "" {
		cls.ClusterAdvanceSettings.NetworkType = networkType
	}
	if cls.NetworkSettings == nil {
		cls.NetworkSettings = &proto.NetworkSetting{}
	}
	if serviceCIDR := utils.StringPtrToString(info.ServiceCidr); serviceCIDR != "" {
		cls.NetworkSettings.ServiceIPv4CIDR = serviceCIDR
		if maxServiceNum, err := utils.ConvertCIDRToStep(serviceCIDR); err == nil {
			cls.NetworkSettings.MaxServiceNum = maxServiceNum
		}
	}
	if subnetCIDR := utils.StringPtrToString(info.SubnetCidr); subnetCIDR != "" {
		cls.NetworkSettings.ClusterIPv4CIDR = subnetCIDR
	}
}

func formatZKSTaskFailure(cloudTaskID string, task *zks.TaskInfo) error {
	parts := []string{fmt.Sprintf("ZKS task[%s] failed", cloudTaskID)}
	if code := utils.StringPtrToString(task.ErrorCode); code != "" {
		parts = append(parts, "code="+code)
	}
	if msg := utils.StringPtrToString(task.ErrorMessage); msg != "" {
		parts = append(parts, "message="+msg)
	}
	if detail := utils.StringPtrToString(task.ErrorDetail); detail != "" {
		parts = append(parts, "detail="+detail)
	}
	return fmt.Errorf("%s", strings.Join(parts, " "))
}

func buildClientToken(taskID, clusterID string) string {
	token := taskID
	if token == "" {
		token = clusterID
	}
	if len(token) > 64 {
		token = token[:64]
	}
	return token
}
