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

package wrapper

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"go-micro.dev/v4/server"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-project-manager/internal/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-project-manager/internal/store/project"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-project-manager/internal/store/quota"
)

type stubProjectModel struct {
	projects map[string]*project.Project
	quotas   map[string]*quota.ProjectQuota
}

func (m stubProjectModel) GetProject(_ context.Context, idOrCode string) (*project.Project, error) {
	for _, p := range m.projects {
		if p.ProjectID == idOrCode || p.ProjectCode == idOrCode {
			return p, nil
		}
	}
	return nil, errors.New("not found")
}

func (m stubProjectModel) GetProjectQuotaById(_ context.Context, id string) (*quota.ProjectQuota, error) {
	if q, ok := m.quotas[id]; ok {
		return q, nil
	}
	return nil, errors.New("not found")
}

func TestGetTenantProject(t *testing.T) {
	model := stubProjectModel{
		projects: map[string]*project.Project{
			"p1": {ProjectID: "p1", ProjectCode: "proj1", TenantID: "t1"},
			"p2": {ProjectID: "p2", ProjectCode: "proj2", TenantID: "t2"},
		},
		quotas: map[string]*quota.ProjectQuota{"q1": {QuotaId: "q1", ProjectId: "p1"}},
	}
	tests := []struct {
		name    string
		body    string
		want    string
		wantErr bool
	}{
		{name: "project code", body: `{"projectCode":"proj2"}`, want: "p2"},
		{name: "quota only", body: `{"quotaId":"q1"}`, want: "p1"},
		{name: "quota with its project", body: `{"quotaId":"q1","projectID":"p1"}`, want: "p1"},
		{name: "quota of other project", body: `{"quotaId":"q1","projectCode":"proj2"}`, wantErr: true},
		{name: "quota not exists", body: `{"quotaId":"q9"}`, wantErr: true},
		{name: "callback form data", body: `{"id":"1","formData":{"projectCode":"proj2","namespace":"ns"}}`,
			want: "p2"},
		{name: "project not exists", body: `{"projectCode":"proj9"}`, wantErr: true},
		{name: "empty", body: `{"name":"x"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &tenantResource{}
			if err := json.Unmarshal([]byte(tt.body), r); err != nil {
				t.Fatal(err)
			}
			p, err := getTenantProject(context.Background(), model, r)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expect error, got project %+v", p)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if p.ProjectID != tt.want {
				t.Fatalf("expect project %s, got %s", tt.want, p.ProjectID)
			}
		})
	}
}

type stubRequest struct {
	server.Request
	method string
}

func (r stubRequest) Method() string { return r.method }

func TestSkipTenantByWhiteList(t *testing.T) {
	old := config.GlobalConf
	config.GlobalConf = &config.ProjectConfig{
		ClientActionExemptTenant: config.ClientActionExemptTenantConfig{
			ClientActions: []config.ClientActionsConfig{{ClientID: "app", All: true}},
		},
	}
	defer func() { config.GlobalConf = old }()

	req := stubRequest{method: "BCSProject.GetProject"}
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
