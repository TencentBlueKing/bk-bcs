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
	"slices"
	"strconv"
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

const defaultContainerNetworkType = "VPC_NATIVE"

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

	syncClusterMetaFromZKS(cls, info, opt.Area)
	return nil
}

// UpdateClusterCloudInfo updates cluster cloud configuration.
func (c *CloudInfoManager) UpdateClusterCloudInfo(cls *proto.Cluster) error {
	if c == nil || cls == nil {
		return fmt.Errorf("%s UpdateClusterCloudInfo request is empty", cloudName)
	}
	return nil
}

func syncClusterMetaFromZKS(cls *proto.Cluster, info *zks.ClusterInfo, area *proto.CloudArea) {
	if cls == nil || info == nil {
		return
	}
	if clusterID := utils.StringPtrToString(info.ClusterId); clusterID != "" {
		cls.SystemID = clusterID
	}
	cls.ManageType = common.ClusterManageTypeManaged
	cls.NetworkType = common.ClusterUnderlayNetwork
	if vpcID := utils.StringPtrToString(info.VpcId); vpcID != "" {
		cls.VpcID = vpcID
	}

	clusterBasicSettingByZKS(cls, info, area)
	clusterAdvanceSettingByZKS(cls, info)
	clusterNetworkSettingByZKS(cls, info)
	if cls.NodeSettings == nil {
		cls.NodeSettings = &proto.NodeSetting{}
	}
	if info.NatGatewayEnabled != nil {
		if cls.ExtraInfo == nil {
			cls.ExtraInfo = make(map[string]string)
		}
		cls.ExtraInfo["natGatewayEnabled"] = strconv.FormatBool(*info.NatGatewayEnabled)
	}
}

func clusterBasicSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo, area *proto.CloudArea) {
	if cls.ClusterBasicSettings == nil {
		cls.ClusterBasicSettings = &proto.ClusterBasicSetting{}
	}
	basic := cls.ClusterBasicSettings
	version := utils.StringPtrToString(info.CurrentVersion)
	if version == "" {
		version = utils.StringPtrToString(info.InitVersion)
	}
	if version != "" {
		basic.Version = version
		basic.VersionName = version
	}
	if spec := utils.StringPtrToString(info.ClusterSpec); spec != "" {
		basic.ClusterLevel = spec
	}
	if area != nil {
		basic.Area = area
	}
	if subnetID := utils.StringPtrToString(info.SubnetId); subnetID != "" {
		basic.SubnetID = subnetID
	}
}

func clusterAdvanceSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
	if cls.ClusterAdvanceSettings == nil {
		cls.ClusterAdvanceSettings = &proto.ClusterAdvanceSetting{}
	}
	advance := cls.ClusterAdvanceSettings
	if proxyMode := utils.StringPtrToString(info.ProxyMode); proxyMode != "" {
		advance.IPVS = strings.EqualFold(proxyMode, common.Ipvs)
	}
	if networkType := utils.StringPtrToString(info.ContainerNetworkType); networkType != "" {
		advance.NetworkType = networkType
	} else if advance.NetworkType == "" {
		advance.NetworkType = defaultContainerNetworkType
	}

	group := utils.StringPtrToString(info.SecurityGroupId)
	if info.EndpointPublicAccess != nil || group != "" {
		if advance.ClusterConnectSetting == nil {
			advance.ClusterConnectSetting = &proto.ClusterConnectSetting{}
		}
		connect := advance.ClusterConnectSetting
		if info.EndpointPublicAccess != nil {
			connect.IsExtranet = *info.EndpointPublicAccess
		}
		if group != "" {
			connect.SecurityGroup = group
		}
	}
}

func clusterNetworkSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
	if cls.NetworkSettings == nil {
		cls.NetworkSettings = &proto.NetworkSetting{}
	}
	networkSettings := cls.NetworkSettings
	if subnetCIDR := utils.StringPtrToString(info.SubnetCidr); subnetCIDR != "" {
		networkSettings.ClusterIPv4CIDR = subnetCIDR
	}
	if info.PodSubnets != nil {
		podSubnets := make([]string, 0, len(info.PodSubnets))
		for _, subnet := range info.PodSubnets {
			if subnet == nil {
				continue
			}
			id := utils.StringPtrToString(subnet.SubnetId)
			if id != "" && !slices.Contains(podSubnets, id) {
				podSubnets = append(podSubnets, id)
			}
		}
		networkSettings.EniSubnetIDs = podSubnets
	}

	if serviceCIDR := utils.StringPtrToString(info.ServiceCidr); serviceCIDR != "" {
		networkSettings.ServiceIPv4CIDR = serviceCIDR
		maxServiceNum, err := utils.ConvertCIDRToStep(serviceCIDR)
		if err != nil {
			blog.Warnf("zenlayer clusterNetworkSettingByZKS parse serviceCidr[%s] failed: %v", serviceCIDR, err)
		} else {
			networkSettings.MaxServiceNum = maxServiceNum
		}
	}
}
