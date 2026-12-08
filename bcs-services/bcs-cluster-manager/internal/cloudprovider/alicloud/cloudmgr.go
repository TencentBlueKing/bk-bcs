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
	"errors"
	"strings"

	cs "github.com/alibabacloud-go/cs-20151215/v8/client"
	"github.com/alibabacloud-go/tea/tea"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/alicloud/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
)

var _ cloudprovider.CloudInfoManager = (*CloudInfoManager)(nil)

func init() {
	cloudprovider.InitCloudInfoManager(cloudName, &CloudInfoManager{})
}

// CloudInfoManager synchronizes metadata for imported ACK clusters.
type CloudInfoManager struct{}

// InitCloudClusterDefaultInfo is not supported yet.
func (*CloudInfoManager) InitCloudClusterDefaultInfo(*proto.Cluster, *cloudprovider.InitClusterConfigOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// SyncClusterCloudInfo reads the selected ACK cluster before it is saved to BCS.
func (*CloudInfoManager) SyncClusterCloudInfo(cls *proto.Cluster,
	opt *cloudprovider.SyncClusterCloudInfoOption) error {
	if cls == nil || opt == nil || opt.Common == nil || opt.ImportMode == nil {
		return errors.New("alicloud cluster import options are required")
	}
	client, err := api.NewCSClient(opt.Common.Account)
	if err != nil {
		return err
	}
	detail, err := client.GetClusterDetail(opt.ImportMode.CloudID, opt.Common.Region)
	if err != nil {
		return err
	}
	return syncACKClusterInfo(cls, detail, opt.Area)
}

func syncACKClusterInfo(cls *proto.Cluster, detail *cs.DescribeClusterDetailResponseBody,
	area *proto.CloudArea) error {
	if !strings.EqualFold(tea.StringValue(detail.ClusterType), "ManagedKubernetes") ||
		(tea.StringValue(detail.Profile) != "" && !strings.EqualFold(tea.StringValue(detail.Profile), "Default")) {
		return errors.New("alicloud import only supports ACK managed clusters")
	}
	cls.SystemID = tea.StringValue(detail.ClusterId)
	cls.VpcID = tea.StringValue(detail.VpcId)
	cls.ManageType = common.ClusterManageTypeManaged
	version := tea.StringValue(detail.CurrentVersion)
	cls.ClusterBasicSettings = &proto.ClusterBasicSetting{
		Version:      version,
		VersionName:  version,
		ClusterLevel: tea.StringValue(detail.ClusterSpec),
		Area:         area,
	}
	cls.NetworkSettings = &proto.NetworkSetting{
		ClusterIPv4CIDR: tea.StringValue(detail.ContainerCidr),
		ServiceIPv4CIDR: tea.StringValue(detail.ServiceCidr),
	}
	return nil
}

// UpdateClusterCloudInfo does not change the cloud cluster when editing BCS metadata.
func (*CloudInfoManager) UpdateClusterCloudInfo(cls *proto.Cluster) error {
	if cls == nil {
		return errors.New("alicloud cluster information is required")
	}
	return nil
}
