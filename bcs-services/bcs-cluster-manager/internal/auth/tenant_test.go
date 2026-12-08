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

package auth

import (
	"context"
	"errors"
	"testing"

	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"

	types "github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/api/clustermanager"
)

func TestSkipTenantByWhiteList(t *testing.T) {
	old := TenantClientWhiteList
	TenantClientWhiteList = map[string][]string{"app": {"*"}}
	defer func() { TenantClientWhiteList = old }()

	req := stubRequest{method: "ClusterManager.GetCluster"}
	tests := []struct {
		name string
		user middleauth.AuthUser
		want bool
	}{
		{"legacy gateway app", middleauth.AuthUser{SubType: "user", ClientName: "app"}, true},
		{"bk-bcs system app", middleauth.AuthUser{SubType: "system", Gateway: "bk-bcs", ClientName: "app"}, false},
		{"bk-bcs user named app", middleauth.AuthUser{SubType: "user", Gateway: "bk-bcs", Username: "app"}, false},
		{"legacy app not in list", middleauth.AuthUser{SubType: "user", ClientName: "other"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := skipTenantByWhiteList(context.Background(), req, tt.user); got != tt.want {
				t.Fatalf("expect %v, got %v", tt.want, got)
			}
		})
	}
}

func TestResolveOperator(t *testing.T) {
	tests := []struct {
		name     string
		user     *middleauth.AuthUser
		operator string
		want     string
		wantErr  bool
	}{
		{name: "system uses operator", user: &middleauth.AuthUser{SubType: "system", Gateway: "bk-bcs",
			ClientName: "app"}, operator: "alice", want: "alice"},
		{name: "system requires operator", user: &middleauth.AuthUser{SubType: "system", Gateway: "bk-bcs",
			ClientName: "app"}, wantErr: true},
		{name: "bk-bcs user ignores operator", user: &middleauth.AuthUser{SubType: "user", Gateway: "bk-bcs",
			ClientName: "app", Username: "bob"}, operator: "alice", want: "bob"},
		{name: "legacy gateway uses operator", user: &middleauth.AuthUser{SubType: "user", ClientName: "app",
			Username: "bob"}, operator: "alice", want: "alice"},
		{name: "legacy gateway defaults to current user", user: &middleauth.AuthUser{SubType: "user",
			ClientName: "app", Username: "bob"}, want: "bob"},
		{name: "no user", operator: "alice", want: "alice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.user != nil {
				ctx = context.WithValue(ctx, middleauth.AuthUserKey, *tt.user)
			}
			got, err := ResolveOperator(ctx, tt.operator)
			if (err != nil) != tt.wantErr {
				t.Fatalf("expect err %v, got %v", tt.wantErr, err)
			}
			if got != tt.want {
				t.Fatalf("expect %q, got %q", tt.want, got)
			}
		})
	}
}

func TestResolveResourceTenantId(t *testing.T) {
	model := newStubStoreModel()
	model.clusters["cls-c"] = &types.Cluster{ClusterID: "cls-c", ProjectID: "proj-c"}
	projectTenants := map[string]string{"proj-a": "tenant-a", "proj-b": "tenant-b", "proj-c": "tenant-a"}
	projectTenant := func(_ context.Context, projectID string) (string, error) {
		if id, ok := projectTenants[projectID]; ok {
			return id, nil
		}
		return "", errors.New("project not found")
	}

	tests := []struct {
		name       string
		in         resourceID
		wantTenant string
		wantErr    bool
	}{
		{name: "project only", in: resourceID{ProjectID: "proj-a"}, wantTenant: "tenant-a"},
		{name: "cluster only", in: resourceID{ClusterID: "cls-b"}, wantTenant: "tenant-b"},
		{name: "cluster of project in same tenant", in: resourceID{ProjectID: "proj-a", ClusterID: "cls-c"},
			wantTenant: "tenant-a"},
		{name: "cluster of another tenant", in: resourceID{ProjectID: "proj-a", ClusterID: "cls-b"}, wantErr: true},
		{name: "node group of another tenant", in: resourceID{ProjectID: "proj-a", NodeGroupID: "np-b"},
			wantErr: true},
		{name: "task of another tenant", in: resourceID{ClusterID: "cls-a", TaskID: "task-b"}, wantErr: true},
		{name: "node of another tenant", in: resourceID{ClusterID: "cls-a", InnerIP: "10.0.0.2"}, wantErr: true},
		{name: "cloud account of another tenant", in: resourceID{ProjectID: "proj-a", CloudID: "tencentCloud",
			AccountID: "acct-b"}, wantErr: true},
		{name: "cluster to be created", in: resourceID{ProjectID: "proj-a", ClusterID: "cls-new"},
			wantTenant: "tenant-a"},
		{name: "cluster not found", in: resourceID{ClusterID: "cls-new"}, wantErr: true},
		{name: "no resource", in: resourceID{}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveResourceTenantId(context.Background(), model, projectTenant, tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("expect err %v, got %v", tt.wantErr, err)
			}
			if got != tt.wantTenant {
				t.Fatalf("expect tenant %q, got %q", tt.wantTenant, got)
			}
		})
	}
}
