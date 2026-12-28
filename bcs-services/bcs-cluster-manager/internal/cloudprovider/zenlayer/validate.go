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
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	cloudName        = "zenlayer"
	maxKeySecretSize = 16384
)

var (
	validateMgr               sync.Once
	validLoginUsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,32}$`)
)

func init() {
	validateMgr.Do(func() {
		cloudprovider.InitCloudValidateManager(cloudName, &CloudValidateManager{})
	})
}

// CloudValidateManager validates Zenlayer cloud accounts and cluster operations.
type CloudValidateManager struct{}

// CreateClusterValidate validates parameters, ZKS service enablement, and performs a dry-run preflight.
func (c *CloudValidateManager) CreateClusterValidate(req *proto.CreateClusterReq,
	opt *cloudprovider.CommonOption) error {
	if c == nil || req == nil || opt == nil || opt.Account == nil {
		return fmt.Errorf("%s CreateClusterValidate request or options is empty", cloudName)
	}
	if opts := options.GetGlobalCMOptions(); opts == nil || !opts.Encrypt.Enabled {
		return errors.New("credential encryption must be enabled to create a Zenlayer ZKS cluster")
	}
	if err := api.ValidateAccountCredentials(opt.Account); err != nil {
		return fmt.Errorf("%s CreateClusterValidate invalid credential: %w", cloudName, err)
	}
	if req.GetCloudAccountID() == "" {
		return errors.New("a Zenlayer cloud account is required")
	}
	if len(req.GetMaster()) > 0 || len(req.GetNodes()) > 0 {
		return errors.New("managed ZKS cluster creation does not accept pre-existing master or worker node IPs")
	}
	if err := validateCreateClusterNodeGroups(req); err != nil {
		return fmt.Errorf("%s CreateClusterValidate initial node pool failed: %w", cloudName, err)
	}

	probeCluster := &proto.Cluster{
		ClusterName:            req.GetClusterName(),
		Region:                 req.GetRegion(),
		VpcID:                  req.GetVpcID(),
		Labels:                 req.GetLabels(),
		ClusterBasicSettings:   req.GetClusterBasicSettings(),
		ClusterAdvanceSettings: req.GetClusterAdvanceSettings(),
		NetworkSettings:        req.GetNetworkSettings(),
		ExtraInfo:              req.GetExtraInfo(),
	}
	dryRunReq, err := api.BuildCreateClusterRequest(probeCluster, "", true)
	if err != nil {
		return fmt.Errorf("%s CreateClusterValidate failed: %w", cloudName, err)
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return fmt.Errorf("%s CreateClusterValidate NewZKSClient failed: %w", cloudName, err)
	}
	enabled, err := cli.CheckServiceStatusEnabled()
	if err != nil {
		return fmt.Errorf("%s CreateClusterValidate CheckServiceStatus failed: %w", cloudName, err)
	}
	if !enabled {
		return errors.New("ZKS service is not enabled for this Zenlayer account; please enable it first")
	}
	if _, err = cli.CreateCluster(dryRunReq); err != nil {
		return fmt.Errorf("%s CreateClusterValidate dry-run preflight failed: %w", cloudName, err)
	}

	req.SystemReinstall = false
	if req.ClusterCategory == "" {
		req.ClusterCategory = common.Builder
	}

	blog.Infof("%s CreateClusterValidate cluster[%s] region[%s] success",
		cloudName, req.GetClusterName(), req.GetRegion())
	return nil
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

// GetCloudRegionZonesValidate validates parameters for querying ZEC availability zones.
func (c *CloudValidateManager) GetCloudRegionZonesValidate(req *proto.GetCloudRegionZonesRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s GetCloudRegionZonesValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s GetCloudRegionZonesValidate invalid credential: %w", cloudName, err)
	}
	if !api.ValidResourceID(req.GetRegion()) {
		return errors.New("a valid Zenlayer region is required")
	}
	return nil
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

// ListCloudSubnetsValidate validates parameters for listing ZEC subnets.
func (c *CloudValidateManager) ListCloudSubnetsValidate(req *proto.ListCloudSubnetsRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListCloudSubnetsValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListCloudSubnetsValidate invalid credential: %w", cloudName, err)
	}
	if !api.ValidResourceID(req.GetRegion()) || !api.ValidResourceID(req.GetVpcID()) {
		return errors.New("a valid Zenlayer region and vpcID are required")
	}
	return nil
}

// ListCloudVpcsValidate validates parameters for listing ZEC VPCs.
func (c *CloudValidateManager) ListCloudVpcsValidate(req *proto.ListCloudVpcsRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListCloudVpcsValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListCloudVpcsValidate invalid credential: %w", cloudName, err)
	}
	if req.GetVpcID() != "" && !api.ValidResourceID(req.GetVpcID()) {
		return errors.New("invalid Zenlayer vpcID")
	}
	return nil
}

// ListSecurityGroupsValidate validates parameters for listing ZEC security groups.
func (c *CloudValidateManager) ListSecurityGroupsValidate(req *proto.ListCloudSecurityGroupsRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListSecurityGroupsValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListSecurityGroupsValidate invalid credential: %w", cloudName, err)
	}
	return nil
}

// ListKeyPairsValidate validates parameters for listing Zenlayer CCS key pairs.
func (c *CloudValidateManager) ListKeyPairsValidate(req *proto.ListKeyPairsRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListKeyPairsValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListKeyPairsValidate invalid credential: %w", cloudName, err)
	}
	if req.GetRegion() != "" && !api.ValidResourceID(req.GetRegion()) {
		return errors.New("invalid Zenlayer region")
	}
	return nil
}

// ListInstanceTypeValidate validates parameters for listing ZEC instance types.
func (c *CloudValidateManager) ListInstanceTypeValidate(req *proto.ListCloudInstanceTypeRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListInstanceTypeValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListInstanceTypeValidate invalid credential: %w", cloudName, err)
	}
	if req.GetZone() == "" && req.GetRegion() == "" {
		return errors.New("a Zenlayer zone or region is required")
	}
	if req.GetZone() != "" && !api.ValidResourceID(req.GetZone()) {
		return errors.New("invalid Zenlayer zone")
	}
	if req.GetRegion() != "" && !api.ValidResourceID(req.GetRegion()) {
		return errors.New("invalid Zenlayer region")
	}
	return nil
}

// ListCloudOsImageValidate validates parameters for listing ZKS worker images.
func (c *CloudValidateManager) ListCloudOsImageValidate(req *proto.ListCloudOsImageRequest,
	account *proto.Account) error {
	if c == nil || req == nil || account == nil {
		return fmt.Errorf("%s ListCloudOsImageValidate request is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(account); err != nil {
		return fmt.Errorf("%s ListCloudOsImageValidate invalid credential: %w", cloudName, err)
	}
	if strings.TrimSpace(req.GetClusterID()) == "" {
		return errors.New("a clusterID is required to query Zenlayer ZKS worker images")
	}
	return nil
}

// CreateNodeGroupValidate validates ZKS node pool creation parameters against SDK constraints and cluster images.
func (c *CloudValidateManager) CreateNodeGroupValidate(req *proto.CreateNodeGroupRequest,
	opt *cloudprovider.CommonOption) error {
	if c == nil || req == nil || opt == nil || opt.Account == nil {
		return fmt.Errorf("%s CreateNodeGroupValidate request or options is empty", cloudName)
	}
	if err := api.ValidateAccountCredentials(opt.Account); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate invalid credential: %w", cloudName, err)
	}
	if err := api.ValidateNodePoolName(req.GetName()); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}
	if !api.ValidResourceID(req.GetRegion()) {
		return errors.New("a valid Zenlayer region is required")
	}

	if err := validateNodeGroupScalingAndNetwork(req); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}
	if err := validateNodeGroupLogin(req.GetLaunchTemplate()); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}
	if err := api.ValidateNodePoolPublicNetwork(req.GetLaunchTemplate().GetInternetAccess()); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}

	imageID := api.ResolveNodePoolImageID(
		req.GetLaunchTemplate().GetImageInfo(), req.GetNodeTemplate().GetImage(), req.GetNodeOS(),
	)
	if !api.ValidResourceID(imageID) {
		return errors.New("a valid ZKS worker imageId is required")
	}
	imageSource := api.ResolveNodePoolImageSource(
		req.GetLaunchTemplate().GetImageInfo(), req.GetNodeTemplate().GetImage(),
	)
	if imageSource != api.ImageSourceOfficial && imageSource != api.ImageSourceCustom {
		return fmt.Errorf("unsupported ZKS imageSource %q", imageSource)
	}

	runtimeName := strings.TrimSpace(req.GetNodeTemplate().GetRuntime().GetContainerRuntime())
	runtimeVersion := strings.TrimSpace(req.GetNodeTemplate().GetRuntime().GetRuntimeVersion())
	if runtimeName != "" && !strings.EqualFold(runtimeName, api.DefaultNodePoolRuntime) {
		return fmt.Errorf("ZKS node pools only support %s container runtime", api.DefaultNodePoolRuntime)
	}

	minSystemDiskGiB, err := validateNodeGroupClusterAndImage(req.GetClusterID(), imageID, imageSource, runtimeVersion, opt)
	if err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}

	dataDisks := api.ResolveNodePoolDataDisks(req.GetNodeTemplate().GetDataDisks(), req.GetLaunchTemplate().GetDataDisks())
	if err = api.ValidateNodePoolDisks(req.GetLaunchTemplate().GetSystemDisk(), dataDisks, minSystemDiskGiB); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}

	mergedLabels := make(map[string]string, len(req.GetLabels())+len(req.GetNodeTemplate().GetLabels()))
	for k, v := range req.GetLabels() {
		mergedLabels[k] = v
	}
	for k, v := range req.GetNodeTemplate().GetLabels() {
		mergedLabels[k] = v
	}
	if err = api.ValidateNodePoolLabels(mergedLabels); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}
	if err = api.ValidateNodePoolTaints(req.GetNodeTemplate().GetTaints()); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}
	if err = api.ValidateNodePoolTags(req.GetTags()); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}

	initScript := req.GetNodeTemplate().GetPreStartUserScript()
	if initScript == "" {
		initScript = req.GetNodeTemplate().GetUserScript()
	}
	if err = api.ValidateNodePoolInitScriptRaw(initScript); err != nil {
		return fmt.Errorf("%s CreateNodeGroupValidate: %w", cloudName, err)
	}

	blog.Infof("%s CreateNodeGroupValidate cluster[%s] nodeGroup[%s] success",
		cloudName, req.GetClusterID(), req.GetName())
	return nil
}

func validateNodeGroupScalingAndNetwork(req *proto.CreateNodeGroupRequest) error {
	return validateNodeGroupScalingAndNetworkSpec(req.GetAutoScaling(), req.GetLaunchTemplate())
}

func validateNodeGroupScalingAndNetworkSpec(as *proto.AutoScalingGroup, lt *proto.LaunchConfiguration) error {
	if as == nil || lt == nil {
		return errors.New("autoScaling and launchTemplate are required")
	}
	if len(as.GetZones()) != 1 || !api.ValidResourceID(as.GetZones()[0]) {
		return errors.New("ZKS node pool requires exactly 1 valid availability zone")
	}
	if len(as.GetSubnetIDs()) > 1 {
		return errors.New("ZKS node pool supports at most 1 subnetId")
	}
	if len(as.GetSubnetIDs()) == 1 && !api.ValidResourceID(as.GetSubnetIDs()[0]) {
		return fmt.Errorf("invalid ZKS subnetId %q", as.GetSubnetIDs()[0])
	}
	if as.GetMaxSize() > api.MaxNodePoolSize || as.GetDesiredSize() > api.MaxNodePoolSize {
		return fmt.Errorf("ZKS node pool size cannot exceed %d nodes", api.MaxNodePoolSize)
	}
	if as.GetMinSize() > as.GetMaxSize() {
		return errors.New("minSize cannot exceed maxSize")
	}
	if as.GetDesiredSize() > as.GetMaxSize() {
		return errors.New("desiredSize cannot exceed maxSize")
	}
	if as.GetDesiredSize() < as.GetMinSize() {
		return errors.New("desiredSize cannot be less than minSize")
	}
	if !api.ValidClusterSpec(strings.TrimSpace(lt.GetInstanceType())) {
		return errors.New("a valid ZEC instanceType is required")
	}
	if len(lt.GetSecurityGroupIDs()) > 1 {
		return errors.New("ZKS node pool supports at most 1 securityGroupId")
	}
	if len(lt.GetSecurityGroupIDs()) == 1 && !api.ValidResourceID(lt.GetSecurityGroupIDs()[0]) {
		return fmt.Errorf("invalid ZKS securityGroupId %q", lt.GetSecurityGroupIDs()[0])
	}
	return nil
}

func validateCreateClusterNodeGroups(req *proto.CreateClusterReq) error {
	groups := req.GetNodeGroups()
	if len(groups) == 0 {
		return nil
	}
	if len(groups) > 1 {
		return errors.New("Zenlayer ZKS cluster creation supports at most 1 initial node pool")
	}
	ng := groups[0]
	if ng == nil {
		return errors.New("initial node pool entry is nil")
	}
	if ng.GetLaunchTemplate() == nil || ng.GetNodeTemplate() == nil || ng.GetAutoScaling() == nil {
		return errors.New("initial node pool requires autoScaling, launchTemplate, and nodeTemplate")
	}
	if err := api.ValidateNodePoolName(ng.GetName()); err != nil {
		return err
	}
	if err := validateNodeGroupScalingAndNetworkSpec(ng.GetAutoScaling(), ng.GetLaunchTemplate()); err != nil {
		return err
	}
	if strings.TrimSpace(req.GetVpcID()) == "" && len(ng.GetAutoScaling().GetSubnetIDs()) > 0 {
		return errors.New("node pool subnetId cannot be specified when cluster VPC is auto-created")
	}
	if err := validateNodeGroupLogin(ng.GetLaunchTemplate()); err != nil {
		return err
	}
	if err := api.ValidateNodePoolPublicNetwork(ng.GetLaunchTemplate().GetInternetAccess()); err != nil {
		return err
	}

	imageSource := api.ResolveNodePoolImageSource(ng.GetLaunchTemplate().GetImageInfo(), ng.GetNodeTemplate().GetImage())
	if imageSource != api.ImageSourceOfficial && imageSource != api.ImageSourceCustom {
		return fmt.Errorf("unsupported ZKS imageSource %q", imageSource)
	}
	imageID := api.ResolveNodePoolImageID(
		ng.GetLaunchTemplate().GetImageInfo(), ng.GetNodeTemplate().GetImage(), ng.GetNodeOS(),
	)
	if imageSource == api.ImageSourceCustom {
		if !api.ValidResourceID(imageID) {
			return errors.New("a valid custom ZKS imageId is required when imageSource is CUSTOM")
		}
	} else if imageID != "" && !api.ValidResourceID(imageID) {
		return fmt.Errorf("invalid ZKS worker imageId %q", imageID)
	}

	runtimeName := strings.TrimSpace(ng.GetNodeTemplate().GetRuntime().GetContainerRuntime())
	if runtimeName != "" && !strings.EqualFold(runtimeName, api.DefaultNodePoolRuntime) {
		return fmt.Errorf("ZKS node pools only support %s container runtime", api.DefaultNodePoolRuntime)
	}

	dataDisks := api.ResolveNodePoolDataDisks(ng.GetNodeTemplate().GetDataDisks(), ng.GetLaunchTemplate().GetDataDisks())
	if err := api.ValidateNodePoolDisks(ng.GetLaunchTemplate().GetSystemDisk(), dataDisks, 0); err != nil {
		return err
	}

	mergedLabels := make(map[string]string, len(ng.GetLabels())+len(ng.GetNodeTemplate().GetLabels()))
	for k, v := range ng.GetLabels() {
		mergedLabels[k] = v
	}
	for k, v := range ng.GetNodeTemplate().GetLabels() {
		mergedLabels[k] = v
	}
	if err := api.ValidateNodePoolLabels(mergedLabels); err != nil {
		return err
	}
	if err := api.ValidateNodePoolTaints(ng.GetNodeTemplate().GetTaints()); err != nil {
		return err
	}
	if err := api.ValidateNodePoolTags(ng.GetTags()); err != nil {
		return err
	}

	initScript := ng.GetNodeTemplate().GetPreStartUserScript()
	if initScript == "" {
		initScript = ng.GetNodeTemplate().GetUserScript()
	}
	return api.ValidateNodePoolInitScriptRaw(initScript)
}

func validateNodeGroupLogin(lt *proto.LaunchConfiguration) error {
	if username := strings.TrimSpace(lt.GetInitLoginUsername()); username != "" {
		if !validLoginUsernamePattern.MatchString(username) {
			return errors.New("invalid SSH login username; must be 1~32 chars of letters, digits, '.', '_', or '-'")
		}
	}
	keyPairID := strings.TrimSpace(lt.GetKeyPair().GetKeyID())
	password := lt.GetInitLoginPassword()
	if keyPairID == "" && password == "" {
		return errors.New("either SSH keyPairId or login password is required")
	}
	if keyPairID != "" && password != "" {
		return errors.New("SSH keyPairId and login password are mutually exclusive")
	}
	if keyPairID != "" {
		if !api.ValidResourceID(keyPairID) {
			return fmt.Errorf("invalid Zenlayer keyPairId %q", keyPairID)
		}
		if keySecret := lt.GetKeyPair().GetKeySecret(); keySecret != "" {
			if len(keySecret) > maxKeySecretSize {
				return errors.New("SSH private key exceeds maximum allowed length")
			}
			if opts := options.GetGlobalCMOptions(); opts == nil || !opts.Encrypt.Enabled {
				return errors.New("credential encryption must be enabled when specifying an SSH private key")
			}
		}
		return nil
	}
	if opts := options.GetGlobalCMOptions(); opts == nil || !opts.Encrypt.Enabled {
		return errors.New("credential encryption must be enabled when specifying a node login password")
	}
	return api.ValidateNodePoolPassword(password)
}

func validateNodeGroupClusterAndImage(clusterID, imageID, imageSource, runtimeVersion string,
	opt *cloudprovider.CommonOption) (int, error) {
	model := cloudprovider.GetStorageModel()
	if model == nil {
		return 0, errors.New("storage model unavailable")
	}
	cls, err := model.GetCluster(context.Background(), clusterID)
	if err != nil {
		return 0, fmt.Errorf("get cluster[%s] failed: %w", clusterID, err)
	}
	if cls == nil || !api.ValidResourceID(cls.SystemID) {
		return 0, fmt.Errorf("cluster[%s] has no valid ZKS systemID", clusterID)
	}
	if cls.Status != "" && cls.Status != common.StatusRunning {
		return 0, fmt.Errorf("cluster[%s] status[%s] must be RUNNING to create a node pool", clusterID, cls.Status)
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return 0, err
	}
	workerResp, err := cli.ListWorkerImages(cls.SystemID)
	if err != nil {
		return 0, err
	}

	minSystemDiskGiB := 0
	if imageSource == api.ImageSourceOfficial {
		matched := false
		for _, img := range workerResp.Images {
			if img != nil && strings.TrimSpace(utils.StringPtrToString(img.ImageId)) == imageID {
				matched = true
				if img.MinSystemDiskSize != nil && *img.MinSystemDiskSize > 0 {
					minSystemDiskGiB = *img.MinSystemDiskSize
				}
				break
			}
		}
		if !matched {
			return 0, fmt.Errorf("worker image %q is not available for ZKS cluster %s", imageID, cls.SystemID)
		}
	}

	if runtimeVersion != "" && len(workerResp.Runtimes) > 0 {
		matchedRT := false
		for _, rt := range workerResp.Runtimes {
			if rt == nil {
				continue
			}
			if strings.EqualFold(utils.StringPtrToString(rt.Name), api.DefaultNodePoolRuntime) &&
				strings.TrimSpace(utils.StringPtrToString(rt.Version)) == runtimeVersion {
				matchedRT = true
				break
			}
		}
		if !matchedRT {
			return 0, fmt.Errorf("runtimeVersion %q is not supported by ZKS cluster %s", runtimeVersion, cls.SystemID)
		}
	}
	return minSystemDiskGiB, nil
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
