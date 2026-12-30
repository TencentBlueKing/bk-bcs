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

// Package zenlayer integrates Zenlayer ZKS with cluster-manager.
package zenlayer

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const cloudName = "zenlayer"

var validateMgr sync.Once

func init() {
	validateMgr.Do(func() {
		cloudprovider.InitCloudValidateManager(cloudName, &CloudValidateManager{})
	})
}

// CloudValidateManager validates Zenlayer cloud accounts and cluster operations.
type CloudValidateManager struct{}

// CreateClusterValidate create cluster validate
func (c *CloudValidateManager) CreateClusterValidate(req *proto.CreateClusterReq,
	opt *cloudprovider.CommonOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ImportClusterValidate import cluster validate
func (c *CloudValidateManager) ImportClusterValidate(req *proto.ImportClusterReq,
	opt *cloudprovider.CommonOption) error {
	if c == nil || req == nil {
		return fmt.Errorf("%s ImportClusterValidate request is empty", cloudName)
	}
	if opt == nil || opt.Account == nil {
		return fmt.Errorf("%s ImportClusterValidate options is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(opt.Account); err != nil {
		return fmt.Errorf("%s ImportClusterValidate invalid credential: %w", cloudName, err)
	}

	mode := req.GetCloudMode()
	if req.GetAccountID() == "" || !api.ValidResourceID(req.GetRegion()) ||
		mode == nil || !api.ValidResourceID(mode.GetCloudID()) ||
		mode.GetKubeConfig() != "" || len(mode.GetNodeIps()) != 0 {
		return errors.New("ZKS import requires a cloud account, region and cloud cluster ID only")
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return fmt.Errorf("%s ImportClusterValidate NewZKSClient failed: %w", cloudName, err)
	}
	info, err := cli.GetClusterDetail(mode.GetCloudID())
	if err != nil {
		return fmt.Errorf("%s ImportClusterValidate GetClusterDetail[%s] failed: %w",
			cloudName, mode.GetCloudID(), err)
	}
	if utils.StringPtrToString(info.RegionId) != req.GetRegion() {
		return fmt.Errorf("%s ImportClusterValidate cluster[%s] does not belong to region[%s]",
			cloudName, mode.GetCloudID(), req.GetRegion())
	}
	if status := utils.StringPtrToString(info.ClusterStatus); !strings.EqualFold(status, api.ClusterStatusRunning) {
		return fmt.Errorf("%s ImportClusterValidate cluster[%s] status[%s] is not running",
			cloudName, mode.GetCloudID(), status)
	}

	blog.Infof("%s ImportClusterValidate CloudMode CloudID[%s] success", cloudName, mode.GetCloudID())
	return nil
}

// AddNodesToClusterValidate validate
func (c *CloudValidateManager) AddNodesToClusterValidate(req *proto.AddNodesV2Request,
	opt *cloudprovider.CommonOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// DeleteNodesFromClusterValidate validate
func (c *CloudValidateManager) DeleteNodesFromClusterValidate(req *proto.DeleteNodesRequest,
	opt *cloudprovider.CommonOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// CreateCloudAccountValidate create cloud account validate
func (c *CloudValidateManager) CreateCloudAccountValidate(account *proto.Account) error {
	if c == nil || account == nil {
		return fmt.Errorf("%s CreateCloudAccountValidate account is null", cloudName)
	}
	client, err := api.NewZKSClient(&cloudprovider.CommonOption{Account: account})
	if err != nil {
		return err
	}
	return client.CheckServiceStatus()
}

// ImportCloudAccountValidate import cloud account validate
func (c *CloudValidateManager) ImportCloudAccountValidate(account *proto.Account) error {
	if c == nil || account == nil {
		return fmt.Errorf("%s ImportCloudAccountValidate account is null", cloudName)
	}
	if opts := options.GetGlobalCMOptions(); opts == nil || !opts.Encrypt.Enabled {
		return errors.New("credential encryption must be enabled to store a Zenlayer cloud account")
	}
	return c.CreateCloudAccountValidate(account)
}

// GetCloudRegionZonesValidate get cloud region zones validate
func (c *CloudValidateManager) GetCloudRegionZonesValidate(req *proto.GetCloudRegionZonesRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListCloudRegionClusterValidate get cloud region clusters validate
func (c *CloudValidateManager) ListCloudRegionClusterValidate(req *proto.ListCloudRegionClusterRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListCloudRegionClusterValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListCloudRegionClusterValidate invalid credential: %w", cloudName, err)
	}
	if req.GetAccountID() == "" || !api.ValidResourceID(req.GetRegion()) {
		return errors.New("a Zenlayer account and region are required")
	}
	return nil
}

// ListCloudSubnetsValidate list subnets validate
func (c *CloudValidateManager) ListCloudSubnetsValidate(req *proto.ListCloudSubnetsRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListCloudVpcsValidate list vpcs validate
func (c *CloudValidateManager) ListCloudVpcsValidate(req *proto.ListCloudVpcsRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListSecurityGroupsValidate list SecurityGroups validate
func (c *CloudValidateManager) ListSecurityGroupsValidate(req *proto.ListCloudSecurityGroupsRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListKeyPairsValidate list key pairs validate
func (c *CloudValidateManager) ListKeyPairsValidate(req *proto.ListKeyPairsRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListInstanceTypeValidate list instance type validate
func (c *CloudValidateManager) ListInstanceTypeValidate(req *proto.ListCloudInstanceTypeRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListCloudOsImageValidate list os image validate
func (c *CloudValidateManager) ListCloudOsImageValidate(req *proto.ListCloudOsImageRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// CreateNodeGroupValidate create node group validate
func (c *CloudValidateManager) CreateNodeGroupValidate(req *proto.CreateNodeGroupRequest,
	opt *cloudprovider.CommonOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListInstancesValidate list instances validate
func (c *CloudValidateManager) ListInstancesValidate(req *proto.ListCloudInstancesRequest,
	account *proto.Account) error {
	return cloudprovider.ErrCloudNotImplemented
}

// AllowCrossBizNodes allow cross biz nodes
func (c *CloudValidateManager) AllowCrossBizNodes(cluster *proto.Cluster) bool {
	return false
}
