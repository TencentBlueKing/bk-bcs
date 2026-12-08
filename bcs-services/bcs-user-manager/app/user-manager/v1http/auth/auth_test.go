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
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	jwtgo "github.com/golang-jwt/jwt/v4"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/component"
	jwt2 "github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/jwt"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/user-manager/models"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/utils"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/options"
)

func newTestJWTClient(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := jwt.NewJWTClient(jwt.JWTOptions{VerifyKey: &key.PublicKey, SignKey: key})
	if err != nil {
		t.Fatal(err)
	}
	old := jwt2.JWTClient
	jwt2.JWTClient = cli
	t.Cleanup(func() { jwt2.JWTClient = old })
	return key
}

func signTestToken(t *testing.T, key *rsa.PrivateKey, claims *jwt.UserClaimsInfo) string {
	t.Helper()
	if claims.StandardClaims == nil {
		claims.StandardClaims = &jwtgo.StandardClaims{} // nolint
	}
	claims.ExpiresAt = time.Now().Add(time.Minute).Unix()
	token, err := jwtgo.NewWithClaims(jwt.BCSJWTSigningMethod, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func pluginIssuer() *jwtgo.StandardClaims {
	return &jwtgo.StandardClaims{Issuer: jwt.BCSAuthPluginIssuer} // nolint
}

func TestGetJWTUserSystem(t *testing.T) {
	key := newTestJWTClient(t)

	tests := []struct {
		name          string
		systemEnabled bool
		claims        *jwt.UserClaimsInfo
		tenantHeader  string
		want          *models.BcsUser
	}{
		{
			name:   "system disabled by default",
			claims: &jwt.UserClaimsInfo{SubType: "system", BKAppCode: "app", StandardClaims: pluginIssuer()},
			want:   nil,
		},
		{
			name:          "system uses bk_app_code without db lookup",
			systemEnabled: true,
			claims: &jwt.UserClaimsInfo{SubType: "system", BKAppCode: "app", TenantId: "t1",
				StandardClaims: pluginIssuer()},
			tenantHeader: "t1",
			want: &models.BcsUser{Name: "app", UserType: models.PlainUser, TenantID: "t1",
				SubType: jwt.System.String()},
		},
		{
			name:          "system without tenant falls back to default",
			systemEnabled: true,
			claims:        &jwt.UserClaimsInfo{SubType: "system", BKAppCode: "app", StandardClaims: pluginIssuer()},
			want: &models.BcsUser{Name: "app", UserType: models.PlainUser, TenantID: utils.DefaultTenantID,
				SubType: jwt.System.String()},
		},
		{
			name:          "system with forged issuer",
			systemEnabled: true,
			claims: &jwt.UserClaimsInfo{SubType: "system", BKAppCode: "app",
				StandardClaims: &jwtgo.StandardClaims{Issuer: "evil"}}, // nolint
			want: nil,
		},
		{
			name:          "system without bk_app_code",
			systemEnabled: true,
			claims:        &jwt.UserClaimsInfo{SubType: "system", StandardClaims: pluginIssuer()},
			want:          nil,
		},
		{
			name:          "system with mismatched tenant header",
			systemEnabled: true,
			claims: &jwt.UserClaimsInfo{SubType: "system", BKAppCode: "app", TenantId: "t1",
				StandardClaims: pluginIssuer()},
			tenantHeader: "t2",
			want:         nil,
		},
		{
			name:          "unknown sub_type",
			systemEnabled: true,
			claims:        &jwt.UserClaimsInfo{SubType: "foo", UserName: "u1"},
			want:          nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", signTestToken(t, key, tt.claims))
			if tt.tenantHeader != "" {
				req.Header.Set(utils.HeaderTenantID, tt.tenantHeader)
			}
			got := newTokenAuthenticater(req, &TokenAuthConfig{
				SourceBearerEnabled: true, SystemEnabled: tt.systemEnabled}).GetJWTUser()
			if tt.want == nil {
				if got != nil {
					t.Fatalf("GetJWTUser() = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatal("GetJWTUser() = nil")
			}
			if got.Name != tt.want.Name || got.UserType != tt.want.UserType || got.TenantID != tt.want.TenantID ||
				!got.IsSystem() || got.ID != 0 {
				t.Fatalf("GetJWTUser() = %+v, want %+v", got, tt.want)
			}
			if got.HasExpired() {
				t.Fatal("system user should not be expired")
			}
		})
	}
}

func TestCheckSystemProjectTenant(t *testing.T) {
	old := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(old) })

	tests := []struct {
		name    string
		mode    string
		project string
		tenant  string
		wantErr bool
	}{
		{name: "multi tenant matched", mode: options.TenantModeMulti, project: "t1", tenant: "t1"},
		{name: "multi tenant mismatched", mode: options.TenantModeMulti, project: "t2", tenant: "t1", wantErr: true},
		{name: "empty project tenant is default", mode: options.TenantModeMulti, project: "", tenant: "default"},
		{name: "empty project tenant mismatched", mode: options.TenantModeMulti, project: "", tenant: "t1",
			wantErr: true},
		{name: "single tenant skips check", mode: options.TenantModeSingle, project: "t2", tenant: "t1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.SetGlobalConfig(&config.UserMgrConfig{Tenant: options.Tenant{Mode: tt.mode}})
			err := checkSystemProjectTenant(&component.Project{TenantID: tt.project}, tt.tenant)
			if (err != nil) != tt.wantErr {
				t.Fatalf("checkSystemProjectTenant() err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
