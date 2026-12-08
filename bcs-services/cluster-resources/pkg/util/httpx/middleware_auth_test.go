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

package httpx

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	bcsJwt "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	jwtGo "github.com/golang-jwt/jwt/v4"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/config"
)

func newTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	old := config.G.Auth.JWTPubKeyObj
	config.G.Auth.JWTPubKeyObj = &key.PublicKey
	t.Cleanup(func() { config.G.Auth.JWTPubKeyObj = old })
	return key
}

func signTestToken(t *testing.T, key *rsa.PrivateKey, claims *bcsJwt.UserClaimsInfo) string {
	t.Helper()
	if claims.StandardClaims == nil {
		claims.StandardClaims = &jwtGo.StandardClaims{} // nolint
	}
	claims.ExpiresAt = time.Now().Add(time.Minute).Unix()
	token, err := jwtGo.NewWithClaims(bcsJwt.BCSJWTSigningMethod, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func TestAuthenticationMiddleware(t *testing.T) {
	key := newTestKey(t)
	issuer := func(iss string) *jwtGo.StandardClaims { return &jwtGo.StandardClaims{Issuer: iss} } // nolint

	tests := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		want       middleauth.AuthUser
	}{
		{
			name: "no token keeps X-Bcs-Client and X-Bcs-Username",
			headers: map[string]string{
				middleauth.InnerClientHeaderKey:    "app",
				middleauth.CustomUsernameHeaderKey: "alice",
			},
			wantStatus: http.StatusOK,
			want:       middleauth.AuthUser{ClientName: "app", Username: "alice"},
		},
		{
			name: "legacy gateway app code reads X-Bcs-Username",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signTestToken(t, key, &bcsJwt.UserClaimsInfo{
					SubType: "user", UserName: "u1", BKAppCode: "app", TenantId: "t1"}),
				middleauth.CustomUsernameHeaderKey: "alice",
			},
			wantStatus: http.StatusOK,
			want: middleauth.AuthUser{SubType: "user", ClientName: "app", Username: "alice",
				TenantId: "t1"},
		},
		{
			name: "bk-bcs user ignores X-Bcs-Username and X-Bcs-Client",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signTestToken(t, key, &bcsJwt.UserClaimsInfo{
					SubType: "user", UserName: "u1", BKAppCode: "app", Gateway: bcsJwt.GatewayBKBCS}),
				middleauth.CustomUsernameHeaderKey: "admin",
				middleauth.InnerClientHeaderKey:    "inner",
			},
			wantStatus: http.StatusOK,
			want: middleauth.AuthUser{SubType: "user", Gateway: bcsJwt.GatewayBKBCS, ClientName: "app",
				Username: "u1"},
		},
		{
			name: "unknown sub_type rejected",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signTestToken(t, key, &bcsJwt.UserClaimsInfo{
					SubType: "foo", UserName: "u1"}),
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "system with forged issuer rejected",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signTestToken(t, key, &bcsJwt.UserClaimsInfo{
					SubType: "system", BKAppCode: "app", StandardClaims: issuer("evil")}),
			},
			wantStatus: http.StatusUnauthorized,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got middleauth.AuthUser
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, _ = middleauth.GetUserFromContext(r.Context())
			})
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			AuthenticationMiddleware(next).ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d, body %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if tt.wantStatus == http.StatusOK && got != tt.want {
				t.Fatalf("auth user = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestAuthzMiddlewareSystemSkipsIAM(t *testing.T) {
	old := config.G.Auth.Disabled
	config.G.Auth.Disabled = false
	t.Cleanup(func() { config.G.Auth.Disabled = old })

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleauth.AuthUserKey, middleauth.AuthUser{
		SubType: bcsJwt.System.String(), Gateway: bcsJwt.GatewayBKBCS, ClientName: "app"}))
	rec := httptest.NewRecorder()
	AuthorizationMiddleware(next).ServeHTTP(rec, req)
	if !called {
		t.Fatalf("system caller should reach handler, status = %d, body %s", rec.Code, rec.Body.String())
	}
}
