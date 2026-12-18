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
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	proto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
)

type clusterNodeLister interface {
	ListClusterNodes(context.Context, string) ([]*corev1.Node, error)
}

// updateACKRuntimeInfo follows the other cloud providers' runtime selection.
// Runtime is optional detail data, so unavailable nodes leave the two fields empty.
func updateACKRuntimeInfo(cls *proto.Cluster, lister clusterNodeLister) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nodes, err := lister.ListClusterNodes(ctx, cls.ClusterID)
	var runtime, version string
	if err == nil {
		for _, node := range nodes {
			if node == nil {
				continue
			}
			parts := strings.Split(node.Status.NodeInfo.ContainerRuntimeVersion, "://")
			if len(parts) != 2 || parts[1] == "" {
				continue
			}
			if parts[0] == common.ContainerdRuntime {
				runtime, version = parts[0], parts[1]
				break
			}
			if parts[0] == common.DockerContainerRuntime && runtime == "" {
				runtime, version = parts[0], parts[1]
			}
		}
	}
	if cls.ClusterAdvanceSettings == nil {
		cls.ClusterAdvanceSettings = &proto.ClusterAdvanceSetting{}
	}
	cls.ClusterAdvanceSettings.ContainerRuntime = runtime
	cls.ClusterAdvanceSettings.RuntimeVersion = version
}
