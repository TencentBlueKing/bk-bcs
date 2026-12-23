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
	"context"
	"fmt"
	"strings"
	"sync"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

var nodeMgr sync.Once

func init() {
	nodeMgr.Do(func() {
		cloudprovider.InitNodeManager(cloudName, &NodeManager{})
	})
}

// NodeManager implements cloudprovider.NodeManager for Zenlayer ZKS.
type NodeManager struct{}

// GetCloudRegions queries available ZKS regions for the given cloud account.
func (nm *NodeManager) GetCloudRegions(opt *cloudprovider.CommonOption) ([]*proto.RegionInfo, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s GetCloudRegions lost credential info", cloudName)
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return nil, err
	}

	cloudRegions, err := cli.ListClusterRegions()
	if err != nil {
		return nil, err
	}

	regions := make([]*proto.RegionInfo, 0, len(cloudRegions))
	for _, region := range cloudRegions {
		if region == nil {
			continue
		}
		regionID := utils.StringPtrToString(region.RegionId)
		if !api.ValidResourceID(regionID) {
			continue
		}
		name := utils.StringPtrToString(region.RegionName)
		if name == "" {
			name = regionID
		}
		regions = append(regions, &proto.RegionInfo{
			Region:      regionID,
			RegionName:  name,
			RegionState: "AVAILABLE",
		})
	}
	return regions, nil
}

// GetNodeByIP gets node info by IP.
func (nm *NodeManager) GetNodeByIP(ip string, opt *cloudprovider.GetNodeOption) (*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListNodesByIP lists nodes by IP set. Managed ZKS creation does not pass pre-existing node IPs.
func (nm *NodeManager) ListNodesByIP(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	if len(ips) == 0 {
		return nil, nil
	}
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetExternalNodeByIP gets external node info by IP.
func (nm *NodeManager) GetExternalNodeByIP(ip string, opt *cloudprovider.GetNodeOption) (*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListExternalNodesByIP lists external nodes by IP set.
func (nm *NodeManager) ListExternalNodesByIP(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetCVMImageIDByImageName gets image ID by image name.
func (nm *NodeManager) GetCVMImageIDByImageName(imageName string, opt *cloudprovider.CommonOption) (string, error) {
	return "", cloudprovider.ErrCloudNotImplemented
}

// GetZoneList queries availability zones from ZEC, filtered by region when provided.
func (nm *NodeManager) GetZoneList(opt *cloudprovider.GetZoneListOption) ([]*proto.ZoneInfo, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s GetZoneList lost credential info", cloudName)
	}

	cli, err := api.NewZECClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListZones()
	if err != nil {
		return nil, err
	}

	zones := make([]*proto.ZoneInfo, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		if opt.Region != "" && utils.StringPtrToString(item.RegionId) != opt.Region {
			continue
		}
		zoneID := utils.StringPtrToString(item.ZoneId)
		if !api.ValidResourceID(zoneID) {
			continue
		}
		zoneName := utils.StringPtrToString(item.ZoneName)
		if zoneName == "" {
			zoneName = zoneID
		}
		zones = append(zones, &proto.ZoneInfo{
			Zone:     zoneID,
			ZoneName: zoneName,
		})
	}
	return zones, nil
}

// ListNodeInstanceType lists available node instance types.
func (nm *NodeManager) ListNodeInstanceType(ctx context.Context, info cloudprovider.InstanceInfo,
	opt *cloudprovider.CommonOption) ([]*proto.InstanceType, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListDiskTypes lists available disk types.
func (nm *NodeManager) ListDiskTypes(instanceTypes []string, zones []string, diskChargeType string,
	cpu, memory uint64, opt *cloudprovider.CommonOption) ([]*proto.DiskConfigSet, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListOsImage lists available OS images.
func (nm *NodeManager) ListOsImage(provider string, opt *cloudprovider.CommonOption) ([]*proto.OsImage, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListKeyPairs lists SSH key pairs.
func (nm *NodeManager) ListKeyPairs(opt *cloudprovider.ListNetworksOption) ([]*proto.KeyPair, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetResourceGroups lists cloud resource groups.
func (nm *NodeManager) GetResourceGroups(opt *cloudprovider.CommonOption) ([]*proto.ResourceGroupInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListRuntimeInfo lists supported container runtime versions.
func (nm *NodeManager) ListRuntimeInfo(opt *cloudprovider.ListRuntimeInfoOption) (map[string][]string, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetServiceRoles lists cloud service roles.
func (nm *NodeManager) GetServiceRoles(opt *cloudprovider.CommonOption,
	roleType string) ([]*proto.ServiceRoleInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListNodePublicPrefixs lists node public prefixes.
func (nm *NodeManager) ListNodePublicPrefixs(
	opt *cloudprovider.ListNodePublicPrefixesOption) ([]*proto.NodePublicPrefix, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListImportClusterNodes lists imported cluster nodes from k8s node info.
func (nm *NodeManager) ListImportClusterNodes(ips []string,
	opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListClusterSpecs queries available ZKS control-plane specifications for the given region.
// Implements optional cloudprovider.ClusterMetadataManager.
func (nm *NodeManager) ListClusterSpecs(opt *cloudprovider.CommonOption) ([]*proto.CloudClusterSpecInfo, error) {
	if opt == nil || opt.Account == nil || !api.ValidResourceID(opt.Region) {
		return nil, fmt.Errorf("%s ListClusterSpecs lost valid credential or region info", cloudName)
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListClusterSpecs(opt.Region)
	if err != nil {
		return nil, err
	}

	specs := make([]*proto.CloudClusterSpecInfo, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		code := strings.TrimSpace(utils.StringPtrToString(item.ClusterSpec))
		if !api.ValidClusterSpec(code) {
			continue
		}
		name := strings.TrimSpace(utils.StringPtrToString(item.SpecName))
		if name == "" {
			name = code
		}
		spec := &proto.CloudClusterSpecInfo{
			ClusterSpec: code,
			SpecName:    name,
			Description: strings.TrimSpace(utils.StringPtrToString(item.Description)),
		}
		if item.PodRate != nil && *item.PodRate > 0 {
			spec.PodRate = uint32(*item.PodRate)
		}
		if item.ApiServerMaxInflightRequests != nil && *item.ApiServerMaxInflightRequests > 0 {
			spec.ApiServerMaxInflightRequests = uint32(*item.ApiServerMaxInflightRequests)
		}
		if item.EtcdStorageGiB != nil && *item.EtcdStorageGiB > 0 {
			spec.EtcdStorageGiB = uint32(*item.EtcdStorageGiB)
		}
		if item.Price != nil {
			spec.HasPrice = true
			if item.Price.UnitPrice != nil {
				spec.UnitPrice = *item.Price.UnitPrice
			}
			if item.Price.DiscountUnitPrice != nil {
				spec.DiscountUnitPrice = *item.Price.DiscountUnitPrice
			}
			spec.ChargeUnit = utils.StringPtrToString(item.Price.ChargeUnit)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// ListKubernetesVersions queries creatable ZKS Kubernetes versions for the given region.
// Implements optional cloudprovider.ClusterMetadataManager.
func (nm *NodeManager) ListKubernetesVersions(
	opt *cloudprovider.CommonOption) ([]*proto.CloudKubernetesVersionInfo, error) {
	if opt == nil || opt.Account == nil || !api.ValidResourceID(opt.Region) {
		return nil, fmt.Errorf("%s ListKubernetesVersions lost valid credential or region info", cloudName)
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListCreatableKubernetesVersions(opt.Region)
	if err != nil {
		return nil, err
	}

	versions := make([]*proto.CloudKubernetesVersionInfo, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		ver := strings.TrimSpace(utils.StringPtrToString(item.Version))
		if ver == "" {
			continue
		}
		versions = append(versions, &proto.CloudKubernetesVersionInfo{
			Version:        ver,
			Creatable:      item.Creatable != nil && *item.Creatable,
			ReleaseTime:    utils.StringPtrToString(item.ReleaseTime),
			ExpirationTime: utils.StringPtrToString(item.ExpirationTime),
		})
	}
	return versions, nil
}
