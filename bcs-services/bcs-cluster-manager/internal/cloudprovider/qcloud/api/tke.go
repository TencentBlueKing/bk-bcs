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
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	tke "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/tke/v20180525"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	icommon "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// NewTkeClient init Tke client
func NewTkeClient(opt *cloudprovider.CommonOption) (*TkeClient, error) {
	if opt == nil || opt.Account == nil || len(opt.Account.SecretID) == 0 || len(opt.Account.SecretKey) == 0 {
		return nil, cloudprovider.ErrCloudCredentialLost
	}
	if len(opt.Region) == 0 {
		return nil, cloudprovider.ErrCloudRegionLost
	}

	// qcloud account
	credential := common.NewCredential(opt.Account.SecretID, opt.Account.SecretKey)
	cpf := profile.NewClientProfile()
	if opt.CommonConf.CloudInternalEnable {
		cpf.HttpProfile.Endpoint = opt.CommonConf.CloudDomain
	}

	// tke client
	cli, err := tke.NewClient(credential, opt.Region, cpf)
	if err != nil {
		return nil, cloudprovider.ErrCloudInitFailed
	}
	commonCli, err := NewClient(credential, opt.Region, cpf)
	if err != nil {
		return nil, cloudprovider.ErrCloudInitFailed
	}

	return &TkeClient{tke: cli, tkeCommon: commonCli}, nil
}

// TkeClient xxx
type TkeClient struct {
	tke       *tke.Client
	tkeCommon *Client
}

// TKE cluster relative interface

// CreateTKECluster create tke cluster
func (cli *TkeClient) CreateTKECluster(createReq *CreateClusterRequest) (*CreateClusterResponse, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	req, err := generateClusterRequestInfo(createReq)
	if err != nil {
		return nil, err
	}

	tags, _ := json.Marshal(createReq.ClusterBasic.TagSpecification)
	blog.Infof("CreateTKECluster tags %s", tags)

	resp, err := cli.tke.CreateCluster(req)
	if err != nil {
		blog.Errorf("create tke cluster failed, clusterName[%s]: %s",
			createReq.ClusterBasic.ClusterName, convertTkeErr(err))
		return nil, fmt.Errorf("create tke cluster failed, clusterName[%s], err: %s", createReq.ClusterBasic.ClusterName, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("CreateTKECluster client CreateCluster[%s] but lost response information",
			createReq.ClusterBasic.ClusterName)
		return nil, cloudprovider.ErrCloudLostResponse
	}

	// check response data
	blog.Infof("RequestId[%s] tke client DescribeClusters[%s] response successful",
		response.RequestId, createReq.ClusterBasic.ClusterName)

	if response.ClusterId == nil || *response.ClusterId == "" {
		return nil, fmt.Errorf("CreateTKECluster client CreateCluster[%s] failed: clusterID is empty",
			createReq.ClusterBasic.ClusterName)
	}

	return &CreateClusterResponse{ClusterID: *response.ClusterId}, nil
}

// GetTKECluster get tke cluster info
func (cli *TkeClient) GetTKECluster(clusterID string) (*tke.Cluster, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	if len(clusterID) == 0 {
		return nil, fmt.Errorf("GetTKECluster failed: clusterID is empty")
	}

	// create cluster request
	req := tke.NewDescribeClustersRequest()
	req.ClusterIds = append(req.ClusterIds, common.StringPtr(clusterID))

	resp, err := cli.tke.DescribeClusters(req)
	if err != nil {
		blog.Errorf("get tke cluster failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("get tke cluster failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("GetTKECluster client DescribeClusters[%s] but lost response information", clusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeClusters[%s] response num %v",
		response.RequestId, clusterID, response.TotalCount,
	)

	if response.TotalCount == nil || *response.TotalCount == 0 || len(response.Clusters) == 0 {
		return nil, fmt.Errorf("GetTKECluster client DescribeClusters[%s] response data empty", clusterID)
	}

	return response.Clusters[0], nil
}

// ListTKECluster get tke cluster list, region parameter init tke client
func (cli *TkeClient) ListTKECluster() ([]*tke.Cluster, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	var (
		initOffset     int64
		clusterList    = make([]*tke.Cluster, 0)
		clusterListLen = 100
	)

	for {
		if clusterListLen != 100 {
			break
		}
		req := tke.NewDescribeClustersRequest()
		req.Offset = common.Int64Ptr(initOffset)
		req.Limit = common.Int64Ptr(int64(100))

		resp, err := cli.tke.DescribeClusters(req)
		if err != nil {
			blog.Errorf("list tke cluster failed,: %s", convertTkeErr(err))
			return nil, fmt.Errorf("list tke cluster failed,, err: %s", convertTkeErr(err))
		}
		// check response
		response := resp.Response
		if response == nil {
			return nil, cloudprovider.ErrCloudLostResponse
		}
		blog.Info("ListTKECluster %v DescribeClusters success", response.RequestId, response.TotalCount)

		clusterList = append(clusterList, response.Clusters...)
		clusterListLen = len(response.Clusters)
		initOffset += 100
	}

	return clusterList, nil
}

// DeleteTKECluster delete cluster bu clusterID, deleteMode: terminate retain
func (cli *TkeClient) DeleteTKECluster(clusterID string, deleteMode DeleteMode) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}

	if len(clusterID) == 0 {
		return fmt.Errorf("DeleteTKECluster failed: clusterID is empty")
	}

	if deleteMode != Terminate && deleteMode != Retain && deleteMode != "" {
		return fmt.Errorf("DeleteTKECluster[%s] invalid deleteMode[%s]", clusterID, deleteMode)
	}

	// default deleteMode
	if deleteMode == "" {
		deleteMode = Retain
	}

	// create cluster request
	req := tke.NewDeleteClusterRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.InstanceDeleteMode = common.StringPtr(deleteMode.String())

	resp, err := cli.tke.DeleteCluster(req)
	if err != nil {
		blog.Errorf("delete tke cluster failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("delete tke cluster failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("DeleteTKECluster client DeleteCluster[%s] but lost response information", clusterID)
		return cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeClusters[%s] response successful",
		response.RequestId, clusterID)

	return nil
}

// TKE node relative interface

// QueryTkeClusterAllInstances query all cluster instances
func (cli *TkeClient) QueryTkeClusterAllInstances(ctx context.Context, clusterID string,
	filter QueryFilter) ([]*InstanceInfo, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	if len(clusterID) == 0 {
		return nil, fmt.Errorf("GetTKECluster failed: clusterID is empty")
	}

	traceID := utils.GetTraceIDFromContext(ctx)

	var (
		initOffset      int64
		instanceList    = make([]*InstanceInfo, 0)
		instanceListLen = 100
		instanceIDList  []string
	)

	for {
		if instanceListLen != 100 {
			break
		}
		req := tke.NewDescribeClusterInstancesRequest()
		req.ClusterId = common.StringPtr(clusterID)
		req.InstanceRole = common.StringPtr(ALL.String())
		if filter != nil {
			req.Filters = filter.BuildFilters()
		}
		req.Offset = common.Int64Ptr(initOffset)
		req.Limit = common.Int64Ptr(int64(100))

		resp, err := cli.tke.DescribeClusterInstances(req)
		if err != nil {
			blog.Errorf("query tke cluster instances failed, clusterID[%s]: %s",
				clusterID, convertTkeErr(err))
			return nil, fmt.Errorf("query tke cluster instances failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
		}
		// check response
		response := resp.Response
		if response == nil {
			return nil, cloudprovider.ErrCloudLostResponse
		}
		blog.Infof("traceID[%s] RequestId[%s] tke client DescribeClusterInstances[%s:%v] response successful",
			traceID, response.RequestId, clusterID, response.TotalCount)

		for _, instance := range response.InstanceSet {
			instanceList = append(instanceList, &InstanceInfo{
				InstanceID:         utils.StringPtrToString(instance.InstanceId),
				InstanceIP:         utils.StringPtrToString(instance.LanIP),
				InstanceRole:       utils.StringPtrToString(instance.InstanceRole),
				InstanceState:      utils.StringPtrToString(instance.InstanceState),
				NodePoolId:         utils.StringPtrToString(instance.NodePoolId),
				AutoscalingGroupId: utils.StringPtrToString(instance.AutoscalingGroupId),
			})

			instanceIDList = append(instanceIDList, utils.StringPtrToString(instance.InstanceId))
		}

		instanceListLen = len(response.InstanceSet)
		initOffset += 100
	}

	blog.Infof("traceID[%s] QueryTkeClusterAllInstances[%+v]", traceID, instanceIDList)
	return instanceList, nil
}

// QueryTkeClusterInstances query cluster specified instances, attention limit max 100.
// if limit > 100, need to split chunks
func (cli *TkeClient) QueryTkeClusterInstances(clusterReq *DescribeClusterInstances) ([]*tke.Instance, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	if len(clusterReq.ClusterID) == 0 || len(clusterReq.InstanceIDs) == 0 {
		return nil, fmt.Errorf("GetTKECluster failed: clusterID or InstanceIDs is empty")
	}

	req := tke.NewDescribeClusterInstancesRequest()
	req.ClusterId = common.StringPtr(clusterReq.ClusterID)

	if len(clusterReq.InstanceIDs) > 0 {
		req.InstanceIds = common.StringPtrs(clusterReq.InstanceIDs)
	}

	req.InstanceRole = common.StringPtr(WORKER.String())
	if len(clusterReq.InstanceRole) > 0 {
		req.InstanceRole = common.StringPtr(clusterReq.InstanceRole.String())
	}
	req.Limit = common.Int64Ptr(limit)

	// tke DescribeClusterInstances
	resp, err := cli.tke.DescribeClusterInstances(req)
	if err != nil {
		blog.Errorf("query tke cluster instances failed, clusterID[%s]: %s",
			clusterReq.ClusterID, convertTkeErr(err))
		return nil, fmt.Errorf("query tke cluster instances failed, clusterID[%s], err: %s", clusterReq.ClusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("QueryTkeClusterInstances client DescribeClusterInstances[%s] but lost response information",
			clusterReq.ClusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeClusterInstances[%s] response num %v",
		response.RequestId, clusterReq.ClusterID, response.TotalCount,
	)

	if response.TotalCount == nil || *response.TotalCount == 0 || len(response.InstanceSet) == 0 {
		return nil, fmt.Errorf("QueryTkeClusterInstances client DescribeClusterInstances[%s] response data empty",
			clusterReq.ClusterID)
	}

	return response.InstanceSet, nil
}

// DeleteTkeClusterInstance delete tke cluster instance
func (cli *TkeClient) DeleteTkeClusterInstance(deleteReq *DeleteInstancesRequest) (*DeleteInstancesResult, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	err := deleteReq.validate()
	if err != nil {
		return nil, err
	}

	// default deleteMode
	if deleteReq.DeleteMode == "" {
		deleteReq.DeleteMode = Retain
	}

	// delete tke cluster instance request
	req := tke.NewDeleteClusterInstancesRequest()
	req.ClusterId = common.StringPtr(deleteReq.ClusterID)
	req.InstanceDeleteMode = common.StringPtr(deleteReq.DeleteMode.String())
	req.ForceDelete = common.BoolPtr(deleteReq.ForceDelete)

	if len(deleteReq.Instances) > 0 {
		req.InstanceIds = common.StringPtrs(deleteReq.Instances)
	}

	// tke DeleteClusterInstances
	resp, err := cli.tke.DeleteClusterInstances(req)
	if err != nil {
		blog.Errorf("delete tke cluster instance failed, clusterID[%s]: %s",
			deleteReq.ClusterID, convertTkeErr(err))
		return nil, fmt.Errorf("delete tke cluster instance failed, clusterID[%s], err: %s", deleteReq.ClusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("DeleteTkeClusterInstance client DeleteTkeClusterInstance[%s] but lost response information",
			deleteReq.ClusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DeleteTkeClusterInstance[%s] response successful",
		response.RequestId, deleteReq.ClusterID)

	result := &DeleteInstancesResult{
		Success:  common.StringValues(response.SuccInstanceIds),
		Failure:  common.StringValues(response.FailedInstanceIds),
		NotFound: common.StringValues(response.NotFoundInstanceIds),
	}

	return result, nil
}

// AddExistedInstancesToCluster add node to cluster
func (cli *TkeClient) AddExistedInstancesToCluster(addReq *AddExistedInstanceReq) (*AddExistedInstanceRsp, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	err := addReq.validate()
	if err != nil {
		return nil, err
	}

	req := generateAddExistedInstancesReq(addReq)

	blog.Infof("AddExistedInstancesToCluster request %+v", req)

	// tke AddExistedInstances
	resp, err := cli.tke.AddExistedInstances(req)
	if err != nil {
		blog.Errorf("add existed instances to cluster failed, clusterID[%s]: %s",
			addReq.ClusterID, convertTkeErr(err))
		return nil, fmt.Errorf("add existed instances to cluster failed, clusterID[%s], err: %s", addReq.ClusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("AddExistedInstancesToCluster client AddExistedInstances[%s] but lost response information",
			addReq.ClusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] tke client AddExistedInstancesToCluster[%s] response successful",
		response.RequestId, addReq.ClusterID)

	result := &AddExistedInstanceRsp{
		FailedInstanceIDs: common.StringValues(response.FailedInstanceIds),
		FailedReasons:     common.StringValues(response.FailedReasons),

		SuccessInstanceIDs: common.StringValues(response.SuccInstanceIds),
		TimeoutInstanceIDs: common.StringValues(response.TimeoutInstanceIds),
	}

	return result, nil
}

// DescribeInstanceCreateProgress describe instance create progress
func (cli *TkeClient) DescribeInstanceCreateProgress(clusterId, instanceId string) (string, error) {
	req := NewDescribeInstanceCreateProgressRequest()
	req.ClusterId = common.StringPtr(clusterId)
	req.InstanceId = common.StringPtr(instanceId)

	resp, err := cli.tkeCommon.DescribeInstanceCreateProgress(req)
	if err != nil {
		blog.Errorf("describe instance create progress failed, clusterID[%s] instanceID[%s]: %s",
			clusterId, instanceId, convertTkeErr(err))
		return "", fmt.Errorf("describe instance create progress failed, clusterID[%s] instanceID[%s], err: %s",
			clusterId, instanceId, convertTkeErr(err))
	}

	if resp == nil || resp.Response == nil {
		return "", fmt.Errorf("response empty")
	}

	var (
		failedReason string
	)
	for i := range resp.Response.Progress {
		if resp.Response.Progress[i] != nil && resp.Response.Progress[i].Status != nil &&
			*resp.Response.Progress[i].Status == FailedInstanceTke.String() {
			failedReason = *resp.Response.Progress[i].Message
			break
		}
	}

	return failedReason, nil
}

// TKE network relative interface

// EnableTKEVpcCniMode enable vpc-cni plugin: tke-route-eni开启的是策略路由模式，tke-direct-eni开启的是独立网卡模式
func (cli *TkeClient) EnableTKEVpcCniMode(input *EnableVpcCniInput) error {
	req := tke.NewEnableVpcCniNetworkTypeRequest()
	req.ClusterId = &input.TkeClusterID
	req.VpcCniType = &input.VpcCniType
	// 是否开启固定IP模式
	req.EnableStaticIp = &input.EnableStaticIp
	// 容器子网
	if len(input.SubnetsIDs) > 0 {
		req.Subnets = common.StringPtrs(input.SubnetsIDs)
	}
	// 固定IP模式下，Pod销毁后退还IP的时间，传参必须大于300；不传默认IP永不销毁。
	if input.ExpiredSeconds >= 0 {
		if input.ExpiredSeconds < 300 {
			input.ExpiredSeconds = 300
		}
		req.ExpiredSeconds = common.Uint64Ptr(uint64(input.ExpiredSeconds))
	}

	// tke EnableVpcCniNetworkType
	resp, err := cli.tke.EnableVpcCniNetworkType(req)
	if err != nil {
		blog.Errorf("enable vpc-cni mode failed,: %s", convertTkeErr(err))
		return fmt.Errorf("enable vpc-cni mode failed,, err: %s", convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("EnableTKEVpcCniMode resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("EnableTKEVpcCniMode successful, requestID[%v]", resp.Response.RequestId)
	return nil
}

// GetEnableVpcCniProgress enable vpc-cni progress
func (cli *TkeClient) GetEnableVpcCniProgress(clusterID string) (*GetEnableVpcCniProgressOutput, error) {
	req := tke.NewDescribeEnableVpcCniProgressRequest()
	req.ClusterId = &clusterID

	// tke DescribeEnableVpcCniProgress
	resp, err := cli.tke.DescribeEnableVpcCniProgress(req)
	if err != nil {
		blog.Errorf("query vpc-cni progress failed,: %s", convertTkeErr(err))
		return nil, fmt.Errorf("query vpc-cni progress failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("GetEnableVpcCniProgress resp is nil")
		return nil, cloudprovider.ErrCloudLostResponse
	}

	// Status: Running/Succeed/Failed, return Message when task Failed
	out := &GetEnableVpcCniProgressOutput{}
	if resp.Response.Status != nil {
		out.Status = *resp.Response.Status
	}
	if resp.Response.ErrorMessage != nil {
		out.Message = *resp.Response.ErrorMessage
	}
	if resp.Response.RequestId != nil {
		out.RequestID = *resp.Response.RequestId
	}
	return out, nil
}

// AddVpcCniSubnets add vpc-cni mode subnet
func (cli *TkeClient) AddVpcCniSubnets(input *AddVpcCniSubnetsInput) error {
	req := tke.NewAddVpcCniSubnetsRequest()
	req.ClusterId = &input.ClusterID
	req.VpcId = &input.VpcID
	if len(input.SubnetIDs) > 0 {
		req.SubnetIds = common.StringPtrs(input.SubnetIDs)
	}

	// tke AddVpcCniSubnets
	resp, err := cli.tke.AddVpcCniSubnets(req)
	if err != nil {
		sdkErrMsg := convertTkeErr(err)
		blog.Errorf("add vpc-cni subnets failed, clusterID[%s] vpcID[%s] subnets[%v]: %s",
			input.ClusterID, input.VpcID, input.SubnetIDs, sdkErrMsg)
		return fmt.Errorf("add vpc-cni subnets failed, clusterID[%s] vpcID[%s] subnets[%v], err: %s",
			input.ClusterID, input.VpcID, input.SubnetIDs, sdkErrMsg)
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("AddVpcCniSubnets resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}

	return nil
}

// CloseVpcCniMode close extra vpc-cni mode
func (cli *TkeClient) CloseVpcCniMode(clusterID string) error {
	req := tke.NewDisableVpcCniNetworkTypeRequest()
	req.ClusterId = &clusterID

	// tke DisableVpcCniNetworkType
	resp, err := cli.tke.DisableVpcCniNetworkType(req)
	if err != nil {
		blog.Errorf("close vpc-cni mode failed,: %s", convertTkeErr(err))
		return fmt.Errorf("close vpc-cni mode failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("CloseVpcCniMode resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}

	return nil
}

// AddClusterCIDR cluster add cidr, support ignore cidr conflict when ignore is true
// AddClusterCIDR 给集群追加容器网段(CIDR)
func (cli *TkeClient) AddClusterCIDR(clusterId string, cidrs []string, ignore bool) error {
	req := tke.NewAddClusterCIDRRequest()
	req.ClusterId = common.StringPtr(clusterId)
	if len(cidrs) > 0 {
		req.ClusterCIDRs = common.StringPtrs(cidrs)
	}
	req.IgnoreClusterCIDRConflict = common.BoolPtr(ignore)

	resp, err := cli.tke.AddClusterCIDR(req)
	if err != nil {
		blog.Errorf("add cluster cidr failed, clusterID[%s]: %s", clusterId, convertTkeErr(err))
		return fmt.Errorf("add cluster cidr failed, clusterID[%s] cidrs[%v], err: %s", clusterId, cidrs, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("AddClusterCIDR resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("cluster[%s] add cidrs[%v] success", clusterId, cidrs)

	return nil
}

// DescribeVpcCniPodLimits 查询机型可支持的最大VPC-CNI模式Pod数量
// return max pod number supported by instance type in vpc-cni mode, including route-eni and direct-eni
func (cli *TkeClient) DescribeVpcCniPodLimits(zone string, instanceType string) (*DescribeVpcCniPodLimitsOut, error) {
	req := tke.NewDescribeVpcCniPodLimitsRequest()
	req.Zone = common.StringPtr(zone)
	req.InstanceType = common.StringPtr(instanceType)

	resp, err := cli.tke.DescribeVpcCniPodLimits(req)
	if err != nil {
		blog.Errorf("describe vpc-cni pod limits failed, zone[%s] instanceType[%s]: %s",
			zone, instanceType, convertTkeErr(err))
		return nil, fmt.Errorf("describe vpc-cni pod limits failed, zone[%s] instanceType[%s], err: %s", zone, instanceType, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DescribeVpcCniPodLimits resp is nil")
		return nil, cloudprovider.ErrCloudLostResponse
	}

	if resp.Response.TotalCount == nil || *resp.Response.TotalCount == 0 ||
		len(resp.Response.PodLimitsInstanceSet) == 0 {
		return nil, fmt.Errorf("DescribeVpcCniPodLimits[%s:%s] empty", zone, instanceType)
	}

	blog.Infof("DescribeVpcCniPodLimits[%s:%s] successful", zone, instanceType)

	limits := PodLimits{}
	if len(resp.Response.PodLimitsInstanceSet) > 0 && resp.Response.PodLimitsInstanceSet[0] != nil &&
		resp.Response.PodLimitsInstanceSet[0].PodLimits != nil {
		if resp.Response.PodLimitsInstanceSet[0].PodLimits.TKERouteENINonStaticIP != nil {
			limits.RouterEniNonStaticIP = *resp.Response.PodLimitsInstanceSet[0].PodLimits.TKERouteENINonStaticIP
		}
		if resp.Response.PodLimitsInstanceSet[0].PodLimits.TKERouteENIStaticIP != nil {
			limits.RouterEniStaticIP = *resp.Response.PodLimitsInstanceSet[0].PodLimits.TKERouteENIStaticIP
		}
		if resp.Response.PodLimitsInstanceSet[0].PodLimits.TKEDirectENI != nil {
			limits.directEni = *resp.Response.PodLimitsInstanceSet[0].PodLimits.TKEDirectENI
		}
	}

	return &DescribeVpcCniPodLimitsOut{
		Zone:         zone,
		InstanceType: instanceType,
		Limits:       limits,
	}, nil
}

// TKE other relative interface

// GetTKEClusterVersions get tke cluster versions, return supported cluster versions list
func (cli *TkeClient) GetTKEClusterVersions() ([]*Versions, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	req := tke.NewDescribeVersionsRequest()

	// tke DescribeVersions
	resp, err := cli.tke.DescribeVersions(req)
	if err != nil {
		blog.Errorf("get tke cluster versions failed,: %s", convertTkeErr(err))
		return nil, fmt.Errorf("get tke cluster versions failed,, err: %s", convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("GetTKEClusterVersions client DescribeVersions but lost response information")
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeVersions response successful", response.RequestId)

	if response.TotalCount == nil || *response.TotalCount == 0 || len(response.VersionInstanceSet) == 0 {
		return nil, fmt.Errorf("GetTKEClusterVersions client DescribeVersions response data empty")
	}

	versions := make([]*Versions, 0)
	for i := range response.VersionInstanceSet {
		versions = append(versions, &Versions{
			Name:    *response.VersionInstanceSet[i].Name,
			Version: *response.VersionInstanceSet[i].Version,
		})
	}

	return versions, nil
}

// GetTKEClusterKubeConfig get clusterKubeConfig: isExtranet internal/external kubeConfig
func (cli *TkeClient) GetTKEClusterKubeConfig(clusterID string, isExtranet bool) (string, error) {
	if cli == nil {
		return "", cloudprovider.ErrServerIsNil
	}

	if clusterID == "" {
		return "", fmt.Errorf("clusterID is null")
	}

	req := tke.NewDescribeClusterKubeconfigRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.IsExtranet = common.BoolPtr(isExtranet)

	// tke DescribeClusterKubeconfig
	resp, err := cli.tke.DescribeClusterKubeconfig(req)
	if err != nil {
		blog.Errorf("get tke cluster kubeconfig failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return "", fmt.Errorf("get tke cluster kubeconfig failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	if resp == nil || resp.Response == nil {
		blog.Errorf("GetTKEClusterKubeConfig client DescribeClusterKubeconfig but lost response information")
		return "", cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%v] tke client DescribeClusterKubeconfig response successful", resp.Response.RequestId)
	if resp.Response.Kubeconfig == nil {
		blog.Errorf("GetTKEClusterKubeConfig client DescribeClusterKubeconfig Kubeconfig is nil")
		return "", cloudprovider.ErrCloudLostResponse
	}
	baseRet := base64.StdEncoding.EncodeToString([]byte(*resp.Response.Kubeconfig))

	return baseRet, nil
}

// GetClusterEndpointStatus 查询集群访问端口状态
func (cli *TkeClient) GetClusterEndpointStatus(clusterID string, isExtranet bool) (EndpointStatus, error) {
	if cli == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if clusterID == "" {
		return "", fmt.Errorf("clusterID is null")
	}

	req := tke.NewDescribeClusterEndpointStatusRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.IsExtranet = common.BoolPtr(isExtranet)

	// tke DescribeClusterEndpointStatus
	resp, err := cli.tke.DescribeClusterEndpointStatus(req)
	if err != nil {
		blog.Errorf("get cluster endpoint status failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return "", fmt.Errorf("get cluster endpoint status failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	if resp == nil || resp.Response == nil {
		blog.Errorf("GetClusterEndpointStatus client DescribeClusterEndpointStatus but lost response information")
		return "", cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%v] tke client DescribeClusterEndpointStatus response successful", resp.Response.RequestId)

	if resp.Response.Status == nil {
		blog.Errorf("GetClusterEndpointStatus client DescribeClusterEndpointStatus failed: %v", "status nil")
		return "", cloudprovider.ErrCloudLostResponse
	}

	return EndpointStatus(*resp.Response.Status), nil
}

// CreateClusterEndpoint create cluster access endpoint, enable public/private network access by default
// CreateClusterEndpoint 创建集群访问端口,默认开启公网访问
func (cli *TkeClient) CreateClusterEndpoint(clusterID string, config ClusterEndpointConfig) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if clusterID == "" {
		return fmt.Errorf("clusterID is null")
	}

	// 开启内网/外网访问的端口
	req := config.getEndpointConfig(clusterID)

	// tke CreateClusterEndpoint
	resp, err := cli.tke.CreateClusterEndpoint(req)
	if err != nil {
		blog.Errorf("create cluster endpoint failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("create cluster endpoint failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("CreateClusterEndpoint resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}

	// check response data
	blog.Infof("RequestId[%v] tke client CreateClusterEndpoint response successful", resp.Response.RequestId)

	return nil
}

// DeleteClusterEndpoint delete cluster access endpoint, support deleting public/private network access
// DeleteClusterEndpoint 删除集群访问端口,默认开启公网访问
func (cli *TkeClient) DeleteClusterEndpoint(clusterID string, isExtranet bool) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if clusterID == "" {
		return fmt.Errorf("clusterID is null")
	}

	req := tke.NewDeleteClusterEndpointRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.IsExtranet = common.BoolPtr(isExtranet)

	// tke DeleteClusterEndpoint
	resp, err := cli.tke.DeleteClusterEndpoint(req)
	if err != nil {
		blog.Errorf("delete cluster endpoint failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("delete cluster endpoint failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DeleteClusterEndpoint resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}

	// check response data
	blog.Infof("RequestId[%v] tke client DeleteClusterEndpoint response successful", resp.Response.RequestId)

	return nil
}

// GetTKEClusterImages get tke cluster images info
func (cli *TkeClient) GetTKEClusterImages() ([]*Images, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	req := tke.NewDescribeImagesRequest()

	// tke DescribeImages
	resp, err := cli.tke.DescribeImages(req)
	if err != nil {
		blog.Errorf("get tke cluster images failed,: %s", convertTkeErr(err))
		return nil, fmt.Errorf("get tke cluster images failed,, err: %s", convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("GetTKEClusterImages client DescribeImages but lost response information")
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeImages response successful", response.RequestId)

	if response.TotalCount == nil || *response.TotalCount == 0 || len(response.ImageInstanceSet) == 0 {
		return nil, fmt.Errorf("GetTKEClusterImages client DescribeImages response data empty")
	}

	images := make([]*Images, 0)
	for i := range response.ImageInstanceSet {
		images = append(images, &Images{
			OsName:  *response.ImageInstanceSet[i].OsName,
			ImageID: *response.ImageInstanceSet[i].ImageId,
		})
	}

	return images, nil
}

// CreateClusterNodePool create cluster node pool, return cluster node pool id
func (cli *TkeClient) CreateClusterNodePool(nodePool *CreateNodePoolInput) (string, error) {
	blog.Infof("CreateClusterNodePool input: %", utils.ToJSONString(nodePool))
	if *nodePool.LaunchConfigurePara.InternetAccessible.InternetChargeType == InternetChargeTypeBandwidthPrepaid {
		nodePool.LaunchConfigurePara.InternetAccessible.InternetChargeType = common.StringPtr(InternetChargeTypeBandwidthPostpaidByHour) // nolint
	}
	req := generateClusterNodePool(nodePool)
	if req == nil {
		blog.Errorf("CreateClusterNodePool failed: generateClusterNodePool failed, CreateClusterNodePoolRequest is nil")
		return "", fmt.Errorf("CreateClusterNodePool failed: CreateClusterNodePoolRequest is nil")
	}
	if len(*req.AutoScalingGroupPara) == 0 {
		blog.Errorf("CreateClusterNodePool failed: AutoScalingGroupPara is empty")
		return "", fmt.Errorf("CreateClusterNodePool failed: AutoScalingGroupPara is empty")
	}
	if len(*req.LaunchConfigurePara) == 0 {
		blog.Errorf("CreateClusterNodePool failed: LaunchConfigurePara is empty")
		return "", fmt.Errorf("CreateClusterNodePool failed: LaunchConfigurePara is empty")
	}

	// tke CreateClusterNodePool
	resp, err := cli.tke.CreateClusterNodePool(req)

	if err != nil {
		blog.Errorf("create cluster node pool failed,: %s", convertTkeErr(err))
		return "", fmt.Errorf("create cluster node pool failed,, err: %s", convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("CreateClusterNodePool client CreateClusterNodePool but lost response information")
		return "", cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%v] tke client CreateClusterNodePool response successful", resp.Response.RequestId)
	if resp.Response.NodePoolId == nil {
		blog.Errorf("CreateClusterNodePool client CreateClusterNodePool NodePoolId is nil")
		return "", cloudprovider.ErrCloudLostResponse
	}
	return *resp.Response.NodePoolId, nil
}

// DescribeClusterNodePools describe cluster node pools
func (cli *TkeClient) DescribeClusterNodePools(clusterID string, filters []*Filter) ([]*tke.NodePool, int, error) {
	blog.Infof("DescribeClusterNodePools input: clusterID[%s], filters[%s]", clusterID, utils.ToJSONString(filters))
	req := tke.NewDescribeClusterNodePoolsRequest()
	req.ClusterId = common.StringPtr(clusterID)
	if len(filters) > 0 {
		req.Filters = make([]*tke.Filter, 0)
		for _, v := range filters {
			req.Filters = append(req.Filters, &tke.Filter{
				Name: common.StringPtr(v.Name), Values: common.StringPtrs(v.Values)})
		}
	}

	// tke DescribeClusterNodePools
	resp, err := cli.tke.DescribeClusterNodePools(req)
	if err != nil {
		blog.Errorf("describe cluster node pools failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, 0, fmt.Errorf("describe cluster node pools failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DescribeClusterNodePools client DescribeClusterNodePools but lost response information")
		return nil, 0, cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%v] tke client DescribeClusterNodePools response successful", resp.Response.RequestId)
	totalCount := 0
	if resp.Response.TotalCount != nil {
		totalCount = int(*resp.Response.TotalCount)
	}
	return resp.Response.NodePoolSet, totalCount, nil
}

// DescribeClusterNodePoolDetail describe cluster node pool detail
func (cli *TkeClient) DescribeClusterNodePoolDetail(clusterID string, nodePoolID string) (*tke.NodePool, error) {
	blog.Infof("DescribeClusterNodePoolDetail, clusterID: %s, nodePoolID: %s", clusterID, nodePoolID)
	req := tke.NewDescribeClusterNodePoolDetailRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(nodePoolID)

	// tke DescribeClusterNodePoolDetail
	resp, err := cli.tke.DescribeClusterNodePoolDetail(req)
	if err != nil {
		blog.Errorf("describe cluster node pool detail failed, clusterID[%s] nodePoolID[%s]: %s",
			clusterID, nodePoolID, convertTkeErr(err))
		return nil, fmt.Errorf("describe cluster node pool detail failed, clusterID[%s] nodePoolID[%s], err: %s", clusterID, nodePoolID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DescribeClusterNodePoolDetail resp is nil")
		return nil, cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] tke client DescribeClusterNodePoolDetail response successful", resp.Response.RequestId)
	return resp.Response.NodePool, nil
}

// ModifyClusterNodePool modify cluster node pool
func (cli *TkeClient) ModifyClusterNodePool(req *tke.ModifyClusterNodePoolRequest) error {
	blog.Infof("ModifyClusterNodePool request: %s", utils.ToJSONString(req))

	// tke ModifyClusterNodePool
	resp, err := cli.tke.ModifyClusterNodePool(req)
	if err != nil {
		blog.Errorf("modify cluster node pool failed,: %s", convertTkeErr(err))
		return fmt.Errorf("modify cluster node pool failed,, err: %s", convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("ModifyClusterNodePool resp is nil")
		return fmt.Errorf("ModifyClusterNodePool resp is nil")
	}
	blog.Infof("RequestId[%s] tke client ModifyClusterNodePool response successful", resp.Response.RequestId)
	return nil
}

// DeleteClusterNodePool delete cluster node pool
func (cli *TkeClient) DeleteClusterNodePool(clusterID string, nodePoolIDs []string, keepInstance bool) error {
	blog.Infof("DeleteClusterNodePool input: clusterID: %s, nodePoolIDs: %s, keepInstance: %t", clusterID,
		utils.ToJSONString(nodePoolIDs), keepInstance)
	req := tke.NewDeleteClusterNodePoolRequest()
	req.ClusterId = common.StringPtr(clusterID)
	if len(nodePoolIDs) > 0 {
		req.NodePoolIds = common.StringPtrs(nodePoolIDs)
	}
	req.KeepInstance = common.BoolPtr(keepInstance)

	// tke DeleteClusterNodePool
	resp, err := cli.tke.DeleteClusterNodePool(req)
	if err != nil {
		blog.Errorf("delete cluster node pool failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("delete cluster node pool failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DeleteClusterNodePool resp is nil")
		return fmt.Errorf("DeleteClusterNodePool resp is nil")
	}
	blog.Infof("RequestId[%s] tke client DeleteClusterNodePool response successful", resp.Response.RequestId)
	return nil
}

// ModifyNodePoolCapacity modify node pool desired capacity about asg
// call tke ModifyNodePoolDesiredCapacityAboutAsg to scale asg desired capacity
func (cli *TkeClient) ModifyNodePoolCapacity(clusterID string, nodePoolID string,
	desiredCapacity int64) error {
	blog.Infof("ModifyNodePoolDesiredCapacityAboutAsg input: clusterID: %s, nodePoolID: %s, desiredCapacity: %d",
		clusterID, nodePoolID, desiredCapacity)
	req := tke.NewModifyNodePoolDesiredCapacityAboutAsgRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(nodePoolID)
	req.DesiredCapacity = common.Int64Ptr(desiredCapacity)

	// tke ModifyNodePoolDesiredCapacityAboutAsg
	resp, err := cli.tke.ModifyNodePoolDesiredCapacityAboutAsg(req)
	if err != nil {
		blog.Errorf("modify node pool capacity failed, clusterID[%s] nodePoolID[%s]: %s",
			clusterID, nodePoolID, convertTkeErr(err))
		return fmt.Errorf("modify node pool capacity failed, clusterID[%s] nodePoolID[%s], err: %s", clusterID, nodePoolID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("ModifyNodePoolDesiredCapacityAboutAsg resp is nil")
		return fmt.Errorf("ModifyNodePoolDesiredCapacityAboutAsg resp is nil")
	}
	blog.Infof("RequestId[%s] tke client ModifyNodePoolDesiredCapacityAboutAsg response successful",
		resp.Response.RequestId)
	return nil
}

// ModifyNodePoolInstanceTypes modify node pool instance types
func (cli *TkeClient) ModifyNodePoolInstanceTypes(clusterID string, nodePoolID string, instanceTypes []string) error {
	blog.Infof("ModifyNodePoolInstanceTypes input: clusterID: %s, nodePoolID: %s, instanceTypes: %s",
		clusterID, nodePoolID, utils.ToJSONString(instanceTypes))
	req := tke.NewModifyNodePoolInstanceTypesRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(nodePoolID)
	if len(instanceTypes) > 0 {
		req.InstanceTypes = common.StringPtrs(instanceTypes)
	}

	// tke ModifyNodePoolInstanceTypes
	resp, err := cli.tke.ModifyNodePoolInstanceTypes(req)
	if err != nil {
		blog.Errorf("modify node pool instance types failed, clusterID[%s] nodePoolID[%s]: %s",
			clusterID, nodePoolID, convertTkeErr(err))
		return fmt.Errorf("modify node pool instance types failed, clusterID[%s] nodePoolID[%s], err: %s",
			clusterID, nodePoolID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("ModifyNodePoolInstanceTypes resp is nil")
		return fmt.Errorf("ModifyNodePoolInstanceTypes resp is nil")
	}
	blog.Infof("RequestId[%s] tke client ModifyNodePoolInstanceTypes response successful", resp.Response.RequestId)
	return nil
}

// RemoveNodeFromNodePool remove node from node pool
func (cli *TkeClient) RemoveNodeFromNodePool(clusterID string, nodePoolID string, nodeIDs []string) error {
	blog.Infof("RemoveNodeFromNodePool input: clusterID: %s, nodePoolID: %s, nodeIDs: %s", clusterID, nodePoolID,
		utils.ToJSONString(nodeIDs))
	req := tke.NewRemoveNodeFromNodePoolRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(nodePoolID)
	allNodes := utils.SplitStringsChunks(nodeIDs, limit)
	for _, v := range allNodes {
		if len(v) > 0 {
			req.InstanceIds = common.StringPtrs(v)
			// tke RemoveNodeFromNodePool
			resp, err := cli.tke.RemoveNodeFromNodePool(req)
			if err != nil {
				blog.Errorf("remove node from node pool failed, clusterID[%s] nodePoolID[%s]: %s",
					clusterID, nodePoolID, convertTkeErr(err))
				return fmt.Errorf("remove node from node pool failed, clusterID[%s] nodePoolID[%s], err: %s",
					clusterID, nodePoolID, convertTkeErr(err))
			}
			if resp == nil || resp.Response == nil {
				blog.Errorf("RemoveNodeFromNodePool resp is nil")
				return fmt.Errorf("RemoveNodeFromNodePool resp is nil")
			}
			blog.Infof("RequestId[%s] tke client RemoveNodeFromNodePool response successful", resp.Response.RequestId)
		}
	}
	return nil
}

// AddNodeToNodePool add node to node pool
func (cli *TkeClient) AddNodeToNodePool(clusterID string, nodePoolID string, nodeIDs []string) error {
	blog.Infof("AddNodeToNodePool input: clusterID: %s, nodePoolID: %s, nodeIDs: %s", clusterID, nodePoolID,
		utils.ToJSONString(nodeIDs))
	req := tke.NewAddNodeToNodePoolRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(nodePoolID)
	allNodes := utils.SplitStringsChunks(nodeIDs, limit)
	for _, v := range allNodes {
		if len(v) > 0 {
			req.InstanceIds = common.StringPtrs(v)
			// tke AddNodeToNodePool
			resp, err := cli.tke.AddNodeToNodePool(req)
			if err != nil {
				blog.Errorf("add node to node pool failed, clusterID[%s] nodePoolID[%s]: %s",
					clusterID, nodePoolID, convertTkeErr(err))
				return fmt.Errorf("add node to node pool failed, clusterID[%s] nodePoolID[%s], err: %s", clusterID, nodePoolID, convertTkeErr(err))
			}
			if resp == nil || resp.Response == nil {
				blog.Errorf("AddNodeToNodePool resp is nil")
				return fmt.Errorf("AddNodeToNodePool resp is nil")
			}
			blog.Infof("RequestId[%s] tke client AddNodeToNodePool response successful", resp.Response.RequestId)
		}
	}
	return nil
}

// GetNodeGroupInstances describe nodegroup instances by clusterID and nodeGroupID,
// use DescribeClusterInstances with nodepool-id filter and paging by limit/offset
func (cli *TkeClient) GetNodeGroupInstances(clusterID, nodeGroupID string) ([]*tke.Instance, error) {
	blog.Infof("GetNodeGroupInstances input: clusterID: %s, nodeGroupID", clusterID, nodeGroupID)
	req := tke.NewDescribeClusterInstancesRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.Limit = common.Int64Ptr(limit)
	req.Filters = make([]*tke.Filter, 0)
	req.Filters = append(req.Filters, &tke.Filter{
		Name: common.StringPtr("nodepool-id"), Values: common.StringPtrs([]string{nodeGroupID})})
	req.Filters = append(req.Filters, &tke.Filter{
		Name: common.StringPtr("nodepool-instance-type"), Values: common.StringPtrs([]string{"ALL"})})
	got, total := 0, 0
	first := true
	ins := make([]*tke.Instance, 0)
	for got < total || first {
		first = false
		req.Offset = common.Int64Ptr(int64(got))
		// tke DescribeClusterInstances
		resp, err := cli.tke.DescribeClusterInstances(req)
		if err != nil {
			blog.Errorf("get node group instances failed, clusterID[%s] nodeGroupID[%s]: %s",
				clusterID, nodeGroupID, convertTkeErr(err))
			return nil, fmt.Errorf("get node group instances failed, clusterID[%s] nodeGroupID[%s], err: %s",
				clusterID, nodeGroupID, convertTkeErr(err))
		}
		if resp == nil || resp.Response == nil {
			blog.Errorf("DescribeClusterInstances resp is nil")
			return nil, fmt.Errorf("DescribeClusterInstances resp is nil")
		}
		blog.Infof("DescribeClusterInstances success, requestID: %v", resp.Response.RequestId)
		ins = append(ins, resp.Response.InstanceSet...)
		got += len(resp.Response.InstanceSet)
		if resp.Response.TotalCount != nil {
			total = int(*resp.Response.TotalCount)
		}
	}
	return ins, nil
}

// TKE集群支持第三方节点功能

// EnableExternalNodeSupport 开启关闭集群第三方节点池特性
func (cli *TkeClient) EnableExternalNodeSupport(clusterID string, config EnableExternalNodeConfig) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return fmt.Errorf("EnableExternalNodeSupport failed: clusterID is empty")
	}

	err := config.validate()
	if err != nil {
		return err
	}

	req := NewEnableExternalNodeSupportRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.ClusterExternalConfig = &ClusterExternalConfig{
		NetworkType: common.StringPtr(config.NetworkType),
		SubnetId:    common.StringPtr(config.SubnetId),
		ClusterCIDR: common.StringPtr(config.ClusterCIDR),
		Enabled:     common.BoolPtr(config.Enabled),
	}

	resp, err := cli.tkeCommon.EnableExternalNodeSupport(req)
	if err != nil {
		blog.Errorf("enable external node support failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("enable external node support failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("EnableExternalNodeSupport resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%v] tke client EnableExternalNodeSupport[%s] success",
		resp.Response.RequestId, clusterID)

	return nil
}

// DescribeExternalNodeScript 获取第三方节点添加脚本
func (cli *TkeClient) DescribeExternalNodeScript(clusterID string,
	config DescribeExternalNodeScriptConfig) (*DescribeExternalNodeScriptResponseParams, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return nil, fmt.Errorf("DescribeExternalNodeScript failed: clusterID is empty")
	}
	err := config.validate()
	if err != nil {
		return nil, err
	}

	req := NewDescribeExternalNodeScriptRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(config.NodePoolId)
	if len(config.Interface) > 0 {
		req.Interface = common.StringPtr(config.Interface)
	}
	if len(config.Name) > 0 {
		req.Name = common.StringPtr(config.Name)
	}
	if config.Internal {
		req.Internal = common.BoolPtr(true)
	}

	resp, err := cli.tkeCommon.DescribeExternalNodeScript(req)
	if err != nil {
		blog.Errorf("describe external node script failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("describe external node script failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	return resp.Response, nil
}

// DeleteExternalNode delete third-party nodes from cluster by node names, force flag controls whether skip graceful draining
// DeleteExternalNode 删除第三方节点
func (cli *TkeClient) DeleteExternalNode(clusterID string, config DeleteExternalNodeConfig) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return fmt.Errorf("DeleteExternalNode failed: clusterID is empty")
	}
	err := config.validate()
	if err != nil {
		return err
	}

	req := NewDeleteExternalNodeRequest()
	req.ClusterId = common.StringPtr(clusterID)
	if len(config.Names) > 0 {
		req.Names = common.StringPtrs(config.Names)
	}
	req.Force = common.BoolPtr(config.Force)

	resp, err := cli.tkeCommon.DeleteExternalNode(req)
	if err != nil {
		blog.Errorf("delete external node failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("delete external node failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DeleteExternalNode resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%v] tke client DeleteExternalNode[%s] success", resp.Response.RequestId, clusterID)

	return nil
}

// DeleteExternalNodePool delete third-party node pools from cluster by node pool ids, force flag controls whether skip graceful draining
// DeleteExternalNodePool 删除第三方节点池
func (cli *TkeClient) DeleteExternalNodePool(clusterID string, config DeleteExternalNodePoolConfig) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return fmt.Errorf("DeleteExternalNodePool failed: clusterID is empty")
	}
	err := config.validate()
	if err != nil {
		return err
	}

	req := NewDeleteExternalNodePoolRequest()
	req.ClusterId = common.StringPtr(clusterID)
	if len(config.NodePoolIds) > 0 {
		req.NodePoolIds = common.StringPtrs(config.NodePoolIds)
	}
	req.Force = common.BoolPtr(config.Force)

	resp, err := cli.tkeCommon.DeleteExternalNodePool(req)
	if err != nil {
		blog.Errorf("delete external node pool failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("delete external node pool failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	if resp == nil || resp.Response == nil {
		blog.Errorf("DeleteExternalNodePool resp is nil")
		return cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%v] tke client DeleteExternalNodePool[%s] success", resp.Response.RequestId, clusterID)

	return nil
}

// DescribeExternalNodePools 查看第三方节点池列表
func (cli *TkeClient) DescribeExternalNodePools(clusterID string) ([]*ExternalNodePool, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return nil, fmt.Errorf("DescribeExternalNodePools failed: clusterID is empty")
	}

	req := NewDescribeExternalNodePoolsRequest()
	req.ClusterId = common.StringPtr(clusterID)

	resp, err := cli.tkeCommon.DescribeExternalNodePools(req)
	if err != nil {
		blog.Errorf("describe external node pools failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("describe external node pools failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("DescribeExternalNodePools[%s] but lost response information", clusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeExternalNodePools[%s] response num %v",
		response.RequestId, clusterID, response.TotalCount,
	)

	return response.NodePoolSet, nil
}

// DescribeExternalNodeSupportConfig 查看开启第三方节点池配置信息
func (cli *TkeClient) DescribeExternalNodeSupportConfig(
	clusterID string) (*DescribeExternalNodeConfigInfoResponse, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return nil, fmt.Errorf("DescribeExternalNodeSupportConfig failed: clusterID is empty")
	}

	req := NewDescribeExternalNodeSupportConfigRequest()
	req.ClusterId = common.StringPtr(clusterID)

	resp, err := cli.tkeCommon.DescribeExternalNodeSupportConfig(req)
	if err != nil {
		blog.Errorf("describe external node support config failed, clusterID[%s]: %s",
			clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("describe external node support config failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("DescribeExternalNodeSupportConfig[%s] but lost response information", clusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeExternalNodeSupportConfig[%s] success",
		response.RequestId, clusterID)

	externalNodeConfig := &DescribeExternalNodeConfigInfoResponse{
		ClusterCIDR:  *response.ClusterCIDR,
		NetworkType:  *response.NetworkType,
		SubnetId:     *response.SubnetId,
		Enabled:      *response.Enabled,
		AS:           *response.AS,
		SwitchIP:     *response.SwitchIP,
		Status:       *response.Status,
		FailedReason: *response.FailedReason,
		Master:       *response.Master,
		Proxy:        *response.Proxy,
	}

	return externalNodeConfig, nil
}

// CreateExternalNodePool 创建第三方节点池
func (cli *TkeClient) CreateExternalNodePool(clusterID string, config CreateExternalNodePoolConfig) (string, error) {
	if cli == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return "", fmt.Errorf("CreateExternalNodePool failed: clusterID is empty")
	}

	err := config.validate()
	if err != nil {
		return "", err
	}
	req := config.transToTkeExternalNodeConfig(clusterID)

	resp, err := cli.tkeCommon.CreateExternalNodePool(req)
	if err != nil {
		blog.Errorf("create external node pool failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return "", fmt.Errorf("create external node pool failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("CreateExternalNodePool[%s] but lost response information", clusterID)
		return "", cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client CreateExternalNodePool[%s] success",
		response.RequestId, clusterID)

	return *response.NodePoolId, nil
}

// ModifyExternalNodePool 修改第三方节点池
func (cli *TkeClient) ModifyExternalNodePool(clusterID string, config ModifyExternalNodePoolConfig) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return fmt.Errorf("CreateExternalNodePool failed: clusterID is empty")
	}

	err := config.validate()
	if err != nil {
		return err
	}

	req := NewModifyExternalNodePoolRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(config.NodePoolId)
	if len(config.Name) > 0 {
		req.Name = common.StringPtr(config.Name)
	}
	if len(config.Labels) > 0 {
		req.Labels = config.Labels
	}
	if len(config.Taints) > 0 {
		req.Taints = config.Taints
	}

	resp, err := cli.tkeCommon.ModifyExternalNodePool(req)
	if err != nil {
		blog.Errorf("modify external node pool failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("modify external node pool failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("ModifyExternalNodePool[%s] but lost response information", clusterID)
		return cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client ModifyExternalNodePool[%s] success",
		response.RequestId, clusterID)

	return nil
}

// DescribeExternalNode 查看第三方节点列表
func (cli *TkeClient) DescribeExternalNode(
	clusterID string, config DescribeExternalNodeConfig) ([]ExternalNodeInfo, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return nil, fmt.Errorf("DescribeExternalNode failed: clusterID is empty")
	}
	err := config.validate()
	if err != nil {
		return nil, err
	}

	req := NewDescribeExternalNodeRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.NodePoolId = common.StringPtr(config.NodePoolId)
	if len(config.Names) > 0 {
		req.Names = common.StringPtrs(config.Names)
	}

	resp, err := cli.tkeCommon.DescribeExternalNode(req)
	if err != nil {
		blog.Errorf("describe external node failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("describe external node failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}
	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("DescribeExternalNode[%s] but lost response information", clusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeExternalNode[%s] success: %v",
		response.RequestId, clusterID, response.TotalCount)

	externalNodes := make([]ExternalNodeInfo, 0)
	for i := range response.Nodes {
		externalNodes = append(externalNodes, ExternalNodeInfo{
			Name:          *response.Nodes[i].Name,
			NodePoolId:    *response.Nodes[i].NodePoolId,
			IP:            *response.Nodes[i].IP,
			Location:      *response.Nodes[i].Location,
			Status:        *response.Nodes[i].Status,
			CreatedTime:   *response.Nodes[i].CreatedTime,
			Reason:        *response.Nodes[i].Reason,
			Unschedulable: *response.Nodes[i].Unschedulable,
		})
	}

	return externalNodes, nil
}

// getCommonImages get common OS image series list from tkeCommon DescribeOSImages
func (cli *TkeClient) getCommonImages() ([]*OSImage, error) {
	req := NewDescribeOSImagesRequest()

	// tke DescribeOSImages
	resp, err := cli.tkeCommon.DescribeOSImages(req)
	if err != nil {
		blog.Errorf("describe os images failed,: %s", convertTkeErr(err))
		return nil, fmt.Errorf("describe os images failed, err: %s", convertTkeErr(err))
	}
	// check response
	response := resp.Response
	if response == nil {
		blog.Errorf("DescribeOsImages but lost response information")
		return nil, cloudprovider.ErrCloudLostResponse
	}
	// check response data
	blog.Infof("RequestId[%s] tke client DescribeOsImages success: %v",
		response.RequestId, response.TotalCount)

	return response.OSImageSeriesSet, nil
}

// DescribeOsImages pull common images
func (cli *TkeClient) DescribeOsImages(provider, clusterID string, bcsImageNameList []string,
	opt *cloudprovider.CommonOption) ([]*OSImage, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}

	images := make([]*OSImage, 0)

	switch provider {
	case icommon.MarketImageProvider:
		// market image provider
		for _, v := range utils.ImageOsList {
			if provider == v.Provider {
				images = append(images, &OSImage{
					SeriesName:      &v.SeriesName,
					Alias:           &v.Alias,
					Arch:            &v.Arch,
					OsName:          &v.OsName,
					OsCustomizeType: &v.OsCustomizeType,
					Status:          &v.Status,
					ImageId:         &v.ImageID,
				})
			}
		}
		return images, nil
	case icommon.PublicImageProvider:
		// public image provider
		return cli.getCommonImages()
	case icommon.PrivateImageProvider:
		// private image provider
		cvmImages, err := getCvmImagesByImageType(provider, opt)
		if err != nil {
			return nil, fmt.Errorf("DescribeOsImages[%s] DescribeImages failed: %v", provider, err)
		}

		for i := range cvmImages {
			images = append(images, &OSImage{
				Alias:   cvmImages[i].ImageName,
				Arch:    cvmImages[i].Architecture,
				OsName:  cvmImages[i].OsName,
				Status:  cvmImages[i].ImageState,
				ImageId: cvmImages[i].ImageId,
			})
		}
		return images, nil
	case icommon.BCSImageProvider:
		// bcs image provider
		if len(bcsImageNameList) > 0 {
			for _, imageName := range bcsImageNameList {
				image, err := getCvmImageByImageName(imageName, opt)
				if err != nil {
					return nil, fmt.Errorf("qcloud getCvmImageByImageName[%s] failed: %v", imageName, err)
				}

				images = append(images, &OSImage{
					Alias:   image.ImageName,
					Arch:    image.Architecture,
					OsName:  image.OsName,
					Status:  image.ImageState,
					ImageId: image.ImageId,
				})
			}
		}
		return images, nil
	case icommon.ClusterImageProvider:
		// cluster image provider
		if clusterID != "" {
			cls, _ := cloudprovider.GetClusterByID(clusterID)
			if cls != nil {
				clusterImageOs := cls.GetClusterBasicSettings().GetOS()
				image, err := getCvmImageByImageName(clusterImageOs, opt)
				if err != nil {
					return nil, fmt.Errorf("qcloud clusterImageOs getCvmImageByImageName[%s] failed: %v", clusterImageOs, err)
				}

				images = append(images, &OSImage{
					Alias:   image.ImageName,
					Arch:    image.Architecture,
					OsName:  image.OsName,
					Status:  image.ImageState,
					ImageId: image.ImageId,
				})
			}
		}
		return images, nil
	default:
	}

	return nil, fmt.Errorf("not supported image provider[%s]", provider)
}

// AcquireClusterAdminRole 获取账号 tke:admin 权限
func (cli *TkeClient) AcquireClusterAdminRole(clusterID string) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return fmt.Errorf("AcquireClusterAdminRole failed: clusterID is empty")
	}

	req := tke.NewAcquireClusterAdminRoleRequest()
	req.ClusterId = common.StringPtr(clusterID)

	resp, err := cli.tke.AcquireClusterAdminRole(req)
	if err != nil {
		blog.Errorf("acquire cluster admin role failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("acquire cluster admin role failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("AcquireClusterAdminRole[%s] but lost response information", clusterID)
		return cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%s] tke client AcquireClusterAdminRole response successful", resp.Response.RequestId)

	return nil
}

// DescribeClusterEndpoints 获取集群访问地址
func (cli *TkeClient) DescribeClusterEndpoints(clusterID string) (*ClusterEndpointInfo, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return nil, fmt.Errorf("DescribeClusterEndpoints failed: clusterID is empty")
	}

	req := tke.NewDescribeClusterEndpointsRequest()
	req.ClusterId = common.StringPtr(clusterID)

	resp, err := cli.tke.DescribeClusterEndpoints(req)
	if err != nil {
		blog.Errorf("describe cluster endpoints failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("describe cluster endpoints failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("DescribeClusterEndpoints[%s] but lost response information", clusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%s] tke client DescribeClusterEndpoints response successful", resp.Response.RequestId)

	endpointInfo := resp.Response

	return &ClusterEndpointInfo{
		CertClusterAuthority:    utils.StringPtrToString(endpointInfo.CertificationAuthority),
		ClusterExternalEndpoint: utils.StringPtrToString(endpointInfo.ClusterExternalEndpoint),
		ClusterIntranetEndpoint: utils.StringPtrToString(endpointInfo.ClusterIntranetEndpoint),
		ClusterExternalDomain:   utils.StringPtrToString(endpointInfo.ClusterExternalDomain),
		ClusterIntranetDomain:   utils.StringPtrToString(endpointInfo.ClusterIntranetDomain),
		ClusterDomain:           utils.StringPtrToString(endpointInfo.ClusterDomain),
		SecurityGroup:           utils.StringPtrToString(endpointInfo.SecurityGroup),
		ClusterExternalACL:      common.StringValues(endpointInfo.ClusterExternalACL),
	}, nil
}

/* Addon相关接口 */

// GetTkeAppChartVersionByName 获取AppChart版本
func (cli *TkeClient) GetTkeAppChartVersionByName(clusterType string, appName string) (string, error) {
	if cli == nil {
		return "", cloudprovider.ErrServerIsNil
	}
	if clusterType == "" {
		clusterType = TkeClusterType
	}

	req := tke.NewGetTkeAppChartListRequest()

	resp, err := cli.tke.GetTkeAppChartList(req)
	if err != nil {
		blog.Errorf("get tke app chart list failed, clusterType[%s] appName[%s]: %s",
			clusterType, appName, convertTkeErr(err))
		return "", fmt.Errorf("get tke app chart list failed, clusterType[%s] appName[%s], err: %s", clusterType, appName, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("GetTkeAppChartList[%s:%s] but lost response information", clusterType, appName)
		return "", cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%s] tke client GetTkeAppChartList response successful", resp.Response.RequestId)

	appChart := resp.Response

	for i := range appChart.AppCharts {
		if *appChart.AppCharts[i].Name == appName {
			return *appChart.AppCharts[i].LatestVersion, nil
		}
	}

	return "", nil
}

// EnableClusterAudit 开启集群审计
func (cli *TkeClient) EnableClusterAudit(clusterID, logsetId, topicId, topicRegion string, withoutCollection bool) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return fmt.Errorf("EnableClusterAudit failed: clusterID is empty")
	}

	req := NewEnableClusterAuditRequest()
	req.ClusterId = common.StringPtr(clusterID)
	req.LogsetId = common.StringPtr(logsetId)
	req.TopicId = common.StringPtr(topicId)
	req.TopicRegion = common.StringPtr(topicRegion)
	req.WithoutCollection = common.BoolPtr(withoutCollection)

	resp, err := cli.tkeCommon.EnableClusterAudit(req)
	if err != nil {
		blog.Errorf("enable cluster audit failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return fmt.Errorf("enable cluster audit failed, clusterID[%s], err: %s", clusterID, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("EnableClusterAudit[%s] but lost response information", clusterID)
		return cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%s] tke client EnableClusterAudit response successful", resp.Response.RequestId)

	return nil
}

// convertTkeErr 将腾讯云 SDK 返回的错误转换为去除 TencentCloudSDKError 包装前缀、
// 但保留具体错误原因(错误码/错误信息/RequestId)的字符串, 避免错误文案中出现无意义的
// TencentCloudSDKError 字样, 同时不丢失排查所需的真实报错信息
func convertTkeErr(err error) string {
	if err == nil {
		return ""
	}
	if sdkErr, ok := err.(*tcerr.TencentCloudSDKError); ok {
		return fmt.Sprintf("code[%s] message[%s] requestID[%s]", sdkErr.Code, sdkErr.Message, sdkErr.RequestId)
	}
	return err.Error()
}

// DescribeAvailableClusterVersion 获取集群可升级的所有版本
// 返回值: availableVersions 可升级版本(来自响应顶层 Versions)
func (cli *TkeClient) DescribeAvailableClusterVersion(clusterID string) (
	availableVersions []string, err error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if len(clusterID) == 0 {
		return nil, fmt.Errorf("DescribeAvailableClusterVersion failed: clusterID is empty")
	}

	req := tke.NewDescribeAvailableClusterVersionRequest()
	req.ClusterId = common.StringPtr(clusterID)

	// tke DescribeAvailableClusterVersion
	resp, err := cli.tke.DescribeAvailableClusterVersion(req)
	if err != nil {
		blog.Errorf("describe available cluster version failed, clusterID[%s]: %s", clusterID, convertTkeErr(err))
		return nil, fmt.Errorf("describe available cluster version failed, clusterID[%s], err: %s",
			clusterID, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("DescribeAvailableClusterVersion[%s] but lost response information", clusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%s] tke client DescribeAvailableClusterVersion[%s] response successful, "+
		"topVersions[%v] clusters[%v]",
		resp.Response.RequestId, clusterID, resp.Response.Versions, resp.Response.Clusters)

	// 可升级版本取自响应顶层 Versions
	availableVersions = make([]string, 0)
	for _, v := range resp.Response.Versions {
		availableVersions = append(availableVersions, utils.StringPtrToString(v))
	}

	return availableVersions, nil
}

// UpdateClusterVersion 升级集群组件到指定版本
func (cli *TkeClient) UpdateClusterVersion(input *UpdateClusterVersionInput) error {
	if cli == nil {
		return cloudprovider.ErrServerIsNil
	}
	if input == nil || len(input.ClusterID) == 0 {
		return fmt.Errorf("UpdateClusterVersion failed: clusterID is empty")
	}
	if len(input.DstVersion) == 0 {
		return fmt.Errorf("UpdateClusterVersion failed: dstVersion is empty")
	}

	req := tke.NewUpdateClusterVersionRequest()
	req.ClusterId = common.StringPtr(input.ClusterID)
	req.DstVersion = common.StringPtr(input.DstVersion)
	if len(input.KubeAPIServer) > 0 || len(input.KubeControllerManager) > 0 ||
		len(input.KubeScheduler) > 0 || len(input.Etcd) > 0 {
		req.ExtraArgs = &tke.ClusterExtraArgs{
			KubeAPIServer:         input.KubeAPIServer,
			KubeControllerManager: input.KubeControllerManager,
			KubeScheduler:         input.KubeScheduler,
			Etcd:                  input.Etcd,
		}
	}
	if input.MaxNotReadyPercent != nil {
		req.MaxNotReadyPercent = input.MaxNotReadyPercent
	}
	if input.SkipPreCheck != nil {
		req.SkipPreCheck = input.SkipPreCheck
	}

	// tke UpdateClusterVersion
	resp, err := cli.tke.UpdateClusterVersion(req)
	if err != nil {
		blog.Errorf("update cluster version failed, clusterID[%s] dstVersion[%s]: %s",
			input.ClusterID, input.DstVersion, convertTkeErr(err))
		return fmt.Errorf("update cluster version failed, clusterID[%s] dstVersion[%s], err: %s",
			input.ClusterID, input.DstVersion, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("UpdateClusterVersion[%s] but lost response information", input.ClusterID)
		return cloudprovider.ErrCloudLostResponse
	}
	blog.Infof("RequestId[%s] tke client UpdateClusterVersion[%s] dstVersion[%s] response successful",
		resp.Response.RequestId, input.ClusterID, input.DstVersion)

	return nil
}

// CheckInstancesUpgradeAble 检查给定节点列表是否可升级
func (cli *TkeClient) CheckInstancesUpgradeAble(input *CheckInstancesUpgradeAbleInput) (*tke.CheckInstancesUpgradeAbleResponseParams, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if input == nil || len(input.ClusterID) == 0 {
		return nil, fmt.Errorf("CheckInstancesUpgradeAble failed: clusterID is empty")
	}

	req := tke.NewCheckInstancesUpgradeAbleRequest()
	req.ClusterId = common.StringPtr(input.ClusterID)
	if len(input.InstanceIDs) > 0 {
		req.InstanceIds = StringSliceToPtrSlice(input.InstanceIDs)
	}
	if len(input.UpgradeType) > 0 {
		req.UpgradeType = common.StringPtr(input.UpgradeType)
	}
	if input.Offset != nil {
		req.Offset = input.Offset
	}
	if input.Limit != nil {
		req.Limit = input.Limit
	}
	if len(input.Filters) > 0 {
		req.Filter = make([]*tke.Filter, 0, len(input.Filters))
		for _, f := range input.Filters {
			if f == nil {
				continue
			}
			req.Filter = append(req.Filter, &tke.Filter{
				Name:   common.StringPtr(f.Name),
				Values: StringSliceToPtrSlice(f.Values),
			})
		}
	}

	// tke CheckInstancesUpgradeAble
	resp, err := cli.tke.CheckInstancesUpgradeAble(req)
	if err != nil {
		blog.Errorf("check instances upgrade able failed, clusterID[%s]: %s", input.ClusterID, convertTkeErr(err))
		return nil, fmt.Errorf("check instances upgrade able failed, clusterID[%s], err: %s",
			input.ClusterID, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("CheckInstancesUpgradeAble[%s] but lost response information", input.ClusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}

	ua := resp.Response
	ableInstances := make([]string, 0)
	for _, ins := range ua.UpgradeAbleInstances {
		if ins == nil {
			continue
		}
		ableInstances = append(ableInstances, fmt.Sprintf(
			"InstanceId[%s]Version[%s]LatestVersion[%s]RuntimeVersion[%s]RuntimeLatestVersion[%s]",
			utils.StringPtrToString(ins.InstanceId), utils.StringPtrToString(ins.Version),
			utils.StringPtrToString(ins.LatestVersion), utils.StringPtrToString(ins.RuntimeVersion),
			utils.StringPtrToString(ins.RuntimeLatestVersion)))
	}
	unavailable := make([]string, 0)
	for _, un := range ua.UnavailableVersionReason {
		if un == nil {
			continue
		}
		unavailable = append(unavailable, fmt.Sprintf("InstanceId[%s]Reason[%s]",
			utils.StringPtrToString(un.InstanceId), utils.StringPtrToString(un.Reason)))
	}
	blog.Infof("RequestId[%s] tke client CheckInstancesUpgradeAble[%s] success, "+
		"clusterVersion[%s] latestVersion[%s] total[%d] upgradeAbleInstances[%v] unavailableReason[%v]",
		utils.StringPtrToString(ua.RequestId), input.ClusterID,
		utils.StringPtrToString(ua.ClusterVersion), utils.StringPtrToString(ua.LatestVersion),
		utils.Int64PtrToInt64(ua.Total), ableInstances, unavailable)

	return resp.Response, nil
}

// UpgradeClusterInstancesInput 升级节点实例入参
type UpgradeClusterInstancesInput struct {
	ClusterID          string
	InstanceIDs        []string
	Operation          string
	UpgradeType        string
	SkipPreCheck       bool
	MaxNotReadyPercent float64
	UpgradeRunTime     bool
	ResetParam         *tke.UpgradeNodeResetParam
}

// UpgradeClusterInstances 给集群的一批节点进行升级
// 仅做通用调用, 错误处理与 response 校验由调用方负责
func (cli *TkeClient) UpgradeClusterInstances(input *UpgradeClusterInstancesInput) (
	*tke.UpgradeClusterInstancesResponse, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if input == nil || len(input.ClusterID) == 0 {
		return nil, fmt.Errorf("upgrade cluster instances failed, clusterID is empty")
	}
	if len(input.InstanceIDs) == 0 {
		return nil, fmt.Errorf("upgrade cluster instances failed, instanceIDs is empty")
	}

	req := tke.NewUpgradeClusterInstancesRequest()
	req.ClusterId = common.StringPtr(input.ClusterID)
	// Operation 由外层传入, 空则默认为 create(开始一次升级任务)
	operation := input.Operation
	if len(operation) == 0 {
		operation = "create"
	}
	req.Operation = common.StringPtr(operation)
	if len(input.UpgradeType) > 0 {
		req.UpgradeType = common.StringPtr(input.UpgradeType)
	}
	req.InstanceIds = common.StringPtrs(input.InstanceIDs)
	req.SkipPreCheck = common.BoolPtr(input.SkipPreCheck)
	if input.MaxNotReadyPercent > 0 {
		req.MaxNotReadyPercent = common.Float64Ptr(input.MaxNotReadyPercent)
	}
	req.UpgradeRunTime = common.BoolPtr(input.UpgradeRunTime)
	if input.ResetParam != nil {
		req.ResetParam = input.ResetParam
	}

	resp, err := cli.tke.UpgradeClusterInstances(req)
	return resp, err
}

// GetUpgradeInstanceProgressInput 查询升级节点进度入参
type GetUpgradeInstanceProgressInput struct {
	ClusterID string
	Limit     int64
	Offset    int64
}

// GetUpgradeInstanceProgress 查询集群节点升级进度
// 直接返回 TKE SDK 完整 response, 不做任何字段处理, 解析由调用方负责
func (cli *TkeClient) GetUpgradeInstanceProgress(input *GetUpgradeInstanceProgressInput) (
	*tke.GetUpgradeInstanceProgressResponse, error) {
	if cli == nil {
		return nil, cloudprovider.ErrServerIsNil
	}
	if input == nil || len(input.ClusterID) == 0 {
		return nil, fmt.Errorf("get upgrade instance progress failed, clusterID is empty")
	}

	req := tke.NewGetUpgradeInstanceProgressRequest()
	req.ClusterId = common.StringPtr(input.ClusterID)
	if input.Limit > 0 {
		req.Limit = common.Int64Ptr(input.Limit)
	}
	if input.Offset > 0 {
		req.Offset = common.Int64Ptr(input.Offset)
	}

	resp, err := cli.tke.GetUpgradeInstanceProgress(req)
	if err != nil {
		blog.Errorf("get upgrade instance progress failed, clusterID[%s]: %s",
			input.ClusterID, convertTkeErr(err))
		return nil, fmt.Errorf("get upgrade instance progress failed, clusterID[%s], err: %s",
			input.ClusterID, convertTkeErr(err))
	}

	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("GetUpgradeInstanceProgress[%s] but lost response information", input.ClusterID)
		return nil, cloudprovider.ErrCloudLostResponse
	}

	return resp, nil
}
