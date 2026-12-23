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
	"strings"
	"sync"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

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

// InitCloudClusterDefaultInfo initializes default cluster configuration.
func (c *CloudInfoManager) InitCloudClusterDefaultInfo(cls *proto.Cluster,
	opt *cloudprovider.InitClusterConfigOption) error {
	return cloudprovider.ErrCloudNotImplemented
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

	syncClusterMetaFromZKS(cls, info, opt.Area)
	return nil
}

// UpdateClusterCloudInfo updates cluster cloud configuration.
func (c *CloudInfoManager) UpdateClusterCloudInfo(cls *proto.Cluster) error {
	return cloudprovider.ErrCloudNotImplemented
}

func syncClusterMetaFromZKS(cls *proto.Cluster, info *zks.ClusterInfo, area *proto.CloudArea) {
	cls.SystemID = utils.StringPtrToString(info.ClusterId)
	cls.ManageType = common.ClusterManageTypeManaged
	cls.VpcID = utils.StringPtrToString(info.VpcId)

	clusterBasicSettingByZKS(cls, info, area)
	clusterAdvanceSettingByZKS(cls, info)
	clusterNetworkSettingByZKS(cls, info)
	cls.NodeSettings = &proto.NodeSetting{}
}

func clusterBasicSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo, area *proto.CloudArea) {
	version := utils.StringPtrToString(info.CurrentVersion)
	cls.ClusterBasicSettings = &proto.ClusterBasicSetting{
		Version:      version,
		VersionName:  version,
		ClusterLevel: utils.StringPtrToString(info.ClusterSpec),
		Area:         area,
	}
}

func clusterAdvanceSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
	cls.ClusterAdvanceSettings = &proto.ClusterAdvanceSetting{
		IPVS:        strings.EqualFold(utils.StringPtrToString(info.ProxyMode), common.Ipvs),
		NetworkType: utils.StringPtrToString(info.ContainerNetworkType),
	}
}

func clusterNetworkSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
	serviceCIDR := utils.StringPtrToString(info.ServiceCidr)
	subnetCIDR := utils.StringPtrToString(info.SubnetCidr)

	networkSettings := &proto.NetworkSetting{
		ClusterIPv4CIDR: subnetCIDR,
		ServiceIPv4CIDR: serviceCIDR,
	}
	if serviceCIDR != "" {
		maxServiceNum, err := utils.ConvertCIDRToStep(serviceCIDR)
		if err != nil {
			blog.Warnf("zenlayer clusterNetworkSettingByZKS parse serviceCidr[%s] failed: %v", serviceCIDR, err)
		} else {
			networkSettings.MaxServiceNum = maxServiceNum
		}
	}
	cls.NetworkSettings = networkSettings
}
