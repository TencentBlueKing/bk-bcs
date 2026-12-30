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

// Package cluster xxx
package cluster

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/i18n"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/drivers"
	cmproto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/actions"
	autils "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/actions/utils"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/clusterops"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/store"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/taskserver"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// GetClusterVersionAction action for getting cluster current version and available upgrade version
type GetClusterVersionAction struct {
	ctx context.Context

	model store.ClusterManagerModel
	req   *cmproto.GetClusterVersionRequest
	resp  *cmproto.GetClusterVersionResponse

	k8sOp *clusterops.K8SOperator

	cluster *cmproto.Cluster
	cloud   *cmproto.Cloud
}

// NewGetClusterVersionAction create action for getting cluster version
func NewGetClusterVersionAction(model store.ClusterManagerModel,
	k8sOp *clusterops.K8SOperator) *GetClusterVersionAction {
	return &GetClusterVersionAction{
		model: model,
		k8sOp: k8sOp,
	}
}

func (ga *GetClusterVersionAction) setResp(code uint32, msg string) {
	ga.resp.Code = code
	ga.resp.Message = msg
	ga.resp.Result = (code == common.BcsErrClusterManagerSuccess)
}

// Handle handle getting cluster current version and available upgrade version
func (ga *GetClusterVersionAction) Handle(
	ctx context.Context, req *cmproto.GetClusterVersionRequest,
	resp *cmproto.GetClusterVersionResponse) {
	if req == nil || resp == nil {
		blog.Errorf("get cluster version failed, req or resp is empty")
		return
	}
	ga.ctx = ctx
	ga.req = req
	ga.resp = resp

	if err := req.Validate(); err != nil {
		ga.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	cluster, err := ga.model.GetCluster(ctx, req.ClusterID)
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, GetCluster err: %s", req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return
	}
	ga.cluster = cluster

	cloud, err := actions.GetCloudByCloudID(ga.model, cluster.Provider)
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, GetCloudByCloudID err: %s",
			req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	ga.cloud = cloud

	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     cloud,
		AccountID: cluster.CloudAccountID,
	})
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, GetCredential err: %s",
			req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	cmOption.Region = cluster.Region

	clsMgr, err := cloudprovider.GetClusterMgr(cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, GetClusterMgr err: %s",
			req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	clusterVersionInfo, err := clsMgr.GetClusterVersionInfo(
		ga.ctx, cmOption, cluster.SystemID)
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, GetClusterVersionInfo err: %s",
			req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	listNodes, err := ga.listNodes(ga.ctx)
	if err != nil {
		blog.Errorf("get cluster[%s] node list failed, err: %s",
			req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	workerNodeIDs := make([]string, 0)
	workerNodeNames := make([]string, 0)
	nodeIDToName := make(map[string]string)
	nodeIDToIP := make(map[string]string)
	for _, node := range listNodes {
		if node.NodeID == "" {
			continue
		}
		workerNodeIDs = append(workerNodeIDs, node.NodeID)
		workerNodeNames = append(workerNodeNames, node.NodeName)
		nodeIDToName[node.NodeID] = node.NodeName
		nodeIDToIP[node.NodeID] = node.InnerIP
	}

	nodesVersionAndRuntimeMap, err := ga.k8sOp.GetClusterNodesVersionAndRuntime(ga.ctx, ga.req.ClusterID, workerNodeNames)
	if err != nil {
		blog.Errorf("get cluster[%s] nodes version and runtime failed, err: %s",
			req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	nodeUpgradeInfo, nodesErr := clsMgr.GetNodesVersionUpgradeInfo(
		ga.ctx, cmOption, cluster.SystemID, workerNodeIDs)
	if nodesErr != nil {
		blog.Errorf("get cluster[%s] version failed, GetNodesVersionUpgradeInfo err: %s",
			req.ClusterID, nodesErr.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, nodesErr.Error())
		return
	}

	nodeCurrentVersionMap := make(map[string]string)

	nodeVersionInfos := make([]*cmproto.NodeVersionInfo, 0)
	for _, nodeID := range workerNodeIDs {
		canUpgrade := ga.canNodeUpgrade(nodeUpgradeInfo, nodeID)

		nodeVer := ""
		if nodeVersionAndRuntime := nodesVersionAndRuntimeMap[nodeIDToName[nodeID]]; nodeVersionAndRuntime != nil {
			nodeVer = strings.TrimPrefix(nodeVersionAndRuntime.KubeletVersion, "v")
		}
		nodeCurrentVersionMap[nodeID] = nodeVer

		latestPatchVersion := ""
		if nodeUpgradeInfo != nil {
			latestPatchVersion = nodeUpgradeInfo.NodeLatestPatchVersion[nodeID]
		}

		var upgradePatchBlockReason string
		if nodeVer == "" {
			canUpgrade = false
			latestPatchVersion = ""
			upgradePatchBlockReason = ""
		} else {
			latestPatchVersion, upgradePatchBlockReason, canUpgrade = ga.generateNodePatchUpgradeInfo(
				clusterVersionInfo.CurrentVersion, nodeVer, latestPatchVersion, canUpgrade)
		}

		nodeVersionInfo := &cmproto.NodeVersionInfo{
			NodeIP:                  nodeIDToIP[nodeID],
			NodeID:                  nodeID,
			Version:                 nodeVer,
			CanUpgrade:              canUpgrade,
			AvailableUpgradeVersion: latestPatchVersion,
			UpgradeBlockReason:      upgradePatchBlockReason,
		}
		nodeVersionInfos = append(nodeVersionInfos, nodeVersionInfo)
	}

	// 集群能否升级: 大版本或小版本任一可升级即可(与节点维度相同的两边比较)
	clusterPatchCanUpgrade := utils.CompareTKEPatchVersion(
		clusterVersionInfo.LatestPatchVersion, clusterVersionInfo.CurrentVersion) > 0

	// 大版本可升级性 & 阻断原因统一收敛在 generateClusterMajorBlockReason:
	// 仅当目标大版本高于当前(确有可升的大版本)时, 额外校验集群内所有节点是否与当前大版本处于同一大版本
	nodeVersions := make([]string, 0, len(nodeCurrentVersionMap))
	for _, nodeVer := range nodeCurrentVersionMap {
		nodeVersions = append(nodeVersions, nodeVer)
	}
	clusterMajorCanUpgrade, clusterMajorBlockReason := generateClusterMajorBlockReason(
		ga.ctx, clusterVersionInfo.LatestMajorVersion, clusterVersionInfo.CurrentVersion, nodeVersions...)

	clusterCanUpgrade := clusterMajorCanUpgrade || clusterPatchCanUpgrade
	upgradePatchBlockReason := ga.generateClusterPatchBlockReason(clusterVersionInfo.LatestPatchVersion,
		clusterVersionInfo.CurrentVersion)

	ga.resp.Data = &cmproto.ClusterVersionUpgradeInfo{
		ClusterID: req.ClusterID,
		ClusterVersionInfo: &cmproto.ClusterVersionInfo{
			Version:                      clusterVersionInfo.CurrentVersion,
			CanUpgrade:                   clusterCanUpgrade,
			AvailableUpgradeMajorVersion: clusterVersionInfo.LatestMajorVersion,
			AvailableUpgradePatchVersion: clusterVersionInfo.LatestPatchVersion,
			UpgradeMajorBlockReason:      clusterMajorBlockReason,
			UpgradePatchBlockReason:      upgradePatchBlockReason,
		},
		NodeVersionInfo: nodeVersionInfos,
	}
	ga.setResp(common.BcsErrClusterManagerSuccess, common.BcsErrClusterManagerSuccessStr)
}

func (ga *GetClusterVersionAction) listNodes(ctx context.Context) ([]*cmproto.ClusterNode, error) {
	cmNodes, err := getClusterNodes(ga.model, ga.cluster)
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, getClusterNodes err: %s",
			ga.req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return nil, err
	}

	listK8sNodes, err := ga.k8sOp.ListClusterNodes(ctx, ga.cluster.ClusterID)
	if err != nil {
		blog.Errorf("get cluster[%s] version failed, ListClusterNodes err: %s",
			ga.req.ClusterID, err.Error())
		ga.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return nil, err
	}

	// 排除 master, 仅保留 worker 节点
	filterK8sNodes := autils.FilterNodesRole(listK8sNodes, false)
	return mergeClusterNodes(ga.cluster, cmNodes, filterK8sNodes), nil
}

// canNodeUpgrade 判断指定节点是否可升级
func (ga *GetClusterVersionAction) canNodeUpgrade(
	nodeUpgradeInfo *cloudprovider.NodeVersionUpgradeInfo, nodeID string) bool {
	if nodeUpgradeInfo == nil {
		return false
	}

	// 列表维度: 节点被标记为不可升级
	for _, failedNode := range nodeUpgradeInfo.UnablePatchUpgradeNodes {
		if failedNode == nodeID {
			return false
		}
	}

	if reason, ok := nodeUpgradeInfo.NodeUpgradePatchBlockReason[nodeID]; ok && reason != "" {
		return false
	}

	return true
}

// versionBelow124 判断版本是否低于 1.24, 低于 1.24 的集群/节点不支持升级
func versionBelow124(version string) bool {
	v := strings.TrimPrefix(version, "v")
	if v == "" {
		return false
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return false
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	if majorErr != nil || minorErr != nil {
		return false
	}
	return major < 1 || (major == 1 && minor < 24)
}

// generateClusterMajorBlockReason 根据集群目标大版本与当前大版本、节点版本比较结果
func generateClusterMajorBlockReason(ctx context.Context, targetMajorVersion,
	currentMajorVersion string, nodeVersions ...string) (bool, string) {
	majorCmp := utils.CompareTKEMajorVersion(targetMajorVersion, currentMajorVersion)
	switch {
	case majorCmp == 0:
		return false, i18n.Tf(ctx, "{{.AlreadyLatestMajorVersion}}", currentMajorVersion)
	case majorCmp < 0:
		return false, i18n.Tf(ctx, "{{.LatestMajorLowerThanCurrent}}", targetMajorVersion, currentMajorVersion)
	}
	// 目标大版本高于当前: 集群内所有节点必须与当前大版本(基准)处于同一大版本
	for _, nodeVer := range nodeVersions {
		if nodeVer == "" {
			continue
		}
		if utils.CompareTKEMajorVersion(currentMajorVersion, nodeVer) == 1 {
			return false, i18n.Tf(ctx, "{{.NodeLowerThanClusterMajor}}", nodeVer, currentMajorVersion)
		}
		if utils.CompareTKEMajorVersion(currentMajorVersion, nodeVer) != 0 {
			return false, i18n.Tf(ctx, "{{.NodeMajorVersionMismatch}}", nodeVer, currentMajorVersion)
		}
	}
	return true, ""
}

// generateNodePatchUpgradeInfo 统一处理节点小版本升级信息
func (ga *GetClusterVersionAction) generateNodePatchUpgradeInfo(clusterCurVersion, nodeVer,
	latestPatchVersion string, canUpgrade bool) (string, string, bool) {
	// 集群大版本大于节点大版本，可以升级，且升级版本使用集群当前版本
	if utils.CompareTKEMajorVersion(clusterCurVersion, nodeVer) > 0 {
		return clusterCurVersion, "", true
	}

	return latestPatchVersion, ga.generateNodePatchBlockReason(latestPatchVersion, nodeVer), canUpgrade
}

// generateNodePatchBlockReason 根据版本比较结果生成节点小版本不可升级原因
func (ga *GetClusterVersionAction) generateNodePatchBlockReason(latestPatchVersion,
	clusterCurVersion string) string {
	if versionBelow124(clusterCurVersion) {
		return i18n.Tf(ga.ctx, "{{.Below124UpgradeBlockReason}}")
	}
	if versionBelow124(latestPatchVersion) {
		return i18n.Tf(ga.ctx, "{{.Below124UpgradeBlockReason}}")
	}
	patchCmp := utils.CompareTKEPatchVersion(latestPatchVersion, clusterCurVersion)
	switch {
	case patchCmp == 0:
		return i18n.Tf(ga.ctx, "{{.AlreadyLatestPatchVersion}}", clusterCurVersion)
	case patchCmp < 0:
		return i18n.Tf(ga.ctx, "{{.LatestPatchLowerThanCurrent}}", latestPatchVersion, clusterCurVersion)
	}
	return ""
}

// generateClusterPatchBlockReason 根据版本比较结果生成集群小版本不可升级原因
func (ga *GetClusterVersionAction) generateClusterPatchBlockReason(latestPatchVersion,
	clusterCurVersion string) string {
	if versionBelow124(clusterCurVersion) {
		return i18n.Tf(ga.ctx, "{{.Below124UpgradeBlockReason}}")
	}
	if versionBelow124(latestPatchVersion) {
		return i18n.Tf(ga.ctx, "{{.Below124UpgradeBlockReason}}")
	}
	patchCmp := utils.CompareTKEPatchVersion(latestPatchVersion, clusterCurVersion)
	switch {
	case patchCmp == 0:
		return i18n.Tf(ga.ctx, "{{.AlreadyLatestPatchVersion}}", clusterCurVersion)
	case patchCmp < 0:
		return i18n.Tf(ga.ctx, "{{.LatestPatchLowerThanCurrent}}", latestPatchVersion, clusterCurVersion)
	}
	return ""
}

// UpgradeClusterAction action for upgrading control plane version
type UpgradeClusterAction struct {
	ctx context.Context

	model store.ClusterManagerModel
	req   *cmproto.UpgradeClusterRequest
	resp  *cmproto.UpgradeClusterResponse

	k8sOp *clusterops.K8SOperator
}

// NewUpgradeClusterAction create action for upgrading control plane version
func NewUpgradeClusterAction(model store.ClusterManagerModel,
	k8sOp *clusterops.K8SOperator) *UpgradeClusterAction {
	return &UpgradeClusterAction{
		model: model,
		k8sOp: k8sOp,
	}
}

func (ua *UpgradeClusterAction) setResp(code uint32, msg string) {
	ua.resp.Code = code
	ua.resp.Message = msg
	ua.resp.Result = (code == common.BcsErrClusterManagerSuccess)
}

func (ua *UpgradeClusterAction) validate(cluster *cmproto.Cluster) error {
	if cluster.Status != common.StatusRunning {
		return fmt.Errorf("cluster[%s] current status %s, not allow upgrade cluster",
			cluster.ClusterID, cluster.Status)
	}
	return nil
}

// Handle handle upgrading control plane version
func (ua *UpgradeClusterAction) Handle(
	ctx context.Context, req *cmproto.UpgradeClusterRequest, resp *cmproto.UpgradeClusterResponse) {
	if req == nil || resp == nil {
		blog.Errorf("upgrade cluster failed, req or resp is empty")
		return
	}
	ua.ctx = ctx
	ua.req = req
	ua.resp = resp
	ua.resp.Data = &cmproto.UpgradeClusterInfo{}

	if err := req.Validate(); err != nil {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	if req.ClusterID == "" {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "clusterID is empty")
		return
	}
	if req.TargetVersion == "" {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "targetVersion is empty")
		return
	}
	if versionBelow124(req.CurrentVersion) {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter,
			i18n.Tf(ua.ctx, "{{.Below124UpgradeBlockReason}}"))
		return
	}

	// 获取集群与云厂商信息, 用于构建升级任务
	cluster, err := ua.model.GetCluster(ctx, req.ClusterID)
	if err != nil {
		blog.Errorf("get cluster[%s] failed, %s", req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return
	}
	if versionBelow124(cluster.GetClusterBasicSettings().GetVersion()) {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter,
			i18n.Tf(ua.ctx, "{{.Below124UpgradeBlockReason}}"))
		return
	}

	if err := ua.validate(cluster); err != nil {
		blog.Errorf(err.Error())
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	cloud, err := actions.GetCloudByCloudID(ua.model, cluster.Provider)
	if err != nil {
		blog.Errorf("get cloud[%s] failed, %s", cluster.Provider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     cloud,
		AccountID: cluster.CloudAccountID,
	})
	if err != nil {
		blog.Errorf("get credential for cloud[%s] failed, %s", cluster.Provider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	cmOption.Region = cluster.Region

	// 获取云厂商任务管理器, 构建升级集群任务(包含 steps)
	taskMgr, err := cloudprovider.GetTaskManager(cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get task manager for cloud[%s] failed, %s", cloud.CloudProvider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	// 获取集群内 worker 节点 IP 列表
	workerNodeIPs, errNode := ua.listWorkerNodeIPs(ctx, cluster)
	if errNode != nil {
		blog.Errorf("list cluster[%s] worker nodes failed, %s", cluster.ClusterID, errNode.Error())
	}

	task, err := taskMgr.BuildUpgradeClusterTask(cluster, &cloudprovider.UpgradeClusterOption{
		CommonOption:  *cmOption,
		Cluster:       cluster,
		Cloud:         cloud,
		TargetVersion: req.TargetVersion,
		Operator:      req.Operator,
		ExtraArgs:     req.ExtraArgs,
		WorkerNodeIPs: workerNodeIPs,
	})
	if err != nil {
		blog.Errorf("build upgrade cluster task for cluster[%s] failed, %s", req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	if err := ua.model.CreateTask(ctx, task); err != nil {
		blog.Errorf("save upgrade cluster task for cluster %s failed, %s", req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return
	}

	if err := taskserver.GetTaskServer().Dispatch(task); err != nil {
		blog.Errorf("dispatch upgrade cluster task for cluster %s failed, %s", req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerTaskErr, err.Error())
		return
	}

	// 升级 task 已开始
	cluster.Status = common.StatusUpgrading
	if err := ua.model.UpdateCluster(ctx, cluster); err != nil {
		blog.Errorf("update cluster[%s] status to Upgrading failed, %s", cluster.ClusterID, err.Error())
		// 状态更新失败不阻断升级流程, 仅记录日志
	}

	// 记录操作日志
	err = ua.model.CreateOperationLog(ua.ctx, &cmproto.OperationLog{
		ResourceType: common.Cluster.String(),
		ResourceID:   cluster.ClusterID,
		TaskID:       task.TaskID,
		Message: fmt.Sprintf("集群%s升级控制面版本 %s → %s",
			cluster.ClusterID, req.CurrentVersion, req.TargetVersion),
		CreateTime:   time.Now().UTC().Format(time.RFC3339),
		ClusterID:    cluster.ClusterID,
		ProjectID:    cluster.ProjectID,
		ResourceName: cluster.ClusterName,
		OpUser:       req.Operator,
	})
	if err != nil {
		blog.Errorf("upgrade cluster[%s] CreateOperationLog failed: %v", req.ClusterID, err)
	}

	ua.resp.Data.Task = task
	ua.setResp(common.BcsErrClusterManagerSuccess, common.BcsErrClusterManagerSuccessStr)
}

func (ua *UpgradeClusterAction) listWorkerNodeIPs(
	ctx context.Context, cluster *cmproto.Cluster) ([]string, error) {
	cmNodes, err := GetClusterStatusNodes(ua.model, cluster,
		[]string{common.StatusRunning, common.StatusInitialization})
	if err != nil {
		return nil, err
	}

	workerIPs := make([]string, 0)
	for i := range cmNodes {
		node := transNodeToClusterNode(ua.model, cmNodes[i])
		if node.InnerIP != "" {
			workerIPs = append(workerIPs, node.InnerIP)
		}
	}
	return workerIPs, nil
}

// UpgradeNodeAction action for upgrading cluster nodes
type UpgradeNodeAction struct {
	ctx context.Context

	model store.ClusterManagerModel
	req   *cmproto.UpgradeNodeRequest
	resp  *cmproto.UpgradeNodeResponse

	cluster *cmproto.Cluster
	cloud   *cmproto.Cloud
	task    *cmproto.Task

	nodes []*cmproto.Node

	// nodeIPToVersion 保存请求中每个节点对应的当前版本，用于按版本分组升级
	nodeIPToVersion map[string]string
}

// NewUpgradeNodeAction create action for upgrading cluster nodes
func NewUpgradeNodeAction(model store.ClusterManagerModel) *UpgradeNodeAction {
	return &UpgradeNodeAction{
		model: model,
	}
}

func (ua *UpgradeNodeAction) setResp(code uint32, msg string) {
	ua.resp.Code = code
	ua.resp.Message = msg
	ua.resp.Result = (code == common.BcsErrClusterManagerSuccess)
}

func (ua *UpgradeNodeAction) validate(cluster *cmproto.Cluster) error {
	if cluster.Status != common.StatusRunning {
		return fmt.Errorf("cluster[%s] current status %s, not allow upgrade node",
			cluster.ClusterID, cluster.Status)
	}
	for _, node := range ua.req.Nodes {
		if node == nil || node.GetNodeIP() == "" {
			return fmt.Errorf("upgrade node request contains empty nodeIP")
		}
		if node.GetNodeVersion() == "" {
			return fmt.Errorf("node[%s] current version is empty", node.GetNodeIP())
		}

		ip := node.GetNodeIP()
		checkNode, nodeErr := ua.model.GetNodeByIP(ua.ctx, ip)
		if nodeErr == nil && checkNode != nil && checkNode.ClusterID != ua.cluster.ClusterID {
			blog.Errorf("upgrade node[%s] of Cluster %s belongs to cluster[%s], not allow upgrade",
				ip, ua.req.ClusterID, checkNode.ClusterID)
			return fmt.Errorf("upgrade node[%s] of Cluster %s belongs to cluster[%s], not allow upgrade",
				ip, ua.req.ClusterID, checkNode.ClusterID)
		}
	}
	return nil
}

// Handle handle upgrading cluster nodes
func (ua *UpgradeNodeAction) Handle(
	ctx context.Context, req *cmproto.UpgradeNodeRequest, resp *cmproto.UpgradeNodeResponse) {
	if req == nil || resp == nil {
		blog.Errorf("upgrade node failed, req or resp is empty")
		return
	}
	ua.ctx = ctx
	ua.req = req
	ua.resp = resp
	ua.resp.Data = &cmproto.UpgradeNodeInfo{}

	if err := req.Validate(); err != nil {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	if req.ClusterID == "" {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "clusterID is empty")
		return
	}
	if len(req.Nodes) == 0 {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "nodes is empty")
		return
	}
	if req.TargetVersion == "" {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "targetVersion is empty")
		return
	}
	if err := initUpgradeNodeVersionMap(req.Nodes); err != nil {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}
	ua.nodeIPToVersion = buildUpgradeNodeVersionMap(req.Nodes)
	for _, node := range req.Nodes {
		if versionBelow124(node.GetNodeVersion()) {
			ua.setResp(common.BcsErrClusterManagerInvalidParameter,
				i18n.Tf(ua.ctx, "{{.Below124UpgradeBlockReason}}"))
			return
		}
	}

	// 构建并下发升级节点任务
	if err := ua.upgradeNodeToCluster(); err != nil {
		return
	}

	// 记录操作日志
	err := ua.model.CreateOperationLog(ua.ctx, &cmproto.OperationLog{
		ResourceType: common.Cluster.String(),
		ResourceID:   ua.cluster.ClusterID,
		TaskID:       ua.task.TaskID,
		Message: fmt.Sprintf("集群%s升级节点版本 %s → %s",
			ua.cluster.ClusterID, strings.Join(ua.upgradeNodeVersions(), ","), req.TargetVersion),
		OpUser:       req.Operator,
		CreateTime:   time.Now().UTC().Format(time.RFC3339),
		ClusterID:    ua.cluster.ClusterID,
		ProjectID:    ua.cluster.ProjectID,
		ResourceName: ua.cluster.ClusterName,
	})
	if err != nil {
		blog.Errorf("upgrade node[%s] CreateOperationLog failed: %v", req.ClusterID, err)
	}

	ua.resp.Data.Task = ua.task
	ua.setResp(common.BcsErrClusterManagerSuccess, common.BcsErrClusterManagerSuccessStr)
}

// upgradeNodeToCluster build & dispatch upgrade node task
func (ua *UpgradeNodeAction) upgradeNodeToCluster() error {
	// 获取集群与云厂商信息, 用于构建升级任务
	cluster, err := ua.model.GetCluster(ua.ctx, ua.req.ClusterID)
	if err != nil {
		blog.Errorf("get cluster[%s] failed, %s", ua.req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return err
	}
	ua.cluster = cluster

	if err := ua.validate(cluster); err != nil {
		blog.Errorf(err.Error())
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return err
	}

	cloud, err := actions.GetCloudByCloudID(ua.model, cluster.Provider)
	if err != nil {
		blog.Errorf("get cloud[%s] failed, %s", cluster.Provider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}
	ua.cloud = cloud

	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     cloud,
		AccountID: cluster.CloudAccountID,
	})
	if err != nil {
		blog.Errorf("get credential for cloud[%s] failed, %s", cluster.Provider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}
	cmOption.Region = cluster.Region

	// 获取云厂商任务管理器, 构建升级节点任务(包含 steps)
	taskMgr, err := cloudprovider.GetTaskManager(cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get task manager for cloud[%s] failed, %s", cloud.CloudProvider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}

	// 根据请求节点 IP 获取完整 node 结构, 通过 nodes 参数传入(不通过 opt 传 NodeID/NodeIP)
	if err := ua.transCloudNode(); err != nil {
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}

	if err := ua.updateNodesStatus(common.StatusUpgrading, ua.upgradeNodeIPs()); err != nil {
		blog.Errorf("UpgradeNodeAction updateNodesStatus failed: %v", err)
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return err
	}

	groups := groupUpgradeNodesByVersion(ua.nodes, ua.nodeIPToVersion)
	if len(groups) == 0 {
		err := fmt.Errorf("upgrade nodes failed, node groups empty")
		blog.Errorf(err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}

	tasks := make([]*cmproto.Task, 0, len(groups))
	for _, group := range groups {
		task, err := taskMgr.BuildUpgradeNodeTask(cluster, group.nodes, &cloudprovider.UpgradeNodeOption{
			CommonOption:       *cmOption,
			Cluster:            cluster,
			Cloud:              cloud,
			TargetVersion:      ua.req.TargetVersion,
			NodeVersion:        group.nodeVersion,
			Operator:           ua.req.Operator,
			MaxNotReadyPercent: ua.req.MaxNotReadyPercent,
			UpgradeRunTime:     ua.req.UpgradeRunTime,
		})
		if err != nil {
			blog.Errorf("build upgrade node task for cluster[%s] failed, %s", ua.req.ClusterID, err.Error())
			ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
			return err
		}
		tasks = append(tasks, task)
	}

	for _, task := range tasks {
		if err := ua.model.CreateTask(ua.ctx, task); err != nil {
			blog.Errorf("save upgrade node task for cluster %s failed, %s", ua.req.ClusterID, err.Error())
			ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
			return err
		}

		if err := taskserver.GetTaskServer().Dispatch(task); err != nil {
			blog.Errorf("dispatch upgrade node task for cluster %s failed, %s", ua.req.ClusterID, err.Error())
			ua.setResp(common.BcsErrClusterManagerTaskErr, err.Error())
			return err
		}
	}

	ua.task = tasks[0]
	return nil
}

// transCloudNode by req nodeIPs trans to complete cloud node structure
func (ua *UpgradeNodeAction) transCloudNode() error {
	nodeIPs := upgradeNodeIPsFromReq(ua.req.Nodes)

	nodeMgr, err := cloudprovider.GetNodeMgr(ua.cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cloudprovider %s NodeManager for upgrade nodes %v of Cluster %s failed, %s",
			ua.cloud.CloudProvider, nodeIPs, ua.req.ClusterID, err.Error())
		return err
	}
	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     ua.cloud,
		AccountID: ua.cluster.CloudAccountID,
	})
	if err != nil {
		blog.Errorf("get credential for cloudprovider %s/%s when upgrade nodes %v of cluster %s failed, %s",
			ua.cloud.CloudID, ua.cloud.CloudProvider, nodeIPs, ua.req.ClusterID, err.Error())
		return err
	}
	cmOption.Region = ua.cluster.Region

	nodeList, err := nodeMgr.ListNodesByIP(nodeIPs, &cloudprovider.ListNodesOption{
		Common: cmOption,
	})
	if err != nil {
		blog.Errorf("upgrade node %v of Cluster %s ListNodesByIP failed, %s",
			nodeIPs, ua.req.ClusterID, err.Error())
		return err
	}
	if len(nodeList) == 0 {
		blog.Errorf("upgrade node %v of Cluster %s failed, all Nodes are not under control",
			nodeIPs, ua.req.ClusterID)
		return fmt.Errorf("upgrade node %v of Cluster %s failed, all Nodes are not under control",
			nodeIPs, ua.req.ClusterID)
	}

	ua.nodes = nodeList
	blog.Infof("upgrade nodes %v of Cluster %s trans to complete nodes successfully",
		nodeIPs, ua.req.ClusterID)
	return nil
}

// updateNodesStatus 更新指定 IP 列表节点的状态(升级节点流程: 置为升级中)
func (ua *UpgradeNodeAction) updateNodesStatus(status string, ips []string) error {
	for i := range ips {
		node, err := ua.model.GetNodeByIP(ua.ctx, ips[i])
		if err != nil {
			if errors.Is(err, drivers.ErrTableRecordNotFound) {
				blog.Infof("UpgradeNodeAction GetNodeByIP[%s] not exist", ips[i])
				continue
			}
			errMsg := fmt.Sprintf("UpgradeNodeAction GetNodeByIP[%s] failed: %v", ips[i], err)
			blog.Errorf(errMsg)
			return errors.New(errMsg)
		}
		node.Status = status
		err = ua.model.UpdateNode(ua.ctx, node)
		if err != nil {
			errMsg := fmt.Sprintf("UpgradeNodeAction UpdateNode[%s] failed: %v", ips[i], err)
			blog.Errorf(errMsg)
			return errors.New(errMsg)
		}
	}

	return nil
}

// upgradeNodeVersionGroup 按节点当前版本聚合待升级节点
type upgradeNodeVersionGroup struct {
	nodeVersion string
	nodes       []*cmproto.Node
}

// initUpgradeNodeVersionMap 校验请求节点信息
func initUpgradeNodeVersionMap(nodes []*cmproto.UpgradeNodeItem) error {
	ipSet := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		if node == nil || node.GetNodeIP() == "" {
			return fmt.Errorf("upgrade node request contains empty nodeIP")
		}
		if node.GetNodeVersion() == "" {
			return fmt.Errorf("node[%s] current version is empty", node.GetNodeIP())
		}
		if _, ok := ipSet[node.GetNodeIP()]; ok {
			return fmt.Errorf("duplicate nodeIP[%s] in upgrade node request", node.GetNodeIP())
		}
		ipSet[node.GetNodeIP()] = struct{}{}
	}
	return nil
}

// buildUpgradeNodeVersionMap 构建节点IP到当前版本的映射
func buildUpgradeNodeVersionMap(nodes []*cmproto.UpgradeNodeItem) map[string]string {
	nodeIPToVersion := make(map[string]string, len(nodes))
	for _, node := range nodes {
		if node == nil || node.GetNodeIP() == "" {
			continue
		}
		nodeIPToVersion[node.GetNodeIP()] = node.GetNodeVersion()
	}
	return nodeIPToVersion
}

// upgradeNodeIPsFromReq 获取请求中的节点IP列表
func upgradeNodeIPsFromReq(nodes []*cmproto.UpgradeNodeItem) []string {
	nodeIPs := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if node == nil || node.GetNodeIP() == "" {
			continue
		}
		nodeIPs = append(nodeIPs, node.GetNodeIP())
	}
	return nodeIPs
}

// groupUpgradeNodesByVersion 按节点当前版本对完整节点结构分组
func groupUpgradeNodesByVersion(nodes []*cmproto.Node, nodeIPToVersion map[string]string) []*upgradeNodeVersionGroup {
	groupMap := make(map[string][]*cmproto.Node)
	versions := make([]string, 0)

	for _, node := range nodes {
		if node == nil || node.InnerIP == "" {
			continue
		}
		version := nodeIPToVersion[node.InnerIP]
		if version == "" {
			continue
		}
		if _, ok := groupMap[version]; !ok {
			versions = append(versions, version)
		}
		groupMap[version] = append(groupMap[version], node)
	}

	groups := make([]*upgradeNodeVersionGroup, 0, len(versions))
	for _, version := range versions {
		groupNodes := groupMap[version]
		if len(groupNodes) == 0 {
			continue
		}
		groups = append(groups, &upgradeNodeVersionGroup{
			nodeVersion: version,
			nodes:       groupNodes,
		})
	}
	return groups
}

// upgradeNodeIPs 获取当前 action 中所有待升级节点IP
func (ua *UpgradeNodeAction) upgradeNodeIPs() []string {
	return upgradeNodeIPsFromReq(ua.req.Nodes)
}

// upgradeNodeVersions 获取当前 action 中所有待升级节点的去重当前版本
func (ua *UpgradeNodeAction) upgradeNodeVersions() []string {
	versionSet := make(map[string]struct{}, len(ua.req.Nodes))
	versions := make([]string, 0, len(ua.req.Nodes))
	for _, node := range ua.req.Nodes {
		if node == nil || node.GetNodeVersion() == "" {
			continue
		}
		version := node.GetNodeVersion()
		if _, ok := versionSet[version]; ok {
			continue
		}
		versionSet[version] = struct{}{}
		versions = append(versions, version)
	}
	return versions
}

// UpgradeClusterAllAction action for one-click upgrading cluster nodes
type UpgradeClusterAllAction struct {
	ctx context.Context

	model store.ClusterManagerModel
	req   *cmproto.UpgradeClusterAllRequest
	resp  *cmproto.UpgradeClusterAllResponse

	k8sOp   *clusterops.K8SOperator
	cluster *cmproto.Cluster
	cloud   *cmproto.Cloud
	task    *cmproto.Task

	nodes []*cmproto.Node
}

// NewUpgradeClusterAllAction create action for one-click upgrading cluster nodes
func NewUpgradeClusterAllAction(model store.ClusterManagerModel,
	k8sOp *clusterops.K8SOperator) *UpgradeClusterAllAction {
	return &UpgradeClusterAllAction{
		model: model,
		k8sOp: k8sOp,
	}
}

func (ua *UpgradeClusterAllAction) setResp(code uint32, msg string) {
	ua.resp.Code = code
	ua.resp.Message = msg
	ua.resp.Result = (code == common.BcsErrClusterManagerSuccess)
}

func (ua *UpgradeClusterAllAction) validate(cluster *cmproto.Cluster, workerNodeIPs []string) error {
	if cluster.Status != common.StatusRunning {
		return fmt.Errorf("cluster[%s] current status %s, not allow upgrade cluster all",
			cluster.ClusterID, cluster.Status)
	}
	for _, ip := range workerNodeIPs {
		checkNode, nodeErr := ua.model.GetNodeByIP(ua.ctx, ip)
		if nodeErr == nil && checkNode != nil && checkNode.ClusterID != ua.cluster.ClusterID {
			blog.Errorf("upgrade cluster all node[%s] of Cluster %s belongs to cluster[%s], not allow upgrade",
				ip, ua.req.ClusterID, checkNode.ClusterID)
			return fmt.Errorf("upgrade cluster all node[%s] of Cluster %s belongs to cluster[%s], not allow upgrade",
				ip, ua.req.ClusterID, checkNode.ClusterID)
		}
	}

	// 一键升级集群节点白名单校验: 若 cloud 配置了允许一键升级集群节点的集群名单, 仅名单内集群允许调用
	if confInfo := ua.cloud.GetConfInfo(); confInfo != nil && len(confInfo.WhiteClusterUpgradeAllName) > 0 {
		if !utils.StringInSlice(cluster.ClusterName, confInfo.WhiteClusterUpgradeAllName) {
			blog.Errorf("cluster[%s] name[%s] not in whiteClusterUpgradeAllName, not allow upgrade cluster all",
				cluster.ClusterID, cluster.ClusterName)
			return fmt.Errorf("cluster[%s] name[%s] not in whiteClusterUpgradeAllName, not allow upgrade cluster all",
				cluster.ClusterID, cluster.ClusterName)
		}
	}
	return nil
}

// Handle handle one-click upgrading cluster nodes
func (ua *UpgradeClusterAllAction) Handle(
	ctx context.Context, req *cmproto.UpgradeClusterAllRequest, resp *cmproto.UpgradeClusterAllResponse) {
	if req == nil || resp == nil {
		blog.Errorf("upgrade cluster all failed, req or resp is empty")
		return
	}
	ua.ctx = ctx
	ua.req = req
	ua.resp = resp
	ua.resp.Data = &cmproto.UpgradeClusterAllInfo{}

	if err := req.Validate(); err != nil {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	if req.ClusterID == "" {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "clusterID is empty")
		return
	}
	if req.TargetVersion == "" {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, "targetVersion is empty")
		return
	}
	if versionBelow124(req.CurrentVersion) {
		ua.setResp(common.BcsErrClusterManagerInvalidParameter,
			i18n.Tf(ua.ctx, "{{.Below124UpgradeBlockReason}}"))
		return
	}

	// 构建并下发一键升级集群节点任务
	if err := ua.upgradeClusterAll(); err != nil {
		return
	}

	// 记录操作日志
	err := ua.model.CreateOperationLog(ua.ctx, &cmproto.OperationLog{
		ResourceType: common.Cluster.String(),
		ResourceID:   ua.cluster.ClusterID,
		TaskID:       ua.task.TaskID,
		Message: fmt.Sprintf("集群%s一键升级集群节点版本 %s → %s",
			ua.cluster.ClusterID, req.CurrentVersion, req.TargetVersion),
		CreateTime:   time.Now().UTC().Format(time.RFC3339),
		ClusterID:    ua.cluster.ClusterID,
		ProjectID:    ua.cluster.ProjectID,
		ResourceName: ua.cluster.ClusterName,
		OpUser:       req.Operator,
	})
	if err != nil {
		blog.Errorf("upgrade cluster all[%s] CreateOperationLog failed: %v", req.ClusterID, err)
	}

	ua.resp.Data.TaskID = ua.task
	ua.setResp(common.BcsErrClusterManagerSuccess, common.BcsErrClusterManagerSuccessStr)
}

// upgradeClusterAll build & dispatch one-click upgrading cluster nodes task
func (ua *UpgradeClusterAllAction) upgradeClusterAll() error {
	// 获取集群与云厂商信息, 用于构建升级任务
	cluster, err := ua.model.GetCluster(ua.ctx, ua.req.ClusterID)
	if err != nil {
		blog.Errorf("get cluster[%s] failed, %s", ua.req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return err
	}
	ua.cluster = cluster
	if versionBelow124(cluster.GetClusterBasicSettings().GetVersion()) {
		errMsg := i18n.Tf(ua.ctx, "{{.Below124UpgradeBlockReason}}")
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, errMsg)
		return errors.New(errMsg)
	}

	cloud, err := actions.GetCloudByCloudID(ua.model, cluster.Provider)
	if err != nil {
		blog.Errorf("get cloud[%s] failed, %s", cluster.Provider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}
	ua.cloud = cloud

	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     cloud,
		AccountID: cluster.CloudAccountID,
	})
	if err != nil {
		blog.Errorf("get credential for cloud[%s] failed, %s", cluster.Provider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}
	cmOption.Region = cluster.Region

	// 获取云厂商任务管理器, 构建升级任务(包含 steps)
	taskMgr, err := cloudprovider.GetTaskManager(cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get task manager for cloud[%s] failed, %s", cloud.CloudProvider, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}

	// 获取集群内全部 worker 节点 IP 列表(默认升级全部节点)
	workerNodeIPs, errNode := ua.listWorkerNodeIPs(ua.ctx, cluster)
	if errNode != nil {
		blog.Errorf("list cluster[%s] worker nodes failed, %s", cluster.ClusterID, errNode.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, errNode.Error())
		return errNode
	}

	// 校验集群状态与节点归属(在构建任务之前)
	if err := ua.validate(cluster, workerNodeIPs); err != nil {
		blog.Errorf(err.Error())
		ua.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return err
	}

	// 根据 worker 节点 IP 获取完整 node 结构, 通过 nodes 参数传入(不通过 opt 传 NodeID/NodeIP)
	if err := ua.transCloudNode(workerNodeIPs); err != nil {
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}

	// 下发一键升级任务前, 将待升级节点状态置为升级中(与升级节点流程保持一致)
	if err := ua.updateNodesStatus(common.StatusUpgrading, workerNodeIPs); err != nil {
		blog.Errorf("UpgradeClusterAllAction updateNodesStatus failed: %v", err)
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return err
	}

	// 构建并下发一键升级集群节点任务
	task, err := taskMgr.BuildUpgradeClusterAllTask(cluster, ua.nodes, &cloudprovider.UpgradeClusterAllOption{
		CommonOption:       *cmOption,
		Cluster:            cluster,
		Cloud:              cloud,
		TargetVersion:      ua.req.TargetVersion,
		Operator:           ua.req.Operator,
		ExtraArgs:          ua.req.ExtraArgs,
		WorkerNodeIPs:      workerNodeIPs,
		MaxNotReadyPercent: ua.req.MaxNotReadyPercent,
		UpgradeRunTime:     ua.req.UpgradeRunTime,
	})
	if err != nil {
		blog.Errorf("build upgrade cluster all task for cluster[%s] failed, %s", ua.req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return err
	}
	if err := ua.model.CreateTask(ua.ctx, task); err != nil {
		blog.Errorf("save upgrade cluster all task for cluster %s failed, %s", ua.req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerDBOperation, err.Error())
		return err
	}
	if err := taskserver.GetTaskServer().Dispatch(task); err != nil {
		blog.Errorf("dispatch upgrade cluster all task for cluster %s failed, %s", ua.req.ClusterID, err.Error())
		ua.setResp(common.BcsErrClusterManagerTaskErr, err.Error())
		return err
	}

	// 升级 task 已开始, 集群置为升级中
	cluster.Status = common.StatusUpgrading
	if err := ua.model.UpdateCluster(ua.ctx, cluster); err != nil {
		blog.Errorf("update cluster[%s] status to Upgrading failed, %s", cluster.ClusterID, err.Error())
	}

	ua.task = task
	return nil
}

func (ua *UpgradeClusterAllAction) listWorkerNodeIPs(
	ctx context.Context, cluster *cmproto.Cluster) ([]string, error) {
	cmNodes, err := GetClusterStatusNodes(ua.model, cluster,
		[]string{common.StatusRunning, common.StatusInitialization})
	if err != nil {
		return nil, err
	}

	workerIPs := make([]string, 0)
	for i := range cmNodes {
		node := transNodeToClusterNode(ua.model, cmNodes[i])
		if node.InnerIP != "" {
			workerIPs = append(workerIPs, node.InnerIP)
		}
	}
	return workerIPs, nil
}

// transCloudNode by worker node IPs trans to complete cloud node structure
func (ua *UpgradeClusterAllAction) transCloudNode(ips []string) error {
	nodeMgr, err := cloudprovider.GetNodeMgr(ua.cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cloudprovider %s NodeManager for upgrade cluster all %v of Cluster %s failed, %s",
			ua.cloud.CloudProvider, ips, ua.req.ClusterID, err.Error())
		return err
	}
	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     ua.cloud,
		AccountID: ua.cluster.CloudAccountID,
	})
	if err != nil {
		blog.Errorf("get credential for cloudprovider %s/%s when upgrade cluster all %v of cluster %s failed, %s",
			ua.cloud.CloudID, ua.cloud.CloudProvider, ips, ua.req.ClusterID, err.Error())
		return err
	}
	cmOption.Region = ua.cluster.Region

	nodeList, err := nodeMgr.ListNodesByIP(ips, &cloudprovider.ListNodesOption{
		Common: cmOption,
	})
	if err != nil {
		blog.Errorf("upgrade cluster all %v of Cluster %s ListNodesByIP failed, %s",
			ips, ua.req.ClusterID, err.Error())
		return err
	}
	if len(nodeList) == 0 {
		blog.Errorf("upgrade cluster all %v of Cluster %s failed, all Nodes are not under control",
			ips, ua.req.ClusterID)
		return fmt.Errorf("upgrade cluster all %v of Cluster %s failed, all Nodes are not under control",
			ips, ua.req.ClusterID)
	}

	ua.nodes = nodeList
	blog.Infof("upgrade cluster all %v of Cluster %s trans to complete nodes successfully",
		ips, ua.req.ClusterID)
	return nil
}

// updateNodesStatus 更新指定 IP 列表节点的状态(一键升级流程: 置为升级中)
func (ua *UpgradeClusterAllAction) updateNodesStatus(status string, ips []string) error {
	for i := range ips {
		node, err := ua.model.GetNodeByIP(ua.ctx, ips[i])
		if err != nil {
			if errors.Is(err, drivers.ErrTableRecordNotFound) {
				blog.Infof("UpgradeClusterAllAction GetNodeByIP[%s] not exist", ips[i])
				continue
			}
			errMsg := fmt.Sprintf("UpgradeClusterAllAction GetNodeByIP[%s] failed: %v", ips[i], err)
			blog.Errorf(errMsg)
			return errors.New(errMsg)
		}
		node.Status = status
		err = ua.model.UpdateNode(ua.ctx, node)
		if err != nil {
			errMsg := fmt.Sprintf("UpgradeClusterAllAction UpdateNode[%s] failed: %v", ips[i], err)
			blog.Errorf(errMsg)
			return errors.New(errMsg)
		}
	}

	return nil
}
