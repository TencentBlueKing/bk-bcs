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
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	bcsJwt "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	jwtGo "github.com/golang-jwt/jwt/v4"
	"go-micro.dev/v4/metadata"
	"go-micro.dev/v4/server"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/ctxkey"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/common/errcode"
	conf "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/config"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/errorx"
)

func newTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	old := conf.G.Auth.JWTPubKeyObj
	conf.G.Auth.JWTPubKeyObj = &key.PublicKey
	t.Cleanup(func() { conf.G.Auth.JWTPubKeyObj = old })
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

func errCode(err error) int {
	var e *errorx.BaseError
	if errors.As(err, &e) {
		return e.Code()
	}
	return -1
}

func TestParseUsername(t *testing.T) {
	key := newTestKey(t)
	issuer := func(iss string) *jwtGo.StandardClaims { return &jwtGo.StandardClaims{Issuer: iss} } // nolint

	tests := []struct {
		name     string
		claims   *bcsJwt.UserClaimsInfo
		headers  map[string]string
		want     string
		wantCode int
	}{
		{
			name:   "legacy user keeps jwt username",
			claims: &bcsJwt.UserClaimsInfo{SubType: "user", UserName: "u1", BKAppCode: "app"},
			want:   "u1",
		},
		{
			name:   "legacy user without username falls back to client id",
			claims: &bcsJwt.UserClaimsInfo{SubType: "user", ClientID: "c1"},
			want:   "c1",
		},
		{
			name:    "legacy client reads X-Bcs-Username",
			claims:  &bcsJwt.UserClaimsInfo{SubType: "client", ClientID: "c1"},
			headers: map[string]string{ctxkey.CustomUsernameHeaderKey: "alice"},
			want:    "alice",
		},
		{
			name:     "legacy client without X-Bcs-Username",
			claims:   &bcsJwt.UserClaimsInfo{SubType: "client", ClientID: "c1"},
			wantCode: errcode.Unauth,
		},
		{
			name: "bk-bcs user ignores X-Bcs-Username",
			claims: &bcsJwt.UserClaimsInfo{SubType: "user", UserName: "u1", BKAppCode: "app",
				Gateway: bcsJwt.GatewayBKBCS},
			headers: map[string]string{ctxkey.CustomUsernameHeaderKey: "admin"},
			want:    "u1",
		},
		{
			name:     "bk-bcs user without username",
			claims:   &bcsJwt.UserClaimsInfo{SubType: "user", BKAppCode: "app", Gateway: bcsJwt.GatewayBKBCS},
			wantCode: errcode.Unauth,
		},
		{
			name: "system uses bk_app_code",
			claims: &bcsJwt.UserClaimsInfo{SubType: "system", BKAppCode: "app", Gateway: bcsJwt.GatewayBKBCS,
				StandardClaims: issuer(bcsJwt.BCSAuthPluginIssuer)},
			headers: map[string]string{ctxkey.CustomUsernameHeaderKey: "admin"},
			want:    "app",
		},
		{
			name: "system with forged issuer",
			claims: &bcsJwt.UserClaimsInfo{SubType: "system", BKAppCode: "app",
				StandardClaims: issuer("evil")},
			wantCode: errcode.Unauth,
		},
		{
			name:     "unknown sub_type",
			claims:   &bcsJwt.UserClaimsInfo{SubType: "foo", UserName: "u1"},
			wantCode: errcode.Unauth,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			md := metadata.Metadata{ctxkey.AuthorizationHeaderKey: signTestToken(t, key, tt.claims)}
			for k, v := range tt.headers {
				md[k] = v
			}
			got, _, err := parseUsername(md)
			if tt.wantCode != 0 {
				if errCode(err) != tt.wantCode {
					t.Fatalf("err = %v, want code %d", err, tt.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			if got != tt.want {
				t.Fatalf("username = %q, want %q", got, tt.want)
			}
		})
	}
}

type stubRequest struct {
	server.Request
	method   string
	endpoint string
}

func (r stubRequest) Method() string   { return r.method }
func (r stubRequest) Endpoint() string { return r.endpoint }

func TestContextInjectMarksSystemCaller(t *testing.T) {
	key := newTestKey(t)
	issuer := &jwtGo.StandardClaims{Issuer: bcsJwt.BCSAuthPluginIssuer} // nolint
	tests := []struct {
		name   string
		claims *bcsJwt.UserClaimsInfo
		want   bool
	}{
		{name: "system", claims: &bcsJwt.UserClaimsInfo{SubType: "system", BKAppCode: "app",
			Gateway: bcsJwt.GatewayBKBCS, StandardClaims: issuer}, want: true},
		{name: "bk-bcs user", claims: &bcsJwt.UserClaimsInfo{SubType: "user", UserName: "u1",
			Gateway: bcsJwt.GatewayBKBCS}},
		{name: "legacy user", claims: &bcsJwt.UserClaimsInfo{SubType: "user", UserName: "u1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := metadata.NewContext(context.Background(), metadata.Metadata{
				ctxkey.AuthorizationHeaderKey: signTestToken(t, key, tt.claims)})
			var got bool
			fn := NewContextInjectWrapper()(func(ctx context.Context, _ server.Request, _ interface{}) error {
				got = ctxkey.IsSystemCaller(ctx)
				return nil
			})
			if err := fn(ctx, stubRequest{endpoint: "Basic.Echo"}, nil); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			if got != tt.want {
				t.Fatalf("IsSystemCaller = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFromBKBCSGateway(t *testing.T) {
	key := newTestKey(t)
	tests := []struct {
		name string
		md   metadata.Metadata
		want bool
	}{
		{name: "no authorization", md: metadata.Metadata{}, want: false},
		{name: "invalid token", md: metadata.Metadata{ctxkey.AuthorizationHeaderKey: "Bearer bad"}, want: false},
		{
			name: "legacy token",
			md: metadata.Metadata{ctxkey.AuthorizationHeaderKey: signTestToken(t, key,
				&bcsJwt.UserClaimsInfo{SubType: "user", UserName: "u1"})},
			want: false,
		},
		{
			name: "bk-bcs user token",
			md: metadata.Metadata{ctxkey.AuthorizationHeaderKey: signTestToken(t, key,
				&bcsJwt.UserClaimsInfo{SubType: "user", UserName: "u1", Gateway: bcsJwt.GatewayBKBCS})},
			want: true,
		},
		{
			name: "system token",
			md: metadata.Metadata{ctxkey.AuthorizationHeaderKey: signTestToken(t, key,
				&bcsJwt.UserClaimsInfo{SubType: "system", BKAppCode: "app"})},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fromBKBCSGateway(tt.md); got != tt.want {
				t.Fatalf("fromBKBCSGateway() = %v, want %v", got, tt.want)
			}
		})
	}
}
