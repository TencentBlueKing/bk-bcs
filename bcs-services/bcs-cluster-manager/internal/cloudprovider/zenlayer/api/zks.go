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

// Package api wraps Zenlayer ZKS SDK clients and API calls for cluster-manager.
package api

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zcommon "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/common"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"
	"k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/clusterops"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/types"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	// ClusterStatusRunning indicates a ZKS cluster is running and ready.
	ClusterStatusRunning = "RUNNING"
	// ClusterStatusFailed indicates a ZKS cluster failed to create or is abnormal.
	ClusterStatusFailed = "FAILED"
	// ClusterStatusDeleted indicates a ZKS cluster has been deleted.
	ClusterStatusDeleted = "DELETED"
	// ClusterStatusRecycle indicates a ZKS cluster is in the recycle bin.
	ClusterStatusRecycle = "RECYCLE"
	// TaskStatusSuccess indicates an async ZKS cluster task succeeded.
	TaskStatusSuccess = "SUCCEEDED"
	// TaskStatusPartiallySucceeded indicates a ZKS node pool task partially succeeded with failed sub-items.
	TaskStatusPartiallySucceeded = "PARTIALLY_SUCCEEDED"
	// TaskStatusFailed indicates an async ZKS cluster task failed.
	TaskStatusFailed = "FAILED"
	// NodeStatusRunning indicates a ZKS node has joined the cluster.
	NodeStatusRunning = "RUNNING"
	// DefaultContainerNetworkType is the default ZKS container network type.
	DefaultContainerNetworkType = "VPC_NATIVE"
	// KubernetesVersionQueryModeCreatable queries versions available for new clusters.
	KubernetesVersionQueryModeCreatable = "CREATABLE"
	// ExtraInfoNatGatewayEnabledKey controls whether ZKS creates or reuses a NAT gateway.
	ExtraInfoNatGatewayEnabledKey = "natGatewayEnabled"
	// ExtraInfoSecurityGroupIDKey allows passing a Zenlayer security group ID via ExtraInfo.
	ExtraInfoSecurityGroupIDKey = "securityGroupId"
	// ExtraInfoSubnetIDKey allows passing a Zenlayer cluster subnet ID via ExtraInfo.
	ExtraInfoSubnetIDKey = "subnetId"
	// ExtraInfoPodSubnetIDsKey allows passing comma-separated Pod subnet IDs via ExtraInfo.
	ExtraInfoPodSubnetIDsKey = "podSubnetIds"
	// TemporaryKubeConfigMinutes is the ZKS temporary kubeconfig duration (7 days).
	TemporaryKubeConfigMinutes = 10080

	maxClusterNameRunes       = 63
	maxClientTokenLength      = 64
	minPodSubnets             = 1
	maxPodSubnets             = 5
	minServiceCIDRMask        = 12
	maxServiceCIDRMask        = 28
	defaultPageSize           = 100
	maxPageNum                = 1000000
	defaultHTTPTimeoutSeconds = 10
	defaultKubeConnectTimeout = 30 * time.Second
)

var (
	// ErrClusterNotFound indicates the target ZKS cluster no longer exists on Zenlayer.
	ErrClusterNotFound = errors.New("ZKS cluster not found")

	validIDPattern          = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	validClusterSpecPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)
	accessKeyIDPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	accessKeySecretPattern = regexp.MustCompile(`^[!-~]{1,256}$`)
	allowedServiceCIDRs    = []netip.Prefix{
		netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 0, 0, 0}), 8),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{172, 16, 0, 0}), 12),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 168, 0, 0}), 16),
		netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10),
	}
)

// ValidResourceID checks whether a Zenlayer region or cluster identifier matches expected format.
func ValidResourceID(id string) bool {
	return validIDPattern.MatchString(id)
}

// ValidClusterSpec checks whether a Zenlayer ZKS clusterSpec code (e.g. "zks.cluster.usr.std") is valid.
func ValidClusterSpec(spec string) bool {
	return validClusterSpecPattern.MatchString(spec)
}

// ValidateAccountCredentials validates the local format of Zenlayer AccessKey credentials.
func ValidateAccountCredentials(account *proto.Account) error {
	if account == nil {
		return cloudprovider.ErrCloudCredentialLost
	}
	if !accessKeyIDPattern.MatchString(account.GetSecretID()) {
		return errors.New("enter a valid Zenlayer AccessKey ID")
	}
	if !accessKeySecretPattern.MatchString(account.GetSecretKey()) {
		return errors.New("enter a valid Zenlayer AccessKey Secret")
	}
	return nil
}

// ValidateClusterName checks whether a cluster name satisfies Zenlayer ZKS constraints:
// 1~63 characters containing digits, letters (including Han), or '-', not starting with '-'.
func ValidateClusterName(name string) error {
	count := utf8.RuneCountInString(name)
	if count < 1 || count > maxClusterNameRunes {
		return fmt.Errorf("ZKS cluster name length must be between 1 and %d characters", maxClusterNameRunes)
	}
	if strings.HasPrefix(name, "-") {
		return errors.New("ZKS cluster name cannot start with '-'")
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' {
			return errors.New("ZKS cluster name may only contain letters, digits, Chinese characters, and '-'")
		}
	}
	return nil
}

// ValidateClientToken validates a Zenlayer idempotency token (printable ASCII, max 64 chars).
func ValidateClientToken(token string) error {
	if token == "" {
		return nil
	}
	if len(token) > maxClientTokenLength {
		return fmt.Errorf("ZKS clientToken length must not exceed %d characters", maxClientTokenLength)
	}
	for i := 0; i < len(token); i++ {
		if token[i] < 0x20 || token[i] > 0x7e {
			return errors.New("ZKS clientToken must contain only printable ASCII characters")
		}
	}
	return nil
}

// ValidateServiceCIDR verifies that a custom Service CIDR matches Zenlayer ZKS rules.
func ValidateServiceCIDR(cidr string) error {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return fmt.Errorf("invalid ZKS serviceCidr %q: %w", cidr, err)
	}
	if !prefix.Addr().Is4() {
		return fmt.Errorf("ZKS serviceCidr %q must be an IPv4 CIDR", cidr)
	}
	if prefix != prefix.Masked() {
		return fmt.Errorf("ZKS serviceCidr %q must be a network address", cidr)
	}
	if prefix.Bits() < minServiceCIDRMask || prefix.Bits() > maxServiceCIDRMask {
		return fmt.Errorf("ZKS serviceCidr %q mask length must be between %d and %d",
			cidr, minServiceCIDRMask, maxServiceCIDRMask)
	}
	for _, allowed := range allowedServiceCIDRs {
		if allowed.Contains(prefix.Addr()) && prefix.Bits() >= allowed.Bits() {
			return nil
		}
	}
	return fmt.Errorf("ZKS serviceCidr %q must fall within RFC1918 or RFC6598 IPv4 private ranges", cidr)
}

// ValidateCreateClusterNetwork checks the mutual requirements of vpcId, subnetId, and podSubnetIds.
func ValidateCreateClusterNetwork(vpcID, subnetID string, podSubnetIDs []string) error {
	if vpcID == "" {
		if subnetID != "" || len(podSubnetIDs) > 0 {
			return errors.New("subnetId and podSubnetIds must be omitted when vpcId is empty (auto-create VPC)")
		}
		return nil
	}
	if !ValidResourceID(vpcID) {
		return fmt.Errorf("invalid ZKS vpcId %q", vpcID)
	}
	if !ValidResourceID(subnetID) {
		return errors.New("a valid cluster subnetId is required when using an existing VPC")
	}
	if len(podSubnetIDs) < minPodSubnets || len(podSubnetIDs) > maxPodSubnets {
		return fmt.Errorf("between %d and %d podSubnetIds are required when using an existing VPC",
			minPodSubnets, maxPodSubnets)
	}
	seen := make(map[string]struct{}, len(podSubnetIDs))
	for _, id := range podSubnetIDs {
		if !ValidResourceID(id) {
			return fmt.Errorf("invalid ZKS podSubnetId %q", id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("duplicate ZKS podSubnetId %q", id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

// BuildCreateClusterRequest builds and validates a ZKS CreateClusterRequest from a BCS Cluster definition.
func BuildCreateClusterRequest(cls *proto.Cluster, clientToken string, dryRun bool) (*zks.CreateClusterRequest, error) {
	if cls == nil {
		return nil, errors.New("ZKS cluster specification is empty")
	}
	if !ValidResourceID(cls.GetRegion()) {
		return nil, fmt.Errorf("invalid ZKS region %q", cls.GetRegion())
	}
	if err := ValidateClusterName(cls.GetClusterName()); err != nil {
		return nil, err
	}
	clusterSpec := strings.TrimSpace(cls.GetClusterBasicSettings().GetClusterLevel())
	if !ValidClusterSpec(clusterSpec) {
		return nil, errors.New("a valid ZKS clusterSpec (clusterBasicSettings.clusterLevel) is required")
	}
	k8sVersion := strings.TrimSpace(cls.GetClusterBasicSettings().GetVersion())
	if k8sVersion == "" || len(k8sVersion) > 64 {
		return nil, errors.New("a valid ZKS kubernetesVersion (clusterBasicSettings.version) is required")
	}
	if err := ValidateClientToken(clientToken); err != nil {
		return nil, err
	}

	extra := cls.GetExtraInfo()
	vpcID := strings.TrimSpace(cls.GetVpcID())
	subnetID := strings.TrimSpace(cls.GetClusterBasicSettings().GetSubnetID())
	if subnetID == "" {
		subnetID = strings.TrimSpace(extra[ExtraInfoSubnetIDKey])
	}
	podSubnetIDs := resolvePodSubnetIDs(cls)
	if err := ValidateCreateClusterNetwork(vpcID, subnetID, podSubnetIDs); err != nil {
		return nil, err
	}

	securityGroupID := strings.TrimSpace(cls.GetClusterAdvanceSettings().GetClusterConnectSetting().GetSecurityGroup())
	if securityGroupID == "" {
		securityGroupID = strings.TrimSpace(extra[ExtraInfoSecurityGroupIDKey])
	}
	if securityGroupID != "" && !ValidResourceID(securityGroupID) {
		return nil, fmt.Errorf("invalid ZKS securityGroupId %q", securityGroupID)
	}

	serviceCIDR := strings.TrimSpace(cls.GetNetworkSettings().GetServiceIPv4CIDR())
	if serviceCIDR != "" {
		if err := ValidateServiceCIDR(serviceCIDR); err != nil {
			return nil, err
		}
	}

	networkType := strings.TrimSpace(cls.GetClusterAdvanceSettings().GetNetworkType())
	if networkType == "" {
		networkType = DefaultContainerNetworkType
	}
	if networkType != DefaultContainerNetworkType {
		return nil, fmt.Errorf("unsupported ZKS containerNetworkType %q", networkType)
	}

	endpointPublicAccess := cls.GetClusterAdvanceSettings().GetClusterConnectSetting().GetIsExtranet()
	req := zks.NewCreateClusterRequest()
	req.RegionId = stringPtr(cls.GetRegion())
	req.ClusterName = stringPtr(cls.GetClusterName())
	req.ClusterSpec = stringPtr(clusterSpec)
	req.KubernetesVersion = stringPtr(k8sVersion)
	req.ContainerNetworkType = stringPtr(networkType)
	req.EndpointPublicAccess = boolPtr(endpointPublicAccess)
	if dryRun {
		req.DryRun = boolPtr(true)
	}
	if clientToken != "" {
		req.ClientToken = stringPtr(clientToken)
	}
	if vpcID != "" {
		req.VpcId = stringPtr(vpcID)
		req.SubnetId = stringPtr(subnetID)
		req.PodSubnetIds = podSubnetIDs
	}
	if securityGroupID != "" {
		req.SecurityGroupId = stringPtr(securityGroupID)
	}
	if serviceCIDR != "" {
		req.ServiceCidr = stringPtr(serviceCIDR)
	}
	if cls.GetClusterAdvanceSettings().GetIPVS() {
		req.ProxyMode = stringPtr(common.Ipvs)
	}
	if rawNat, ok := extra[ExtraInfoNatGatewayEnabledKey]; ok && strings.TrimSpace(rawNat) != "" {
		switch strings.ToLower(strings.TrimSpace(rawNat)) {
		case "true":
			req.NatGatewayEnabled = boolPtr(true)
		case "false":
			req.NatGatewayEnabled = boolPtr(false)
		default:
			return nil, fmt.Errorf("invalid ZKS %s value %q", ExtraInfoNatGatewayEnabledKey, rawNat)
		}
	}
	rawTags := cls.GetLabels()
	if len(rawTags) == 0 {
		rawTags = cls.GetClusterBasicSettings().GetClusterTags()
	}
	if tags := buildZKSTags(rawTags); tags != nil {
		req.Tags = tags
	}

	return req, nil
}

// SyncClusterMetaFromZKS populates BCS cluster metadata fields from a ZKS ClusterInfo payload.
func SyncClusterMetaFromZKS(cls *proto.Cluster, info *zks.ClusterInfo, area *proto.CloudArea) {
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

	syncClusterBasicSettingByZKS(cls, info, area)
	syncClusterAdvanceSettingByZKS(cls, info)
	syncClusterNetworkSettingByZKS(cls, info)
	if cls.NodeSettings == nil {
		cls.NodeSettings = &proto.NodeSetting{}
	}
	if info.NatGatewayEnabled != nil {
		if cls.ExtraInfo == nil {
			cls.ExtraInfo = make(map[string]string)
		}
		cls.ExtraInfo[ExtraInfoNatGatewayEnabledKey] = strconv.FormatBool(*info.NatGatewayEnabled)
	}
}

func syncClusterBasicSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo, area *proto.CloudArea) {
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

func syncClusterAdvanceSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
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
		advance.NetworkType = DefaultContainerNetworkType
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

func syncClusterNetworkSettingByZKS(cls *proto.Cluster, info *zks.ClusterInfo) {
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
			blog.Warnf("zenlayer syncClusterNetworkSettingByZKS parse serviceCidr[%s] failed: %v", serviceCIDR, err)
		} else {
			networkSettings.MaxServiceNum = maxServiceNum
		}
	}
}

func resolvePodSubnetIDs(cls *proto.Cluster) []string {
	var raw []string
	switch {
	case len(cls.GetNetworkSettings().GetEniSubnetIDs()) > 0:
		raw = cls.GetNetworkSettings().GetEniSubnetIDs()
	case len(cls.GetNetworkSettings().GetSubnetSource().GetExisted().GetIds()) > 0:
		raw = cls.GetNetworkSettings().GetSubnetSource().GetExisted().GetIds()
	case cls.GetExtraInfo()[ExtraInfoPodSubnetIDsKey] != "":
		raw = strings.Split(cls.GetExtraInfo()[ExtraInfoPodSubnetIDsKey], ",")
	}
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func buildZKSTags(raw map[string]string) *zks.TagAssociation {
	if len(raw) == 0 {
		return nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		if k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	tags := make([]*zks.Tag, 0, len(keys))
	for _, k := range keys {
		tags = append(tags, &zks.Tag{
			Key:   stringPtr(k),
			Value: stringPtr(raw[k]),
		})
	}
	return &zks.TagAssociation{Tags: tags}
}

func newSDKConfig(opt *cloudprovider.CommonOption) (*zcommon.Config, error) {
	if opt == nil || opt.Account == nil {
		return nil, cloudprovider.ErrCloudCredentialLost
	}
	if err := ValidateAccountCredentials(opt.Account); err != nil {
		return nil, err
	}

	debug := false
	conf := zcommon.NewConfig().
		WithScheme(zcommon.HTTPS).
		WithTimeout(defaultHTTPTimeoutSeconds).
		WithRateLimitRetry(0, nil)
	conf.Debug = &debug
	if opt.CommonConf.CloudInternalEnable && opt.CommonConf.CloudDomain != "" {
		conf.Domain = opt.CommonConf.CloudDomain
	}
	return conf, nil
}

// ZKSClient wraps the Zenlayer ZKS SDK client.
type ZKSClient struct {
	client *zks.Client
}

// NewZKSClient initializes a Zenlayer ZKS client from cloudprovider CommonOption.
func NewZKSClient(opt *cloudprovider.CommonOption) (*ZKSClient, error) {
	conf, err := newSDKConfig(opt)
	if err != nil {
		return nil, err
	}

	cli, err := zks.NewClient(conf, opt.Account.SecretID, opt.Account.SecretKey)
	if err != nil {
		blog.Errorf("zenlayer NewZKSClient failed: %v", err)
		return nil, fmt.Errorf("%w: could not initialize the Zenlayer ZKS client", cloudprovider.ErrCloudInitFailed)
	}

	return &ZKSClient{client: cli}, nil
}

// CheckServiceStatus verifies that the Zenlayer AccessKey can call the ZKS service status API.
func (cli *ZKSClient) CheckServiceStatus() error {
	_, err := cli.CheckServiceStatusEnabled()
	return err
}

// CheckServiceStatusEnabled checks ZKS service status and returns whether ZKS is enabled for the account.
func (cli *ZKSClient) CheckServiceStatusEnabled() (bool, error) {
	if cli == nil || cli.client == nil {
		return false, cloudprovider.ErrServerIsNil
	}

	resp, err := cli.client.DescribeKubernetesServiceStatus(zks.NewDescribeKubernetesServiceStatusRequest())
	if err != nil {
		blog.Errorf("zenlayer DescribeKubernetesServiceStatus failed: %s", formatZKSErr(err))
		var sdkErr *zcommon.ZenlayerCloudSdkError
		if errors.As(err, &sdkErr) {
			switch sdkErr.Code {
			case "AUTHFAILURE_SIGNATURE_FAILURE":
				return false, errors.New("zenlayer rejected the AccessKey signature, check the AccessKey ID and Secret")
			case "AUTHFAILURE_UNAUTHORIZED_OPERATION":
				return false, errors.New("the Zenlayer AccessKey lacks permission to query ZKS service status")
			}
		}
		return false, errors.New("could not verify the Zenlayer AccessKey, retry or check the Zenlayer API status")
	}
	if resp == nil || resp.Response == nil || resp.Response.Enabled == nil {
		return false, errors.New("zenlayer returned an incomplete ZKS service status response")
	}

	return *resp.Response.Enabled, nil
}

// ListClusterRegions queries all regions supporting ZKS clusters.
func (cli *ZKSClient) ListClusterRegions() ([]*zks.ClusterRegion, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	resp, err := cli.client.DescribeClusterRegions(zks.NewDescribeClusterRegionsRequest())
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterRegions failed: %s", formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS regions failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterRegions response count %d",
		utils.StringPtrToString(resp.Response.RequestId), len(resp.Response.Regions))
	return resp.Response.Regions, nil
}

// ListClusterSpecs queries available control-plane cluster specifications in a region.
func (cli *ZKSClient) ListClusterSpecs(region string) ([]*zks.ClusterSpecInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(region) {
		return nil, fmt.Errorf("invalid ZKS region %q", region)
	}

	req := zks.NewDescribeClusterSpecsRequest()
	req.RegionId = stringPtr(region)

	resp, err := cli.client.DescribeClusterSpecs(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterSpecs region[%s] failed: %s", region, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS cluster specs failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterSpecs region[%s] count[%d]",
		utils.StringPtrToString(resp.Response.RequestId), region, len(resp.Response.Specs))
	return resp.Response.Specs, nil
}

// ListCreatableKubernetesVersions queries Kubernetes versions available for creating clusters in a region.
func (cli *ZKSClient) ListCreatableKubernetesVersions(region string) ([]*zks.KubernetesVersion, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(region) {
		return nil, fmt.Errorf("invalid ZKS region %q", region)
	}

	req := zks.NewDescribeKubernetesVersionsRequest()
	req.RegionId = stringPtr(region)
	req.QueryMode = stringPtr(KubernetesVersionQueryModeCreatable)

	resp, err := cli.client.DescribeKubernetesVersions(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeKubernetesVersions region[%s] failed: %s", region, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS kubernetes versions failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeKubernetesVersions region[%s] count[%d]",
		utils.StringPtrToString(resp.Response.RequestId), region, len(resp.Response.Versions))
	return resp.Response.Versions, nil
}

// ListWorkerImages queries official worker images and supported runtimes matching a ZKS cluster's Kubernetes version.
func (cli *ZKSClient) ListWorkerImages(clusterID string) (*zks.DescribeWorkerImagesResponseParams, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	req := zks.NewDescribeWorkerImagesRequest()
	req.ClusterId = stringPtr(clusterID)

	resp, err := cli.client.DescribeWorkerImages(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeWorkerImages clusterID[%s] failed: %s", clusterID, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS worker images[%s] failed: %s", clusterID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeWorkerImages clusterID[%s] images[%d] runtimes[%d]",
		utils.StringPtrToString(resp.Response.RequestId), clusterID,
		len(resp.Response.Images), len(resp.Response.Runtimes))
	return resp.Response, nil
}

// CreateCluster submits a cluster creation or dry-run validation request to Zenlayer ZKS.
func (cli *ZKSClient) CreateCluster(req *zks.CreateClusterRequest) (*zks.CreateClusterResponseParams, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if req == nil {
		return nil, errors.New("ZKS CreateCluster request is nil")
	}

	resp, err := cli.client.CreateCluster(req)
	if err != nil {
		blog.Errorf("zenlayer CreateCluster region[%s] name[%s] dryRun[%v] failed: %s",
			utils.StringPtrToString(req.RegionId), utils.StringPtrToString(req.ClusterName),
			req.DryRun != nil && *req.DryRun, formatZKSErr(err))
		return nil, fmt.Errorf("create ZKS cluster failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer CreateCluster region[%s] name[%s] dryRun[%v] clusterID[%s] taskID[%s]",
		utils.StringPtrToString(resp.Response.RequestId), utils.StringPtrToString(req.RegionId),
		utils.StringPtrToString(req.ClusterName), req.DryRun != nil && *req.DryRun,
		utils.StringPtrToString(resp.Response.ClusterId), utils.StringPtrToString(resp.Response.TaskId))
	return resp.Response, nil
}

// DeleteCluster submits an async deletion request for a ZKS cluster and returns the cloud task ID.
func (cli *ZKSClient) DeleteCluster(clusterID string) (string, error) {
	if cli == nil || cli.client == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return "", fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	req := zks.NewDeleteClusterRequest()
	req.ClusterId = stringPtr(clusterID)

	resp, err := cli.client.DeleteCluster(req)
	if err != nil {
		blog.Errorf("zenlayer DeleteCluster clusterID[%s] failed: %s", clusterID, formatZKSErr(err))
		if isNotFoundSDKError(err) {
			return "", fmt.Errorf("%w: delete ZKS cluster[%s] failed: %s",
				ErrClusterNotFound, clusterID, formatZKSErr(err))
		}
		return "", fmt.Errorf("delete ZKS cluster[%s] failed: %s", clusterID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return "", cloudprovider.ErrCloudLostResponse
	}

	taskID := utils.StringPtrToString(resp.Response.TaskId)
	blog.Infof("RequestId[%s] zenlayer DeleteCluster clusterID[%s] taskID[%s] submitted",
		utils.StringPtrToString(resp.Response.RequestId), clusterID, taskID)
	return taskID, nil
}

// GetClusterTaskDetail queries progress and failure details for an async ZKS cluster task.
func (cli *ZKSClient) GetClusterTaskDetail(taskID string) (*zks.DescribeClusterTaskDetailResponseParams, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(taskID) {
		return nil, fmt.Errorf("invalid ZKS task ID %q", taskID)
	}

	req := zks.NewDescribeClusterTaskDetailRequest()
	req.TaskId = stringPtr(taskID)

	resp, err := cli.client.DescribeClusterTaskDetail(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterTaskDetail taskID[%s] failed: %s", taskID, formatZKSErr(err))
		return nil, fmt.Errorf("describe ZKS task detail[%s] failed: %s", taskID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	return resp.Response, nil
}

// ListClusters queries all ZKS clusters in the specified region with automatic pagination.
func (cli *ZKSClient) ListClusters(region string) ([]*zks.ClusterInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(region) {
		return nil, fmt.Errorf("invalid ZKS region %q", region)
	}

	return collectPages(func(page, size int) ([]*zks.ClusterInfo, *int, error) {
		req := zks.NewDescribeClustersRequest()
		req.RegionIds = []string{region}
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeClusters(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeClusters region[%s] page[%d] failed: %s",
				region, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZKS clusters failed: %s", formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeClusters region[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), region, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// GetClusterDetail queries detailed metadata for a single ZKS cluster.
func (cli *ZKSClient) GetClusterDetail(clusterID string) (*zks.ClusterInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	req := zks.NewDescribeClusterDetailRequest()
	req.ClusterId = &clusterID

	resp, err := cli.client.DescribeClusterDetail(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterDetail clusterID[%s] failed: %s",
			clusterID, formatZKSErr(err))
		if isNotFoundSDKError(err) {
			return nil, fmt.Errorf("%w: describe ZKS cluster detail[%s] failed: %s",
				ErrClusterNotFound, clusterID, formatZKSErr(err))
		}
		return nil, fmt.Errorf("describe ZKS cluster detail[%s] failed: %s", clusterID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil || resp.Response.Cluster == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	info := resp.Response.Cluster
	if utils.StringPtrToString(info.ClusterId) != clusterID {
		return nil, fmt.Errorf("ZKS cluster detail mismatch: expected %s, got %s",
			clusterID, utils.StringPtrToString(info.ClusterId))
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterDetail clusterID[%s] success",
		utils.StringPtrToString(resp.Response.RequestId), clusterID)
	return info, nil
}

// GetClusterKubeConfig retrieves a ZKS cluster kubeconfig.
// When temporary is true (used for connectivity checks), it requests a 7-day temporary credential
// instead of issuing a 3-year long-term credential on every test click.
func (cli *ZKSClient) GetClusterKubeConfig(clusterID string, isExtranet bool, temporary bool) (string, error) {
	if cli == nil || cli.client == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return "", fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	privateIP := !isExtranet
	req := zks.NewDescribeClusterUserKubeconfigRequest()
	req.ClusterId = &clusterID
	req.PrivateIpAddress = &privateIP
	if temporary {
		minutes := TemporaryKubeConfigMinutes
		req.TemporaryDurationMinutes = &minutes
	}

	resp, err := cli.client.DescribeClusterUserKubeconfig(req)
	if err != nil {
		blog.Errorf("zenlayer DescribeClusterUserKubeconfig clusterID[%s] extranet[%v] failed: %s",
			clusterID, isExtranet, formatZKSErr(err))
		return "", fmt.Errorf("get ZKS cluster kubeconfig[%s] failed: %s", clusterID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil || resp.Response.Kubeconfig == nil || *resp.Response.Kubeconfig == "" {
		return "", cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer DescribeClusterUserKubeconfig clusterID[%s] extranet[%v] temporary[%v] success",
		utils.StringPtrToString(resp.Response.RequestId), clusterID, isExtranet, temporary)
	return *resp.Response.Kubeconfig, nil
}

// ListClusterNodes queries all nodes in a ZKS cluster with automatic pagination.
func (cli *ZKSClient) ListClusterNodes(clusterID string) ([]*zks.NodeInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	return collectPages(func(page, size int) ([]*zks.NodeInfo, *int, error) {
		req := zks.NewDescribeClusterNodesRequest()
		req.ClusterId = &clusterID
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeClusterNodes(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeClusterNodes clusterID[%s] page[%d] failed: %s",
				clusterID, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZKS cluster nodes[%s] failed: %s", clusterID, formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeClusterNodes clusterID[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), clusterID, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// ParseAndValidateKubeConfig validates kubeconfig security constraints and parses it into rest and BCS configs.
func ParseAndValidateKubeConfig(raw string) (*rest.Config, *types.Config, error) {
	cfg, err := clusterops.RESTConfigFromKubeConfig([]byte(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("invalid ZKS kubeconfig: %w", err)
	}
	if cfg.Insecure || !strings.HasPrefix(cfg.Host, "https://") {
		return nil, nil, errors.New("insecure or non-HTTPS ZKS kubeconfig is not allowed")
	}

	parsed, err := types.GetKubeConfigFromYAMLBody(false, types.YamlInput{YamlContent: raw})
	if err != nil {
		return nil, nil, fmt.Errorf("parse ZKS kubeconfig YAML failed: %w", err)
	}
	if len(parsed.Clusters) == 0 || len(parsed.AuthInfos) == 0 {
		return nil, nil, errors.New("ZKS kubeconfig missing cluster or user credentials")
	}

	return cfg, parsed, nil
}

// CheckClusterKubeConfig validates kubeconfig security and verifies API server connectivity and CRD read permission.
func CheckClusterKubeConfig(raw string) (*types.Config, error) {
	cfg, parsed, err := ParseAndValidateKubeConfig(raw)
	if err != nil {
		return nil, err
	}

	cfg.Timeout = defaultKubeConnectTimeout
	cs, err := clientset.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create ZKS apiextensions client failed: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultKubeConnectTimeout)
	defer cancel()

	if _, err = cs.ApiextensionsV1().CustomResourceDefinitions().List(ctx, metav1.ListOptions{}); err != nil {
		return nil, fmt.Errorf("connect ZKS cluster API server failed: %w", err)
	}

	return parsed, nil
}

func collectPages[T any](fetch func(page, size int) ([]*T, *int, error)) ([]*T, error) {
	items := make([]*T, 0)
	for page := 1; page <= maxPageNum; page++ {
		batch, total, err := fetch(page, defaultPageSize)
		if err != nil {
			return nil, err
		}
		if total == nil || *total < 0 || len(items)+len(batch) > *total {
			return nil, errors.New("invalid ZKS paginated total count")
		}
		items = append(items, batch...)
		if len(items) == *total {
			return items, nil
		}
		if len(batch) == 0 {
			return nil, errors.New("incomplete ZKS paginated response")
		}
	}
	return nil, errors.New("ZKS paginated response exceeded max page limit")
}

func stringPtr(v string) *string { return &v }

func boolPtr(v bool) *bool { return &v }

func isNotFoundSDKError(err error) bool {
	var sdkErr *zcommon.ZenlayerCloudSdkError
	if !errors.As(err, &sdkErr) {
		return false
	}
	code := strings.ToUpper(strings.TrimSpace(sdkErr.Code))
	return strings.Contains(code, "NOT_FOUND") || strings.Contains(code, "NOTFOUND")
}

// formatZKSErr sanitizes SDK errors into code/message/requestId without leaking credentials.
func formatZKSErr(err error) string {
	var sdkErr *zcommon.ZenlayerCloudSdkError
	if errors.As(err, &sdkErr) {
		return fmt.Sprintf("code=%s message=%s requestId=%s", sdkErr.Code, sdkErr.Message, sdkErr.RequestId)
	}
	return err.Error()
}
