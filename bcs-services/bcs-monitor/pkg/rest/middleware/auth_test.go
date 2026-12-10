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
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jwtauth "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"github.com/golang-jwt/jwt/v4"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/component/bcs"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/rest"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/storage"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/utils"
)

func newTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	old := config.G.BCS.JWTPubKeyObj
	config.G.BCS.JWTPubKeyObj = &key.PublicKey
	t.Cleanup(func() { config.G.BCS.JWTPubKeyObj = old })
	return key
}

func signTestToken(t *testing.T, key *rsa.PrivateKey, claims *jwtauth.UserClaimsInfo, expiresIn time.Duration) string {
	t.Helper()
	if claims.StandardClaims == nil {
		claims.StandardClaims = &jwt.StandardClaims{} // nolint
	}
	claims.ExpiresAt = time.Now().Add(expiresIn).Unix()
	token, err := jwt.NewWithClaims(jwtauth.BCSJWTSigningMethod, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func issuer(iss string) *jwt.StandardClaims {
	return &jwt.StandardClaims{Issuer: iss} // nolint
}

func TestAuthenticationRequiredBCSJwt(t *testing.T) {
	key := newTestKey(t)
	// dev 运行模式会用该环境变量兜底认证
	t.Setenv("BCS_MONITOR_USERNAME", "")

	tests := []struct {
		name       string
		claims     *jwtauth.UserClaimsInfo
		headers    map[string]string
		wantStatus int
		wantUser   string
	}{
		{
			name:       "legacy gateway app code reads X-Bcs-Username",
			claims:     &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1", BKAppCode: "app"},
			headers:    map[string]string{middleauth.CustomUsernameHeaderKey: "alice"},
			wantStatus: http.StatusOK,
			wantUser:   "alice",
		},
		{
			name:       "legacy client falls back to client id",
			claims:     &jwtauth.UserClaimsInfo{SubType: "client", ClientID: "c1"},
			wantStatus: http.StatusOK,
			wantUser:   "c1",
		},
		{
			name: "bk-bcs user ignores X-Bcs-Username",
			claims: &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1", BKAppCode: "app",
				Gateway: jwtauth.GatewayBKBCS},
			headers: map[string]string{middleauth.CustomUsernameHeaderKey: "admin",
				middleauth.InnerClientHeaderKey: "inner"},
			wantStatus: http.StatusOK,
			wantUser:   "u1",
		},
		{
			name:       "bk-bcs user without username does not fall back to X-Bcs-Client",
			claims:     &jwtauth.UserClaimsInfo{SubType: "user", Gateway: jwtauth.GatewayBKBCS},
			headers:    map[string]string{middleauth.InnerClientHeaderKey: "inner"},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "bk-bcs user without username does not fall back to bk_app_code",
			claims:     &jwtauth.UserClaimsInfo{SubType: "user", BKAppCode: "app", Gateway: jwtauth.GatewayBKBCS},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "system uses bk_app_code",
			claims: &jwtauth.UserClaimsInfo{SubType: "system", BKAppCode: "app", TenantId: "t1",
				Gateway: jwtauth.GatewayBKBCS, StandardClaims: issuer(jwtauth.BCSAuthPluginIssuer)},
			headers: map[string]string{middleauth.CustomUsernameHeaderKey: "admin",
				utils.TenantIDHeaderKey: "t1"},
			wantStatus: http.StatusOK,
			wantUser:   "app",
		},
		{
			name: "system with forged issuer",
			claims: &jwtauth.UserClaimsInfo{SubType: "system", BKAppCode: "app",
				StandardClaims: issuer("evil")},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "system without bk_app_code",
			claims: &jwtauth.UserClaimsInfo{SubType: "system",
				StandardClaims: issuer(jwtauth.BCSAuthPluginIssuer)},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "system with mismatched tenant header",
			claims: &jwtauth.UserClaimsInfo{SubType: "system", BKAppCode: "app",
				StandardClaims: issuer(jwtauth.BCSAuthPluginIssuer)},
			headers:    map[string]string{utils.TenantIDHeaderKey: "t2"},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "unknown sub_type",
			claims:     &jwtauth.UserClaimsInfo{SubType: "foo", UserName: "u1"},
			wantStatus: http.StatusUnauthorized,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotUser string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := rest.GetRestContext(r.Context())
				if err != nil {
					t.Fatal(err)
				}
				gotUser = c.Username
			})
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set(middleauth.AuthorizationHeaderKey, signTestToken(t, key, tt.claims, time.Minute))
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			AuthenticationRequired(next).ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d, body %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if gotUser != tt.wantUser {
				t.Fatalf("username = %q, want %q", gotUser, tt.wantUser)
			}
		})
	}
}

func TestIsBKBCSGatewayRequest(t *testing.T) {
	key := newTestKey(t)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		token string
		want  bool
	}{
		{name: "no token", token: "", want: false},
		{name: "admin token", token: "Bearer admin", want: false},
		{
			name: "bk-bcs user",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1",
				Gateway: jwtauth.GatewayBKBCS}, time.Minute),
			want: true,
		},
		{
			name: "bk-bcs user without username",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "user", BKAppCode: "app",
				Gateway: jwtauth.GatewayBKBCS}, time.Minute),
			want: false,
		},
		{
			name: "bk-bcs system",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "system", BKAppCode: "app",
				Gateway: jwtauth.GatewayBKBCS, StandardClaims: issuer(jwtauth.BCSAuthPluginIssuer)}, time.Minute),
			want: true,
		},
		{
			name:  "legacy gateway",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1"}, time.Minute),
			want:  false,
		},
		{
			name: "system with forged issuer",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "system", BKAppCode: "app",
				Gateway: jwtauth.GatewayBKBCS, StandardClaims: issuer("evil")}, time.Minute),
			want: false,
		},
		{
			name: "bk-bcs client sub_type",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "client", ClientID: "c1",
				Gateway: jwtauth.GatewayBKBCS}, time.Minute),
			want: false,
		},
		{
			name: "expired",
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1",
				Gateway: jwtauth.GatewayBKBCS}, -time.Minute),
			want: false,
		},
		{
			name: "signed by other key",
			token: signTestToken(t, otherKey, &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1",
				Gateway: jwtauth.GatewayBKBCS}, time.Minute),
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.token != "" {
				req.Header.Set(middleauth.AuthorizationHeaderKey, tt.token)
			}
			if got := IsBKBCSGatewayRequest(req); got != tt.want {
				t.Fatalf("IsBKBCSGatewayRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAuthorization(t *testing.T) {
	storage.LocalCache.Slot.Set("bcs.ListClusters", map[string]*bcs.Cluster{
		"BCS-K8S-1": {ProjectID: "p1", ClusterID: "BCS-K8S-1"},
	}, time.Minute)
	t.Cleanup(func() { storage.LocalCache.Slot.Delete("bcs.ListClusters") })

	system := &middleauth.AuthUser{SubType: "system", ClientName: "app"}
	tests := []struct {
		name       string
		projectID  string
		user       *middleauth.AuthUser
		wantCalled bool
	}{
		{name: "system cluster of project", projectID: "p1", user: system, wantCalled: true},
		{name: "system cluster of other project", projectID: "p2", user: system},
		{name: "user without username", projectID: "p1", user: &middleauth.AuthUser{SubType: "user"}},
	}
	for name, mw := range map[string]func(http.Handler) http.Handler{
		"project": ProjectAuthorization,
		"cluster": ClusterAuthorization,
	} {
		for _, tt := range tests {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				called := false
				next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				rec := httptest.NewRecorder()
				c := rest.InitRestContext(rec, req)
				c.BindBCS = tt.user
				c.ProjectId, c.ClusterId = tt.projectID, "BCS-K8S-1"
				mw(next).ServeHTTP(rec, c.Request)
				if called != tt.wantCalled {
					t.Fatalf("called = %v, want %v, status = %d", called, tt.wantCalled, rec.Code)
				}
				if !tt.wantCalled && rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
				}
			})
		}
	}
}
