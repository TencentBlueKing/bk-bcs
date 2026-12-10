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

package query

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jwtauth "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	"github.com/golang-jwt/jwt/v4"
	extpromhttp "github.com/thanos-io/thanos/pkg/extprom/http"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/config"
)

func signTestToken(t *testing.T, key *rsa.PrivateKey, claims *jwtauth.UserClaimsInfo) string {
	t.Helper()
	if claims.StandardClaims == nil {
		claims.StandardClaims = &jwt.StandardClaims{} // nolint
	}
	claims.ExpiresAt = time.Now().Add(time.Minute).Unix()
	token, err := jwt.NewWithClaims(jwtauth.BCSJWTSigningMethod, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func TestTenantAuthMiddlewareQueryAuth(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	oldKey, oldQueryAuth := config.G.BCS.JWTPubKeyObj, config.G.Web.QueryAuth
	config.G.BCS.JWTPubKeyObj = &key.PublicKey
	t.Cleanup(func() { config.G.BCS.JWTPubKeyObj, config.G.Web.QueryAuth = oldKey, oldQueryAuth })

	systemClaims := &jwtauth.UserClaimsInfo{SubType: "system", BKAppCode: "app", Gateway: jwtauth.GatewayBKBCS,
		StandardClaims: &jwt.StandardClaims{Issuer: jwtauth.BCSAuthPluginIssuer}} // nolint
	tests := []struct {
		name      string
		queryAuth bool
		token     string
		want      bool
	}{
		{name: "query auth disabled", queryAuth: false, token: "", want: true},
		{name: "admin token", queryAuth: true, token: "Bearer admin", want: true},
		{name: "no token", queryAuth: true, token: "", want: false},
		{name: "bk-bcs system", queryAuth: true, token: signTestToken(t, key, systemClaims), want: true},
		{
			name:      "bk-bcs user",
			queryAuth: true,
			token: signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1",
				Gateway: jwtauth.GatewayBKBCS}),
			want: true,
		},
		{
			name:      "legacy gateway",
			queryAuth: true,
			token:     signTestToken(t, key, &jwtauth.UserClaimsInfo{SubType: "user", UserName: "u1"}),
			want:      false,
		},
	}

	m, _ := NewTenantAuthMiddleware(context.Background(), extpromhttp.NewNopInstrumentationMiddleware())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config.G.Web.QueryAuth = tt.queryAuth
			called := false
			h := m.NewHandler("query", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
			req := httptest.NewRequest(http.MethodGet, "/api/v1/query?query=up", nil)
			if tt.token != "" {
				req.Header.Set("Authorization", tt.token)
			}
			h(httptest.NewRecorder(), req)
			if called != tt.want {
				t.Fatalf("handler called = %v, want %v", called, tt.want)
			}
		})
	}
}
