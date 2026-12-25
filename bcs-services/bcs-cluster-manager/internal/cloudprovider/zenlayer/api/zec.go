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

package api

import (
	"fmt"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zec "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zec20250901"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// ZECClient wraps the Zenlayer ZEC SDK client for querying network and location resources.
type ZECClient struct {
	client *zec.Client
}

// NewZECClient initializes a Zenlayer ZEC client from cloudprovider CommonOption.
func NewZECClient(opt *cloudprovider.CommonOption) (*ZECClient, error) {
	conf, err := newSDKConfig(opt)
	if err != nil {
		return nil, err
	}

	cli, err := zec.NewClient(conf, opt.Account.SecretID, opt.Account.SecretKey)
	if err != nil {
		blog.Errorf("zenlayer NewZECClient failed: %v", err)
		return nil, fmt.Errorf("%w: could not initialize the Zenlayer ZEC client", cloudprovider.ErrCloudInitFailed)
	}

	return &ZECClient{client: cli}, nil
}

// ListZones queries all ZEC availability zones.
func (cli *ZECClient) ListZones() ([]*zec.ZoneInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	resp, err := cli.client.DescribeZones(zec.NewDescribeZonesRequest())
	if err != nil {
		blog.Errorf("zenlayer DescribeZones failed: %s", formatZKSErr(err))
		return nil, fmt.Errorf("describe ZEC zones failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeZones response count %d",
		utils.StringPtrToString(resp.Response.RequestId), len(resp.Response.ZoneSet))
	return resp.Response.ZoneSet, nil
}

// ListVpcs queries ZEC VPCs with automatic pagination, optionally filtered by vpcID.
func (cli *ZECClient) ListVpcs(vpcID string) ([]*zec.VpcInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if vpcID != "" && !ValidResourceID(vpcID) {
		return nil, fmt.Errorf("invalid ZEC vpc ID %q", vpcID)
	}

	return collectPages(func(page, size int) ([]*zec.VpcInfo, *int, error) {
		req := zec.NewDescribeVpcsRequest()
		if vpcID != "" {
			req.VpcIds = []string{vpcID}
		}
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeVpcs(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeVpcs vpcID[%s] page[%d] failed: %s",
				vpcID, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZEC VPCs failed: %s", formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeVpcs vpcID[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), vpcID, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// ListSubnets queries ZEC subnets in the given region and VPC with automatic pagination.
func (cli *ZECClient) ListSubnets(region, vpcID string) ([]*zec.SubnetInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if region != "" && !ValidResourceID(region) {
		return nil, fmt.Errorf("invalid ZEC region %q", region)
	}
	if vpcID != "" && !ValidResourceID(vpcID) {
		return nil, fmt.Errorf("invalid ZEC vpc ID %q", vpcID)
	}

	return collectPages(func(page, size int) ([]*zec.SubnetInfo, *int, error) {
		req := zec.NewDescribeSubnetsRequest()
		if region != "" {
			req.RegionId = stringPtr(region)
		}
		if vpcID != "" {
			req.VpcIds = []string{vpcID}
		}
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeSubnets(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeSubnets region[%s] vpcID[%s] page[%d] failed: %s",
				region, vpcID, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZEC subnets failed: %s", formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeSubnets region[%s] vpcID[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), region, vpcID, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// ListSecurityGroups queries all ZEC security groups (Global scope) with automatic pagination.
func (cli *ZECClient) ListSecurityGroups() ([]*zec.SecurityGroupInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	return collectPages(func(page, size int) ([]*zec.SecurityGroupInfo, *int, error) {
		req := zec.NewDescribeSecurityGroupsRequest()
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeSecurityGroups(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeSecurityGroups page[%d] failed: %s", page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZEC security groups failed: %s", formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeSecurityGroups page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// ListZoneInstanceConfigs queries available ZEC instance types and stock for a zone.
func (cli *ZECClient) ListZoneInstanceConfigs(zoneID, instanceType string) ([]*zec.InstanceTypeQuotaItem, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if zoneID != "" && !ValidResourceID(zoneID) {
		return nil, fmt.Errorf("invalid ZEC zone ID %q", zoneID)
	}
	if instanceType != "" && !ValidClusterSpec(instanceType) {
		return nil, fmt.Errorf("invalid ZEC instance type %q", instanceType)
	}

	req := zec.NewDescribeZoneInstanceConfigInfosRequest()
	if zoneID != "" {
		req.ZoneId = stringPtr(zoneID)
	}
	if instanceType != "" {
		req.InstanceType = stringPtr(instanceType)
	}

	resp, err := cli.client.DescribeZoneInstanceConfigInfos(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeZoneInstanceConfigInfos zone[%s] type[%s] failed: %s",
			zoneID, instanceType, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZEC zone instance configs failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeZoneInstanceConfigInfos zone[%s] count[%d]",
		utils.StringPtrToString(resp.Response.RequestId), zoneID, len(resp.Response.InstanceTypeQuotaSet))
	return resp.Response.InstanceTypeQuotaSet, nil
}

// ListDiskCategories queries supported ZEC disk categories, optionally filtered by zoneID.
func (cli *ZECClient) ListDiskCategories(zoneID string) ([]*zec.DescribeDiskCategoryItem, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if zoneID != "" && !ValidResourceID(zoneID) {
		return nil, fmt.Errorf("invalid ZEC zone ID %q", zoneID)
	}

	req := zec.NewDescribeDiskCategoryRequest()
	if zoneID != "" {
		req.ZoneId = stringPtr(zoneID)
	}

	resp, err := cli.client.DescribeDiskCategory(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeDiskCategory zone[%s] failed: %s", zoneID, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZEC disk categories failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeDiskCategory zone[%s] count[%d]",
		utils.StringPtrToString(resp.Response.RequestId), zoneID, len(resp.Response.CategoryZoneSet))
	return resp.Response.CategoryZoneSet, nil
}
