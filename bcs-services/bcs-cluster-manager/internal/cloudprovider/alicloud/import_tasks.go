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

package alicloud

import (
	"context"
	"errors"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/alicloud/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/encrypt"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/types"
)

func importClusterNodesTask(taskID, stepName string) error {
	return runImportStep(taskID, stepName, func(data *cloudprovider.CloudDependBasicInfo) error {
		client, err := api.NewCSClient(data.CmOption.Account)
		if err != nil {
			return err
		}
		nodes, err := client.ListClusterNodes(data.Cluster.SystemID, data.Cluster.Region)
		if err != nil {
			return err
		}
		ctx := cloudprovider.WithTaskIDForContext(context.Background(), taskID)
		for _, node := range nodes {
			node.ClusterID = data.Cluster.ClusterID
			node.VPC = data.Cluster.VpcID
			if err = cloudprovider.SaveNodeInfoToDB(ctx, node, false); err != nil {
				return err
			}
		}
		return nil
	})
}

func registerClusterKubeConfigTask(taskID, stepName string) error {
	return runImportStep(taskID, stepName, func(data *cloudprovider.CloudDependBasicInfo) error {
		client, err := api.NewCSClient(data.CmOption.Account)
		if err != nil {
			return err
		}
		isExtranet := data.Cluster.GetExtraInfo()[common.ImportType] != common.InterImport
		config, _, err := client.GetImportKubeConfig(data.Cluster.SystemID, data.Cluster.Region, isExtranet)
		if err != nil {
			return err
		}
		if err = checkKubernetesAccess(config); err != nil {
			return err
		}
		credentialConfig, err := currentContextConfig(config)
		if err != nil {
			return err
		}
		data.Cluster.KubeConfig, err = encrypt.Encrypt(nil, config)
		if err != nil {
			return err
		}
		if err = cloudprovider.UpdateCluster(data.Cluster); err != nil {
			return err
		}
		return cloudprovider.UpdateClusterCredentialByConfig(data.Cluster.ClusterID, credentialConfig)
	})
}

// currentContextConfig keeps the credential store's first cluster and user aligned
// with the context that was used to check Kubernetes access.
func currentContextConfig(config string) (*types.Config, error) {
	parsed, err := clientcmd.Load([]byte(config))
	if err != nil {
		return nil, errors.New("alicloud invalid cluster kubeconfig")
	}
	if err = clientcmdapi.MinifyConfig(parsed); err != nil {
		return nil, errors.New("alicloud invalid kubeconfig current context")
	}
	normalized, err := clientcmd.Write(*parsed)
	if err != nil {
		return nil, errors.New("alicloud invalid cluster kubeconfig")
	}
	result, err := types.GetKubeConfigFromYAMLBody(false, types.YamlInput{YamlContent: string(normalized)})
	if err != nil {
		return nil, errors.New("alicloud invalid cluster kubeconfig")
	}
	return result, nil
}

func runImportStep(taskID, stepName string, action func(*cloudprovider.CloudDependBasicInfo) error) error {
	start := time.Now()
	state, step, err := cloudprovider.GetTaskStateAndCurrentStep(taskID, stepName)
	if err != nil || step == nil {
		return err
	}
	data, err := cloudprovider.GetClusterDependBasicInfo(cloudprovider.GetBasicInfoReq{
		ClusterID: step.Params[cloudprovider.ClusterIDKey.String()],
		CloudID:   step.Params[cloudprovider.CloudIDKey.String()],
	})
	if err == nil {
		err = action(data)
	}
	if err != nil {
		_ = state.UpdateStepFailure(start, stepName, err)
		return err
	}
	return state.UpdateStepSucc(start, stepName)
}
