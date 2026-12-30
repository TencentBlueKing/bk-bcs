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

package business

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
	tke "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/tke/v20180525"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider/qcloud/api"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/cmdb"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/loop"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/tenant"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/utils"
)

// GetCVMImageIDByImageName get image info by image name
func GetCVMImageIDByImageName(imageName string, opt *cloudprovider.CommonOption) (string, error) {
	client, err := api.GetCVMClient(opt)
	if err != nil {
		blog.Errorf("create CVM client when GetCVMImageIDByImageName failed, %s", err.Error())
		return "", err
	}

	return client.GetImageIDByImageName(imageName, opt)
}

// GetCloudRegions get cloud regions
func GetCloudRegions(opt *cloudprovider.CommonOption) ([]*proto.RegionInfo, error) {
	client, err := api.GetCVMClient(opt)
	if err != nil {
		blog.Errorf("create CVM client when GetRegionsInfo failed: %v", err)
		return nil, err
	}

	cloudRegions, err := client.GetCloudRegions()
	if err != nil {
		blog.Errorf("GetCloudRegions failed, %s", err.Error())
		return nil, err
	}

	regions := make([]*proto.RegionInfo, 0)
	for i := range cloudRegions {
		regions = append(regions, &proto.RegionInfo{
			Region:      utils.StringPtrToString(cloudRegions[i].Region),
			RegionName:  utils.StringPtrToString(cloudRegions[i].RegionName),
			RegionState: utils.StringPtrToString(cloudRegions[i].RegionState),
		})
	}

	return regions, nil
}

// ListNodesByInstanceID list node by instanceIDs
func ListNodesByInstanceID(ids []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	idChunks := utils.SplitStringsChunks(ids, common.Limit)
	nodeList := make([]*proto.Node, 0)

	blog.Infof("ListNodesByInstanceID ipChunks %+v", idChunks)
	for _, chunk := range idChunks {
		if len(chunk) > 0 {
			nodes, err := TransInstanceIDsToNodes(chunk, opt)
			if err != nil {
				blog.Errorf("ListNodesByInstanceID failed: %v", err)
				return nil, err
			}
			if len(nodes) == 0 {
				continue
			}
			nodeList = append(nodeList, nodes...)
		}
	}
	return nodeList, nil
}

// ListNodesByIP list node by IP set
func ListNodesByIP(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	ipChunks := utils.SplitStringsChunks(ips, common.MaxFilterValues)
	blog.Infof("ListNodesByIP ipChunks %+v", ipChunks)

	var (
		nodeList = make([]*proto.Node, 0)
		lock     = sync.Mutex{}
	)
	barrier := utils.NewRoutinePool(20)
	defer barrier.Close()

	for _, chunk := range ipChunks {
		if len(chunk) > 0 {
			barrier.Add(1)
			go func(ips []string) {
				defer barrier.Done()
				nodes, err := TransIPsToNodes(ips, opt)
				if err != nil {
					blog.Errorf("ListNodesByIP failed: %v", err)
					return
				}
				if len(nodes) == 0 {
					return
				}
				lock.Lock()
				nodeList = append(nodeList, nodes...)
				lock.Unlock()
			}(chunk)
		}
	}

	barrier.Wait()
	return nodeList, nil
}

// ListExternalNodesByIP list node by IP set
func ListExternalNodesByIP(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	var nodes []*proto.Node

	ctx, err := tenant.WithTenantIdByResourceForContext(context.Background(), tenant.ResourceMetaData{
		ProjectId: opt.ProjectID,
	})
	if err != nil {
		return nil, err
	}

	hostDataList, err := cmdb.GetCmdbClient().QueryHostInfoWithoutBiz(ctx, cmdb.FieldHostIP, ips, cmdb.Page{
		Start: 0,
		Limit: len(ips),
	})
	if err != nil {
		blog.Errorf("ListExternalNodesByIP failed: %v", err)
		return nil, err
	}
	hostMap := make(map[string]cmdb.HostDetailData)
	for i := range hostDataList {
		hostMap[hostDataList[i].BKHostInnerIP] = hostDataList[i]
	}

	for _, ip := range ips {
		if host, ok := hostMap[ip]; ok {
			node := &proto.Node{}
			node.InnerIP = host.BKHostInnerIP
			node.CPU = uint32(host.HostCpu)
			node.Mem = uint32(math.Floor(float64(host.HostMem) / float64(1024)))
			node.InstanceType = host.NormalDeviceType
			node.Region = cmdb.GetCityZoneByCityName(host.IDCCityName)
			node.NodeType = common.IDC.String()

			nodes = append(nodes, node)
		}
	}

	return nodes, nil
}

// InstanceToNode parse Instance information in qcloud to Node in clustermanager
// @param Instance: qcloud instance information, can not be nil;
// @return Node: cluster-manager node information;
func InstanceToNode(inst *cvm.Instance, zoneInfo map[string]*proto.ZoneInfo) *proto.Node {
	var zone *proto.ZoneInfo
	var zoneStr string
	if inst.Placement != nil {
		zoneStr = utils.StringPtrToString(inst.Placement.Zone)
	}
	// zone may be nil when api qps limit exceed or zone not exist
	if zoneInfo != nil {
		zone = zoneInfo[zoneStr]
	}

	node := &proto.Node{
		NodeID:       utils.StringPtrToString(inst.InstanceId),
		InstanceType: utils.StringPtrToString(inst.InstanceType),
		CPU:          uint32(utils.Int64PtrToInt64(inst.CPU)),
		Mem:          uint32(utils.Int64PtrToInt64(inst.Memory)),
		GPU: func() uint32 {
			if inst.GPUInfo != nil {
				return uint32(utils.Float64PtrToFloat64(inst.GPUInfo.GPUCount))
			}
			return 0
		}(),
		VPC: func() string {
			if inst.VirtualPrivateCloud != nil {
				return utils.StringPtrToString(inst.VirtualPrivateCloud.VpcId)
			}
			return ""
		}(),
		ZoneID: zoneStr,
		Zone: func() uint32 {
			if zone != nil {
				zoneID, _ := strconv.ParseUint(zone.ZoneID, 10, 32)
				return uint32(zoneID)
			}
			return 0
		}(),
		InnerIPv6: utils.SlicePtrToString(inst.IPv6Addresses),
		ZoneName: func() string {
			if zone != nil {
				return zone.ZoneName
			}
			return ""
		}(),
		IsGpuNode: func() bool {
			return inst.GPUInfo != nil
		}(),
	}
	return node
}

// GetZoneInfoByRegion region: ap-nanjing/ap-shenzhen
func GetZoneInfoByRegion(opt *cloudprovider.CommonOption) (map[string]*proto.ZoneInfo,
	map[string]*proto.ZoneInfo, error) {
	cvmClient, err := api.GetCVMClient(opt)
	if err != nil {
		return nil, nil, fmt.Errorf("getZoneInfoByRegion GetZoneInfo failed: %v", err)
	}

	zones, err := cvmClient.DescribeZones()
	if err != nil {
		return nil, nil, fmt.Errorf("getZoneInfoByRegion GetZoneInfo failed: %v", err)
	}

	var (
		zoneMap   = make(map[string]*proto.ZoneInfo)
		zoneIdMap = make(map[string]*proto.ZoneInfo)
	)

	for i := range zones {
		zoneStr := utils.StringPtrToString(zones[i].Zone)
		zoneIDStr := utils.StringPtrToString(zones[i].ZoneId)
		zoneNameStr := utils.StringPtrToString(zones[i].ZoneName)
		if _, ok := zoneMap[zoneStr]; !ok {
			// zoneID, _ := strconv.ParseUint(zones[i].ZoneID, 10, 32)
			zoneMap[zoneStr] = &proto.ZoneInfo{
				ZoneID:   zoneIDStr,
				Zone:     zoneStr,
				ZoneName: zoneNameStr,
			}
		}

		if _, ok := zoneIdMap[zoneIDStr]; !ok {
			zoneIdMap[zoneIDStr] = &proto.ZoneInfo{
				ZoneID:   zoneIDStr,
				Zone:     zoneStr,
				ZoneName: zoneNameStr,
			}
		}
	}

	return zoneIdMap, zoneMap, nil
}

// TransInstanceIDsToNodes trans IDList to Nodes
func TransInstanceIDsToNodes(
	ids []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	client, err := api.GetCVMClient(opt.Common)
	if err != nil {
		blog.Errorf("create CVM client when transInstanceIDsToNodes failed, %s", err.Error())
		return nil, err
	}

	cloudInstances, err := client.GetInstancesByID(ids)
	if err != nil {
		blog.Errorf("cvm client GetInstancesById len(%d) failed, %s", len(ids), err.Error())
		return nil, err
	}
	_, zoneInfo, err := GetZoneInfoByRegion(opt.Common)
	if err != nil {
		blog.Errorf("cvm client GetZoneInfoByRegion failed: %v", err)
	}

	var (
		nodeMap = make(map[string]*proto.Node)
		nodes   []*proto.Node
	)

	for _, inst := range cloudInstances {
		node := InstanceToNode(inst, zoneInfo)
		// clean duplicated Node if user input multiple ip that
		// belong to one cvm instance
		if _, ok := nodeMap[node.NodeID]; ok {
			continue
		}

		nodeMap[node.NodeID] = node
		// default get first privateIP
		if len(inst.PrivateIpAddresses) > 0 {
			node.InnerIP = utils.StringPtrToString(inst.PrivateIpAddresses[0])
		}
		node.Region = opt.Common.Region

		// check node vpc and cluster vpc
		if opt.ClusterVPCID != "" && !strings.EqualFold(node.VPC, opt.ClusterVPCID) {
			return nil, fmt.Errorf(cloudprovider.ErrCloudNodeVPCDiffWithClusterResponse, node.InnerIP)
		}

		nodes = append(nodes, node)
	}

	return nodes, nil
}

// TransIPsToNodes trans IPList to Nodes, filter max 5 values
func TransIPsToNodes(ips []string, opt *cloudprovider.ListNodesOption) ([]*proto.Node, error) {
	client, err := api.GetCVMClient(opt.Common)
	if err != nil {
		blog.Errorf("create CVM client when transIPsToNodes failed, %s", err.Error())
		return nil, err
	}
	cloudInstances, err := client.GetInstancesByIP(ips)
	if err != nil {
		blog.Errorf("cvm client transIPsToNodes GetInstancesByIp len(%d) "+
			"ip address failed, %s", len(ips), err.Error())
		return nil, err
	}
	_, zoneInfo, err := GetZoneInfoByRegion(opt.Common)
	if err != nil {
		blog.Errorf("cvm client transIPsToNodes GetZoneInfoByRegion failed: %v", err)
	}

	var (
		nodeMap = make(map[string]*proto.Node)
		nodes   []*proto.Node
	)

	for _, ip := range ips {
		for _, inst := range cloudInstances {
			// ip in instance.PrivateIp list
			found := false
			for _, instIP := range inst.PrivateIpAddresses {
				if ip == utils.StringPtrToString(instIP) {
					found = true
				}
			}
			if !found {
				continue
			}
			node := InstanceToNode(inst, zoneInfo)
			// clean duplicated Node if user input multiple ip that
			// belong to one cvm instance
			if _, ok := nodeMap[node.NodeID]; ok {
				continue
			}
			nodeMap[node.NodeID] = node
			node.InnerIP = ip
			node.Region = opt.Common.Region
			node.DataDiskNum = uint32(len(inst.DataDisks))

			// check node vpc and cluster vpc
			if opt.ClusterVPCID != "" && !strings.EqualFold(node.VPC, opt.ClusterVPCID) {
				return nil, fmt.Errorf(cloudprovider.ErrCloudNodeVPCDiffWithClusterResponse, node.InnerIP)
			}

			nodes = append(nodes, node)
		}
	}
	return nodes, nil
}

// InstanceList cvm list
type InstanceList struct {
	SuccessNodes []InstanceInfo
	FailedNodes  []InstanceInfo
}

// GetNodeIds get success node ids
func (insList InstanceList) GetNodeIds(success bool) []string {
	var (
		ids         []string
		insListData []InstanceInfo
	)
	if success {
		insListData = insList.SuccessNodes
	} else {
		insListData = insList.FailedNodes
	}

	for _, ins := range insListData {
		ids = append(ids, ins.NodeID)
	}
	return ids
}

// MapSuccessNodeIdToIp get success node ids
func (insList InstanceList) MapSuccessNodeIdToIp() map[string]string {
	var (
		idToIp = make(map[string]string, 0)
	)
	for _, ins := range insList.SuccessNodes {
		idToIp[ins.NodeID] = ins.NodeIP
	}
	return idToIp
}

// GetNodeIps get success node ips
func (insList InstanceList) GetNodeIps(success bool) []string {
	var (
		ips         []string
		ipsListData []InstanceInfo
	)
	if success {
		ipsListData = insList.SuccessNodes
	} else {
		ipsListData = insList.FailedNodes
	}

	for _, ins := range ipsListData {
		ips = append(ips, ins.NodeIP)
	}
	return ips
}

// InstanceInfo cvm id/ip
type InstanceInfo struct {
	NodeID       string
	NodeIP       string
	VpcID        string
	FailedReason string
}

// GetNodeFailedReason failed reason
func (ins InstanceInfo) GetNodeFailedReason() string {
	return fmt.Sprintf("node[%s:%s]: %s", ins.NodeIP, ins.NodeID, ins.FailedReason)
}

// logInstanceInfo logs key instance fields for debugging
func logInstanceInfo(taskID string, ins *cvm.Instance) {
	instanceID := utils.StringPtrToString(ins.InstanceId)
	instanceState := utils.StringPtrToString(ins.InstanceState)
	latestOp := utils.StringPtrToString(ins.LatestOperation)
	latestOpState := utils.StringPtrToString(ins.LatestOperationState)
	latestOpRequestID := utils.StringPtrToString(ins.LatestOperationRequestId)
	vpcID := func() string {
		if ins.VirtualPrivateCloud != nil {
			return utils.StringPtrToString(ins.VirtualPrivateCloud.VpcId)
		}
		return ""
	}()
	privateIP := func() string {
		if len(ins.PrivateIpAddresses) > 0 {
			return utils.StringPtrToString(ins.PrivateIpAddresses[0])
		}
		return ""
	}()
	zone := func() string {
		if ins.Placement != nil {
			return utils.StringPtrToString(ins.Placement.Zone)
		}
		return ""
	}()
	instanceType := utils.StringPtrToString(ins.InstanceType)
	osName := utils.StringPtrToString(ins.OsName)
	createdTime := utils.StringPtrToString(ins.CreatedTime)
	blog.Infof("CheckCvmInstanceState[%s] instance[%s] InstanceState[%s] LatestOperation[%s] "+
		"LatestOperationState[%s] LatestOperationRequestId[%s] VpcID[%s] PrivateIP[%s] Zone[%s] "+
		"InstanceType[%s] OsName[%s] CreatedTime[%s]",
		taskID, instanceID, instanceState, latestOp, latestOpState, latestOpRequestID,
		vpcID, privateIP, zone, instanceType, osName, createdTime)
}

// waitAndLogInstanceInit waits for instance initialization, polls instance info every 5s for 40s
func waitAndLogInstanceInit(timeContext context.Context, client *api.NodeClient, ids []string,
	taskID string, opRequestIDs map[string]string) {
	initWaitTicker := time.NewTicker(5 * time.Second)
	defer initWaitTicker.Stop()
	initWaitTimer := time.NewTimer(40 * time.Second)
	defer initWaitTimer.Stop()
initWaitLoop:
	for {
		select {
		case <-initWaitTimer.C:
			break initWaitLoop
		case <-initWaitTicker.C:
			initInstances, errInit := client.GetInstancesByID(ids)
			if errInit != nil {
				blog.Errorf("CheckCvmInstanceState[%s] GetInstancesByID during initial wait failed, %s",
					taskID, errInit.Error())
				continue
			}
			for _, ins := range initInstances {
				logInstanceInfo(taskID, ins)
				instanceID := utils.StringPtrToString(ins.InstanceId)
				latestOpRequestID := utils.StringPtrToString(ins.LatestOperationRequestId)
				if expectedReqID, ok := opRequestIDs[instanceID]; ok && expectedReqID != "" {
					blog.Infof("CheckCvmInstanceState[%s] instance[%s] LatestOperationRequestId[%s] expected[%s] matched[%v]",
						taskID, instanceID, latestOpRequestID, expectedReqID, latestOpRequestID == expectedReqID)
				}
			}
		case <-timeContext.Done():
			blog.Warnf("CheckCvmInstanceState[%s] context done during initial wait: %v",
				taskID, timeContext.Err())
			break initWaitLoop
		}
	}
}

// CheckCvmInstanceState check cvm nodes state
// opRequestIDs: instanceID -> LatestOperationRequestId 映射，用于校验LatestOperationState对应的操作是否为当前操作；
// 如果opRequestIDs为空或某instanceID不在map中，则跳过RequestId校验
// nolint
func CheckCvmInstanceState(ctx context.Context, ids []string,
	opRequestIDs map[string]string, opt *cloudprovider.ListNodesOption) (*InstanceList, error) {
	taskID, stepName := cloudprovider.GetTaskIDAndStepNameFromContext(ctx)

	client, err := api.GetCVMClient(opt.Common)
	if err != nil {
		blog.Errorf("create CVM client when transInstanceIDsToNodes failed, %s", err.Error())
		return nil, err
	}

	var (
		instances = &InstanceList{
			SuccessNodes: make([]InstanceInfo, 0),
			FailedNodes:  make([]InstanceInfo, 0),
		}
	)

	// wait check delete component status
	timeContext, cancel := context.WithTimeout(ctx, time.Minute*10)
	defer cancel()

	// wait for instance initialization before polling status
	waitAndLogInstanceInit(timeContext, client, ids, taskID, opRequestIDs)

	// wait all nodes to be ready
	err = loop.LoopDoFunc(timeContext, func() error {
		cloudInstances, errLocal := client.GetInstancesByID(ids)
		if errLocal != nil {
			blog.Errorf("cvm client GetInstancesById len(%d) failed, %s", len(ids), errLocal.Error())
			return nil
		}
		index := 0
		running, failure := make([]InstanceInfo, 0), make([]InstanceInfo, 0)

		for _, ins := range cloudInstances {
			instanceID := utils.StringPtrToString(ins.InstanceId)
			instanceState := utils.StringPtrToString(ins.InstanceState)
			latestOpState := utils.StringPtrToString(ins.LatestOperationState)
			latestOpRequestID := utils.StringPtrToString(ins.LatestOperationRequestId)
			vpcID := func() string {
				if ins.VirtualPrivateCloud != nil {
					return utils.StringPtrToString(ins.VirtualPrivateCloud.VpcId)
				}
				return ""
			}()
			blog.Infof("CheckCvmInstanceState[%s] instance[%s] status[%s:%s] latestOpRequestID[%s]",
				taskID, instanceID, instanceState, latestOpState, latestOpRequestID)

			// 校验LatestOperationRequestId是否匹配当前操作
			// 如果opRequestIDs不为空且instanceID在map中，则只有RequestId匹配时才判断latestOpState
			if len(opRequestIDs) > 0 {
				expectedRequestID, ok := opRequestIDs[instanceID]
				if ok && expectedRequestID != "" && latestOpRequestID != expectedRequestID {
					blog.Infof("CheckCvmInstanceState[%s] instance[%s] LatestOperationRequestId[%s] "+
						"not match expected[%s], skip status judgment", taskID, instanceID,
						latestOpRequestID, expectedRequestID)
					continue
				}
			}

			switch latestOpState {
			case api.SUCCESS:
				running = append(running, InstanceInfo{
					NodeID: instanceID,
					NodeIP: func() string {
						if len(ins.PrivateIpAddresses) > 0 {
							return utils.StringPtrToString(ins.PrivateIpAddresses[0])
						}
						return ""
					}(),
					VpcID: vpcID,
				})
				index++
			case api.FAILED:
				failure = append(failure, InstanceInfo{
					NodeID: instanceID,
					NodeIP: func() string {
						if len(ins.PrivateIpAddresses) > 0 {
							return utils.StringPtrToString(ins.PrivateIpAddresses[0])
						}
						return ""
					}(),
					VpcID: vpcID,
				})
				index++
			default:
			}
		}

		if index == len(ids) {
			instances.SuccessNodes = running
			instances.FailedNodes = failure
			return loop.EndLoop
		}

		return nil
	}, loop.LoopInterval(30*time.Second))
	// other error
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		blog.Errorf("CheckCvmInstanceState[%s] GetInstancesByID failed: %v", taskID, err)
		return nil, err
	}
	// timeout error
	if errors.Is(err, context.DeadlineExceeded) {
		blog.Errorf("CheckCvmInstanceState[%s] GetInstancesByID timeout failed: %v", taskID, err)

		cloudInstances, errLocal := client.GetInstancesByID(ids)
		if errLocal != nil {
			blog.Errorf("cvm client GetInstancesByID len(%d) failed, %s", len(ids), errLocal.Error())
			return nil, errLocal
		}

		running, failure := make([]InstanceInfo, 0), make([]InstanceInfo, 0)
		for _, ins := range cloudInstances {
			instanceID := utils.StringPtrToString(ins.InstanceId)
			instanceState := utils.StringPtrToString(ins.InstanceState)
			latestOpState := utils.StringPtrToString(ins.LatestOperationState)
			latestOpRequestID := utils.StringPtrToString(ins.LatestOperationRequestId)
			vpcID := func() string {
				if ins.VirtualPrivateCloud != nil {
					return utils.StringPtrToString(ins.VirtualPrivateCloud.VpcId)
				}
				return ""
			}()
			blog.Infof("CheckCvmInstanceState[%s] instance[%s] status[%s:%s] latestOpRequestID[%s]",
				taskID, instanceID, instanceState, latestOpState, latestOpRequestID)

			// 校验LatestOperationRequestId是否匹配当前操作
			if len(opRequestIDs) > 0 {
				expectedRequestID, ok := opRequestIDs[instanceID]
				if ok && expectedRequestID != "" && latestOpRequestID != expectedRequestID {
					blog.Infof("CheckCvmInstanceState[%s] instance[%s] LatestOperationRequestId[%s] "+
						"not match expected[%s], skip status judgment", taskID, instanceID,
						latestOpRequestID, expectedRequestID)
					continue
				}
			}

			switch latestOpState {
			case api.SUCCESS:
				running = append(running, InstanceInfo{
					NodeID: instanceID,
					NodeIP: func() string {
						if len(ins.PrivateIpAddresses) > 0 {
							return utils.StringPtrToString(ins.PrivateIpAddresses[0])
						}
						return ""
					}(),
					VpcID: vpcID,
				})
			default:
				failure = append(failure, InstanceInfo{
					NodeID: instanceID,
					NodeIP: func() string {
						if len(ins.PrivateIpAddresses) > 0 {
							return utils.StringPtrToString(ins.PrivateIpAddresses[0])
						}
						return ""
					}(),
					VpcID: vpcID,
				})
			}
		}
		instances.SuccessNodes = running
		instances.FailedNodes = failure
	}
	blog.Infof("CheckCvmInstanceState[%s] success[%v] failure[%v]",
		taskID, instances.SuccessNodes, instances.FailedNodes)

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("CheckCvmInstanceState success nodes:[%v], failure node:[%v]", instances.SuccessNodes, instances.FailedNodes))

	return instances, nil
}

// ModifyInstancesVpcAttribute modify instance vpc attribute, 返回instanceID->requestID映射
func ModifyInstancesVpcAttribute(ctx context.Context, vpcID string, ids []string,
	opt *cloudprovider.CommonOption) (map[string]string, error) {
	taskID, stepName := cloudprovider.GetTaskIDAndStepNameFromContext(ctx)
	opRequestIDs := make(map[string]string)

	if vpcID == "" || len(ids) == 0 {
		return nil, fmt.Errorf("ModifyInstancesVpcAttribute[%s] vpcID/instanceIDs empty", taskID)
	}

	// 转移vpc的节点按照可用区分类
	zoneNodes, err := sortInstancesByZone(ids, opt)
	if err != nil {
		blog.Errorf("ModifyInstancesVpcAttribute[%s] sortInstancesByZone[%s][%v] failed: %v",
			taskID, vpcID, ids, err)
		return nil, err
	}
	blog.Infof("ModifyInstancesVpcAttribute[%s] selectZoneAvailableSubnet[%+v]", taskID, zoneNodes)

	// 计算每个可用区需要的IP个数
	zoneSubnetNum := make(map[string]int, 0)
	for zone := range zoneNodes {
		zoneSubnetNum[zone] = len(zoneNodes[zone])
	}
	// 选取可用的subnet && 子网资源不足时主动分配指定数量子网
	zoneSubnets, err := selectZoneAvailableSubnet(vpcID, zoneSubnetNum, opt)
	if err != nil {
		blog.Errorf("ModifyInstancesVpcAttribute[%s] selectZoneAvailableSubnet failed: %v", taskID, err)
		return nil, err
	}

	blog.Infof("ModifyInstancesVpcAttribute[%s] selectZoneAvailableSubnet[%+v]", taskID, zoneSubnets)
	// modify cvm vpc attribute
	nodeClient, err := api.GetCVMClient(opt)
	if err != nil {
		blog.Errorf("ModifyInstancesVpcAttribute[%s] getCVMClient failed: %v", taskID, err)
		return nil, err
	}

	for zone := range zoneNodes {
		subnetID, ok := zoneSubnets[zone]
		if !ok {
			blog.Errorf("ModifyInstancesVpcAttribute[%s] zone[%s] not exist subnet", taskID, zone)
			continue
		}
		// tke modify instances vpc attribute support max 20 nodes

		// get zone nodes instanceIDs
		instanceIDs := make([]string, 0)
		for i := range zoneNodes[zone] {
			instanceIDs = append(instanceIDs, zoneNodes[zone][i].NodeID)
		}
		instanceIDsSlice := utils.SplitStringsChunks(instanceIDs, 20)
		for i := range instanceIDsSlice {
			// modify instances vpc
			requestID, errLocal := nodeClient.ModifyInstancesVpcAttribute(vpcID, subnetID, instanceIDsSlice[i])
			if errLocal != nil {
				blog.Errorf("ModifyInstancesVpcAttribute[%s][%s:%s] instances[%v] failed: %v",
					taskID, vpcID, zone, instanceIDsSlice[i], errLocal)
				return opRequestIDs, errLocal
			}
			// 记录每个实例对应的requestID
			for _, insID := range instanceIDsSlice[i] {
				opRequestIDs[insID] = requestID
			}
		}

		blog.Infof("ModifyInstancesVpcAttribute[%s][%s:%s] instances successful",
			taskID, vpcID, zone, instanceIDs)

		cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
			fmt.Sprintf("ModifyInstancesVpcAttribute successful, vpcID:[%s], zone:[%s], instanceIDs:[%v]",
				vpcID, zone, instanceIDs))
	}

	return opRequestIDs, nil
}

func sortInstancesByZone(ids []string, opt *cloudprovider.CommonOption) (map[string][]*proto.Node, error) {
	nodes, err := ListNodesByInstanceID(ids, &cloudprovider.ListNodesOption{
		Common: opt,
	})
	if err != nil {
		blog.Errorf("sortInstancesByZone[%+v] failed: %v", ids, err)
		return nil, err
	}

	zoneNodes := make(map[string][]*proto.Node)
	for i := range nodes {
		if zoneNodes[nodes[i].ZoneID] == nil {
			zoneNodes[nodes[i].ZoneID] = make([]*proto.Node, 0)
		}
		zoneNodes[nodes[i].ZoneID] = append(zoneNodes[nodes[i].ZoneID], nodes[i])
	}

	return zoneNodes, nil
}

// PreCheckModifyInstancesVpc 迁移 VPC 前置校验：通过 CMDB 查询实例信息，
// 对比 CMDB 中记录的云实例 ID（BkCloudInstID）与传入的 instanceID 是否一致
// 不一致说明 CMDB 数据与实际云资源不匹配，返回错误
func PreCheckModifyInstancesVpc(ctx context.Context, nodeIds []string, opt *cloudprovider.CommonOption) error {
	taskID, stepName := cloudprovider.GetTaskIDAndStepNameFromContext(ctx)

	// 通过数据库获取云上 id -> ip 的映射
	idToIPMap := cloudprovider.GetNodeIdToIpMapByNodeIds(ctx, nodeIds)
	if len(idToIPMap) == 0 {
		return fmt.Errorf("PreCheckModifyInstancesVpc[%s] idToIPMap is empty, ids:[%v]", taskID, nodeIds)
	}

	// 获取云上 ip 列表，并构建 ip -> id 的反向映射，方便后续比对
	ips := make([]string, 0, len(idToIPMap))
	ipToInstID := make(map[string]string, len(idToIPMap))
	for instID, ip := range idToIPMap {
		ips = append(ips, ip)
		ipToInstID[ip] = instID
	}
	blog.Info("PreCheckModifyInstancesVpc[%s] ipToInstID: %s", taskID, ipToInstID)

	// 查询 CMDB 获取 ip -> BkCloudInstID 的映射
	cmdbIPToInstID, err := listCMDBInstIDByIps(ctx, ips)
	if err != nil {
		blog.Errorf("PreCheckModifyInstancesVpc[%s] listCMDBInstIDByIps failed: %v, ips: %v",
			taskID, err, ips)
		cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
			fmt.Sprintf("PreCheckModifyInstancesVpc listCMDBInstIDByIps failed, nodeIds:[%s], err:[%s]", nodeIds, err))
		return fmt.Errorf("PreCheckModifyInstancesVpc[%s] query CMDB failed: %v", taskID, err)
	}

	blog.Info("PreCheckModifyInstancesVpc[%s] cmdbIPToInstID: %s", taskID, cmdbIPToInstID)

	// 对比 CMDB 中的 BkCloudInstID 与传入的 instanceID
	var mismatchList []string
	idx := 1
	for ip, instID := range ipToInstID {
		cmdbInstID, ok := cmdbIPToInstID[ip]
		if !ok || cmdbInstID == "" {
			errMsg := fmt.Sprintf("[%d] ip[%s] id[%s]: BkCloudInstID is empty or not found in CMDB", idx, ip, instID)
			mismatchList = append(mismatchList, errMsg)
			blog.Errorf("PreCheckModifyInstancesVpc[%s] %s", taskID, errMsg)
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("PreCheckModifyInstancesVpc %s", errMsg))
			idx++
			continue
		}
		if cmdbInstID != instID {
			errMsg := fmt.Sprintf("[%d] ip[%s]: cmdb instID[%s] != actual instID[%s]", idx, ip, cmdbInstID, instID)
			mismatchList = append(mismatchList, errMsg)
			blog.Errorf("PreCheckModifyInstancesVpc[%s] %s", taskID, errMsg)
			cloudprovider.GetStorageModel().CreateTaskStepLogError(context.Background(), taskID, stepName,
				fmt.Sprintf("PreCheckModifyInstancesVpc %s", errMsg))
			idx++
		}
	}

	if len(mismatchList) > 0 {
		return fmt.Errorf("PreCheckModifyInstancesVpc[%s] CMDB instID mismatch(total %d):\n%s",
			taskID, len(mismatchList), strings.Join(mismatchList, "\n"))
	}

	cloudprovider.GetStorageModel().CreateTaskStepLogInfo(context.Background(), taskID, stepName,
		fmt.Sprintf("PreCheckModifyInstancesVpc[%s] all instances passed CMDB instID check, count:%d, instanceIDs:[%v]",
			taskID, len(idToIPMap), nodeIds))
	blog.Infof("PreCheckModifyInstancesVpc[%s] all instances passed CMDB instID check, count:%d, instanceIDs:[%v]",
		taskID, len(idToIPMap), nodeIds)
	return nil
}

// listCMDBInstIDByIps 通过 IP 列表查询 CMDB，返回 IP -> BkCloudInstID 的映射
func listCMDBInstIDByIps(ctx context.Context, ips []string) (map[string]string, error) {
	hostDataList, err := cmdb.GetCmdbClient().QueryHostInfoWithoutBiz(ctx, cmdb.FieldHostIP, ips, cmdb.Page{
		Start: 0,
		Limit: len(ips),
	})
	if err != nil {
		blog.Errorf("ListCMDBInstIDByIps QueryHostInfoWithoutBiz failed: [%v], ips:[%s]", err, ips)
		return nil, err
	}

	ipToInstID := make(map[string]string, len(hostDataList))
	for i := range hostDataList {
		ipToInstID[hostDataList[i].BKHostInnerIP] = hostDataList[i].BkCloudInstID
	}

	return ipToInstID, nil
}

// GenerateNodeUpgradeType 根据当前版本和目标版本生成节点升级类型
func GenerateNodeUpgradeType(ctx context.Context, nodeVersion, targetVersion string) string {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)

	nodeMaj, nodeMin, nodeErr := parseK8sVersion(nodeVersion)
	tarMaj, tarMin, tarErr := parseK8sVersion(targetVersion)
	if nodeErr != nil || tarErr != nil {
		blog.Errorf("GenerateNodeUpgradeType[%s] parse version failed, nodeVersion[%s] targetVersion[%s]",
			taskID, nodeVersion, targetVersion)
		return ""
	}

	// 目标版本必须不早于当前版本
	if tarMaj < nodeMaj || (tarMaj == nodeMaj && tarMin < nodeMin) {
		blog.Errorf("GenerateNodeUpgradeType[%s] targetVersion[%s] is lower than nodeVersion[%s]",
			taskID, targetVersion, nodeVersion)
		return ""
	}

	// 仅补丁版本(patch)差异, 使用小版本热升级; 否则使用大版本原地升级
	if tarMaj == nodeMaj && tarMin == nodeMin {
		return "hot"
	}
	return "major"
}

// parseK8sVersion 解析 k8s 版本号(形如 v1.20.3 或 1.20.3), 返回 major/minor 和错误
func parseK8sVersion(version string) (int, int, error) {
	v := strings.TrimPrefix(version, "v")
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return 0, 0, fmt.Errorf("invalid version format: %s", version)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, err
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, err
	}
	return maj, min, nil
}

// UpgradeClusterInstances 升级指定集群的节点实例
func UpgradeClusterInstances(ctx context.Context, info *cloudprovider.CloudDependBasicInfo,
	nodeIDs []string, nodeUpgradeType string,
	operation string, maxNotReadyPercent float64, upgradeRunTime bool) error {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)

	if info == nil || info.CmOption == nil {
		return fmt.Errorf("UpgradeClusterInstances failed: cloud depend basic info is empty")
	}
	if len(nodeIDs) == 0 {
		return fmt.Errorf("UpgradeClusterInstances failed: nodeIDs is empty")
	}
	if len(nodeUpgradeType) == 0 {
		return fmt.Errorf("UpgradeClusterInstances failed: nodeUpgradeType is empty")
	}

	tkeCli, err := api.NewTkeClient(info.CmOption)
	if err != nil {
		blog.Errorf("UpgradeClusterInstances[%s] NewTkeClient failed: %v", taskID, err)
		return err
	}

	input := &api.UpgradeClusterInstancesInput{
		ClusterID:          info.Cluster.SystemID,
		InstanceIDs:        nodeIDs,
		Operation:          operation,
		UpgradeType:        nodeUpgradeType,
		SkipPreCheck:       false,
		MaxNotReadyPercent: maxNotReadyPercent,
		UpgradeRunTime:     upgradeRunTime,
	}

	// reset 大版本重装升级需要 ResetParam, 复用节点当前已有的配置信息
	if nodeUpgradeType == upgradeTypeReset {
		resetParam, resetErr := generateUpgradeNodeResetParam(ctx, info, nodeIDs)
		if resetErr != nil {
			blog.Errorf("UpgradeClusterInstances[%s] generateUpgradeNodeResetParam failed, %s", taskID, resetErr.Error())
			return resetErr
		}
		if resetParam != nil {
			input.ResetParam = resetParam
		}
	}

	resp, err := tkeCli.UpgradeClusterInstances(input)
	if err != nil {
		blog.Errorf("UpgradeClusterInstances[%s] UpgradeClusterInstances failed, %s", taskID, err.Error())
		if strings.Contains(err.Error(), "TASK_ALREADY_RUNNING") {
			return fmt.Errorf("upgrade cluster instances failed, clusterID[%s], err: TASK_ALREADY_RUNNING",
				info.Cluster.ClusterID)
		}
		return fmt.Errorf("upgrade cluster instances failed, clusterID[%s]",
			info.Cluster.ClusterID)
	}
	// check response
	if resp == nil || resp.Response == nil {
		blog.Errorf("UpgradeClusterInstances[%s] but lost response information", info.Cluster.ClusterID)
		return cloudprovider.ErrCloudLostResponse
	}

	blog.Infof("RequestId[%s] tke client UpgradeClusterInstances[%s] instanceIDs[%v] success",
		resp.Response.RequestId, info.Cluster.ClusterID, nodeIDs)

	blog.Infof("UpgradeClusterInstances[%s] cluster[%s] instanceIDs[%v] upgradeType[%s] operation[%s] success",
		taskID, info.Cluster.ClusterID, nodeIDs, nodeUpgradeType, operation)

	return nil
}

// upgradeTypeReset reset 大版本重装升级类型
const upgradeTypeReset = "reset"

// generateUpgradeNodeResetParam 复用节点当前已有的配置信息构建 ResetParam
// 这里查询节点当前的 InstanceAdvancedSettings / SecurityGroupIds / LoginSettings 并复用
func generateUpgradeNodeResetParam(ctx context.Context, info *cloudprovider.CloudDependBasicInfo,
	nodeIDs []string) (*tke.UpgradeNodeResetParam, error) {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)
	if info.Cluster == nil {
		return nil, fmt.Errorf("generateUpgradeNodeResetParam failed: cluster is empty")
	}

	resetParam := &tke.UpgradeNodeResetParam{}

	// 1. 查询 TKE 集群实例, 复用节点当前 InstanceAdvancedSettings(节点标签/污点/数据盘等)
	tkeCli, err := api.NewTkeClient(info.CmOption)
	if err != nil {
		blog.Errorf("generateUpgradeNodeResetParam[%s] NewTkeClient failed: %v", taskID, err)
		return nil, err
	}
	tkeInstances, err := tkeCli.QueryTkeClusterInstances(&api.DescribeClusterInstances{
		ClusterID:   info.Cluster.SystemID,
		InstanceIDs: nodeIDs,
		Limit:       int64(len(nodeIDs)),
	})
	if err != nil {
		blog.Errorf("generateUpgradeNodeResetParam[%s] QueryTkeClusterInstances failed: %v", taskID, err)
		return nil, err
	}
	for _, ins := range tkeInstances {
		if ins.InstanceAdvancedSettings != nil {
			resetParam.InstanceAdvancedSettings = ins.InstanceAdvancedSettings
			break
		}
	}

	// 2. 查询 CVM 实例, 复用节点当前 SecurityGroupIds / LoginSettings
	cvmCli, err := api.GetCVMClient(info.CmOption)
	if err != nil {
		blog.Errorf("generateUpgradeNodeResetParam[%s] GetCVMClient failed: %v", taskID, err)
		return nil, err
	}
	cvmInstances, err := cvmCli.GetInstancesByID(nodeIDs)
	if err != nil {
		blog.Errorf("generateUpgradeNodeResetParam[%s] GetInstancesByID failed: %v", taskID, err)
		return nil, err
	}
	for _, ins := range cvmInstances {
		if len(ins.SecurityGroupIds) > 0 {
			resetParam.SecurityGroupIds = ins.SecurityGroupIds
		}
		if ins.LoginSettings != nil {
			// cvm.LoginSettings 与 tke.LoginSettings 类型不同, 需逐字段转换复用
			resetParam.LoginSettings = &tke.LoginSettings{
				Password:       ins.LoginSettings.Password,
				KeyIds:         ins.LoginSettings.KeyIds,
				KeepImageLogin: ins.LoginSettings.KeepImageLogin,
			}
		}
		break
	}

	blog.Infof("generateUpgradeNodeResetParam[%s] cluster[%s] instanceIDs[%v] build resetParam success",
		taskID, info.Cluster.ClusterID, nodeIDs)

	return resetParam, nil
}

// CheckUpgradeInstanceProgress 查询集群节点升级进度
func CheckUpgradeInstanceProgress(ctx context.Context, info *cloudprovider.CloudDependBasicInfo,
	nodeIDs []string) (*tke.GetUpgradeInstanceProgressResponse, error) {
	taskID := cloudprovider.GetTaskIDFromContext(ctx)

	if info == nil || info.CmOption == nil {
		return nil, fmt.Errorf("CheckUpgradeInstanceProgress failed: cloud depend basic info is empty")
	}

	tkeCli, err := api.NewTkeClient(info.CmOption)
	if err != nil {
		blog.Errorf("CheckUpgradeInstanceProgress[%s] NewTkeClient failed: %v", taskID, err)
		return nil, err
	}

	input := &api.GetUpgradeInstanceProgressInput{
		ClusterID: info.Cluster.SystemID,
		Limit:     int64(len(nodeIDs)),
	}
	progress, err := tkeCli.GetUpgradeInstanceProgress(input)
	if err != nil {
		blog.Errorf("CheckUpgradeInstanceProgress[%s] GetUpgradeInstanceProgress failed, %s", taskID, err.Error())
		return nil, err
	}

	return progress, nil
}
