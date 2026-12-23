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
	"errors"
	"strings"
	"testing"

	cmproto "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/cloudprovider"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/common"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/store"
)

type fakeClusterMetadataModel struct {
	store.ClusterManagerModel
	clouds   map[string]*cmproto.Cloud
	accounts map[string]*cmproto.CloudAccount
	cloudErr error
	acctErr  error
}

func (f *fakeClusterMetadataModel) GetCloud(_ context.Context, cloudID string) (*cmproto.Cloud, error) {
	if f.cloudErr != nil {
		return nil, f.cloudErr
	}
	c, ok := f.clouds[cloudID]
	if !ok {
		return nil, errors.New("cloud not found")
	}
	return c, nil
}

func (f *fakeClusterMetadataModel) GetCloudAccount(
	_ context.Context, cloudID, accountID string, _ bool) (*cmproto.CloudAccount, error) {
	if f.acctErr != nil {
		return nil, f.acctErr
	}
	a, ok := f.accounts[cloudID+"/"+accountID]
	if !ok {
		return nil, errors.New("account not found")
	}
	return a, nil
}

type fakeUnsupportedNodeMgr struct {
	cloudprovider.NodeManager
}

type fakeValidateMgr struct {
	cloudprovider.CloudValidateManager
	err error
}

func (f *fakeValidateMgr) ImportCloudAccountValidate(_ *cmproto.Account) error {
	return f.err
}

type fakeMetadataNodeMgr struct {
	cloudprovider.NodeManager
	specs       []*cmproto.CloudClusterSpecInfo
	specsErr    error
	versions    []*cmproto.CloudKubernetesVersionInfo
	versionsErr error
	capturedOpt *cloudprovider.CommonOption
}

func (f *fakeMetadataNodeMgr) ListClusterSpecs(opt *cloudprovider.CommonOption) (
	[]*cmproto.CloudClusterSpecInfo, error) {
	f.capturedOpt = opt
	if f.specsErr != nil {
		return nil, f.specsErr
	}
	return f.specs, nil
}

func (f *fakeMetadataNodeMgr) ListKubernetesVersions(opt *cloudprovider.CommonOption) (
	[]*cmproto.CloudKubernetesVersionInfo, error) {
	f.capturedOpt = opt
	if f.versionsErr != nil {
		return nil, f.versionsErr
	}
	return f.versions, nil
}

func setupMetadataTestEnv(t *testing.T, metaMgr *fakeMetadataNodeMgr) *fakeClusterMetadataModel {
	t.Helper()

	const (
		supportedProvider   = "test-metadata-supported"
		unsupportedProvider = "test-metadata-unsupported"
	)

	model := &fakeClusterMetadataModel{
		clouds: map[string]*cmproto.Cloud{
			"cloud-supported": {
				CloudID:       "cloud-supported",
				CloudProvider: supportedProvider,
				ConfInfo:      &cmproto.CloudConfigInfo{},
			},
			"cloud-unsupported": {
				CloudID:       "cloud-unsupported",
				CloudProvider: unsupportedProvider,
				ConfInfo:      &cmproto.CloudConfigInfo{},
			},
			"cloud-unregistered": {
				CloudID:       "cloud-unregistered",
				CloudProvider: "test-metadata-unregistered",
				ConfInfo:      &cmproto.CloudConfigInfo{},
			},
		},
		accounts: map[string]*cmproto.CloudAccount{
			"cloud-supported/acct-1": {
				AccountID: "acct-1",
				CloudID:   "cloud-supported",
				Account: &cmproto.Account{
					SecretID:  "ak-test",
					SecretKey: "sk-test",
				},
			},
		},
	}

	prevStorage := cloudprovider.GetStorageModel()
	cloudprovider.InitStorageModel(model)
	t.Cleanup(func() {
		cloudprovider.InitStorageModel(prevStorage)
	})

	cloudprovider.InitNodeManager(supportedProvider, metaMgr)
	cloudprovider.InitNodeManager(unsupportedProvider, &fakeUnsupportedNodeMgr{})
	cloudprovider.InitCloudValidateManager(supportedProvider, &fakeValidateMgr{})

	return model
}

func TestListCloudClusterSpecsAction(t *testing.T) {
	t.Run("nil req or resp does not panic", func(t *testing.T) {
		action := NewListCloudClusterSpecsAction(&fakeClusterMetadataModel{})
		action.Handle(context.Background(), nil, &cmproto.ListCloudClusterSpecsResponse{})
		action.Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{}, nil)
	})

	t.Run("invalid parameters", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		cases := []struct {
			name string
			req  *cmproto.ListCloudClusterSpecsRequest
		}{
			{
				name: "missing cloudID",
				req:  &cmproto.ListCloudClusterSpecsRequest{AccountID: "acct-1", Region: "na-west-1"},
			},
			{
				name: "missing accountID",
				req:  &cmproto.ListCloudClusterSpecsRequest{CloudID: "cloud-supported", Region: "na-west-1"},
			},
			{
				name: "missing region",
				req:  &cmproto.ListCloudClusterSpecsRequest{CloudID: "cloud-supported", AccountID: "acct-1"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resp := &cmproto.ListCloudClusterSpecsResponse{}
				NewListCloudClusterSpecsAction(model).Handle(context.Background(), tc.req, resp)
				if resp.Code != common.BcsErrClusterManagerInvalidParameter {
					t.Fatalf("expected invalid parameter code %d, got %d (msg=%s)",
						common.BcsErrClusterManagerInvalidParameter, resp.Code, resp.Message)
				}
				if resp.Result {
					t.Fatalf("expected Result=false")
				}
			})
		}
	})

	t.Run("cloud not found returns invalid parameter", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudClusterSpecsResponse{}
		NewListCloudClusterSpecsAction(model).Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{
			CloudID:   "cloud-missing",
			AccountID: "acct-1",
			Region:    "na-west-1",
		}, resp)
		if resp.Code != common.BcsErrClusterManagerInvalidParameter {
			t.Fatalf("expected code %d, got %d (msg=%s)",
				common.BcsErrClusterManagerInvalidParameter, resp.Code, resp.Message)
		}
		if resp.Result {
			t.Fatalf("expected Result=false")
		}
	})

	t.Run("provider without ClusterMetadataManager returns ErrCloudNotImplemented", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudClusterSpecsResponse{}
		NewListCloudClusterSpecsAction(model).Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{
			CloudID:   "cloud-unsupported",
			AccountID: "acct-1",
			Region:    "na-west-1",
		}, resp)
		if resp.Code != common.BcsErrClusterManagerCloudProviderErr {
			t.Fatalf("expected code %d, got %d", common.BcsErrClusterManagerCloudProviderErr, resp.Code)
		}
		if resp.Message != cloudprovider.ErrCloudNotImplemented.Error() {
			t.Fatalf("expected ErrCloudNotImplemented message %q, got %q",
				cloudprovider.ErrCloudNotImplemented.Error(), resp.Message)
		}
		if resp.Result {
			t.Fatalf("expected Result=false")
		}
	})

	t.Run("unregistered provider returns cloud provider error", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudClusterSpecsResponse{}
		NewListCloudClusterSpecsAction(model).Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{
			CloudID:   "cloud-unregistered",
			AccountID: "acct-1",
			Region:    "na-west-1",
		}, resp)
		if resp.Code != common.BcsErrClusterManagerCloudProviderErr {
			t.Fatalf("expected code %d, got %d", common.BcsErrClusterManagerCloudProviderErr, resp.Code)
		}
		if resp.Result {
			t.Fatalf("expected Result=false")
		}
	})

	t.Run("missing credential returns cloud provider error", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudClusterSpecsResponse{}
		NewListCloudClusterSpecsAction(model).Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{
			CloudID:   "cloud-supported",
			AccountID: "acct-missing",
			Region:    "na-west-1",
		}, resp)
		if resp.Code != common.BcsErrClusterManagerCloudProviderErr {
			t.Fatalf("expected code %d, got %d", common.BcsErrClusterManagerCloudProviderErr, resp.Code)
		}
		if !strings.Contains(resp.Message, "account not found") {
			t.Fatalf("expected account error in message, got %q", resp.Message)
		}
	})

	t.Run("upstream cloud error returns cloud provider error", func(t *testing.T) {
		metaMgr := &fakeMetadataNodeMgr{
			specsErr: errors.New("upstream ZKS unavailable"),
		}
		model := setupMetadataTestEnv(t, metaMgr)
		resp := &cmproto.ListCloudClusterSpecsResponse{}
		NewListCloudClusterSpecsAction(model).Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{
			CloudID:   "cloud-supported",
			AccountID: "acct-1",
			Region:    "na-west-1",
		}, resp)
		if resp.Code != common.BcsErrClusterManagerCloudProviderErr {
			t.Fatalf("expected code %d, got %d", common.BcsErrClusterManagerCloudProviderErr, resp.Code)
		}
		if !strings.Contains(resp.Message, "upstream ZKS unavailable") {
			t.Fatalf("expected upstream error message, got %q", resp.Message)
		}
		if len(resp.Data) != 0 {
			t.Fatalf("expected empty data on error, got %d items", len(resp.Data))
		}
	})

	t.Run("success propagates option and returns specs", func(t *testing.T) {
		expected := []*cmproto.CloudClusterSpecInfo{
			{
				ClusterSpec: "zks.cluster.usr.std",
				SpecName:    "Standard",
				Description: "Standard control plane",
				PodRate:     200,
			},
		}
		metaMgr := &fakeMetadataNodeMgr{specs: expected}
		model := setupMetadataTestEnv(t, metaMgr)
		resp := &cmproto.ListCloudClusterSpecsResponse{}
		NewListCloudClusterSpecsAction(model).Handle(context.Background(), &cmproto.ListCloudClusterSpecsRequest{
			CloudID:   "cloud-supported",
			AccountID: "acct-1",
			Region:    "europe-central-1",
		}, resp)
		if resp.Code != common.BcsErrClusterManagerSuccess || !resp.Result {
			t.Fatalf("expected success, got code=%d result=%v msg=%s", resp.Code, resp.Result, resp.Message)
		}
		if len(resp.Data) != 1 || resp.Data[0].ClusterSpec != "zks.cluster.usr.std" {
			t.Fatalf("unexpected specs data: %+v", resp.Data)
		}
		if metaMgr.capturedOpt == nil || metaMgr.capturedOpt.Region != "europe-central-1" ||
			metaMgr.capturedOpt.Account == nil || metaMgr.capturedOpt.Account.SecretID != "ak-test" {
			t.Fatalf("expected region and credential propagated, got %+v", metaMgr.capturedOpt)
		}
	})
}

func TestListCloudKubernetesVersionsAction(t *testing.T) {
	t.Run("nil req or resp does not panic", func(t *testing.T) {
		action := NewListCloudKubernetesVersionsAction(&fakeClusterMetadataModel{})
		action.Handle(context.Background(), nil, &cmproto.ListCloudKubernetesVersionsResponse{})
		action.Handle(context.Background(), &cmproto.ListCloudKubernetesVersionsRequest{}, nil)
	})

	t.Run("invalid parameters", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudKubernetesVersionsResponse{}
		NewListCloudKubernetesVersionsAction(model).Handle(context.Background(),
			&cmproto.ListCloudKubernetesVersionsRequest{CloudID: "cloud-supported", AccountID: "acct-1"}, resp)
		if resp.Code != common.BcsErrClusterManagerInvalidParameter || resp.Result {
			t.Fatalf("expected invalid parameter, got code=%d result=%v", resp.Code, resp.Result)
		}
	})

	t.Run("cloud not found returns invalid parameter", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudKubernetesVersionsResponse{}
		NewListCloudKubernetesVersionsAction(model).Handle(context.Background(),
			&cmproto.ListCloudKubernetesVersionsRequest{
				CloudID:   "cloud-missing",
				AccountID: "acct-1",
				Region:    "na-west-1",
			}, resp)
		if resp.Code != common.BcsErrClusterManagerInvalidParameter || resp.Result {
			t.Fatalf("expected invalid parameter, got code=%d result=%v", resp.Code, resp.Result)
		}
	})

	t.Run("provider without ClusterMetadataManager returns ErrCloudNotImplemented", func(t *testing.T) {
		model := setupMetadataTestEnv(t, &fakeMetadataNodeMgr{})
		resp := &cmproto.ListCloudKubernetesVersionsResponse{}
		NewListCloudKubernetesVersionsAction(model).Handle(context.Background(),
			&cmproto.ListCloudKubernetesVersionsRequest{
				CloudID:   "cloud-unsupported",
				AccountID: "acct-1",
				Region:    "na-west-1",
			}, resp)
		if resp.Code != common.BcsErrClusterManagerCloudProviderErr {
			t.Fatalf("expected code %d, got %d", common.BcsErrClusterManagerCloudProviderErr, resp.Code)
		}
		if resp.Message != cloudprovider.ErrCloudNotImplemented.Error() {
			t.Fatalf("expected ErrCloudNotImplemented message %q, got %q",
				cloudprovider.ErrCloudNotImplemented.Error(), resp.Message)
		}
	})

	t.Run("upstream cloud error returns cloud provider error", func(t *testing.T) {
		metaMgr := &fakeMetadataNodeMgr{
			versionsErr: errors.New("upstream version query failed"),
		}
		model := setupMetadataTestEnv(t, metaMgr)
		resp := &cmproto.ListCloudKubernetesVersionsResponse{}
		NewListCloudKubernetesVersionsAction(model).Handle(context.Background(),
			&cmproto.ListCloudKubernetesVersionsRequest{
				CloudID:   "cloud-supported",
				AccountID: "acct-1",
				Region:    "na-west-1",
			}, resp)
		if resp.Code != common.BcsErrClusterManagerCloudProviderErr || resp.Result {
			t.Fatalf("expected cloud provider error, got code=%d result=%v", resp.Code, resp.Result)
		}
		if !strings.Contains(resp.Message, "upstream version query failed") {
			t.Fatalf("unexpected error message %q", resp.Message)
		}
	})

	t.Run("success propagates option and returns versions", func(t *testing.T) {
		expected := []*cmproto.CloudKubernetesVersionInfo{
			{
				Version:   "1.36.8-zenlayer.1",
				Creatable: true,
			},
		}
		metaMgr := &fakeMetadataNodeMgr{versions: expected}
		model := setupMetadataTestEnv(t, metaMgr)
		resp := &cmproto.ListCloudKubernetesVersionsResponse{}
		NewListCloudKubernetesVersionsAction(model).Handle(context.Background(),
			&cmproto.ListCloudKubernetesVersionsRequest{
				CloudID:   "cloud-supported",
				AccountID: "acct-1",
				Region:    "na-west-1",
			}, resp)
		if resp.Code != common.BcsErrClusterManagerSuccess || !resp.Result {
			t.Fatalf("expected success, got code=%d result=%v msg=%s", resp.Code, resp.Result, resp.Message)
		}
		if len(resp.Data) != 1 || resp.Data[0].Version != "1.36.8-zenlayer.1" {
			t.Fatalf("unexpected versions data: %+v", resp.Data)
		}
		if metaMgr.capturedOpt == nil || metaMgr.capturedOpt.Region != "na-west-1" ||
			metaMgr.capturedOpt.Account == nil || metaMgr.capturedOpt.Account.SecretKey != "sk-test" {
			t.Fatalf("expected region and credential propagated, got %+v", metaMgr.capturedOpt)
		}
	})
}
