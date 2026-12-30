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
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/qcloud/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/qcloud/business"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
	tke "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/tke/v20180525"
)

// upgrade operation, 对应 TKE UpgradeClusterInstances 接口的 Operation 参数
const (
	// upgradeOperationCreate 发起节点升级
	upgradeOperationCreate = "create"
	// upgradeOperationAbort 终止节点升级
	upgradeOperationAbort = "abort"
)

// hasTkeErrorCode 按 convertTkeErr 保留的 SDK ErrorCode 判定, 不使用通用 Message 文案匹配
func hasTkeErrorCode(err error, code string) bool {
	if err == nil || code == "" {
		return false
	}

	return strings.Contains(err.Error(), code)
}

// isUpgradeTaskAlreadyTerminatedErr 判断 TKE abort 节点升级任务时, 是否属于“无活跃任务/已终止”类错误
// 服务端 TaskNotFound 对外错误码为 ResourceNotFound, 按 Code 判定
func isUpgradeTaskAlreadyTerminatedErr(err error) bool {
	return hasTkeErrorCode(err, "ResourceNotFound")
}

// isUpgradeTaskLifeStateError 判断 TKE abort 节点升级任务时, 是否属于 TaskLifeStateError 类错误
func isUpgradeTaskLifeStateError(err error) bool {
	return hasTkeErrorCode(err, "TaskLifeStateError")
}

// isUpgradeProgressNotFoundErr 判断查询升级进度时是否返回“任务不存在”错误。
// 服务端 TaskNotFound 对外错误码为 ResourceNotFound, 按 Code 判定, 不按通用 Message 匹配。
func isUpgradeProgressNotFoundErr(err error) bool {
	return hasTkeErrorCode(err, "ResourceNotFound")
}

// 清场轮询配置:
// - upgradeProgressPollTimeout: 清场/create 重试的总超时时间, 避免无限等待
// - upgradeProgressPollStep: 两次回读之间的固定间隔, 控制 TKE 接口调用频率
// - upgradeProgressStableLimit: TaskLifeStateError 后状态连续不变次数达到阈值时判定旧任务卡住
const (
	upgradeProgressPollTimeout = 1 * time.Minute
	upgradeProgressPollStep    = 5 * time.Second
	upgradeProgressStableLimit = 3
)

// isActiveUpgradeProgressState 判断 TKE 升级实例进度是否仍处于非终态活跃状态。
// pending/process/pausing/paused 均认为旧任务还未彻底结束，create 前需要继续清场。
func isActiveUpgradeProgressState(lifeState string) bool {
	switch lifeState {
	case api.UpgradeInstanceLifeStatePending,
		api.UpgradeInstanceLifeStateProcess,
		api.UpgradeInstanceLifeStatePausing,
		api.UpgradeInstanceLifeStatePaused:
		return true
	default:
		return false
	}
}

// hasActiveUpgradeInstance 从 GetUpgradeInstanceProgress 响应中找出第一个非终态实例状态。
// 第二个返回值表示是否存在仍在进行的升级任务。
func hasActiveUpgradeInstance(resp *tke.GetUpgradeInstanceProgressResponse) (string, bool) {
	if resp == nil || resp.Response == nil {
		return "", false
	}

	for _, item := range resp.Response.Instances {
		if item == nil || item.LifeState == nil {
			continue
		}
		if isActiveUpgradeProgressState(*item.LifeState) {
			return *item.LifeState, true
		}
	}

	return "", false
}

// UpgradeNodeAndCheckStatusTask 发起节点升级并在同一个 step 内轮询升级结果
func UpgradeNodeAndCheckStatusTask(taskID string, stepName string) error {
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start upgrade cluster instances and check status")
	start := time.Now()

	// 1. 获取当前 state/step，step 为 nil 表示重试时当前步骤已成功，直接跳过
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("UpgradeNodeAndCheckStatusTask[%s]: current step[%s] successful and skip", taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("current step[%s] successful and skip", stepName))
		return nil
	}
	blog.Infof("UpgradeNodeAndCheckStatusTask[%s] task %s run current step %s, params %v",
		taskID, taskID, stepName, step.Params)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("task %s run current step %s", taskID, stepName))

	// 2. 提取 step 参数和公共参数:
	// - currentNodeIDs/currentNodeUpgradeType 来自公共参数，用于 abort 上一次升级任务
	// - nodeIDs/nodeIPs/nodeVersion/targetVersion 来自当前 step，用于本次升级范围与升级类型计算
	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]
	maxNotReadyPercent := utils.ParseFloat64(
		step.Params[cloudprovider.MaxNotReadyPercentKey.String()])
	upgradeRunTime := false
	if v := step.Params[cloudprovider.UpgradeRunTimeKey.String()]; len(v) > 0 {
		if b, parseErr := strconv.ParseBool(v); parseErr == nil {
			upgradeRunTime = b
		}
	}
	currentNodeIDs := cloudprovider.ParseNodeIpOrIdFromCommonMap(state.Task.CommonParams,
		cloudprovider.NodeIDsKey.String(), ",")
	currentNodeUpgradeType := state.Task.CommonParams[cloudprovider.NodeUpgradeTypeKey.String()]
	nodeIDs := cloudprovider.ParseNodeIpOrIdFromCommonMap(step.Params,
		cloudprovider.NodeIDsKey.String(), ",")
	nodeIPs := cloudprovider.ParseNodeIpOrIdFromCommonMap(step.Params,
		cloudprovider.NodeIPsKey.String(), ",")
	nodeVersion := step.Params[cloudprovider.NodeVersionKey.String()]
	targetVersion := step.Params[cloudprovider.TargetVersionKey.String()]

	// 3. 获取云依赖信息，后续所有 TKE OpenAPI 调用都依赖该信息构造客户端
	dependInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] GetClusterDependBasicInfo in task %s step %s failed, %s",
			taskID, taskID, stepName, err.Error())
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("get cloud/project information failed, %s", err.Error()))
		retErr := fmt.Errorf("get cloud/project information failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	ctx := cloudprovider.WithTaskIDAndStepNameForContext(context.Background(), taskID, stepName)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("get cluster information successful, clusterID[%s], cloudID[%s]", clusterID, cloudID))

	// 4. 第 0 步 幂等对账前置: 先检查节点是否可升级，得到 PENDING(upgradeAbleNodeIDs)
	// 只有 PENDING 中的节点才允许提交 create；不可升级节点只记录日志和原因，不参与后续升级请求
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("start check instances upgrade able, nodeIDs[%v], nodeIPs[%v]", nodeIDs, nodeIPs))
	if len(nodeIDs) != len(nodeIPs) {
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] [inner fatal] task %s step %s NodeID %d is not equal to "+
			"InnerIP %d, fatal", taskID, taskID, stepName,
			len(nodeIDs), len(nodeIPs))
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("NodeID[%d] is not equal to IP[%d], parameter err", len(nodeIDs), len(nodeIPs)))
		_ = state.UpdateStepFailure(start, stepName, fmt.Errorf("NodeID & InnerIP params err"))
		return fmt.Errorf("task %s parameter err", taskID)
	}

	nodeIDToIPMap := make(map[string]string, 0)
	for i := 0; i < len(nodeIPs); i++ {
		nodeIDToIPMap[nodeIDs[i]] = nodeIPs[i]
	}

	nodeUpgradeType := business.GenerateNodeUpgradeType(ctx, nodeVersion, targetVersion)
	if nodeUpgradeType == "" {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("node upgrade type generate failed, please check if currentVersion[%s] targetVersion[%s] are adjacent",
				nodeVersion, targetVersion))
		blog.Errorf("node upgrade type generate failed, currentVersion[%s] targetVersion[%s]",
			nodeVersion, targetVersion)
		retErr := fmt.Errorf("UpgradeNodeAndCheckStatusTask GenerateNodeUpgradeType failed currentVersion[%s] targetVersion[%s]",
			nodeVersion, targetVersion)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("generate node upgrade type successful, nodeUpgradeType[%s], nodeVersion[%s], targetVersion[%s]",
			nodeUpgradeType, nodeVersion, targetVersion))

	upgradeResp, err := business.CheckInstancesUpgradeAble(ctx, dependInfo, nodeIDs, nodeUpgradeType)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("call CheckInstancesUpgradeAble api failed:[%s]", err))
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] CheckInstancesUpgradeAble failed, %s",
			taskID, err.Error())
		retErr := fmt.Errorf("CheckInstancesUpgradeAble failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("call CheckInstancesUpgradeAble successful, upgradeAbleInstances[%d], unavailableVersionReason[%d]",
			len(upgradeResp.UpgradeAbleInstances), len(upgradeResp.UnavailableVersionReason)))

	upgradeAbleNodeIDs := make([]string, 0)
	unUpgradeAbleNodeIDs := make([]string, 0)
	for _, item := range upgradeResp.UpgradeAbleInstances {
		if item == nil || item.InstanceId == nil {
			continue
		}
		upgradeAbleNodeIDs = append(upgradeAbleNodeIDs, *item.InstanceId)
	}
	for _, r := range upgradeResp.UnavailableVersionReason {
		if r == nil {
			continue
		}
		id := utils.StringPtrToString(r.InstanceId)
		if id != "" {
			unUpgradeAbleNodeIDs = append(unUpgradeAbleNodeIDs, id)
		}
	}

	upgradeNodesInfo := make([]string, 0)
	for _, id := range upgradeAbleNodeIDs {
		upgradeNodesInfo = append(upgradeNodesInfo, fmt.Sprintf("id[%s] ip[%s]", id, nodeIDToIPMap[id]))
	}
	notUpgradeNodesInfo := make([]string, 0)
	for _, id := range unUpgradeAbleNodeIDs {
		notUpgradeNodesInfo = append(notUpgradeNodesInfo, fmt.Sprintf("id[%s] ip[%s]", id, nodeIDToIPMap[id]))
	}
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("check upgradeable nodes, needs upgrade nodes: %s, not need upgrade nodes: %s",
			strings.Join(upgradeNodesInfo, "; "), strings.Join(notUpgradeNodesInfo, "; ")))

	// 5. 第 1~4 步: 读权威状态 -> 必要时 abort 并轮询到终态 -> create
	// PENDING 为空是唯一的幂等成功出口之一：需要显式标记 step 成功，避免 task 卡在执行中
	if len(upgradeAbleNodeIDs) == 0 {
		blog.Infof("UpgradeNodeAndCheckStatusTask[%s] no nodes need to upgrade, skip upgrade cluster instances", taskID)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			"no nodes need to upgrade, skip upgrade cluster instances")
		if err := state.UpdateStepSucc(start, stepName); err != nil {
			blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("cluster[%s] update step[%s] to storage fatal", clusterID, stepName))
			return err
		}
		return nil
	}

	// 外层清场循环使用项目统一的 loop.LoopDoFunc，按总时间+固定间隔控制
	createCtx, createCancel := context.WithTimeout(ctx, upgradeProgressPollTimeout)
	defer createCancel()
	clearLoopErr := loop.LoopDoFunc(createCtx, func() error {
		// 第 1 步 读权威状态(先读后写, 代替无脑 abort)
		// TaskNotFound 视为无旧任务，其他查询错误直接失败，避免误判后并发 create
		progressResp, progressErr := business.CheckUpgradeInstanceProgress(ctx, dependInfo, upgradeAbleNodeIDs)
		if progressErr != nil && !isUpgradeProgressNotFoundErr(progressErr) {
			retErr := fmt.Errorf("GetUpgradeInstanceProgress failed, clusterID[%s]", clusterID)
			blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] failed: %v, cloudErr: %v", taskID, retErr, progressErr)
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("get upgrade instance progress failed: %v, cloudErr: %v", retErr, progressErr))
			_ = state.UpdateStepFailure(start, stepName, retErr)
			return retErr
		}

		// noActiveUpgradeTask 表示 TKE 返回 TaskNotFound，当前集群没有旧升级任务，跳过 abort 直接 create
		noActiveUpgradeTask := isUpgradeProgressNotFoundErr(progressErr)
		if noActiveUpgradeTask {
			cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
				"no active upgrade task found, skip abort and continue create")
		}

		var activeState string
		var hasActive bool
		if !noActiveUpgradeTask {
			activeState, hasActive = hasActiveUpgradeInstance(progressResp)
		}
		if hasActive {
			// 第 2 步 只有确认存在“非终态任务”才 abort，避免对无任务集群做无意义清理
			cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
				fmt.Sprintf("active upgrade task exists, state[%s], abort before create, "+
					"nodeIDs[%v], nodeUpgradeType[%s]",
					activeState, currentNodeIDs, currentNodeUpgradeType))

			// abort 请求本身可能因任务已结束或状态机约束返回错误；
			// 仅对未知错误立即失败，已知状态类错误统一交给后续进度回读裁决
			var abortErr error
			if len(currentNodeIDs) > 0 && currentNodeUpgradeType != "" {
				abortErr = business.UpgradeClusterInstances(ctx, dependInfo, currentNodeIDs,
					currentNodeUpgradeType, upgradeOperationAbort, 0, false)
			}
			// abort 成功 / TaskNotFound / TaskLifeStateError 一律不作结论, 统一下沉到第 3 步回读
			if abortErr != nil &&
				!isUpgradeTaskAlreadyTerminatedErr(abortErr) &&
				!isUpgradeTaskLifeStateError(abortErr) {
				retErr := fmt.Errorf("abort previous node upgrade task failed, clusterID[%s], nodeIDs[%v], "+
					"nodeUpgradeType[%s]", clusterID, currentNodeIDs, currentNodeUpgradeType)
				blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] failed: %v, cloudErr: %v", taskID, retErr, abortErr)
				cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
					fmt.Sprintf("abort previous upgrade task failed: %v, cloudErr: %v", retErr, abortErr))
				_ = state.UpdateStepFailure(start, stepName, retErr)
				return retErr
			}

			// 只要还需要清场, 就必须轮询到终态(abort 是异步的, pauing -> aborted)
			// cleared 表示已观察到无活跃任务或 TaskNotFound
			stableCount := 0
			lastState := ""
			cleared := false
			clearLoopErr := loop.LoopDoFunc(createCtx, func() error {
				checkResp, checkErr := business.CheckUpgradeInstanceProgress(ctx, dependInfo, upgradeAbleNodeIDs)
				// 查询进度出现 TaskNotFound 时也认为清场完成；其他查询异常继续按间隔重试直到总超时
				if checkErr != nil {
					if isUpgradeProgressNotFoundErr(checkErr) {
						cleared = true
						return loop.EndLoop
					}
					return nil
				}

				curState, curActive := hasActiveUpgradeInstance(checkResp)
				if !curActive {
					cleared = true
					return loop.EndLoop
				}

				// 记录连续相同状态次数，用于识别 TaskLifeStateError 后旧任务未被受理/卡住的场景
				if curState == lastState {
					stableCount++
				} else {
					lastState = curState
					stableCount = 1
				}

				cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
					fmt.Sprintf("waiting previous upgrade task to terminal, state[%s], stable[%d]",
						curState, stableCount))

				// 第 3 步 回读裁判: abort 未被受理/旧任务卡住时不 create
				if abortErr != nil && isUpgradeTaskLifeStateError(abortErr) &&
					stableCount >= upgradeProgressStableLimit {
					return loop.EndLoop
				}
				return nil
			}, loop.LoopInterval(upgradeProgressPollStep))
			// 仅 DeadlineExceeded 继续由后续 cleared 分支判定，其他错误均视为清场等待失败
			if clearLoopErr != nil && !errors.Is(clearLoopErr, context.DeadlineExceeded) {
				blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] wait upgrade task terminal failed: %v",
					taskID, clearLoopErr)
				cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
					fmt.Sprintf("wait upgrade task terminal failed: %v", clearLoopErr))
				return clearLoopErr
			}

			// 未能确认清场完成时，明确抛错并提示用户先处理 TKE 上旧的升级任务，绝不 fall through 到 create
			if !cleared {
				retErr := fmt.Errorf("previous upgrade task still active or stuck, clusterID[%s], nodeIDs[%v], "+
					"nodeUpgradeType[%s], lastState[%s], please check and handle the existing "+
					"upgrade task on TKE console or via TKE API before retrying",
					clusterID, currentNodeIDs, currentNodeUpgradeType, lastState)
				blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] failed: %v", taskID, retErr)
				cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
					fmt.Sprintf("abort previous upgrade task not accepted: %v", retErr))
				_ = state.UpdateStepFailure(start, stepName, retErr)
				return retErr
			}

			cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
				"previous upgrade task cleared, continue create")
			return loop.EndLoop
		}

		// 无活跃旧任务，清场检查完成，跳出循环后执行 create
		return loop.EndLoop
	}, loop.LoopInterval(upgradeProgressPollStep))
	// 仅 DeadlineExceeded 继续由后续 create 结果判定，其他错误均视为清场检查失败
	if clearLoopErr != nil && !errors.Is(clearLoopErr, context.DeadlineExceeded) {
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] clear upgrade task loop failed: %v",
			taskID, clearLoopErr)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("clear upgrade task loop failed: %v", clearLoopErr))
		return clearLoopErr
	}

	// 第 4 步 create: 清场/检查完成后仅执行一次，仅使用 upgradeAbleNodeIDs 发起升级
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("start upgrade cluster instances, clusterID[%s], nodeIDs[%v], nodeUpgradeType[%s], "+
			"maxNotReadyPercent[%v], upgradeRunTime[%v]",
			clusterID, upgradeAbleNodeIDs, nodeUpgradeType, maxNotReadyPercent, upgradeRunTime))

	err = business.UpgradeClusterInstances(ctx, dependInfo, upgradeAbleNodeIDs, nodeUpgradeType,
		upgradeOperationCreate, maxNotReadyPercent, upgradeRunTime)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("%v", err))
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s]: call UpgradeClusterInstances[%s] api in task %s "+
			"step %s failed, %v", taskID, upgradeAbleNodeIDs, taskID, stepName, err)
		retErr := fmt.Errorf("call UpgradeClusterInstances[%s] api err: %v", upgradeAbleNodeIDs, err)
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	blog.Infof("UpgradeNodeAndCheckStatusTask[%s]: call UpgradeClusterInstances successful", taskID)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("cluster[%s] call UpgradeClusterInstances successful", clusterID))

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("upgrade cluster[%s] instances[%s] request successful", clusterID, upgradeAbleNodeIDs))

	// 7. 轮询节点升级状态
	// create 成功后按 20s 间隔回读进度，最长等待 30min；
	// 只要出现失败终态立刻停止等待，成功节点与失败节点分别收集供下一步状态回写
	defaultTime := 30 * time.Minute
	var successInstanceID, failedInstanceID, pendingInstanceID []string
	var errMsg []string
	nodeSet := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		nodeSet[id] = true
	}

	if len(upgradeAbleNodeIDs) > 0 {
		timeCtx, cancel := context.WithTimeout(context.TODO(), defaultTime)
		defer cancel()
		loopErr := loop.LoopDoFunc(timeCtx, func() error {
			// 单次查询失败仅记录日志并继续下一轮，避免因短暂接口抖动直接中断升级任务
			resp, errLocal := business.CheckUpgradeInstanceProgress(ctx, dependInfo, upgradeAbleNodeIDs)
			if errLocal != nil {
				blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] CheckUpgradeInstanceProgress failed, %s",
					taskID, errLocal.Error())
				return nil
			}

			// 每轮重新汇总结果，确保最终落库的节点列表与最后一次轮询一致
			successInstanceID = make([]string, 0)
			failedInstanceID = make([]string, 0)
			pendingInstanceID = make([]string, 0)
			errMsg = make([]string, 0)
			if resp != nil && resp.Response != nil {
				for _, item := range resp.Response.Instances {
					if item == nil || item.InstanceID == nil {
						continue
					}
					instanceID := *item.InstanceID
					if item.LifeState == nil {
						continue
					}
					switch *item.LifeState {
					case "done":
						successInstanceID = append(successInstanceID, instanceID)
					case "timeout", "aborted", "paused":
						failedInstanceID = append(failedInstanceID, instanceID)
						errMsg = append(errMsg, fmt.Sprintf("node[%s] upgrade state[%s]",
							instanceID, *item.LifeState))
					default:
						pendingInstanceID = append(pendingInstanceID, instanceID)
					}
				}
			}

			// 任意一个节点进入 timeout/aborted/paused，立即停止轮询；
			// 其余仍可能处于 pending/running 的节点不再等待
			if len(failedInstanceID) > 0 {
				cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
					fmt.Sprintf("check upgrade nodes status stop, failedNodes[%v], reason[%s]",
						failedInstanceID, utils.SliceToString(errMsg)))
				return loop.EndLoop
			}

			terminal := make(map[string]bool)
			for _, id := range successInstanceID {
				terminal[id] = true
			}
			for _, id := range failedInstanceID {
				terminal[id] = true
			}
			if len(terminal) >= len(nodeSet) {
				cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
					fmt.Sprintf("check upgrade nodes status all nodes reached terminal, successNodes[%v], failedNodes[%v], pendingNodes[%v]",
						successInstanceID, failedInstanceID, pendingInstanceID))
				return loop.EndLoop
			}

			blog.Infof("UpgradeNodeAndCheckStatusTask[%s] upgrading, terminal[%d]/total[%d], waiting",
				taskID, len(terminal), len(nodeSet))
			cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
				fmt.Sprintf("check upgrade nodes status, terminal[%d]/total[%d], waiting",
					len(terminal), len(nodeSet)))
			return nil
		}, loop.LoopInterval(20*time.Second))

		if loopErr != nil && !errors.Is(loopErr, context.DeadlineExceeded) {
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("check cluster instance status failed [%s]", loopErr))
			blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] CheckUpgradeInstanceProgress failed, %s",
				taskID, loopErr.Error())
			retErr := fmt.Errorf("UpgradeNodeAndCheckStatusTask failed, %s", loopErr.Error())
			_ = state.UpdateStepFailure(start, stepName, retErr)
			return retErr
		}
		if errors.Is(loopErr, context.DeadlineExceeded) {
			blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] upgrade nodes timeout, some nodes may still upgrading",
				taskID)
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				"check upgrade nodes status timeout, some nodes may still upgrading")
		}
		if len(successInstanceID) == 0 && len(failedInstanceID) == 0 {
			retErr := fmt.Errorf("UpgradeNodeAndCheckStatusTask[%s] upgradeResp is nil", taskID)
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("check upgrade nodes status failed, no success or failed nodes, pendingNodes[%v]",
					pendingInstanceID))
			_ = state.UpdateStepFailure(start, stepName, retErr)
			return retErr
		}

		blog.Infof("UpgradeNodeAndCheckStatusTask[%s] addSuccessNodes[%v] addFailureNodes[%v]",
			taskID, successInstanceID, failedInstanceID)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("check upgrade nodes status, successNodes[%v] failureNodes[%v]",
				successInstanceID, failedInstanceID))
	}

	// 8. 回写升级结果，供后续 step 更新节点/集群状态使用，并输出结果信息
	state.Task.CommonParams[cloudprovider.SuccessNodeIDsKey.String()] = strings.Join(successInstanceID, ",")
	state.Task.CommonParams[cloudprovider.FailedNodeIDsKey.String()] = strings.Join(failedInstanceID, ",")

	errMsgStr := utils.SliceToString(errMsg)
	if len(failedInstanceID) > 0 {
		state.Task.CommonParams[cloudprovider.FailedClusterNodeIDsKey.String()] = strings.Join(failedInstanceID, ",")
		state.Task.CommonParams[cloudprovider.FailedClusterNodeReasonKey.String()] = errMsgStr

		failedNodeIPs := cloudprovider.GetInstanceIPsByID(ctx, failedInstanceID)
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] upgrade failed nodes, failedNodes id[%s] ip[%s] reason[%s]",
			taskID, failedInstanceID, failedNodeIPs, errMsgStr)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("upgrade failed nodes id[%s] ip[%s] reason[%s]",
				failedInstanceID, failedNodeIPs, errMsgStr))
	}

	pendingNodeIPs := cloudprovider.GetInstanceIPsByID(ctx, pendingInstanceID)
	if len(pendingInstanceID) > 0 {
		state.Task.CommonParams[cloudprovider.PendingNodeIDsKey.String()] = strings.Join(pendingInstanceID, ",")
		blog.Infof("UpgradeNodeAndCheckStatusTask[%s] upgrade pending nodes, pendingNodes id[%s] ip[%s]",
			taskID, pendingInstanceID, pendingNodeIPs)
		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("upgrade pending nodes id[%s] ip[%s]", pendingInstanceID, pendingNodeIPs))
	}

	successNodeIPs := cloudprovider.GetInstanceIPsByID(ctx, successInstanceID)
	blog.Infof("UpgradeNodeAndCheckStatusTask[%s] successNodeIds[%v] successNodeIps[%v] failedNodeIds[%v]",
		taskID, successInstanceID, successNodeIPs, failedInstanceID)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("check upgrade nodes status done, successNodes[%v] failedNodes[%v], "+
			"status update deferred to next step", successInstanceID, failedInstanceID))

	// 9. 更新 step 状态：只要存在失败节点，step 直接失败
	if len(failedInstanceID) > 0 {
		retErr := fmt.Errorf("UpgradeNodeAndCheckStatusTask[%s] upgrade nodes failed, failedNodes[%v]",
			taskID, failedInstanceID)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("upgrade nodes failed, failedNodes[%v], failedNodeIPs[%s], reason[%s]",
				failedInstanceID, cloudprovider.GetInstanceIPsByID(ctx, failedInstanceID), errMsgStr))
		if err = state.UpdateStepFailure(start, stepName, retErr); err != nil {
			blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] task %s %s update to storage fatal",
				taskID, taskID, stepName)
			return err
		}
		return retErr
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("upgrade nodes and check status successful, successNodes[%v], successNodeIPs[%s]",
			successInstanceID, successNodeIPs))
	if err := state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("UpgradeNodeAndCheckStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] update step[%s] to storage fatal", clusterID, stepName))
		return err
	}

	return nil
}

// UpdateUpgradeNodesStatusTask 节点升级检查（UpgradeNodeAndCheckStatusTask）通过后统一更新节点/集群状态
func UpdateUpgradeNodesStatusTask(taskID string, stepName string) error {
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start update upgrade nodes status")
	start := time.Now()

	// get task and task current step
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	// previous step successful when retry task
	if step == nil {
		blog.Infof("UpdateUpgradeNodesStatusTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}

	// extract valid info
	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	_ = step.Params[cloudprovider.CloudIDKey.String()]
	successInstanceID := cloudprovider.ParseNodeIpOrIdFromCommonMap(state.Task.CommonParams,
		cloudprovider.SuccessNodeIDsKey.String(), ",")
	failedInstanceID := cloudprovider.ParseNodeIpOrIdFromCommonMap(state.Task.CommonParams,
		cloudprovider.FailedNodeIDsKey.String(), ",")
	errMsgStr := state.Task.CommonParams[cloudprovider.FailedClusterNodeReasonKey.String()]

	// inject taskID
	ctx := cloudprovider.WithTaskIDAndStepNameForContext(context.Background(), taskID, stepName)

	// 失败节点置 UpgradeFailed
	if len(failedInstanceID) > 0 {
		insInfo := make(map[string]business.InstanceInfo)
		for _, nodeID := range failedInstanceID {
			insInfo[nodeID] = business.InstanceInfo{
				NodeIP:       nodeID,
				FailedReason: errMsgStr,
			}
		}
		if uErr := updateFailedNodeStatusByNodeID(ctx, insInfo, common.StatusUpgradeFailed); uErr != nil {
			blog.Errorf("UpdateUpgradeNodesStatusTask[%s] update failed nodes status failed: %v", taskID, uErr)
		}
	}

	// 成功节点置 Running
	if len(successInstanceID) > 0 {
		if uErr := updateNodeStatusByNodeID(successInstanceID, common.StatusRunning, ""); uErr != nil {
			blog.Errorf("UpdateUpgradeNodesStatusTask[%s] update success nodes status failed: %v", taskID, uErr)
		}
	}

	nodeIPs := cloudprovider.GetInstanceIPsByID(ctx, successInstanceID)
	blog.Infof("UpdateUpgradeNodesStatusTask[%s] successNodeIds[%v] successNodeIps[%v] failedNodeIds[%v]",
		taskID, successInstanceID, nodeIPs, failedInstanceID)
	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("update upgraded nodes status, successNodes[%v] failedNodes[%v]",
			successInstanceID, failedInstanceID))

	// update step
	if err := state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("UpdateUpgradeNodesStatusTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("cluster[%s] update step[%s] to storage fatal", clusterID, stepName))
		return err
	}
	return nil
}
