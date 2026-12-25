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
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/zenlayer/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/clusterops"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

var clsMgr sync.Once

func init() {
	clsMgr.Do(func() {
		cloudprovider.InitClusterManager(cloudName, &Cluster{})
	})
}

// Cluster implements cloudprovider.ClusterManager for Zenlayer ZKS.
type Cluster struct{}

// ImportCluster builds the background task to import an existing ZKS cluster.
func (c *Cluster) ImportCluster(cls *proto.Cluster, opt *cloudprovider.ImportClusterOption) (*proto.Task, error) {
	if cls == nil {
		return nil, fmt.Errorf("%s ImportCluster cluster is empty", cloudName)
	}
	if opt == nil || opt.Cloud == nil {
		return nil, fmt.Errorf("%s ImportCluster cluster opt or cloud is empty", cloudName)
	}
	if opt.Account == nil || len(opt.Account.SecretID) == 0 || len(opt.Account.SecretKey) == 0 ||
		len(opt.Region) == 0 {
		return nil, fmt.Errorf("%s ImportCluster opt lost valid credential info", cloudName)
	}

	mgr, err := cloudprovider.GetTaskManager(opt.Cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when ImportCluster %s failed, %s",
			opt.Cloud.CloudID, cls.ClusterName, err.Error())
		return nil, err
	}

	task, err := mgr.BuildImportClusterTask(cls, opt)
	if err != nil {
		blog.Errorf("build ImportCluster task for cluster %s with cloudprovider %s failed, %s",
			cls.ClusterName, cls.Provider, err.Error())
		return nil, err
	}

	return task, nil
}

// ListCluster queries ZKS clusters in the requested region.
func (c *Cluster) ListCluster(opt *cloudprovider.ListClusterOption) ([]*proto.CloudClusterInfo, error) {
	if opt == nil || opt.Account == nil || len(opt.Account.SecretID) == 0 ||
		len(opt.Account.SecretKey) == 0 || len(opt.Region) == 0 {
		return nil, fmt.Errorf("%s ListCluster lost credential or region info", cloudName)
	}

	cli, err := api.NewZKSClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}

	items, err := cli.ListClusters(opt.Region)
	if err != nil {
		return nil, err
	}

	list := make([]*proto.CloudClusterInfo, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		clusterID := utils.StringPtrToString(item.ClusterId)
		if utils.StringPtrToString(item.RegionId) != opt.Region || !api.ValidResourceID(clusterID) {
			continue
		}
		list = append(list, &proto.CloudClusterInfo{
			ClusterID:      clusterID,
			ClusterName:    utils.StringPtrToString(item.ClusterName),
			ClusterVersion: utils.StringPtrToString(item.CurrentVersion),
			ClusterStatus:  utils.StringPtrToString(item.ClusterStatus),
			Location:       opt.Region,
		})
	}
	return list, nil
}

// CheckClusterEndpointStatus checks cluster availability, endpoint mode, and API server CRD connectivity.
func (c *Cluster) CheckClusterEndpointStatus(clusterID string, isExtranet bool,
	opt *cloudprovider.CheckEndpointStatusOption) (bool, error) {
	if opt == nil || opt.Account == nil || len(opt.Account.SecretID) == 0 ||
		len(opt.Account.SecretKey) == 0 || len(opt.Region) == 0 {
		return false, fmt.Errorf("%s CheckClusterEndpointStatus lost authorization", cloudName)
	}
	if !api.ValidResourceID(clusterID) {
		return false, fmt.Errorf("%s CheckClusterEndpointStatus invalid clusterID", cloudName)
	}

	cli, err := api.NewZKSClient(&opt.CommonOption)
	if err != nil {
		return false, err
	}

	info, err := cli.GetClusterDetail(clusterID)
	if err != nil {
		return false, err
	}
	if utils.StringPtrToString(info.RegionId) != opt.Region {
		return false, fmt.Errorf("ZKS cluster[%s] does not belong to region[%s]", clusterID, opt.Region)
	}
	status := utils.StringPtrToString(info.ClusterStatus)
	if !strings.EqualFold(status, api.ClusterStatusRunning) {
		return false, fmt.Errorf("ZKS cluster[%s] status[%s] is not running", clusterID, status)
	}
	if isExtranet && info.EndpointPublicAccess != nil && !*info.EndpointPublicAccess {
		return false, fmt.Errorf("ZKS cluster[%s] public API server access is disabled", clusterID)
	}

	kubeConfig, err := cli.GetClusterKubeConfig(clusterID, isExtranet, true)
	if err != nil {
		return false, err
	}

	if _, err = api.CheckClusterKubeConfig(kubeConfig); err != nil {
		return false, err
	}

	return true, nil
}

// CreateCluster builds the background task to create a managed ZKS cluster.
func (c *Cluster) CreateCluster(cls *proto.Cluster, opt *cloudprovider.CreateClusterOption) (*proto.Task, error) {
	if cls == nil {
		return nil, fmt.Errorf("%s CreateCluster cluster is empty", cloudName)
	}
	if opt == nil || opt.Cloud == nil {
		return nil, fmt.Errorf("%s CreateCluster cluster opt or cloud is empty", cloudName)
	}
	if opt.Account == nil || len(opt.Account.SecretID) == 0 || len(opt.Account.SecretKey) == 0 ||
		len(opt.Region) == 0 {
		return nil, fmt.Errorf("%s CreateCluster opt lost valid credential info", cloudName)
	}

	mgr, err := cloudprovider.GetTaskManager(opt.Cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when CreateCluster %s failed, %s",
			opt.Cloud.CloudID, cls.ClusterName, err.Error())
		return nil, err
	}

	task, err := mgr.BuildCreateClusterTask(cls, opt)
	if err != nil {
		blog.Errorf("build CreateCluster task for cluster %s with cloudprovider %s failed, %s",
			cls.ClusterName, cls.Provider, err.Error())
		return nil, err
	}

	return task, nil
}

// CreateVirtualCluster creates a virtual cluster.
func (c *Cluster) CreateVirtualCluster(cls *proto.Cluster,
	opt *cloudprovider.CreateVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// DeleteCluster deletes a Kubernetes cluster.
func (c *Cluster) DeleteCluster(cls *proto.Cluster, opt *cloudprovider.DeleteClusterOption) (*proto.Task, error) {
	if cls == nil {
		return nil, fmt.Errorf("%s DeleteCluster cluster is empty", cloudName)
	}
	if opt == nil || opt.Cloud == nil {
		return nil, fmt.Errorf("%s DeleteCluster cluster opt or cloud is empty", cloudName)
	}
	if opt.Account == nil || len(opt.Account.SecretID) == 0 || len(opt.Account.SecretKey) == 0 ||
		len(opt.Region) == 0 {
		return nil, fmt.Errorf("%s DeleteCluster opt lost valid credential info", cloudName)
	}

	mgr, err := cloudprovider.GetTaskManager(opt.Cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cloud %s TaskManager when DeleteCluster %s failed, %s",
			opt.Cloud.CloudID, cls.ClusterName, err.Error())
		return nil, err
	}

	task, err := mgr.BuildDeleteClusterTask(cls, opt)
	if err != nil {
		blog.Errorf("build DeleteCluster task for cluster %s with cloudprovider %s failed, %s",
			cls.ClusterName, cls.Provider, err.Error())
		return nil, err
	}

	return task, nil
}

// DeleteVirtualCluster deletes a virtual cluster.
func (c *Cluster) DeleteVirtualCluster(cls *proto.Cluster,
	opt *cloudprovider.DeleteVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetCluster retrieves cluster details from cloud provider.
func (c *Cluster) GetCluster(cloudID string, opt *cloudprovider.GetClusterOption) (*proto.Cluster, error) {
	if !api.ValidResourceID(cloudID) || opt == nil || opt.Cluster == nil {
		return nil, fmt.Errorf("%s GetCluster invalid cluster ID or option", cloudName)
	}
	cli, err := api.NewZKSClient(&opt.CommonOption)
	if err != nil {
		return nil, err
	}
	info, err := cli.GetClusterDetail(cloudID)
	if err != nil {
		return nil, err
	}

	api.SyncClusterMetaFromZKS(opt.Cluster, info, nil)
	syncClusterRuntime(opt.Cluster)
	return opt.Cluster, nil
}

// Node access can lag behind import. Keep the last known runtime until nodes are reachable.
func syncClusterRuntime(cls *proto.Cluster) {
	if cls == nil {
		return
	}
	if cls.ClusterAdvanceSettings == nil {
		cls.ClusterAdvanceSettings = &proto.ClusterAdvanceSetting{}
	}
	opts, model := options.GetGlobalCMOptions(), cloudprovider.GetStorageModel()
	if cls.ClusterID == "" || opts == nil || model == nil {
		blog.Warnf("zenlayer GetCluster[%s] cluster client is not ready", cls.ClusterID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nodes, err := clusterops.NewK8SOperator(opts, model).ListClusterNodes(ctx, cls.ClusterID)
	if err != nil {
		blog.Warnf("zenlayer GetCluster[%s] failed to list nodes for runtime discovery: %v", cls.ClusterID, err)
		return
	}

	versions := make(map[string]string)
	for _, node := range nodes {
		if node == nil {
			continue
		}
		name, version, ok := strings.Cut(node.Status.NodeInfo.ContainerRuntimeVersion, "://")
		name = strings.ToLower(strings.TrimSpace(name))
		version = strings.TrimSpace(version)
		if ok && name != "" && version != "" && versions[name] == "" {
			versions[name] = version
		}
	}
	for _, name := range []string{common.ContainerdRuntime, common.DockerContainerRuntime} {
		if version := versions[name]; version != "" {
			cls.ClusterAdvanceSettings.ContainerRuntime = name
			cls.ClusterAdvanceSettings.RuntimeVersion = version
			return
		}
	}
	blog.Warnf("zenlayer GetCluster[%s] no runtime found on %d nodes", cls.ClusterID, len(nodes))
}

// CheckClusterCidrAvailable checks whether cluster CIDR is available.
func (c *Cluster) CheckClusterCidrAvailable(cls *proto.Cluster,
	opt *cloudprovider.CheckClusterCIDROption) (bool, error) {
	return false, cloudprovider.ErrCloudNotImplemented
}

// GetNodesInCluster lists nodes in the cluster.
func (c *Cluster) GetNodesInCluster(cls *proto.Cluster, opt *cloudprovider.GetNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// AddNodesToCluster adds nodes to the cluster.
func (c *Cluster) AddNodesToCluster(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.AddNodesOption) ([]*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// DeleteNodesFromCluster removes nodes from the cluster.
func (c *Cluster) DeleteNodesFromCluster(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.DeleteNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// EnableExternalNodeSupport enables external node support for the cluster.
func (c *Cluster) EnableExternalNodeSupport(cls *proto.Cluster,
	opt *cloudprovider.EnableExternalNodeOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListOsImage lists official ZKS worker images matching the target cluster's Kubernetes version.
func (c *Cluster) ListOsImage(provider, clusterID string, opt *cloudprovider.CommonOption) ([]*proto.OsImage, error) {
	if opt == nil || opt.Account == nil {
		return nil, fmt.Errorf("%s ListOsImage lost credential info", cloudName)
	}
	// When ListCloudOsImageAction fans out ALL across providers, only return official images once.
	if provider != "" && provider != common.PublicImageProvider && !strings.EqualFold(provider, api.ImageSourceOfficial) {
		return []*proto.OsImage{}, nil
	}

	systemID, err := resolveZKSClusterSystemID(clusterID)
	if err != nil {
		return nil, fmt.Errorf("%s ListOsImage %w", cloudName, err)
	}

	cli, err := api.NewZKSClient(opt)
	if err != nil {
		return nil, err
	}

	resp, err := cli.ListWorkerImages(systemID)
	if err != nil {
		return nil, err
	}

	images := make([]*proto.OsImage, 0, len(resp.Images))
	for _, img := range resp.Images {
		if img == nil {
			continue
		}
		imageID := strings.TrimSpace(utils.StringPtrToString(img.ImageId))
		if imageID == "" {
			continue
		}
		osName := strings.TrimSpace(utils.StringPtrToString(img.OsName))
		alias := strings.TrimSpace(utils.StringPtrToString(img.ImageName))
		if alias == "" {
			alias = osName
		}
		if alias == "" {
			alias = imageID
		}
		if osName == "" {
			osName = alias
		}
		series := strings.TrimSpace(strings.Join([]string{
			strings.TrimSpace(utils.StringPtrToString(img.OsDistro)),
			strings.TrimSpace(utils.StringPtrToString(img.OsVersion)),
		}, " "))
		customize := ""
		if img.MinSystemDiskSize != nil && *img.MinSystemDiskSize > 0 {
			customize = fmt.Sprintf("%s%d", api.MinSystemDiskSizePrefix, *img.MinSystemDiskSize)
		}
		images = append(images, &proto.OsImage{
			ImageID:         imageID,
			Alias:           alias,
			OsName:          osName,
			SeriesName:      series,
			OsCustomizeType: customize,
			Status:          "NORMAL",
			Provider:        common.PublicImageProvider,
		})
	}
	return images, nil
}

func resolveZKSClusterSystemID(clusterID string) (string, error) {
	id := strings.TrimSpace(clusterID)
	if id == "" {
		return "", errors.New("clusterID is required to query ZKS worker images")
	}
	if model := cloudprovider.GetStorageModel(); model != nil {
		cls, err := model.GetCluster(context.Background(), id)
		if err == nil && cls != nil && strings.TrimSpace(cls.SystemID) != "" {
			return strings.TrimSpace(cls.SystemID), nil
		}
		if strings.HasPrefix(id, "BCS-") {
			if err != nil {
				return "", fmt.Errorf("get cluster[%s] failed: %w", id, err)
			}
			return "", fmt.Errorf("cluster[%s] has no ZKS systemID", id)
		}
	} else if strings.HasPrefix(id, "BCS-") {
		return "", fmt.Errorf("storage model unavailable to resolve cluster[%s]", id)
	}
	if !api.ValidResourceID(id) {
		return "", fmt.Errorf("invalid clusterID %q", id)
	}
	return id, nil
}

// ListProjects lists cloud projects.
func (c *Cluster) ListProjects(opt *cloudprovider.CommonOption) ([]*proto.CloudProject, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// UpdateCloudKubeConfig updates the cluster kubeconfig.
func (c *Cluster) UpdateCloudKubeConfig(kubeconfig string,
	opt *cloudprovider.UpdateCloudKubeConfigOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// GetMasterSuggestedMachines returns suggested master machine specs.
func (c *Cluster) GetMasterSuggestedMachines(level, vpcID string,
	opt *cloudprovider.GetMasterSuggestedMachinesOption) ([]*proto.InstanceTemplateConfig, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// AddSubnetsToCluster adds subnets to the cluster.
func (c *Cluster) AddSubnetsToCluster(ctx context.Context, subnet *proto.SubnetSource,
	opt *cloudprovider.AddSubnetsToClusterOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// AppendCloudNodeInfo appends extra cloud node metadata when listing cluster nodes.
func (c *Cluster) AppendCloudNodeInfo(ctx context.Context, nodes []*proto.ClusterNode,
	opt *cloudprovider.CommonOption) error {
	return nil
}

// CheckIfGetNodesFromCluster checks whether nodes can be queried directly from Kubernetes API.
func (c *Cluster) CheckIfGetNodesFromCluster(ctx context.Context, cluster *proto.Cluster,
	nodes []*proto.ClusterNode) bool {
	return true
}

// SwitchClusterNetwork switches cluster network mode.
func (c *Cluster) SwitchClusterNetwork(cls *proto.Cluster, subnet *proto.SubnetSource,
	opt *cloudprovider.SwitchClusterNetworkOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// CheckClusterNetworkStatus checks cluster network transition status.
func (c *Cluster) CheckClusterNetworkStatus(cloudID string,
	opt *cloudprovider.CheckClusterNetworkStatusOption) (bool, error) {
	return false, cloudprovider.ErrCloudNotImplemented
}

// CheckHighAvailabilityMasterNodes checks master node high availability.
func (c *Cluster) CheckHighAvailabilityMasterNodes(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.CheckHaMasterNodesOption) error {
	return nil
}
