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
	"net"
	"strconv"
	"strings"

	cs "github.com/alibabacloud-go/cs-20151215/v8/client"
	"github.com/alibabacloud-go/tea/tea"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
)

// ListClusterNodes lists existing ACK worker instances for import into BCS.
func (c *CSClient) ListClusterNodes(clusterID, region string) ([]*proto.Node, error) {
	if _, err := c.GetClusterDetail(clusterID, region); err != nil {
		return nil, err
	}
	nodes := make([]*proto.Node, 0)
	for page, count := 1, 0; ; page++ {
		response, err := c.client.DescribeClusterNodes(tea.String(clusterID), &cs.DescribeClusterNodesRequest{
			PageNumber: tea.String(strconv.Itoa(page)), PageSize: tea.String("100"),
		})
		if err != nil {
			return nil, errors.New("alicloud failed to list ACK nodes; check RAM permissions and connectivity")
		}
		if response == nil || response.Body == nil || response.Body.Page == nil ||
			response.Body.Page.TotalCount == nil || tea.Int32Value(response.Body.Page.TotalCount) < 0 {
			return nil, errors.New("alicloud ACK returned an incomplete node list response")
		}
		for _, instance := range response.Body.Nodes {
			if instance == nil || !strings.EqualFold(tea.StringValue(instance.InstanceRole), "Worker") ||
				!strings.HasPrefix(tea.StringValue(instance.InstanceId), "i-") ||
				instance.IsAliyunNode != nil && !tea.BoolValue(instance.IsAliyunNode) {
				continue
			}
			node := &proto.Node{
				NodeID: tea.StringValue(instance.InstanceId), NodeName: tea.StringValue(instance.NodeName),
				InstanceType: tea.StringValue(instance.InstanceType), Region: region,
				NodeType: common.NodeRoleWorker, Status: common.StatusNodeNotReady,
			}
			switch tea.StringValue(instance.NodeStatus) {
			case "Ready":
				node.Status = common.StatusRunning
			case "", "Unknown":
				node.Status = common.StatusNodeUnknown
			}
			for _, address := range instance.IpAddress {
				ip := net.ParseIP(tea.StringValue(address))
				if ip == nil {
					continue
				}
				if ip.To4() != nil && node.InnerIP == "" {
					node.InnerIP = ip.String()
				} else if ip.To4() == nil && node.InnerIPv6 == "" {
					node.InnerIPv6 = ip.String()
				}
			}
			if node.InnerIP == "" && node.InnerIPv6 == "" {
				return nil, errors.New("alicloud ACK returned a worker node without a valid IP address")
			}
			nodes = append(nodes, node)
		}
		count += len(response.Body.Nodes)
		if count >= int(tea.Int32Value(response.Body.Page.TotalCount)) {
			return nodes, nil
		}
		if len(response.Body.Nodes) == 0 {
			return nil, errors.New("alicloud ACK returned an incomplete paginated node list")
		}
	}
}
