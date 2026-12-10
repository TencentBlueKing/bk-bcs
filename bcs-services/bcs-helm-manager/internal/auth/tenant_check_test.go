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

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/bcsapi/bcsproject"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"go-micro.dev/v4/server"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/utils/contextx"
)

type stubRequest struct {
	server.Request
	method string
	body   interface{}
}

func (r *stubRequest) Method() string    { return r.method }
func (r *stubRequest) Body() interface{} { return r.body }

func setTenantTestOptions(t *testing.T, tenantMode string) {
	t.Helper()
	old := options.GlobalOptions
	options.GlobalOptions = &options.HelmManagerOptions{
		Tenant: tenantMode,
		JWT:    options.JWTConfig{Enable: true},
		Credentials: []options.Credential{
			{Name: "wl-app", Enable: true, Scopes: options.CredentialScope{ProjectCode: ".*"}},
		},
	}
	t.Cleanup(func() { options.GlobalOptions = old })
}

func stubProjectTenant(t *testing.T, tenants map[string]string, err error) *int {
	t.Helper()
	calls := 0
	old := getProjectByCode
	getProjectByCode = func(_ context.Context, code string) (*bcsproject.Project, error) {
		calls++
		if err != nil {
			return nil, err
		}
		return &bcsproject.Project{ProjectCode: code, TenantID: tenants[code]}, nil
	}
	t.Cleanup(func() { getProjectByCode = old })
	return &calls
}

func TestCheckUserResourceTenantAttrFunc(t *testing.T) {
	appUser := middleauth.AuthUser{
		SubType: jwt.System.String(), Gateway: jwt.GatewayBKBCS, ClientName: "wl-app", TenantId: "t1",
	}
	tests := []struct {
		name        string
		tenantMode  string
		user        middleauth.AuthUser
		projectCode string
		projectErr  error
		wantErr     bool
		wantLookup  bool
	}{
		{name: "tenant match", user: middleauth.AuthUser{Username: "u", TenantId: "t1"},
			projectCode: "p-t1", wantLookup: true},
		{name: "tenant mismatch", user: middleauth.AuthUser{Username: "u", TenantId: "t1"},
			projectCode: "p-t2", wantErr: true, wantLookup: true},
		{name: "empty project tenant is default", user: middleauth.AuthUser{Username: "u", TenantId: "default"},
			projectCode: "p-empty", wantLookup: true},
		{name: "no project code skips check", user: middleauth.AuthUser{Username: "u", TenantId: "t1"}},
		{name: "legacy whitelist client skips check", user: middleauth.AuthUser{ClientName: "wl-app", TenantId: "t1"},
			projectCode: "p-t2"},
		{name: "bk-bcs gateway ignores whitelist", user: appUser, projectCode: "p-t2",
			wantErr: true, wantLookup: true},
		{name: "bk-bcs gateway tenant match", user: appUser, projectCode: "p-t1", wantLookup: true},
		{name: "inner client skips check", user: middleauth.AuthUser{InnerClient: "bcs-api", TenantId: "t1"},
			projectCode: "p-t2"},
		{name: "project lookup error", user: middleauth.AuthUser{Username: "u", TenantId: "t1"},
			projectCode: "p-t1", projectErr: errors.New("boom"), wantErr: true, wantLookup: true},
		{name: "multi tenant disabled", tenantMode: options.TenantModeSingle,
			user: middleauth.AuthUser{Username: "u", TenantId: "t1"}, projectCode: "p-t2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode := tt.tenantMode
			if mode == "" {
				mode = options.TenantModeMulti
			}
			setTenantTestOptions(t, mode)
			calls := stubProjectTenant(t, map[string]string{"p-t1": "t1", "p-t2": "t2"}, tt.projectErr)

			ctx := context.WithValue(context.Background(), middleauth.AuthUserKey, tt.user)
			if tt.projectCode != "" {
				ctx = context.WithValue(ctx, contextx.ProjectCodeContextKey, tt.projectCode)
			}
			req := &stubRequest{method: "HelmManager.ListReleaseV1",
				body: map[string]string{"projectCode": tt.projectCode}}

			called := false
			err := CheckUserResourceTenantAttrFunc(func(context.Context, server.Request, interface{}) error {
				called = true
				return nil
			})(ctx, req, nil)

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if called == tt.wantErr {
				t.Fatalf("handler called = %v, wantErr %v", called, tt.wantErr)
			}
			if (*calls > 0) != tt.wantLookup {
				t.Fatalf("project lookup calls = %d, wantLookup %v", *calls, tt.wantLookup)
			}
		})
	}
}

func TestGetProjectTenantId(t *testing.T) {
	stubProjectTenant(t, map[string]string{"p-t1": "t1"}, nil)

	if got, err := GetProjectTenantId(context.Background(), "p-t1"); err != nil || got != "t1" {
		t.Fatalf("GetProjectTenantId(p-t1) = %q, %v", got, err)
	}
	if got, err := GetProjectTenantId(context.Background(), "p-empty"); err != nil || got != contextx.DefaultTenantId {
		t.Fatalf("GetProjectTenantId(p-empty) = %q, %v", got, err)
	}
}
