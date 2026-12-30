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
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	zks "github.com/zenlayer/zenlayercloud-sdk-go/zenlayercloud/zks20261201"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

const (
	// MaxNodePoolSize is the Zenlayer ZKS single node pool node count cap.
	MaxNodePoolSize = 50
	// MinNodePoolPasswordLen is the minimum ZKS node login password length.
	MinNodePoolPasswordLen = 8
	// MaxNodePoolPasswordLen is the maximum ZKS node login password length.
	MaxNodePoolPasswordLen = 16
	// MaxInitScriptBytes is the maximum decoded size (24 KiB) of ZKS node pool initScript.
	MaxInitScriptBytes = 24576
	// NodePoolPasswordSpecialChars lists the special characters allowed by Zenlayer ZKS/ZEC passwords.
	NodePoolPasswordSpecialChars = "`~!@$^*-_=+|;:,.?"
	// ImageSourceOfficial represents Zenlayer ZKS official worker images.
	ImageSourceOfficial = "OFFICIAL"
	// ImageSourceCustom represents user custom images in ZEC.
	ImageSourceCustom = "CUSTOM"
	// DefaultNodePoolRuntime is the only container runtime supported by ZKS node pools.
	DefaultNodePoolRuntime = "containerd"
	// DiskCategoryBasicNVMeSSD is Zenlayer ZEC Basic NVMe SSD disk category.
	DiskCategoryBasicNVMeSSD = "Basic NVMe SSD"
	// DiskCategoryStandardNVMeSSD is Zenlayer ZEC Standard NVMe SSD disk category.
	DiskCategoryStandardNVMeSSD = "Standard NVMe SSD"
	// MinSystemDiskSizePrefix encodes worker image minimum system disk size inside OsImage.OsCustomizeType.
	MinSystemDiskSizePrefix = "minSystemDiskSize="
	// PublicNetworkChargeByBandwidth bills public IP by fixed bandwidth.
	PublicNetworkChargeByBandwidth = "ByBandwidth"
	// PublicNetworkChargeByTrafficPackage bills public IP by traffic package.
	PublicNetworkChargeByTrafficPackage = "ByTrafficPackage"
	// PublicNetworkChargeBandwidthCluster bills public IP via shared bandwidth package.
	PublicNetworkChargeBandwidthCluster = "BandwidthCluster"

	// NodePoolStatusActive indicates a ZKS node pool is active and available.
	NodePoolStatusActive = "ACTIVE"
	// NodePoolStatusScaling indicates a ZKS node pool is scaling out.
	NodePoolStatusScaling = "SCALING"
	// NodePoolStatusUpdating indicates a ZKS node pool is removing nodes or updating.
	NodePoolStatusUpdating = "UPDATING"
	// NodePoolStatusDeleting indicates a ZKS node pool is being deleted.
	NodePoolStatusDeleting = "DELETING"
	// NodePoolStatusFailed indicates a ZKS node pool creation or deletion failed.
	NodePoolStatusFailed = "FAILED"
)

// ErrNodePoolNotFound indicates the target ZKS node pool no longer exists on Zenlayer.
var ErrNodePoolNotFound = errors.New("ZKS node pool not found")

var (
	validNodePoolNamePattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,54}[a-z0-9])?$`)
	validLabelNamePattern     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_.-]{0,61}[A-Za-z0-9])?$`)
	validLabelPrefixPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	reservedLabelDomains      = []string{"kubernetes.io", "k8s.io", "zks.zenlayer.com"}
	validZKSNodeTaintEffects  = map[string]struct{}{
		"NoSchedule":       {},
		"PreferNoSchedule": {},
		"NoExecute":        {},
	}
	validZECDiskCategories = map[string]struct{}{
		DiskCategoryBasicNVMeSSD:    {},
		DiskCategoryStandardNVMeSSD: {},
	}
	forbiddenMountPoints = map[string]struct{}{
		"/":                  {},
		"/bin":               {},
		"/boot":              {},
		"/dev":               {},
		"/etc":               {},
		"/lib":               {},
		"/lib64":             {},
		"/proc":              {},
		"/root":              {},
		"/run":               {},
		"/sbin":              {},
		"/sys":               {},
		"/tmp":               {},
		"/usr":               {},
		"/var":               {},
		"/var/lib/containerd": {},
		"/var/lib/kubelet":   {},
		"/var/log/pods":      {},
	}
)

// ValidateNodePoolName checks ZKS nodePoolName rules:
// 1~56 chars, lowercase letters/digits/'-', starting and ending with a letter or digit.
func ValidateNodePoolName(name string) error {
	if !validNodePoolNamePattern.MatchString(name) {
		return errors.New("ZKS nodePoolName must be 1~56 characters of lowercase letters, digits, or '-', starting and ending with a letter or digit")
	}
	return nil
}

// ValidateNodePoolPassword checks ZKS node login password complexity without echoing the secret.
func ValidateNodePoolPassword(password string) error {
	if len(password) < MinNodePoolPasswordLen || len(password) > MaxNodePoolPasswordLen {
		return fmt.Errorf("ZKS node login password must be %d~%d characters",
			MinNodePoolPasswordLen, MaxNodePoolPasswordLen)
	}
	var hasLetter, hasDigit, hasSpecial bool
	for i := 0; i < len(password); i++ {
		ch := password[i]
		switch {
		case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z'):
			hasLetter = true
		case ch >= '0' && ch <= '9':
			hasDigit = true
		case strings.ContainsRune(NodePoolPasswordSpecialChars, rune(ch)):
			hasSpecial = true
		default:
			return fmt.Errorf("ZKS node login password contains an unsupported character; allowed special characters: %s",
				NodePoolPasswordSpecialChars)
		}
	}
	if !hasLetter || !hasDigit || !hasSpecial {
		return fmt.Errorf("ZKS node login password must contain letters, digits, and at least one special character (%s)",
			NodePoolPasswordSpecialChars)
	}
	return nil
}

// ValidateNodePoolDisks validates system disk and data disk specs against ZKS rules.
func ValidateNodePoolDisks(systemDisk *proto.DataDisk, dataDisks []*proto.CloudDataDisk, minSystemDiskGiB int) error {
	if systemDisk != nil {
		if cat := strings.TrimSpace(systemDisk.GetDiskType()); cat != "" {
			if _, ok := validZECDiskCategories[cat]; !ok {
				return fmt.Errorf("unsupported ZKS systemDisk category %q", cat)
			}
		}
		if rawSize := strings.TrimSpace(systemDisk.GetDiskSize()); rawSize != "" {
			size, err := strconv.Atoi(rawSize)
			if err != nil || size < 1 {
				return fmt.Errorf("invalid ZKS systemDisk size %q", rawSize)
			}
			if minSystemDiskGiB > 0 && size < minSystemDiskGiB {
				return fmt.Errorf("ZKS systemDisk size %d GiB must be at least %d GiB required by the selected image",
					size, minSystemDiskGiB)
			}
		}
	}

	formattedSizes := make(map[int]struct{})
	mountPoints := make(map[string]struct{})
	for idx, disk := range dataDisks {
		if disk == nil {
			continue
		}
		if cat := strings.TrimSpace(disk.GetDiskType()); cat != "" {
			if _, ok := validZECDiskCategories[cat]; !ok {
				return fmt.Errorf("unsupported ZKS dataDisks[%d] category %q", idx, cat)
			}
		}
		size, err := strconv.Atoi(strings.TrimSpace(disk.GetDiskSize()))
		if err != nil || size < 1 {
			return fmt.Errorf("invalid ZKS dataDisks[%d] size %q", idx, disk.GetDiskSize())
		}
		mountPoint := strings.TrimSpace(disk.GetMountTarget())
		if disk.GetAutoFormatAndMount() {
			if mountPoint == "" || !strings.HasPrefix(mountPoint, "/") {
				return fmt.Errorf("ZKS formatted dataDisks[%d] requires an absolute mountTarget", idx)
			}
			cleanMount := path.Clean(mountPoint)
			if _, forbidden := forbiddenMountPoints[cleanMount]; forbidden {
				return fmt.Errorf("ZKS dataDisks[%d] mountTarget %q cannot be a system or runtime directory", idx, mountPoint)
			}
			if _, dup := mountPoints[cleanMount]; dup {
				return fmt.Errorf("duplicate ZKS dataDisk mountTarget %q", cleanMount)
			}
			mountPoints[cleanMount] = struct{}{}
			if _, dup := formattedSizes[size]; dup {
				return fmt.Errorf("ZKS formatted dataDisks must have unique disk sizes (duplicate %d GiB)", size)
			}
			formattedSizes[size] = struct{}{}
		} else if mountPoint != "" {
			return fmt.Errorf("ZKS raw dataDisks[%d] (autoFormatAndMount=false) must not specify mountTarget", idx)
		}
	}
	return nil
}

// ValidateNodePoolPublicNetwork validates optional ZKS node public network configuration.
func ValidateNodePoolPublicNetwork(access *proto.InternetAccessible) error {
	if access == nil || !access.GetPublicIPAssigned() {
		return nil
	}
	chargeType := strings.TrimSpace(access.GetInternetChargeType())
	switch chargeType {
	case "", PublicNetworkChargeByBandwidth, PublicNetworkChargeByTrafficPackage, PublicNetworkChargeBandwidthCluster:
	default:
		return fmt.Errorf("unsupported ZKS publicNetwork internetChargeType %q (allowed: %s, %s, %s)",
			chargeType, PublicNetworkChargeByBandwidth, PublicNetworkChargeByTrafficPackage,
			PublicNetworkChargeBandwidthCluster)
	}
	rawBw := strings.TrimSpace(access.GetInternetMaxBandwidth())
	bw := 0
	if rawBw != "" {
		parsed, err := strconv.Atoi(rawBw)
		if err != nil || parsed < 0 {
			return fmt.Errorf("invalid ZKS publicNetwork bandwidth %q", rawBw)
		}
		bw = parsed
	}
	if chargeType == PublicNetworkChargeByBandwidth && bw <= 0 {
		return errors.New("ZKS publicNetwork bandwidth must be > 0 when internetChargeType is ByBandwidth")
	}
	pkgID := strings.TrimSpace(access.GetBandwidthPackageId())
	if chargeType == PublicNetworkChargeBandwidthCluster && !ValidResourceID(pkgID) {
		return errors.New("ZKS publicNetwork bandwidthClusterId is required when internetChargeType is BandwidthCluster")
	}
	if chargeType != PublicNetworkChargeBandwidthCluster && pkgID != "" {
		return errors.New("ZKS publicNetwork bandwidthClusterId is only allowed when internetChargeType is BandwidthCluster")
	}
	return nil
}

// ValidateNodePoolLabels checks ZKS Kubernetes node label rules and rejects reserved domains.
func ValidateNodePoolLabels(labels map[string]string) error {
	for k, v := range labels {
		if err := validateK8sKey(k, true); err != nil {
			return fmt.Errorf("invalid ZKS node label key %q: %w", k, err)
		}
		if v != "" && !validLabelNamePattern.MatchString(v) {
			return fmt.Errorf("invalid ZKS node label value %q for key %q", v, k)
		}
	}
	return nil
}

// ValidateNodePoolTaints checks ZKS Kubernetes node taint rules and rejects duplicate (key, effect).
func ValidateNodePoolTaints(taints []*proto.Taint) error {
	seen := make(map[string]struct{}, len(taints))
	for _, t := range taints {
		if t == nil {
			continue
		}
		if err := validateK8sKey(t.GetKey(), false); err != nil {
			return fmt.Errorf("invalid ZKS node taint key %q: %w", t.GetKey(), err)
		}
		if t.GetValue() != "" && !validLabelNamePattern.MatchString(t.GetValue()) {
			return fmt.Errorf("invalid ZKS node taint value %q for key %q", t.GetValue(), t.GetKey())
		}
		if _, ok := validZKSNodeTaintEffects[t.GetEffect()]; !ok {
			return fmt.Errorf("unsupported ZKS node taint effect %q", t.GetEffect())
		}
		pair := t.GetKey() + "\x00" + t.GetEffect()
		if _, dup := seen[pair]; dup {
			return fmt.Errorf("duplicate ZKS node taint key=%q effect=%q", t.GetKey(), t.GetEffect())
		}
		seen[pair] = struct{}{}
	}
	return nil
}

// ValidateNodePoolTags validates Zenlayer instance tags (1~64 chars, no reserved zks: prefix).
func ValidateNodePoolTags(tags map[string]string) error {
	for k, v := range tags {
		kLen := utf8.RuneCountInString(k)
		if kLen < 1 || kLen > 64 {
			return fmt.Errorf("ZKS instance tag key %q length must be 1~64 characters", k)
		}
		if strings.HasPrefix(strings.ToLower(k), "zks:") {
			return fmt.Errorf("ZKS instance tag key %q cannot use reserved prefix 'zks:'", k)
		}
		vLen := utf8.RuneCountInString(v)
		if vLen < 1 || vLen > 64 {
			return fmt.Errorf("ZKS instance tag value for key %q length must be 1~64 characters", k)
		}
	}
	return nil
}

// ValidateNodePoolInitScriptRaw validates the raw (unencoded) node init script payload.
func ValidateNodePoolInitScriptRaw(script string) error {
	if script == "" {
		return nil
	}
	if !utf8.ValidString(script) {
		return errors.New("ZKS node initScript must be valid UTF-8 text")
	}
	if len(script) > MaxInitScriptBytes {
		return fmt.Errorf("ZKS node initScript exceeds maximum size of %d bytes", MaxInitScriptBytes)
	}
	return nil
}

// ResolveNodePoolImageID extracts the worker image ID from LaunchTemplate, NodeTemplate, or NodeOS.
func ResolveNodePoolImageID(launchImg, tplImg *proto.ImageInfo, nodeOS string) string {
	if id := strings.TrimSpace(launchImg.GetImageID()); id != "" {
		return id
	}
	if id := strings.TrimSpace(tplImg.GetImageID()); id != "" {
		return id
	}
	return strings.TrimSpace(nodeOS)
}

// ResolveNodePoolImageSource resolves the ZKS image source (OFFICIAL or CUSTOM).
func ResolveNodePoolImageSource(launchImg, tplImg *proto.ImageInfo) string {
	raw := strings.TrimSpace(launchImg.GetImageType())
	if raw == "" {
		raw = strings.TrimSpace(tplImg.GetImageType())
	}
	if raw == "" {
		return ImageSourceOfficial
	}
	switch strings.ToUpper(raw) {
	case ImageSourceOfficial, "PUBLIC_IMAGE":
		return ImageSourceOfficial
	case ImageSourceCustom, "PRIVATE_IMAGE":
		return ImageSourceCustom
	default:
		return strings.ToUpper(raw)
	}
}

// ResolveNodePoolDataDisks prefers NodeTemplate.DataDisks and falls back to LaunchTemplate.DataDisks as raw disks.
func ResolveNodePoolDataDisks(tplDisks []*proto.CloudDataDisk, launchDisks []*proto.DataDisk) []*proto.CloudDataDisk {
	if len(tplDisks) > 0 {
		return tplDisks
	}
	if len(launchDisks) == 0 {
		return nil
	}
	out := make([]*proto.CloudDataDisk, 0, len(launchDisks))
	for _, d := range launchDisks {
		if d == nil {
			continue
		}
		out = append(out, &proto.CloudDataDisk{
			DiskType:           d.GetDiskType(),
			DiskSize:           d.GetDiskSize(),
			AutoFormatAndMount: false,
		})
	}
	return out
}

func validateK8sKey(key string, rejectReserved bool) error {
	if key == "" {
		return errors.New("key cannot be empty")
	}
	prefix, name, hasSlash := strings.Cut(key, "/")
	if hasSlash {
		if strings.Contains(name, "/") {
			return errors.New("key cannot contain multiple '/'")
		}
		if len(prefix) == 0 || len(prefix) > 253 || !validLabelPrefixPattern.MatchString(prefix) {
			return errors.New("invalid DNS prefix")
		}
		if rejectReserved {
			for _, domain := range reservedLabelDomains {
				if prefix == domain || strings.HasSuffix(prefix, "."+domain) {
					return fmt.Errorf("prefix %q is reserved by Kubernetes or ZKS", domain)
				}
			}
		}
	} else {
		name = prefix
	}
	if !validLabelNamePattern.MatchString(name) {
		return errors.New("name must be 1~63 chars of letters, digits, '-', '_', or '.'")
	}
	return nil
}

// BuildCreateNodePoolRequest builds a validated ZKS CreateNodePoolRequest from a BCS NodeGroup.
// plainPassword must be the decrypted login password (empty when using keyPairId).
// initScriptBase64 must be standard base64 without newlines (empty when not set).
func BuildCreateNodePoolRequest(clusterSystemID string, group *proto.NodeGroup,
	plainPassword, initScriptBase64, clientToken string) (*zks.CreateNodePoolRequest, error) {
	if !ValidResourceID(clusterSystemID) {
		return nil, fmt.Errorf("invalid ZKS clusterId %q", clusterSystemID)
	}
	if group == nil || group.AutoScaling == nil || group.LaunchTemplate == nil {
		return nil, errors.New("ZKS node group specification is incomplete")
	}
	if err := ValidateNodePoolName(group.GetName()); err != nil {
		return nil, err
	}
	if err := ValidateClientToken(clientToken); err != nil {
		return nil, err
	}

	as := group.GetAutoScaling()
	lt := group.GetLaunchTemplate()
	nt := group.GetNodeTemplate()

	if len(as.GetZones()) != 1 || !ValidResourceID(as.GetZones()[0]) {
		return nil, errors.New("ZKS node pool requires exactly 1 valid availability zone")
	}
	instanceType := strings.TrimSpace(lt.GetInstanceType())
	if !ValidClusterSpec(instanceType) {
		return nil, errors.New("a valid ZEC instanceType is required")
	}
	imageID := ResolveNodePoolImageID(lt.GetImageInfo(), nt.GetImage(), group.GetNodeOS())
	if !ValidResourceID(imageID) {
		return nil, errors.New("a valid ZKS worker imageId is required")
	}
	imageSource := ResolveNodePoolImageSource(lt.GetImageInfo(), nt.GetImage())
	if imageSource != ImageSourceOfficial && imageSource != ImageSourceCustom {
		return nil, fmt.Errorf("unsupported ZKS imageSource %q", imageSource)
	}

	keyPairID := strings.TrimSpace(lt.GetKeyPair().GetKeyID())
	if (keyPairID == "" && plainPassword == "") || (keyPairID != "" && plainPassword != "") {
		return nil, errors.New("ZKS node pool requires either keyPairId or password (mutually exclusive)")
	}
	if keyPairID != "" && !ValidResourceID(keyPairID) {
		return nil, fmt.Errorf("invalid Zenlayer keyPairId %q", keyPairID)
	}
	if plainPassword != "" {
		if err := ValidateNodePoolPassword(plainPassword); err != nil {
			return nil, err
		}
	}

	desiredSize := int(as.GetDesiredSize())
	if desiredSize < 0 || desiredSize > MaxNodePoolSize {
		return nil, fmt.Errorf("ZKS node pool desiredSize must be between 0 and %d", MaxNodePoolSize)
	}

	req := zks.NewCreateNodePoolRequest()
	req.ClusterId = stringPtr(clusterSystemID)
	req.NodePoolName = stringPtr(group.GetName())
	req.ZoneIds = []string{as.GetZones()[0]}
	req.InstanceTypes = []string{instanceType}
	req.ImageId = stringPtr(imageID)
	req.ImageSource = stringPtr(imageSource)
	req.DesiredSize = &desiredSize

	if clientToken != "" {
		req.ClientToken = stringPtr(clientToken)
	}
	if keyPairID != "" {
		req.KeyPairId = stringPtr(keyPairID)
	} else {
		req.Password = stringPtr(plainPassword)
	}

	if len(as.GetSubnetIDs()) > 1 {
		return nil, errors.New("ZKS node pool supports at most 1 subnetId")
	}
	if len(as.GetSubnetIDs()) == 1 {
		subnetID := strings.TrimSpace(as.GetSubnetIDs()[0])
		if !ValidResourceID(subnetID) {
			return nil, fmt.Errorf("invalid ZKS subnetId %q", subnetID)
		}
		req.SubnetId = stringPtr(subnetID)
	}

	if len(lt.GetSecurityGroupIDs()) > 1 {
		return nil, errors.New("ZKS node pool supports at most 1 securityGroupId")
	}
	if len(lt.GetSecurityGroupIDs()) == 1 {
		sgID := strings.TrimSpace(lt.GetSecurityGroupIDs()[0])
		if !ValidResourceID(sgID) {
			return nil, fmt.Errorf("invalid ZKS securityGroupId %q", sgID)
		}
		req.SecurityGroupId = stringPtr(sgID)
	}

	if nt != nil && nt.Runtime != nil {
		if rtName := strings.TrimSpace(nt.Runtime.GetContainerRuntime()); rtName != "" {
			if !strings.EqualFold(rtName, DefaultNodePoolRuntime) {
				return nil, fmt.Errorf("ZKS node pools only support %s runtime", DefaultNodePoolRuntime)
			}
			req.Runtime = stringPtr(DefaultNodePoolRuntime)
		}
		if rtVer := strings.TrimSpace(nt.Runtime.GetRuntimeVersion()); rtVer != "" {
			req.RuntimeVersion = stringPtr(rtVer)
		}
	}

	pubNet, err := buildNodePoolPublicNetwork(lt.GetInternetAccess(), false)
	if err != nil {
		return nil, err
	}
	req.PublicNetwork = pubNet

	dataDisks := ResolveNodePoolDataDisks(nt.GetDataDisks(), lt.GetDataDisks())
	if err = ValidateNodePoolDisks(lt.GetSystemDisk(), dataDisks, 0); err != nil {
		return nil, err
	}
	req.SystemDisk = buildSystemDiskSpec(lt.GetSystemDisk())
	req.DataDisks = buildDataDiskSpecs(dataDisks)

	k8sCfg, err := buildNodePoolK8sConfig(group, initScriptBase64)
	if err != nil {
		return nil, err
	}
	req.KubernetesConfig = k8sCfg

	if len(group.GetTags()) > 0 {
		if err = ValidateNodePoolTags(group.GetTags()); err != nil {
			return nil, err
		}
		req.Tags = buildNodePoolTags(group.GetTags())
	}

	return req, nil
}

// BuildModifyNodePoolAttributeRequest builds a validated ZKS ModifyNodePoolAttributeRequest from a BCS NodeGroup.
func BuildModifyNodePoolAttributeRequest(group *proto.NodeGroup) (*zks.ModifyNodePoolAttributeRequest, error) {
	if group == nil || !ValidResourceID(group.GetCloudNodeGroupID()) {
		return nil, errors.New("a valid ZKS cloudNodeGroupID is required to modify node pool attributes")
	}

	req := zks.NewModifyNodePoolAttributeRequest()
	req.NodePoolId = stringPtr(group.GetCloudNodeGroupID())
	hasField := false

	if name := strings.TrimSpace(group.GetName()); name != "" {
		if err := ValidateNodePoolName(name); err != nil {
			return nil, err
		}
		req.NodePoolName = stringPtr(name)
		hasField = true
	}

	if as := group.GetAutoScaling(); as != nil && len(as.GetSubnetIDs()) > 0 {
		if len(as.GetSubnetIDs()) > 1 {
			return nil, errors.New("ZKS node pool supports at most 1 subnetId")
		}
		subnetID := strings.TrimSpace(as.GetSubnetIDs()[0])
		if !ValidResourceID(subnetID) {
			return nil, fmt.Errorf("invalid ZKS subnetId %q", subnetID)
		}
		req.SubnetId = stringPtr(subnetID)
		hasField = true
	}

	if lt := group.GetLaunchTemplate(); lt != nil {
		if len(lt.GetSecurityGroupIDs()) > 0 {
			if len(lt.GetSecurityGroupIDs()) > 1 {
				return nil, errors.New("ZKS node pool supports at most 1 securityGroupId")
			}
			sgID := strings.TrimSpace(lt.GetSecurityGroupIDs()[0])
			if !ValidResourceID(sgID) {
				return nil, fmt.Errorf("invalid ZKS securityGroupId %q", sgID)
			}
			req.SecurityGroupId = stringPtr(sgID)
			hasField = true
		}
		if lt.GetInternetAccess() != nil {
			pubNet, err := buildNodePoolPublicNetwork(lt.GetInternetAccess(), true)
			if err != nil {
				return nil, err
			}
			req.PublicNetwork = pubNet
			hasField = true
		}
	}

	if nt := group.GetNodeTemplate(); nt != nil {
		if nt.Runtime != nil {
			if rtName := strings.TrimSpace(nt.Runtime.GetContainerRuntime()); rtName != "" {
				if !strings.EqualFold(rtName, DefaultNodePoolRuntime) {
					return nil, fmt.Errorf("ZKS node pools only support %s runtime", DefaultNodePoolRuntime)
				}
				req.Runtime = stringPtr(DefaultNodePoolRuntime)
				hasField = true
			}
			if rtVer := strings.TrimSpace(nt.Runtime.GetRuntimeVersion()); rtVer != "" {
				req.RuntimeVersion = stringPtr(rtVer)
				hasField = true
			}
		}

		mergedLabels := mergeNodeGroupLabels(group)
		if len(mergedLabels) > 0 {
			if err := ValidateNodePoolLabels(mergedLabels); err != nil {
				return nil, err
			}
			req.Labels = buildZKSNodeLabels(mergedLabels)
			hasField = true
		}
		if len(nt.GetTaints()) > 0 {
			if err := ValidateNodePoolTaints(nt.GetTaints()); err != nil {
				return nil, err
			}
			req.Taints = buildZKSNodeTaints(nt.GetTaints())
			hasField = true
		}
	}

	if !hasField {
		return nil, errors.New("at least one modifiable ZKS node pool attribute is required")
	}
	return req, nil
}

func buildNodePoolPublicNetwork(access *proto.InternetAccessible, includeDisabled bool) (*zks.NodePoolPublicNetwork, error) {
	if access == nil {
		return nil, nil
	}
	if !access.GetPublicIPAssigned() {
		if !includeDisabled {
			return nil, nil
		}
		return &zks.NodePoolPublicNetwork{Enabled: boolPtr(false)}, nil
	}
	if err := ValidateNodePoolPublicNetwork(access); err != nil {
		return nil, err
	}
	pub := &zks.NodePoolPublicNetwork{
		Enabled: boolPtr(true),
	}
	if ct := strings.TrimSpace(access.GetInternetChargeType()); ct != "" {
		pub.InternetChargeType = stringPtr(ct)
	}
	if rawBw := strings.TrimSpace(access.GetInternetMaxBandwidth()); rawBw != "" {
		if bw, err := strconv.Atoi(rawBw); err == nil && bw > 0 {
			pub.BandwidthMbps = &bw
		}
	}
	if pkgID := strings.TrimSpace(access.GetBandwidthPackageId()); pkgID != "" {
		pub.BandwidthClusterId = stringPtr(pkgID)
	}
	return pub, nil
}

func buildSystemDiskSpec(disk *proto.DataDisk) *zks.DiskSpec {
	if disk == nil {
		return nil
	}
	spec := &zks.DiskSpec{}
	hasVal := false
	if cat := strings.TrimSpace(disk.GetDiskType()); cat != "" {
		spec.DiskCategory = stringPtr(cat)
		hasVal = true
	}
	if rawSize := strings.TrimSpace(disk.GetDiskSize()); rawSize != "" {
		if size, err := strconv.Atoi(rawSize); err == nil && size > 0 {
			spec.DiskSize = &size
			hasVal = true
		}
	}
	if !hasVal {
		return nil
	}
	return spec
}

func buildDataDiskSpecs(disks []*proto.CloudDataDisk) []*zks.DiskSpec {
	if len(disks) == 0 {
		return nil
	}
	out := make([]*zks.DiskSpec, 0, len(disks))
	for _, d := range disks {
		if d == nil {
			continue
		}
		size, err := strconv.Atoi(strings.TrimSpace(d.GetDiskSize()))
		if err != nil || size < 1 {
			continue
		}
		format := d.GetAutoFormatAndMount()
		spec := &zks.DiskSpec{
			DiskSize: &size,
			Format:   &format,
		}
		if cat := strings.TrimSpace(d.GetDiskType()); cat != "" {
			spec.DiskCategory = stringPtr(cat)
		}
		if format {
			if mp := strings.TrimSpace(d.GetMountTarget()); mp != "" {
				spec.MountPoint = stringPtr(path.Clean(mp))
			}
		}
		out = append(out, spec)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mergeNodeGroupLabels(group *proto.NodeGroup) map[string]string {
	merged := make(map[string]string)
	for k, v := range group.GetLabels() {
		merged[k] = v
	}
	for k, v := range group.GetNodeTemplate().GetLabels() {
		merged[k] = v
	}
	return merged
}

func buildZKSNodeLabels(labels map[string]string) []*zks.NodeLabel {
	if len(labels) == 0 {
		return nil
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]*zks.NodeLabel, 0, len(keys))
	for _, k := range keys {
		out = append(out, &zks.NodeLabel{
			Key:   stringPtr(k),
			Value: stringPtr(labels[k]),
		})
	}
	return out
}

func buildZKSNodeTaints(taints []*proto.Taint) []*zks.NodeTaint {
	if len(taints) == 0 {
		return nil
	}
	out := make([]*zks.NodeTaint, 0, len(taints))
	for _, t := range taints {
		if t == nil {
			continue
		}
		out = append(out, &zks.NodeTaint{
			Key:    stringPtr(t.GetKey()),
			Value:  stringPtr(t.GetValue()),
			Effect: stringPtr(t.GetEffect()),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildNodePoolK8sConfig(group *proto.NodeGroup, initScriptBase64 string) (*zks.NodePoolK8sNodeConfig, error) {
	mergedLabels := mergeNodeGroupLabels(group)
	if err := ValidateNodePoolLabels(mergedLabels); err != nil {
		return nil, err
	}
	taints := group.GetNodeTemplate().GetTaints()
	if err := ValidateNodePoolTaints(taints); err != nil {
		return nil, err
	}
	cleanScript := strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(initScriptBase64))
	if len(mergedLabels) == 0 && len(taints) == 0 && cleanScript == "" {
		return nil, nil
	}
	cfg := &zks.NodePoolK8sNodeConfig{
		Labels: buildZKSNodeLabels(mergedLabels),
		Taints: buildZKSNodeTaints(taints),
	}
	if cleanScript != "" {
		cfg.InitScript = stringPtr(cleanScript)
	}
	return cfg, nil
}

func buildNodePoolTags(raw map[string]string) []*zks.NodePoolTag {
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
	tags := make([]*zks.NodePoolTag, 0, len(keys))
	for _, k := range keys {
		tags = append(tags, &zks.NodePoolTag{
			Key:   stringPtr(k),
			Value: stringPtr(raw[k]),
		})
	}
	return tags
}

// CreateNodePool submits a ZKS node pool creation request.
func (cli *ZKSClient) CreateNodePool(req *zks.CreateNodePoolRequest) (*zks.CreateNodePoolResponseParams, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if req == nil {
		return nil, errors.New("ZKS CreateNodePool request is nil")
	}

	resp, err := cli.client.CreateNodePool(req)
	if err != nil {
		blog.Errorf("zenlayer CreateNodePool clusterID[%s] name[%s] failed: %s",
			utils.StringPtrToString(req.ClusterId), utils.StringPtrToString(req.NodePoolName), formatZKSErr(err))
		return nil, fmt.Errorf("create ZKS node pool failed: %s", formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer CreateNodePool clusterID[%s] name[%s] nodePoolID[%s] taskID[%s]",
		utils.StringPtrToString(resp.Response.RequestId), utils.StringPtrToString(req.ClusterId),
		utils.StringPtrToString(req.NodePoolName), utils.StringPtrToString(resp.Response.NodePoolId),
		utils.StringPtrToString(resp.Response.TaskId))
	return resp.Response, nil
}

// ListNodePools queries ZKS node pools in a cluster with automatic pagination.
func (cli *ZKSClient) ListNodePools(clusterID string, nodePoolIDs []string) ([]*zks.NodePoolInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}

	return collectPages(func(page, size int) ([]*zks.NodePoolInfo, *int, error) {
		req := zks.NewDescribeNodePoolsRequest()
		req.ClusterId = stringPtr(clusterID)
		if len(nodePoolIDs) > 0 {
			req.NodePoolIds = nodePoolIDs
		}
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeNodePools(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeNodePools clusterID[%s] page[%d] failed: %s",
				clusterID, page, formatZKSErr(err))
			if isNotFoundSDKError(err) {
				return nil, nil, fmt.Errorf("%w: describe ZKS node pools[%s] failed: %s",
					ErrNodePoolNotFound, clusterID, formatZKSErr(err))
			}
			return nil, nil, fmt.Errorf("describe ZKS node pools[%s] failed: %s", clusterID, formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeNodePools clusterID[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), clusterID, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}

// GetNodePool retrieves a single ZKS node pool by clusterId and nodePoolId.
func (cli *ZKSClient) GetNodePool(clusterID, nodePoolID string) (*zks.NodePoolInfo, error) {
	if !ValidResourceID(nodePoolID) {
		return nil, fmt.Errorf("invalid ZKS nodePool ID %q", nodePoolID)
	}
	pools, err := cli.ListNodePools(clusterID, []string{nodePoolID})
	if err != nil {
		return nil, err
	}
	for _, pool := range pools {
		if pool != nil && utils.StringPtrToString(pool.NodePoolId) == nodePoolID {
			return pool, nil
		}
	}
	return nil, fmt.Errorf("%w: nodePool[%s] in cluster[%s]", ErrNodePoolNotFound, nodePoolID, clusterID)
}

// ModifyNodePoolAttribute updates modifiable attributes of an existing ZKS node pool.
func (cli *ZKSClient) ModifyNodePoolAttribute(req *zks.ModifyNodePoolAttributeRequest) error {
	if cli == nil || cli.client == nil {
		return cloudprovider.ErrServerIsNil
	}
	if req == nil || !ValidResourceID(utils.StringPtrToString(req.NodePoolId)) {
		return errors.New("invalid ZKS ModifyNodePoolAttribute request")
	}

	resp, err := cli.client.ModifyNodePoolAttribute(req)
	if err != nil {
		blog.Errorf("zenlayer ModifyNodePoolAttribute nodePoolID[%s] failed: %s",
			utils.StringPtrToString(req.NodePoolId), formatZKSErr(err))
		return fmt.Errorf("modify ZKS node pool[%s] failed: %s",
			utils.StringPtrToString(req.NodePoolId), formatZKSErr(err))
	}
	if resp == nil {
		return cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer ModifyNodePoolAttribute nodePoolID[%s] success",
		resp.Response.RequestId, utils.StringPtrToString(req.NodePoolId))
	return nil
}

// ScaleNodePool scales out a ZKS node pool by count (delta) new nodes and returns the cloud task ID.
func (cli *ZKSClient) ScaleNodePool(nodePoolID string, count int, clientToken string) (string, error) {
	if cli == nil || cli.client == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(nodePoolID) {
		return "", fmt.Errorf("invalid ZKS nodePool ID %q", nodePoolID)
	}
	if count < 1 || count > MaxNodePoolSize {
		return "", fmt.Errorf("ZKS ScaleNodePool count must be between 1 and %d", MaxNodePoolSize)
	}
	if err := ValidateClientToken(clientToken); err != nil {
		return "", err
	}

	req := zks.NewScaleNodePoolRequest()
	req.NodePoolId = stringPtr(nodePoolID)
	req.Count = &count
	if clientToken != "" {
		req.ClientToken = stringPtr(clientToken)
	}

	resp, err := cli.client.ScaleNodePool(req)
	if err != nil {
		blog.Errorf("zenlayer ScaleNodePool nodePoolID[%s] count[%d] failed: %s",
			nodePoolID, count, formatZKSErr(err))
		return "", fmt.Errorf("scale ZKS node pool[%s] failed: %s", nodePoolID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return "", cloudprovider.ErrCloudLostResponse
	}

	taskID := utils.StringPtrToString(resp.Response.TaskId)
	blog.Infof("RequestId[%s] zenlayer ScaleNodePool nodePoolID[%s] count[%d] taskID[%s]",
		utils.StringPtrToString(resp.Response.RequestId), nodePoolID, count, taskID)
	return taskID, nil
}

// RemoveNodePoolNodes removes and releases specified nodes (by ZKS nodeId) from a node pool.
func (cli *ZKSClient) RemoveNodePoolNodes(clusterID, nodePoolID string, nodeIDs []string,
	drainNode bool, clientToken string) ([]string, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}
	if nodePoolID != "" && !ValidResourceID(nodePoolID) {
		return nil, fmt.Errorf("invalid ZKS nodePool ID %q", nodePoolID)
	}
	if len(nodeIDs) == 0 {
		return nil, errors.New("nodeIDs is required for RemoveNodePoolNodes")
	}
	if err := ValidateClientToken(clientToken); err != nil {
		return nil, err
	}

	req := zks.NewRemoveNodePoolNodesRequest()
	req.ClusterId = stringPtr(clusterID)
	if nodePoolID != "" {
		req.NodePoolId = stringPtr(nodePoolID)
	}
	req.NodeIds = nodeIDs
	req.DrainNode = boolPtr(drainNode)
	if clientToken != "" {
		req.ClientToken = stringPtr(clientToken)
	}

	resp, err := cli.client.RemoveNodePoolNodes(req)
	if err != nil {
		blog.Errorf("zenlayer RemoveNodePoolNodes clusterID[%s] nodePoolID[%s] nodes[%v] failed: %s",
			clusterID, nodePoolID, nodeIDs, formatZKSErr(err))
		return nil, fmt.Errorf("remove ZKS node pool[%s] nodes failed: %s", nodePoolID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] zenlayer RemoveNodePoolNodes clusterID[%s] nodePoolID[%s] taskIDs[%v]",
		utils.StringPtrToString(resp.Response.RequestId), clusterID, nodePoolID, resp.Response.TaskIds)
	return resp.Response.TaskIds, nil
}

// DeleteNodePool deletes a ZKS node pool and releases all instances in it, returning the cloud task ID.
func (cli *ZKSClient) DeleteNodePool(nodePoolID string) (string, error) {
	if cli == nil || cli.client == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(nodePoolID) {
		return "", fmt.Errorf("invalid ZKS nodePool ID %q", nodePoolID)
	}

	req := zks.NewDeleteNodePoolRequest()
	req.NodePoolId = stringPtr(nodePoolID)

	resp, err := cli.client.DeleteNodePool(req)
	if err != nil {
		blog.Errorf("zenlayer DeleteNodePool nodePoolID[%s] failed: %s", nodePoolID, formatZKSErr(err))
		if isNotFoundSDKError(err) {
			return "", fmt.Errorf("%w: delete ZKS node pool[%s] failed: %s",
				ErrNodePoolNotFound, nodePoolID, formatZKSErr(err))
		}
		return "", fmt.Errorf("delete ZKS node pool[%s] failed: %s", nodePoolID, formatZKSErr(err))
	}
	if resp == nil || resp.Response == nil {
		return "", cloudprovider.ErrCloudLostResponse
	}

	taskID := utils.StringPtrToString(resp.Response.TaskId)
	blog.Infof("RequestId[%s] zenlayer DeleteNodePool nodePoolID[%s] taskID[%s]",
		utils.StringPtrToString(resp.Response.RequestId), nodePoolID, taskID)
	return taskID, nil
}

// ListNodePoolNodes queries all nodes in a ZKS cluster optionally filtered by nodePoolID.
func (cli *ZKSClient) ListNodePoolNodes(clusterID, nodePoolID string) ([]*zks.NodeInfo, error) {
	if cli == nil || cli.client == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if !ValidResourceID(clusterID) {
		return nil, fmt.Errorf("invalid ZKS cluster ID %q", clusterID)
	}
	if nodePoolID != "" && !ValidResourceID(nodePoolID) {
		return nil, fmt.Errorf("invalid ZKS nodePool ID %q", nodePoolID)
	}

	return collectPages(func(page, size int) ([]*zks.NodeInfo, *int, error) {
		req := zks.NewDescribeClusterNodesRequest()
		req.ClusterId = stringPtr(clusterID)
		if nodePoolID != "" {
			req.NodePoolId = stringPtr(nodePoolID)
		}
		req.PageNum = &page
		req.PageSize = &size

		resp, err := cli.client.DescribeClusterNodes(req)
		if err != nil {
			blog.Errorf("zenlayer DescribeClusterNodes clusterID[%s] nodePoolID[%s] page[%d] failed: %s",
				clusterID, nodePoolID, page, formatZKSErr(err))
			return nil, nil, fmt.Errorf("describe ZKS node pool nodes[%s] failed: %s", clusterID, formatZKSErr(err))
		}
		if resp == nil || resp.Response == nil {
			return nil, nil, cloudprovider.ErrCloudLostResponse
		}

		blog.Infof("RequestId[%s] zenlayer DescribeClusterNodes clusterID[%s] nodePoolID[%s] page[%d] count[%d]",
			utils.StringPtrToString(resp.Response.RequestId), clusterID, nodePoolID, page, len(resp.Response.DataSet))
		return resp.Response.DataSet, resp.Response.TotalCount, nil
	})
}
