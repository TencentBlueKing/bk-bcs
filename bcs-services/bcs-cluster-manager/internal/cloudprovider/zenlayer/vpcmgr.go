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
	"net"
	"slices"
	"strings"
	"sync"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zec "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zec20250901"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/cidrtree"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

var vpcMgr sync.Once

func init() {
	vpcMgr.Do(func() {
		cloudprovider.InitVPCManager(cloudName, &VPCManager{})
	})
}

// VPCManager implements cloudprovider.VPCManager for Zenlayer ZKS using ZEC APIs.
type VPCManager struct{}

// ListVpcs queries Zenlayer VPCs, optionally filtered by vpcID.
func (vm *VPCManager) ListVpcs(vpcID string, opt *cloudprovider.ListNetworksOption) ([]*proto.CloudVpc, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s ListVpcs lost credential info", cloudName)
	}

	cli, err := api.NewZECClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListVpcs(vpcID)
	if err != nil {
		return nil, err
	}

	results := make([]*proto.CloudVpc, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		id := utils.StringPtrToString(item.VpcId)
		if !api.ValidResourceID(id) {
			continue
		}
		name := utils.StringPtrToString(item.Name)
		if name == "" {
			name = id
		}
		vpc := &proto.CloudVpc{
			Name:     name,
			VpcId:    id,
			Ipv4Cidr: utils.StringPtrToString(item.CidrBlock),
			Ipv6Cidr: utils.StringPtrToString(item.Ipv6CidrBlock),
		}
		if vpc.Ipv4Cidr != "" {
			if _, ipNet, parseErr := net.ParseCIDR(vpc.Ipv4Cidr); parseErr == nil {
				if ipNum, numErr := cidrtree.GetIPNum(ipNet); numErr == nil {
					vpc.AllocateIpNum = ipNum
				} else {
					blog.Warnf("zenlayer ListVpcs GetIPNum vpc[%s] cidr[%s] failed: %v", id, vpc.Ipv4Cidr, numErr)
				}
			}
		}
		results = append(results, vpc)
	}
	return results, nil
}

// ListSubnets queries Zenlayer subnets in the requested region and VPC.
func (vm *VPCManager) ListSubnets(vpcID, zone string, opt *cloudprovider.ListNetworksOption) ([]*proto.Subnet, error) {
	if opt == nil || opt.Account == nil || opt.Region == "" {
		return nil, fmt.Errorf("%s ListSubnets lost credential or region info", cloudName)
	}

	cli, err := api.NewZECClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListSubnets(opt.Region, vpcID)
	if err != nil {
		return nil, err
	}

	results := make([]*proto.Subnet, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		subnetID := utils.StringPtrToString(item.SubnetId)
		if !api.ValidResourceID(subnetID) {
			continue
		}
		name := utils.StringPtrToString(item.Name)
		if name == "" {
			name = subnetID
		}
		cidr := utils.StringPtrToString(item.CidrBlock)
		var available uint64
		if cidr != "" {
			if totalIPs, cidrErr := utils.ConvertCIDRToStep(cidr); cidrErr == nil {
				used := uint32(0)
				if item.UsageIpv4Count != nil && *item.UsageIpv4Count > 0 {
					used = uint32(*item.UsageIpv4Count)
				}
				if totalIPs > used {
					available = uint64(totalIPs - used)
				}
			}
		}
		results = append(results, &proto.Subnet{
			VpcID:                   utils.StringPtrToString(item.VpcId),
			SubnetID:                subnetID,
			SubnetName:              name,
			CidrRange:               cidr,
			Ipv6CidrRange:           utils.StringPtrToString(item.Ipv6CidrBlock),
			AvailableIPAddressCount: available,
		})
	}
	return results, nil
}

// ListSecurityGroups queries Zenlayer security groups (Global scope).
func (vm *VPCManager) ListSecurityGroups(opt *cloudprovider.ListNetworksOption) ([]*proto.SecurityGroup, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s ListSecurityGroups lost credential info", cloudName)
	}

	cli, err := api.NewZECClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListSecurityGroups()
	if err != nil {
		return nil, err
	}

	results := make([]*proto.SecurityGroup, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		sgID := utils.StringPtrToString(item.SecurityGroupId)
		if !api.ValidResourceID(sgID) {
			continue
		}
		name := utils.StringPtrToString(item.SecurityGroupName)
		if name == "" {
			name = sgID
		}
		results = append(results, &proto.SecurityGroup{
			SecurityGroupID:   sgID,
			SecurityGroupName: name,
		})
	}
	return results, nil
}

// GetCloudNetworkAccountType returns cloud network account type.
func (vm *VPCManager) GetCloudNetworkAccountType(opt *cloudprovider.CommonOption) (*proto.CloudAccountType, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListBandwidthPacks lists bandwidth packages.
func (vm *VPCManager) ListBandwidthPacks(opt *cloudprovider.CommonOption) ([]*proto.BandwidthPackageInfo, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// CheckConflictInVpcCidr checks whether a CIDR conflicts with existing VPC CIDRs or ZKS clusters in the VPC.
func (vm *VPCManager) CheckConflictInVpcCidr(vpcID string, cidr string,
	opt *cloudprovider.CheckConflictInVpcCidrOption) ([]string, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s CheckConflictInVpcCidr lost credential info", cloudName)
	}
	if !api.ValidResourceID(vpcID) {
		return nil, fmt.Errorf("%s CheckConflictInVpcCidr invalid vpcID %q", cloudName, vpcID)
	}

	target, err := parseIPv4CIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("%s CheckConflictInVpcCidr invalid IPv4 CIDR %q", cloudName, cidr)
	}

	zecCli, err := api.NewZECClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}
	vpcs, err := zecCli.ListVpcs(vpcID)
	if err != nil {
		return nil, err
	}
	var targetVPC *zec.VpcInfo
	for _, vpc := range vpcs {
		if vpc != nil && utils.StringPtrToString(vpc.VpcId) == vpcID {
			targetVPC = vpc
			break
		}
	}
	if targetVPC == nil {
		return nil, fmt.Errorf("%s CheckConflictInVpcCidr vpc[%s] not found", cloudName, vpcID)
	}

	occupied := collectZECVpcCIDRs(targetVPC)
	if opt.Region != "" {
		if zksCli, cliErr := api.NewZKSClient(&opt.CommonOption); cliErr == nil {
			clusters, listErr := zksCli.ListClusters(opt.Region)
			if listErr != nil {
				blog.Warnf("zenlayer CheckConflictInVpcCidr ListClusters[%s:%s] skipped: %v",
					opt.Region, vpcID, listErr)
			} else {
				for _, cls := range clusters {
					if cls == nil || utils.StringPtrToString(cls.VpcId) != vpcID {
						continue
					}
					for _, raw := range []string{
						utils.StringPtrToString(cls.ServiceCidr),
						utils.StringPtrToString(cls.SubnetCidr),
					} {
						if parsed, parseErr := parseIPv4CIDR(raw); parseErr == nil {
							occupied = append(occupied, parsed)
						}
					}
				}
			}
		}
	}

	return findOverlappingIPv4CIDRs(target, occupied), nil
}

func parseIPv4CIDR(raw string) (*net.IPNet, error) {
	trimmed := strings.TrimSpace(raw)
	ip, ipNet, err := net.ParseCIDR(trimmed)
	if err != nil {
		return nil, err
	}
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("not an IPv4 CIDR: %s", trimmed)
	}
	return ipNet, nil
}

func collectZECVpcCIDRs(vpc *zec.VpcInfo) []*net.IPNet {
	if vpc == nil {
		return nil
	}
	cidrs := make([]*net.IPNet, 0, 1+len(vpc.SecondaryCidrBlocks))
	if primary, err := parseIPv4CIDR(utils.StringPtrToString(vpc.CidrBlock)); err == nil {
		cidrs = append(cidrs, primary)
	}
	for _, secondary := range vpc.SecondaryCidrBlocks {
		if parsed, err := parseIPv4CIDR(secondary); err == nil {
			cidrs = append(cidrs, parsed)
		}
	}
	return cidrs
}

func findOverlappingIPv4CIDRs(target *net.IPNet, occupied []*net.IPNet) []string {
	conflicts := make([]string, 0)
	for _, item := range occupied {
		if item == nil {
			continue
		}
		if cidrtree.CidrContains(item, target) || cidrtree.CidrContains(target, item) {
			cidrStr := item.String()
			if !slices.Contains(conflicts, cidrStr) {
				conflicts = append(conflicts, cidrStr)
			}
		}
	}
	return conflicts
}

// AllocateOverlayCidr allocates overlay CIDRs for a cluster.
func (vm *VPCManager) AllocateOverlayCidr(vpcID string, cluster *proto.Cluster, cidrLens []uint32,
	reservedBlocks []*net.IPNet, opt *cloudprovider.CommonOption) ([]string, error) {
	return nil, nil
}

// AddClusterOverlayCidr appends overlay CIDRs to a cluster.
func (vm *VPCManager) AddClusterOverlayCidr(clusterID string, cidrs []string, opt *cloudprovider.CommonOption) error {
	return nil
}

// GetVpcIpUsage queries VPC IP usage.
func (vm *VPCManager) GetVpcIpUsage(
	vpcID string, ipType string, reservedBlocks []*net.IPNet, opt *cloudprovider.CommonOption) (uint32, uint32, error) {
	return 0, 0, nil
}

// GetClusterIpUsage queries cluster IP usage.
func (vm *VPCManager) GetClusterIpUsage(clusterID string, ipType string,
	opt *cloudprovider.CommonOption) (uint32, uint32, error) {
	return 0, 0, nil
}
