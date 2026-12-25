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

package zenlayer

import (
	"fmt"
	"sync"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

var cloudInfoMgr sync.Once

func init() {
	cloudInfoMgr.Do(func() {
		cloudprovider.InitCloudInfoManager(cloudName, &CloudInfoManager{})
	})
}

// CloudInfoManager implements cloudprovider.CloudInfoManager for Zenlayer ZKS.
type CloudInfoManager struct{}

// InitCloudClusterDefaultInfo initializes default cluster configuration for cluster creation.
func (c *CloudInfoManager) InitCloudClusterDefaultInfo(cls *proto.Cluster,
	opt *cloudprovider.InitClusterConfigOption) error {
	if c == nil || cls == nil {
		return fmt.Errorf("%s InitCloudClusterDefaultInfo request is empty", cloudName)
	}
	if opt == nil || opt.Cloud == nil {
		return fmt.Errorf("%s InitCloudClusterDefaultInfo option is empty", cloudName)
	}

	if cls.ManageType == "" {
		cls.ManageType = common.ClusterManageTypeManaged
	}
	if cls.NetworkType == "" {
		cls.NetworkType = common.ClusterUnderlayNetwork
	}
	if cls.ClusterBasicSettings == nil {
		cls.ClusterBasicSettings = &proto.ClusterBasicSetting{}
	}
	if cls.ClusterAdvanceSettings == nil {
		cls.ClusterAdvanceSettings = &proto.ClusterAdvanceSetting{}
	}
	if cls.ClusterAdvanceSettings.NetworkType == "" {
		cls.ClusterAdvanceSettings.NetworkType = api.DefaultContainerNetworkType
	}
	if cls.ClusterAdvanceSettings.ClusterConnectSetting == nil {
		cls.ClusterAdvanceSettings.ClusterConnectSetting = &proto.ClusterConnectSetting{}
	}
	if cls.NetworkSettings == nil {
		cls.NetworkSettings = &proto.NetworkSetting{}
	}
	if cls.NodeSettings == nil {
		cls.NodeSettings = &proto.NodeSetting{}
	}
	return nil
}

// SyncClusterCloudInfo synchronizes cluster metadata from Zenlayer ZKS before import.
func (c *CloudInfoManager) SyncClusterCloudInfo(cls *proto.Cluster,
	opt *cloudprovider.SyncClusterCloudInfoOption) error {
	if c == nil || cls == nil {
		return fmt.Errorf("%s SyncClusterCloudInfo request is empty", cloudName)
	}
	if opt == nil || opt.Cloud == nil || opt.Common == nil || opt.ImportMode == nil {
		return fmt.Errorf("%s SyncClusterCloudInfo option is empty", cloudName)
	}

	cli, err := api.NewZKSClient(opt.Common)
	if err != nil {
		return fmt.Errorf("%s SyncClusterCloudInfo NewZKSClient failed: %w", cloudName, err)
	}

	info, err := cli.GetClusterDetail(opt.ImportMode.GetCloudID())
	if err != nil {
		return fmt.Errorf("%s SyncClusterCloudInfo GetClusterDetail failed: %w", cloudName, err)
	}
	if utils.StringPtrToString(info.RegionId) != cls.Region {
		return fmt.Errorf("%s SyncClusterCloudInfo cluster[%s] region[%s] does not match %s",
			cloudName, opt.ImportMode.GetCloudID(), utils.StringPtrToString(info.RegionId), cls.Region)
	}

	api.SyncClusterMetaFromZKS(cls, info, opt.Area)
	return nil
}

// UpdateClusterCloudInfo updates cluster cloud configuration.
func (c *CloudInfoManager) UpdateClusterCloudInfo(cls *proto.Cluster) error {
	if c == nil || cls == nil {
		return fmt.Errorf("%s UpdateClusterCloudInfo request is empty", cloudName)
	}
	return nil
}
