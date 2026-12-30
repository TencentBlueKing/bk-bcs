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

package handler

import (
	"context"
	"strconv"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	cmproto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/actions/cluster"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/metrics"
)

// GetClusterVersion implements interface cmproto.ClusterManagerServer
func (cm *ClusterManager) GetClusterVersion(ctx context.Context,
	req *cmproto.GetClusterVersionRequest, resp *cmproto.GetClusterVersionResponse) error {
	reqID, err := requestIDFromContext(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	ca := cluster.NewGetClusterVersionAction(cm.model, cm.kubeOp)
	ca.Handle(ctx, req, resp)
	metrics.ReportAPIRequestMetric("GetClusterVersion", "grpc", strconv.Itoa(int(resp.Code)), start)
	blog.Infof("reqID: %s, action: GetClusterVersion, req %v, resp %v", reqID, req, resp)
	return nil
}

// UpgradeCluster implements interface cmproto.ClusterManagerServer
func (cm *ClusterManager) UpgradeCluster(ctx context.Context,
	req *cmproto.UpgradeClusterRequest, resp *cmproto.UpgradeClusterResponse) error {
	reqID, err := requestIDFromContext(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	ca := cluster.NewUpgradeClusterAction(cm.model, cm.kubeOp)
	ca.Handle(ctx, req, resp)
	metrics.ReportAPIRequestMetric("UpgradeCluster", "grpc", strconv.Itoa(int(resp.Code)), start)
	blog.Infof("reqID: %s, action: UpgradeCluster, req %v, resp %v", reqID, req, resp)
	return nil
}

// UpgradeNode implements interface cmproto.ClusterManagerServer
func (cm *ClusterManager) UpgradeNode(ctx context.Context,
	req *cmproto.UpgradeNodeRequest, resp *cmproto.UpgradeNodeResponse) error {
	reqID, err := requestIDFromContext(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	ca := cluster.NewUpgradeNodeAction(cm.model)
	ca.Handle(ctx, req, resp)
	metrics.ReportAPIRequestMetric("UpgradeNode", "grpc", strconv.Itoa(int(resp.Code)), start)
	blog.Infof("reqID: %s, action: UpgradeNode, req %v, resp %v", reqID, req, resp)
	return nil
}

// UpgradeClusterAll implements interface cmproto.ClusterManagerServer
func (cm *ClusterManager) UpgradeClusterAll(ctx context.Context,
	req *cmproto.UpgradeClusterAllRequest, resp *cmproto.UpgradeClusterAllResponse) error {
	reqID, err := requestIDFromContext(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	ca := cluster.NewUpgradeClusterAllAction(cm.model, cm.kubeOp)
	ca.Handle(ctx, req, resp)
	metrics.ReportAPIRequestMetric("UpgradeClusterAll", "grpc", strconv.Itoa(int(resp.Code)), start)
	blog.Infof("reqID: %s, action: UpgradeClusterAll, req %v, resp %v", reqID, req, resp)
	return nil
}
