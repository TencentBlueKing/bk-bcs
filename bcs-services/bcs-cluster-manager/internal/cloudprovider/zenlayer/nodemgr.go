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
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	zec "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zec20250901"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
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

// ListNodeInstanceType lists available ZEC instance types for the requested zone or region.
func (nm *NodeManager) ListNodeInstanceType(ctx context.Context, info cloudprovider.InstanceInfo,
	opt *cloudprovider.CommonOption) ([]*proto.InstanceType, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s ListNodeInstanceType lost credential info", cloudName)
	}
	region := strings.TrimSpace(info.Region)
	if region == "" {
		region = strings.TrimSpace(opt.Region)
	}
	zone := strings.TrimSpace(info.Zone)
	if zone == "" && region == "" {
		return nil, fmt.Errorf("%s ListNodeInstanceType requires zone or region", cloudName)
	}

	cli, err := api.NewZECClient(opt)
	if err != nil {
		return nil, err
	}

	targetZones := make([]string, 0, 1)
	if zone != "" {
		targetZones = append(targetZones, zone)
	} else {
		allZones, zErr := cli.ListZones()
		if zErr != nil {
			return nil, zErr
		}
		for _, item := range allZones {
			if item == nil || utils.StringPtrToString(item.RegionId) != region {
				continue
			}
			if zid := utils.StringPtrToString(item.ZoneId); api.ValidResourceID(zid) {
				targetZones = append(targetZones, zid)
			}
		}
	}

	merged := make(map[string]*proto.InstanceType)
	for _, z := range targetZones {
		quotas, qErr := cli.ListZoneInstanceConfigs(z, strings.TrimSpace(info.InstanceType))
		if qErr != nil {
			return nil, qErr
		}
		mergeZECInstanceQuotas(merged, quotas, z, region, info)
	}

	result := make([]*proto.InstanceType, 0, len(merged))
	for _, item := range merged {
		slices.Sort(item.Zones)
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b *proto.InstanceType) int {
		if c := cmp.Compare(a.Cpu, b.Cpu); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Memory, b.Memory); c != 0 {
			return c
		}
		return cmp.Compare(a.NodeType, b.NodeType)
	})
	return result, nil
}

func mergeZECInstanceQuotas(merged map[string]*proto.InstanceType, quotas []*zec.InstanceTypeQuotaItem,
	fallbackZone, region string, filter cloudprovider.InstanceInfo) {
	for _, item := range quotas {
		if item == nil {
			continue
		}
		nodeType := strings.TrimSpace(utils.StringPtrToString(item.InstanceType))
		if nodeType == "" {
			continue
		}
		var cpu, mem uint32
		if item.CpuCount != nil && *item.CpuCount > 0 {
			cpu = uint32(*item.CpuCount)
		}
		if item.Memory != nil && *item.Memory > 0 {
			mem = uint32(*item.Memory)
		}
		if filter.CPU > 0 && cpu != filter.CPU {
			continue
		}
		if filter.Memory > 0 && mem != filter.Memory {
			continue
		}
		family, _, _ := strings.Cut(nodeType, ".")
		if filter.NodeFamily != "" && !strings.EqualFold(family, strings.TrimSpace(filter.NodeFamily)) {
			continue
		}

		zoneID := strings.TrimSpace(utils.StringPtrToString(item.ZoneId))
		if zoneID == "" {
			zoneID = fallbackZone
		}
		status := common.InstanceSoldOut
		if item.WithStock != nil && *item.WithStock {
			status = common.InstanceSell
		}

		existing, ok := merged[nodeType]
		if !ok {
			typeName := strings.TrimSpace(utils.StringPtrToString(item.InstanceTypeName))
			if typeName == "" {
				typeName = nodeType
			}
			merged[nodeType] = &proto.InstanceType{
				NodeType:   nodeType,
				TypeName:   typeName,
				NodeFamily: family,
				Cpu:        cpu,
				Memory:     mem,
				Status:     status,
				Zones:      []string{zoneID},
				Region:     region,
				Provider:   cloudName,
			}
			continue
		}
		if zoneID != "" && !slices.Contains(existing.Zones, zoneID) {
			existing.Zones = append(existing.Zones, zoneID)
		}
		if status == common.InstanceSell {
			existing.Status = common.InstanceSell
		}
	}
}

// ListDiskTypes lists available ZEC NVMe SSD disk categories for the requested zones or region.
func (nm *NodeManager) ListDiskTypes(instanceTypes []string, zones []string, diskChargeType string,
	cpu, memory uint64, opt *cloudprovider.CommonOption) ([]*proto.DiskConfigSet, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s ListDiskTypes lost credential info", cloudName)
	}

	cli, err := api.NewZECClient(opt)
	if err != nil {
		return nil, err
	}

	var items []*zec.DescribeDiskCategoryItem
	cleanZones := make([]string, 0, len(zones))
	for _, z := range zones {
		if trimmed := strings.TrimSpace(z); trimmed != "" {
			cleanZones = append(cleanZones, trimmed)
		}
	}

	if len(cleanZones) > 0 {
		for _, z := range cleanZones {
			batch, qErr := cli.ListDiskCategories(z)
			if qErr != nil {
				return nil, qErr
			}
			items = append(items, batch...)
		}
	} else {
		var allowedZones map[string]struct{}
		if region := strings.TrimSpace(opt.Region); region != "" {
			allZones, zErr := cli.ListZones()
			if zErr != nil {
				return nil, zErr
			}
			allowedZones = make(map[string]struct{})
			for _, z := range allZones {
				if z != nil && utils.StringPtrToString(z.RegionId) == region {
					allowedZones[utils.StringPtrToString(z.ZoneId)] = struct{}{}
				}
			}
		}
		allItems, qErr := cli.ListDiskCategories("")
		if qErr != nil {
			return nil, qErr
		}
		for _, item := range allItems {
			if item == nil {
				continue
			}
			if allowedZones != nil {
				if _, ok := allowedZones[utils.StringPtrToString(item.ZoneId)]; !ok {
					continue
				}
			}
			items = append(items, item)
		}
	}

	seen := make(map[string]struct{})
	categories := make([]string, 0, 2)
	for _, item := range items {
		if item == nil {
			continue
		}
		for _, cat := range item.CategorySet {
			cat = strings.TrimSpace(cat)
			if cat == "" {
				continue
			}
			if _, ok := seen[cat]; !ok {
				seen[cat] = struct{}{}
				categories = append(categories, cat)
			}
		}
	}
	slices.SortFunc(categories, func(a, b string) int {
		if a == api.DiskCategoryStandardNVMeSSD && b != a {
			return -1
		}
		if b == api.DiskCategoryStandardNVMeSSD && a != b {
			return 1
		}
		return cmp.Compare(a, b)
	})

	result := make([]*proto.DiskConfigSet, 0, len(categories))
	for _, cat := range categories {
		result = append(result, &proto.DiskConfigSet{
			DiskType:     cat,
			DiskTypeName: cat,
			MinDiskSize:  20,
			MaxDiskSize:  32768,
			StepSize:     10,
		})
	}
	return result, nil
}

// ListOsImage lists available OS images. ZKS worker images require clusterID via ClusterManager.ListOsImage.
func (nm *NodeManager) ListOsImage(provider string, opt *cloudprovider.CommonOption) ([]*proto.OsImage, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListKeyPairs lists SSH key pairs belonging to the Zenlayer account via CCS.
func (nm *NodeManager) ListKeyPairs(opt *cloudprovider.ListNetworksOption) ([]*proto.KeyPair, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s ListKeyPairs lost credential info", cloudName)
	}

	cli, err := api.NewCCSClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	cloudKeys, err := cli.ListKeyPairs()
	if err != nil {
		return nil, err
	}

	keys := make([]*proto.KeyPair, 0, len(cloudKeys))
	for _, kp := range cloudKeys {
		if kp == nil {
			continue
		}
		keyID := strings.TrimSpace(utils.StringPtrToString(kp.KeyId))
		if keyID == "" {
			continue
		}
		keyName := strings.TrimSpace(utils.StringPtrToString(kp.KeyName))
		if keyName == "" {
			keyName = keyID
		}
		keys = append(keys, &proto.KeyPair{
			KeyID:       keyID,
			KeyName:     keyName,
			Description: strings.TrimSpace(utils.StringPtrToString(kp.KeyDescription)),
		})
	}
	return keys, nil
}

// GetResourceGroups lists cloud resource groups.
func (nm *NodeManager) GetResourceGroups(opt *cloudprovider.CommonOption) ([]*proto.ResourceGroupInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListRuntimeInfo lists supported container runtime versions for the given ZKS cluster.
func (nm *NodeManager) ListRuntimeInfo(opt *cloudprovider.ListRuntimeInfoOption) (map[string][]string, error) {
	if opt == nil || opt.Account == nil || opt.Cluster == nil || !api.ValidResourceID(opt.Cluster.SystemID) {
		return nil, fmt.Errorf("%s ListRuntimeInfo lost valid credential or cluster SystemID", cloudName)
	}

	cli, err := api.NewZKSClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	resp, err := cli.ListWorkerImages(opt.Cluster.SystemID)
	if err != nil {
		return nil, err
	}

	runtimes := make(map[string][]string)
	for _, rt := range resp.Runtimes {
		if rt == nil {
			continue
		}
		name := strings.TrimSpace(utils.StringPtrToString(rt.Name))
		ver := strings.TrimSpace(utils.StringPtrToString(rt.Version))
		if name == "" || ver == "" {
			continue
		}
		existing := runtimes[name]
		if slices.Contains(existing, ver) {
			continue
		}
		if rt.DefaultVersion != nil && *rt.DefaultVersion {
			runtimes[name] = append([]string{ver}, existing...)
		} else {
			runtimes[name] = append(existing, ver)
		}
	}
	return runtimes, nil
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
// Implements optional cloudprovider.ClusterOptionsManager.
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
// Implements optional cloudprovider.ClusterOptionsManager.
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
