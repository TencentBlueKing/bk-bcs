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

// Package tasks implements background task steps for Zenlayer ZKS.
package tasks

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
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
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// RegisterClusterKubeConfigTask retrieves the long-term ZKS kubeconfig and registers cluster credentials.
func RegisterClusterKubeConfigTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("RegisterClusterKubeConfigTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("RegisterClusterKubeConfigTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start register cluster kubeconfig connection")

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("RegisterClusterKubeConfigTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	err = importClusterCredential(basicInfo)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("import cluster credential failed [%s]", err))
		blog.Errorf("RegisterClusterKubeConfigTask[%s]: importClusterCredential failed: %v", taskID, err)
		retErr := fmt.Errorf("importClusterCredential failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		_ = cloudprovider.UpdateClusterErrMessage(clusterID, fmt.Sprintf("import cluster[%s] credential failed: %v",
			clusterID, err.Error()))
		return retErr
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"register cluster kubeconfig connection successful")

	if err := state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("RegisterClusterKubeConfigTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

// ImportClusterNodesTask imports running ZKS worker nodes into cluster-manager storage.
func ImportClusterNodesTask(taskID string, stepName string) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil {
		return err
	}
	if step == nil {
		blog.Infof("ImportClusterNodesTask[%s]: current step[%s] successful and skip", taskID, stepName)
		return nil
	}
	blog.Infof("ImportClusterNodesTask[%s]: task %s run step %s, system: %s, old state: %s, params %v",
		taskID, taskID, stepName, step.System, step.Status, step.Params)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"start import cluster nodes")

	clusterID := step.Params[cloudprovider.ClusterIDKey.String()]
	cloudID := step.Params[cloudprovider.CloudIDKey.String()]

	basicInfo, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: clusterID,
		CloudID:   cloudID,
	})
	if err != nil {
		blog.Errorf("ImportClusterNodesTask[%s]: getClusterDependBasicInfo failed: %v", taskID, err)
		retErr := fmt.Errorf("getClusterDependBasicInfo failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		return retErr
	}

	nodeIPs, nodeIPv6s, err := importClusterInstances(basicInfo)
	if err != nil {
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("import cluster instances failed [%s]", err))
		blog.Errorf("ImportClusterNodesTask[%s]: importClusterInstances failed: %v", taskID, err)
		retErr := fmt.Errorf("importClusterInstances failed, %s", err.Error())
		_ = state.UpdateStepFailure(start, stepName, retErr)
		_ = cloudprovider.UpdateClusterErrMessage(clusterID, fmt.Sprintf("import cluster[%s] nodes failed: %v",
			clusterID, err.Error()))
		return retErr
	}

	if len(nodeIPs) > 0 {
		state.Task.NodeIPList = nodeIPs
		state.Task.CommonParams[cloudprovider.WorkerNodeIPsKey.String()] = strings.Join(nodeIPs, ",")
		state.Task.CommonParams[cloudprovider.NodeIPsKey.String()] = strings.Join(nodeIPs, ",")
	}
	if len(nodeIPv6s) > 0 {
		state.Task.CommonParams[cloudprovider.NodeIPv6sKey.String()] = strings.Join(nodeIPv6s, ",")
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		"import cluster instances successful")

	if err := state.UpdateStepSucc(start, stepName); err != nil {
		blog.Errorf("ImportClusterNodesTask[%s] task %s %s update to storage fatal", taskID, taskID, stepName)
		return err
	}
	return nil
}

func importClusterCredential(data *cloudprovider.CloudDependBasicInfo) error {
	isExtranet := data.Cluster.GetExtraInfo()[icommon.ImportType] != icommon.InterImport
	return importClusterCredentialWithMode(data, isExtranet)
}

func importClusterCredentialWithMode(data *cloudprovider.CloudDependBasicInfo, isExtranet bool) error {
	cli, err := api.NewZKSClient(data.CmOption)
	if err != nil {
		return err
	}

	rawKubeConfig, err := cli.GetClusterKubeConfig(data.Cluster.SystemID, isExtranet, false)
	if err != nil {
		return err
	}

	config, err := api.CheckClusterKubeConfig(rawKubeConfig)
	if err != nil {
		return err
	}

	encrypted, err := encrypt.Encrypt(nil, rawKubeConfig)
	if err != nil {
		return fmt.Errorf("encrypt ZKS kubeconfig failed: %w", err)
	}
	data.Cluster.KubeConfig = encrypted

	if err = cloudprovider.UpdateCluster(data.Cluster); err != nil {
		return fmt.Errorf("save ZKS kubeconfig failed: %w", err)
	}
	if err = cloudprovider.UpdateClusterCredentialByConfig(data.Cluster.ClusterID, config); err != nil {
		return fmt.Errorf("register ZKS cluster credential failed: %w", err)
	}

	return nil
}

func importClusterInstances(data *cloudprovider.CloudDependBasicInfo) ([]string, []string, error) {
	cli, err := api.NewZKSClient(data.CmOption)
	if err != nil {
		return nil, nil, err
	}

	items, err := cli.ListClusterNodes(data.Cluster.SystemID)
	if err != nil {
		return nil, nil, err
	}

	nodeIPs, nodeIPv6s := importClusterNodesToCM(
		context.Background(), cloudprovider.GetStorageModel(), data.Cluster, items)
	return nodeIPs, nodeIPv6s, nil
}

type nodeStore interface {
	GetNodeByIP(ctx context.Context, ip string) (*proto.Node, error)
	CreateNode(ctx context.Context, node *proto.Node) error
	UpdateNode(ctx context.Context, node *proto.Node) error
}

func importClusterNodesToCM(ctx context.Context, model nodeStore,
	cls *proto.Cluster, items []*zks.NodeInfo) ([]string, []string) {
	nodeIPs := make([]string, 0)
	nodeIPv6s := make([]string, 0)

	for _, item := range items {
		if item == nil || utils.StringPtrToString(item.NodeStatus) != api.NodeStatusRunning {
			continue
		}
		node, ok := buildClusterNode(cls, item)
		if !ok {
			blog.Warnf("importClusterNodesToCM[%s] skip node[%s]: missing nodeID or innerIP",
				cls.ClusterID, utils.StringPtrToString(item.NodeName))
			continue
		}

		if node.InnerIP != "" {
			nodeIPs = append(nodeIPs, node.InnerIP)
		}
		if node.InnerIPv6 != "" {
			nodeIPv6s = append(nodeIPv6s, node.InnerIPv6)
		}

		if node.InnerIP == "" {
			// Storage lookup is indexed by InnerIP; skip DB persistence for IPv6-only nodes.
			continue
		}

		existing, err := model.GetNodeByIP(ctx, node.InnerIP)
		if err != nil && !errors.Is(err, drivers.ErrTableRecordNotFound) {
			blog.Errorf("importClusterNodesToCM[%s] GetNodeByIP[%s] failed: %v",
				cls.ClusterID, node.InnerIP, err)
			continue
		}
		if existing == nil {
			if err = model.CreateNode(ctx, node); err != nil {
				blog.Errorf("importClusterNodesToCM[%s] CreateNode[%s] failed: %v",
					cls.ClusterID, node.InnerIP, err)
			}
			continue
		}
		if err = model.UpdateNode(ctx, node); err != nil {
			blog.Errorf("importClusterNodesToCM[%s] UpdateNode[%s] failed: %v",
				cls.ClusterID, node.InnerIP, err)
		}
	}

	return nodeIPs, nodeIPv6s
}

func buildClusterNode(cls *proto.Cluster, item *zks.NodeInfo) (*proto.Node, bool) {
	nodeID := utils.StringPtrToString(item.InstanceId)
	if nodeID == "" {
		nodeID = utils.StringPtrToString(item.NodeId)
	}

	node := &proto.Node{
		ClusterID:    cls.ClusterID,
		Region:       cls.Region,
		VPC:          cls.VpcID,
		NodeID:       nodeID,
		NodeName:     utils.StringPtrToString(item.NodeName),
		InstanceType: utils.StringPtrToString(item.InstanceType),
		ZoneID:       utils.StringPtrToString(item.ZoneId),
		Status:       icommon.StatusRunning,
	}

	for _, ip := range item.IpAddresses {
		addr, err := netip.ParseAddr(ip)
		if err != nil {
			continue
		}
		if addr.Is4() && node.InnerIP == "" {
			node.InnerIP = ip
		}
		if addr.Is6() && node.InnerIPv6 == "" {
			node.InnerIPv6 = ip
		}
	}

	if node.NodeID == "" || (node.InnerIP == "" && node.InnerIPv6 == "") {
		return nil, false
	}
	return node, true
}
