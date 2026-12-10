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

package middleware

import (
	"errors"
	"testing"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	jwtgo "github.com/golang-jwt/jwt/v4"
)

func headerOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func systemClaims(appCode, tenant string) *jwt.UserClaimsInfo {
	return &jwt.UserClaimsInfo{
		SubType:        jwt.System.String(),
		BKAppCode:      appCode,
		TenantId:       tenant,
		Gateway:        jwt.GatewayBKBCS,
		StandardClaims: &jwtgo.StandardClaims{Issuer: jwt.BCSAuthPluginIssuer},
	}
}

func TestResolveAuthUser(t *testing.T) {
	tests := []struct {
		name    string
		preset  AuthUser
		claims  *jwt.UserClaimsInfo
		headers map[string]string
		want    AuthUser
		wantErr error
	}{
		{
			name:    "system caller",
			claims:  systemClaims("app", "t1"),
			headers: map[string]string{CustomUsernameHeaderKey: "admin", TenantIdHeaderKey: "t1"},
			want: AuthUser{SubType: jwt.System.String(), Gateway: jwt.GatewayBKBCS, ClientName: "app",
				TenantId: "t1"},
		},
		{
			name:   "system caller without tenant header",
			claims: systemClaims("app", ""),
			want:   AuthUser{SubType: jwt.System.String(), Gateway: jwt.GatewayBKBCS, ClientName: "app"},
		},
		{
			name:    "system caller tenant header mismatch",
			claims:  systemClaims("app", "t1"),
			headers: map[string]string{TenantIdHeaderKey: "t2"},
			wantErr: ErrTenantMismatch,
		},
		{
			name:    "system caller default tenant mismatch",
			claims:  systemClaims("app", ""),
			headers: map[string]string{TenantIdHeaderKey: "t2"},
			wantErr: ErrTenantMismatch,
		},
		{
			name: "system caller forged issuer",
			claims: func() *jwt.UserClaimsInfo {
				c := systemClaims("app", "t1")
				c.Issuer = jwt.JWTIssuer
				return c
			}(),
			wantErr: ErrInvalidIssuer,
		},
		{
			name: "system caller without standard claims",
			claims: func() *jwt.UserClaimsInfo {
				c := systemClaims("app", "t1")
				c.StandardClaims = nil
				return c
			}(),
			wantErr: ErrInvalidIssuer,
		},
		{
			name:    "system caller without app code",
			claims:  systemClaims("", "t1"),
			wantErr: ErrEmptyAppCode,
		},
		{
			name:    "unsupported sub type",
			claims:  &jwt.UserClaimsInfo{SubType: "foo", UserName: "admin"},
			wantErr: ErrUnsupportedSubType,
		},
		{
			name:    "empty sub type",
			claims:  &jwt.UserClaimsInfo{UserName: "admin"},
			wantErr: ErrUnsupportedSubType,
		},
		{
			name:   "bk-bcs user drops preset inner client and username header",
			preset: AuthUser{InnerClient: "inner", ClientName: "preset"},
			claims: &jwt.UserClaimsInfo{SubType: jwt.User.String(), UserName: "alice", BKAppCode: "app",
				TenantId: "t1", Gateway: jwt.GatewayBKBCS},
			headers: map[string]string{CustomUsernameHeaderKey: "admin"},
			want: AuthUser{SubType: jwt.User.String(), Gateway: jwt.GatewayBKBCS, ClientName: "app",
				Username: "alice", TenantId: "t1"},
		},
		{
			name: "bk-bcs user without username",
			claims: &jwt.UserClaimsInfo{SubType: jwt.User.String(), BKAppCode: "app",
				Gateway: jwt.GatewayBKBCS},
			wantErr: ErrEmptyUsername,
		},
		{
			name:   "legacy gateway app overrides username by header",
			claims: &jwt.UserClaimsInfo{SubType: jwt.User.String(), UserName: "alice", BKAppCode: "app"},
			headers: map[string]string{
				CustomUsernameHeaderKey: "admin",
			},
			want: AuthUser{SubType: jwt.User.String(), ClientName: "app", Username: "admin"},
		},
		{
			name:   "legacy user token",
			preset: AuthUser{InnerClient: "inner"},
			claims: &jwt.UserClaimsInfo{SubType: jwt.User.String(), UserName: "alice", TenantId: "t1"},
			want:   AuthUser{SubType: jwt.User.String(), InnerClient: "inner", Username: "alice", TenantId: "t1"},
		},
		{
			name:    "bcs client token",
			claims:  &jwt.UserClaimsInfo{SubType: jwt.Client.String(), ClientID: "cli"},
			headers: map[string]string{CustomUsernameHeaderKey: "bob"},
			want:    AuthUser{SubType: jwt.Client.String(), ClientName: "cli", Username: "bob"},
		},
		{
			name:    "no token keeps preset and reads username for preset client",
			preset:  AuthUser{ClientName: "preset"},
			headers: map[string]string{CustomUsernameHeaderKey: "bob"},
			want:    AuthUser{ClientName: "preset", Username: "bob"},
		},
		{
			name:    "no token inner client ignores username header",
			preset:  AuthUser{InnerClient: "inner"},
			headers: map[string]string{CustomUsernameHeaderKey: "bob"},
			want:    AuthUser{InnerClient: "inner"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := headerOf(tt.headers)
			if tt.headers == nil {
				header = nil
			}
			got, err := ResolveAuthUser(tt.preset, tt.claims, header)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expect err %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got != tt.want {
				t.Fatalf("expect %+v, got %+v", tt.want, got)
			}
		})
	}
}

func TestAuthUserMode(t *testing.T) {
	system := AuthUser{SubType: jwt.System.String(), Gateway: jwt.GatewayBKBCS, ClientName: "app"}
	if !system.IsSystem() || !system.FromBKBCSGateway() || system.GetUsername() != "app" {
		t.Fatalf("unexpected system user mode: %+v", system)
	}
	legacy := AuthUser{SubType: jwt.User.String(), Username: "alice"}
	if legacy.IsSystem() || legacy.FromBKBCSGateway() {
		t.Fatalf("unexpected legacy user mode: %+v", legacy)
	}
}
