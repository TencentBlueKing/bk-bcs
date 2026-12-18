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

	cs "github.com/alibabacloud-go/cs-20151215/v8/client"
	"github.com/alibabacloud-go/tea/tea"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/alicloud/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/clusterops"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
)

var clusterMgr sync.Once

var _ cloudprovider.ClusterManager = (*Cluster)(nil)

func init() {
	clusterMgr.Do(func() {
		cloudprovider.InitClusterManager(cloudName, &Cluster{})
	})
}

// Cluster implements Alibaba Cloud cluster discovery and connectivity.
type Cluster struct{}

// ListCluster lists cloud clusters in the selected region.
func (*Cluster) ListCluster(opt *cloudprovider.ListClusterOption) ([]*proto.CloudClusterInfo, error) {
	if opt == nil {
		return nil, errors.New("alicloud cluster list options are required")
	}
	client, err := api.NewCSClient(opt.Account)
	if err != nil {
		return nil, err
	}
	return client.ListClusters(opt.Region)
}

// CheckClusterEndpointStatus checks Kubernetes access through the selected cloud endpoint.
func (*Cluster) CheckClusterEndpointStatus(clusterID string, isExtranet bool,
	opt *cloudprovider.CheckEndpointStatusOption) (bool, error) {
	if opt == nil {
		return false, errors.New("alicloud connectivity options are required")
	}
	client, err := api.NewCSClient(opt.Account)
	if err != nil {
		return false, err
	}
	config, err := client.GetClusterKubeConfig(clusterID, opt.Region, isExtranet)
	if err != nil {
		return false, err
	}
	if err = checkKubernetesAccess(config); err != nil {
		return false, err
	}
	return true, nil
}

// CreateCluster is not supported yet.
func (*Cluster) CreateCluster(cls *proto.Cluster, opt *cloudprovider.CreateClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// CreateVirtualCluster is not supported yet.
func (*Cluster) CreateVirtualCluster(cls *proto.Cluster,
	opt *cloudprovider.CreateVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ImportCluster builds the task for importing an existing ACK cluster.
func (*Cluster) ImportCluster(cls *proto.Cluster, opt *cloudprovider.ImportClusterOption) (*proto.Task, error) {
	if cls == nil || opt == nil || opt.Cloud == nil || opt.Account == nil || opt.Region == "" {
		return nil, errors.New("alicloud cluster import options are required")
	}
	mgr, err := cloudprovider.GetTaskManager(cloudName)
	if err != nil {
		return nil, err
	}
	return mgr.BuildImportClusterTask(cls, opt)
}

// DeleteCluster is not supported yet.
func (*Cluster) DeleteCluster(cls *proto.Cluster, opt *cloudprovider.DeleteClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// DeleteVirtualCluster is not supported yet.
func (*Cluster) DeleteVirtualCluster(cls *proto.Cluster,
	opt *cloudprovider.DeleteVirtualClusterOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// GetCluster refreshes cloud fields for the cluster detail page without persisting them.
func (*Cluster) GetCluster(cloudID string, opt *cloudprovider.GetClusterOption) (*proto.Cluster, error) {
	if cloudID == "" || opt == nil || opt.Cluster == nil {
		return nil, errors.New("alicloud cluster detail options are required")
	}
	client, err := api.NewCSClient(opt.Account)
	if err != nil {
		return nil, err
	}
	detail, err := client.GetClusterInfo(cloudID, opt.Region)
	if err != nil {
		return nil, err
	}
	updateACKClusterInfo(opt.Cluster, detail)
	operator := clusterops.NewK8SOperator(options.GetGlobalCMOptions(), cloudprovider.GetStorageModel())
	updateACKRuntimeInfo(opt.Cluster, operator)
	return opt.Cluster, nil
}

func updateACKClusterInfo(cls *proto.Cluster, detail *cs.DescribeClusterDetailResponseBody) {
	cls.SystemID = tea.StringValue(detail.ClusterId)
	cls.VpcID = tea.StringValue(detail.VpcId)
	cls.ManageType = common.ClusterManageTypeManaged
	if cls.ClusterBasicSettings == nil {
		cls.ClusterBasicSettings = &proto.ClusterBasicSetting{}
	}
	cls.ClusterBasicSettings.Version = tea.StringValue(detail.CurrentVersion)
	cls.ClusterBasicSettings.VersionName = tea.StringValue(detail.CurrentVersion)
	cls.ClusterBasicSettings.ClusterLevel = tea.StringValue(detail.ClusterSpec)
	if cls.NetworkSettings == nil {
		cls.NetworkSettings = &proto.NetworkSetting{}
	}
	cls.NetworkSettings.ClusterIPv4CIDR = tea.StringValue(detail.ContainerCidr)
	cls.NetworkSettings.ServiceIPv4CIDR = tea.StringValue(detail.ServiceCidr)
}

// CheckClusterCidrAvailable is not supported yet.
func (*Cluster) CheckClusterCidrAvailable(cls *proto.Cluster, opt *cloudprovider.CheckClusterCIDROption) (bool, error) {
	return false, cloudprovider.ErrCloudNotImplemented
}

// GetNodesInCluster is not supported yet.
func (*Cluster) GetNodesInCluster(cls *proto.Cluster, opt *cloudprovider.GetNodesOption) ([]*proto.Node, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// AddNodesToCluster is not supported yet.
func (*Cluster) AddNodesToCluster(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.AddNodesOption) ([]*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// DeleteNodesFromCluster is not supported yet.
func (*Cluster) DeleteNodesFromCluster(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.DeleteNodesOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// EnableExternalNodeSupport is not supported yet.
func (*Cluster) EnableExternalNodeSupport(cls *proto.Cluster, opt *cloudprovider.EnableExternalNodeOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// ListOsImage is not supported yet.
func (*Cluster) ListOsImage(provider, clusterID string, opt *cloudprovider.CommonOption) ([]*proto.OsImage, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// ListProjects is not supported yet.
func (*Cluster) ListProjects(opt *cloudprovider.CommonOption) ([]*proto.CloudProject, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// UpdateCloudKubeConfig is not supported yet.
func (*Cluster) UpdateCloudKubeConfig(kubeconfig string, opt *cloudprovider.UpdateCloudKubeConfigOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// GetMasterSuggestedMachines is not supported yet.
func (*Cluster) GetMasterSuggestedMachines(level, vpcId string,
	opt *cloudprovider.GetMasterSuggestedMachinesOption) ([]*proto.InstanceTemplateConfig, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// AddSubnetsToCluster is not supported yet.
func (*Cluster) AddSubnetsToCluster(ctx context.Context, subnet *proto.SubnetSource,
	opt *cloudprovider.AddSubnetsToClusterOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// AppendCloudNodeInfo is not supported yet.
func (*Cluster) AppendCloudNodeInfo(ctx context.Context, nodes []*proto.ClusterNode,
	opt *cloudprovider.CommonOption) error {
	return cloudprovider.ErrCloudNotImplemented
}

// CheckIfGetNodesFromCluster is not supported yet.
func (*Cluster) CheckIfGetNodesFromCluster(ctx context.Context, cluster *proto.Cluster,
	nodes []*proto.ClusterNode) bool {
	return false
}

// SwitchClusterNetwork is not supported yet.
func (*Cluster) SwitchClusterNetwork(
	cls *proto.Cluster, subnet *proto.SubnetSource, opt *cloudprovider.SwitchClusterNetworkOption) (*proto.Task, error) {
	return nil, cloudprovider.ErrCloudNotImplemented
}

// CheckClusterNetworkStatus is not supported yet.
func (*Cluster) CheckClusterNetworkStatus(cloudID string,
	opt *cloudprovider.CheckClusterNetworkStatusOption) (bool, error) {
	return false, cloudprovider.ErrCloudNotImplemented
}

// CheckHighAvailabilityMasterNodes is not supported yet.
func (*Cluster) CheckHighAvailabilityMasterNodes(cls *proto.Cluster, nodes []*proto.Node,
	opt *cloudprovider.CheckHaMasterNodesOption) error {
	return cloudprovider.ErrCloudNotImplemented
}
