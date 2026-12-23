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

package cloudresource

import (
	"context"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"

	cmproto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/actions"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/store"
)

func resolveClusterMetadataOption(cloud *cmproto.Cloud, accountID, region string) (
	cloudprovider.ClusterMetadataManager, *cloudprovider.CommonOption, error) {
	nodeMgr, err := cloudprovider.GetNodeMgr(cloud.CloudProvider)
	if err != nil {
		blog.Errorf("get cloudprovider %s NodeManager for cluster metadata failed, %s",
			cloud.CloudProvider, err.Error())
		return nil, nil, err
	}
	metaMgr, ok := nodeMgr.(cloudprovider.ClusterMetadataManager)
	if !ok {
		return nil, nil, cloudprovider.ErrCloudNotImplemented
	}

	cmOption, err := cloudprovider.GetCredential(&cloudprovider.CredentialData{
		Cloud:     cloud,
		AccountID: accountID,
	})
	if err != nil {
		blog.Errorf("get credential for cloudprovider %s/%s cluster metadata failed, %s",
			cloud.CloudID, cloud.CloudProvider, err.Error())
		return nil, nil, err
	}
	cmOption.Region = region
	return metaMgr, cmOption, nil
}

// ListCloudClusterSpecsAction lists available control-plane cluster specifications for a cloud region.
type ListCloudClusterSpecsAction struct {
	model store.ClusterManagerModel
	cloud *cmproto.Cloud
	specs []*cmproto.CloudClusterSpecInfo
	req   *cmproto.ListCloudClusterSpecsRequest
	resp  *cmproto.ListCloudClusterSpecsResponse
}

// NewListCloudClusterSpecsAction creates a ListCloudClusterSpecsAction.
func NewListCloudClusterSpecsAction(model store.ClusterManagerModel) *ListCloudClusterSpecsAction {
	return &ListCloudClusterSpecsAction{model: model}
}

func (la *ListCloudClusterSpecsAction) validate() error {
	if err := la.req.Validate(); err != nil {
		return err
	}
	cloud, err := actions.GetCloudByCloudID(la.model, la.req.CloudID)
	if err != nil {
		return err
	}
	la.cloud = cloud
	return nil
}

func (la *ListCloudClusterSpecsAction) setResp(code uint32, msg string) {
	la.resp.Code = code
	la.resp.Message = msg
	la.resp.Result = (code == common.BcsErrClusterManagerSuccess)
	la.resp.Data = la.specs
}

// Handle handles ListCloudClusterSpecs requests.
func (la *ListCloudClusterSpecsAction) Handle(
	ctx context.Context, req *cmproto.ListCloudClusterSpecsRequest, resp *cmproto.ListCloudClusterSpecsResponse) {
	if req == nil || resp == nil {
		blog.Errorf("list cloud cluster specs failed, req or resp is empty")
		return
	}
	la.req = req
	la.resp = resp

	if err := la.validate(); err != nil {
		la.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	metaMgr, cmOption, err := resolveClusterMetadataOption(la.cloud, req.AccountID, req.Region)
	if err != nil {
		la.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	specs, err := metaMgr.ListClusterSpecs(cmOption)
	if err != nil {
		blog.Errorf("list cloud cluster specs for %s/%s region %s failed, %s",
			la.cloud.CloudID, la.cloud.CloudProvider, req.Region, err.Error())
		la.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	la.specs = specs
	la.setResp(common.BcsErrClusterManagerSuccess, common.BcsErrClusterManagerSuccessStr)
}

// ListCloudKubernetesVersionsAction lists creatable Kubernetes versions for a cloud region.
type ListCloudKubernetesVersionsAction struct {
	model    store.ClusterManagerModel
	cloud    *cmproto.Cloud
	versions []*cmproto.CloudKubernetesVersionInfo
	req      *cmproto.ListCloudKubernetesVersionsRequest
	resp     *cmproto.ListCloudKubernetesVersionsResponse
}

// NewListCloudKubernetesVersionsAction creates a ListCloudKubernetesVersionsAction.
func NewListCloudKubernetesVersionsAction(model store.ClusterManagerModel) *ListCloudKubernetesVersionsAction {
	return &ListCloudKubernetesVersionsAction{model: model}
}

func (la *ListCloudKubernetesVersionsAction) validate() error {
	if err := la.req.Validate(); err != nil {
		return err
	}
	cloud, err := actions.GetCloudByCloudID(la.model, la.req.CloudID)
	if err != nil {
		return err
	}
	la.cloud = cloud
	return nil
}

func (la *ListCloudKubernetesVersionsAction) setResp(code uint32, msg string) {
	la.resp.Code = code
	la.resp.Message = msg
	la.resp.Result = (code == common.BcsErrClusterManagerSuccess)
	la.resp.Data = la.versions
}

// Handle handles ListCloudKubernetesVersions requests.
func (la *ListCloudKubernetesVersionsAction) Handle(
	ctx context.Context, req *cmproto.ListCloudKubernetesVersionsRequest,
	resp *cmproto.ListCloudKubernetesVersionsResponse) {
	if req == nil || resp == nil {
		blog.Errorf("list cloud kubernetes versions failed, req or resp is empty")
		return
	}
	la.req = req
	la.resp = resp

	if err := la.validate(); err != nil {
		la.setResp(common.BcsErrClusterManagerInvalidParameter, err.Error())
		return
	}

	metaMgr, cmOption, err := resolveClusterMetadataOption(la.cloud, req.AccountID, req.Region)
	if err != nil {
		la.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}

	versions, err := metaMgr.ListKubernetesVersions(cmOption)
	if err != nil {
		blog.Errorf("list cloud kubernetes versions for %s/%s region %s failed, %s",
			la.cloud.CloudID, la.cloud.CloudProvider, req.Region, err.Error())
		la.setResp(common.BcsErrClusterManagerCloudProviderErr, err.Error())
		return
	}
	la.versions = versions
	la.setResp(common.BcsErrClusterManagerSuccess, common.BcsErrClusterManagerSuccessStr)
}
