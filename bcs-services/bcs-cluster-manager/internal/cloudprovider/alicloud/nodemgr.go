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
	"sync"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/alicloud/api"
)

var nodeMgr sync.Once

var _ cloudprovider.NodeManager = (*NodeManager)(nil)

func init() {
	nodeMgr.Do(func() {
		cloudprovider.InitNodeManager(cloudName, &NodeManager{})
	})
}

// NodeManager implements Alibaba Cloud region discovery.
type NodeManager struct{}

// GetCloudRegions lists regions supported by ACK.
func (*NodeManager) GetCloudRegions(opt *cloudprovider.CommonOption) ([]*proto.RegionInfo, error) {
	if opt == nil {
		return nil, errors.New("alicloud region options are required")
	}
	client, err := api.NewCSClient(opt.Account)
	if err != nil {
		return nil, err
	}
	return client.GetCloudRegions()
}

// GetNodeByIP is not supported yet.
func (*NodeManager) GetNodeByIP(ip string, opt *cloudprovider.GetNodeOption) (*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListNodesByIP is not supported yet.
func (*NodeManager) ListNodesByIP(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetExternalNodeByIP is not supported yet.
func (*NodeManager) GetExternalNodeByIP(ip string, opt *cloudprovider.GetNodeOption) (*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListExternalNodesByIP is not supported yet.
func (*NodeManager) ListExternalNodesByIP(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetCVMImageIDByImageName is not supported yet.
func (*NodeManager) GetCVMImageIDByImageName(imageName string, opt *cloudprovider.CommonOption) (string, error) {
	return "", cloudprovider.ErrCloudNotImplemented
}

// GetZoneList is not supported yet.
func (*NodeManager) GetZoneList(opt *cloudprovider.GetZoneListOption) ([]*proto.ZoneInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListNodeInstanceType is not supported yet.
func (*NodeManager) ListNodeInstanceType(ctx context.Context, info cloudprovider.InstanceInfo,
	opt *cloudprovider.CommonOption) ([]*proto.InstanceType, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListDiskTypes is not supported yet.
func (*NodeManager) ListDiskTypes(instanceTypes []string, zones []string, diskChargeType string, cpu, memory uint64,
	opt *cloudprovider.CommonOption) ([]*proto.DiskConfigSet, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListOsImage is not supported yet.
func (*NodeManager) ListOsImage(provider string, opt *cloudprovider.CommonOption) ([]*proto.OsImage, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListKeyPairs is not supported yet.
func (*NodeManager) ListKeyPairs(opt *cloudprovider.ListNetworksOption) ([]*proto.KeyPair, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetResourceGroups is not supported yet.
func (*NodeManager) GetResourceGroups(opt *cloudprovider.CommonOption) ([]*proto.ResourceGroupInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListRuntimeInfo is not supported yet.
func (*NodeManager) ListRuntimeInfo(opt *cloudprovider.ListRuntimeInfoOption) (map[string][]string, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetServiceRoles is not supported yet.
func (*NodeManager) GetServiceRoles(opt *cloudprovider.CommonOption,
	roleType string) ([]*proto.ServiceRoleInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListNodePublicPrefixs is not supported yet.
func (*NodeManager) ListNodePublicPrefixs(
	opt *cloudprovider.ListNodePublicPrefixesOption) ([]*proto.NodePublicPrefix, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListImportClusterNodes is not supported yet.
func (*NodeManager) ListImportClusterNodes(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}
