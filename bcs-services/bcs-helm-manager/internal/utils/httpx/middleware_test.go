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
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	authutils "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/utils"
	jwtgo "github.com/golang-jwt/jwt/v4"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/auth"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/utils/contextx"
)

func newTestSigner(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if _, err = auth.NewJWTClient(auth.JWTClientConfig{
		PublicKey: string(pubPEM), PrivateKey: string(privPEM)}); err != nil {
		t.Fatal(err)
	}
	return key
}

func signToken(t *testing.T, key *rsa.PrivateKey, claims *jwt.UserClaimsInfo) string {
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

func setHTTPTestOptions(t *testing.T) {
	t.Helper()
	old := options.GlobalOptions
	options.GlobalOptions = &options.HelmManagerOptions{
		Tenant: options.TenantModeMulti,
		JWT:    options.JWTConfig{Enable: true},
		Credentials: []options.Credential{
			{Name: "wl-app", Enable: true, Scopes: options.CredentialScope{ProjectCode: ".*"}},
		},
	}
	t.Cleanup(func() { options.GlobalOptions = old })
}

func TestAuthenticationMiddleware(t *testing.T) {
	key := newTestSigner(t)
	issuer := func(iss string) *jwtgo.StandardClaims { return &jwtgo.StandardClaims{Issuer: iss} } // nolint

	tests := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		check      func(t *testing.T, u middleauth.AuthUser, tenant string)
	}{
		{
			name:    "no token keeps X-Bcs-Client as client name",
			headers: map[string]string{middleauth.InnerClientHeaderKey: "app", middleauth.CustomUsernameHeaderKey: "alice"},
			check: func(t *testing.T, u middleauth.AuthUser, _ string) {
				if u.ClientName != "app" || u.Username != "alice" || u.IsInner() {
					t.Fatalf("unexpected user %+v", u)
				}
			},
		},
		{
			name: "legacy user token keeps username header override",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey:  signToken(t, key, &jwt.UserClaimsInfo{SubType: "user", UserName: "u1"}),
				middleauth.InnerClientHeaderKey:    "wl-app",
				middleauth.CustomUsernameHeaderKey: "bob",
			},
			check: func(t *testing.T, u middleauth.AuthUser, _ string) {
				if u.ClientName != "wl-app" || u.Username != "bob" {
					t.Fatalf("unexpected user %+v", u)
				}
			},
		},
		{
			name: "bk-bcs gateway user ignores client and username headers",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signToken(t, key, &jwt.UserClaimsInfo{
					SubType: "user", UserName: "carol", BKAppCode: "gw-app", Gateway: jwt.GatewayBKBCS}),
				middleauth.InnerClientHeaderKey:    "wl-app",
				middleauth.CustomUsernameHeaderKey: "bob",
			},
			check: func(t *testing.T, u middleauth.AuthUser, _ string) {
				if u.Username != "carol" || u.ClientName != "gw-app" || !u.FromBKBCSGateway() || u.IsSystem() {
					t.Fatalf("unexpected user %+v", u)
				}
			},
		},
		{
			name: "system token resolves app and tenant",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signToken(t, key, &jwt.UserClaimsInfo{
					SubType: "system", BKAppCode: "sys-app", TenantId: "t1", Gateway: jwt.GatewayBKBCS,
					StandardClaims: issuer(jwt.BCSAuthPluginIssuer)}),
				middleauth.CustomUsernameHeaderKey: "bob",
			},
			check: func(t *testing.T, u middleauth.AuthUser, tenant string) {
				if !u.IsSystem() || u.ClientName != "sys-app" || u.Username != "" || tenant != "t1" {
					t.Fatalf("unexpected user %+v tenant %q", u, tenant)
				}
			},
		},
		{
			name: "system token with wrong issuer",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signToken(t, key, &jwt.UserClaimsInfo{
					SubType: "system", BKAppCode: "sys-app", StandardClaims: issuer("other")}),
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "system token with mismatched tenant header",
			headers: map[string]string{
				middleauth.AuthorizationHeaderKey: signToken(t, key, &jwt.UserClaimsInfo{
					SubType: "system", BKAppCode: "sys-app", TenantId: "t1",
					StandardClaims: issuer(jwt.BCSAuthPluginIssuer)}),
				contextx.TenantIDHeaderKey: "t2",
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "malformed token",
			headers:    map[string]string{middleauth.AuthorizationHeaderKey: "Bearer bad"},
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				got    middleauth.AuthUser
				tenant string
				called bool
			)
			h := AuthenticationMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				called = true
				got, _ = middleauth.GetUserFromContext(r.Context())
				tenant, _ = r.Context().Value(contextx.TenantIDContextKey).(string)
			}))
			req := httptest.NewRequest(http.MethodGet, "/helmmanager/v1/projects/p1/releases", nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if tt.wantStatus != 0 {
				if called || rec.Code != tt.wantStatus {
					t.Fatalf("called=%v code=%d, want code %d", called, rec.Code, tt.wantStatus)
				}
				return
			}
			if !called {
				t.Fatalf("handler not called, code=%d body=%s", rec.Code, rec.Body.String())
			}
			tt.check(t, got, tenant)
		})
	}
}

func TestAuthorizationMiddleware(t *testing.T) {
	tests := []struct {
		name       string
		user       middleauth.AuthUser
		iamAllow   bool
		wantCalled bool
		wantIAM    bool
	}{
		{name: "system app skips iam",
			user:       middleauth.AuthUser{SubType: "system", Gateway: jwt.GatewayBKBCS, ClientName: "sys-app"},
			wantCalled: true},
		{name: "legacy whitelist client skips iam", user: middleauth.AuthUser{ClientName: "wl-app"}, wantCalled: true},
		{name: "bk-bcs gateway user ignores whitelist",
			user:    middleauth.AuthUser{SubType: "user", Gateway: jwt.GatewayBKBCS, ClientName: "wl-app", Username: "u"},
			wantIAM: true},
		{name: "bk-bcs gateway user allowed by iam",
			user:     middleauth.AuthUser{SubType: "user", Gateway: jwt.GatewayBKBCS, ClientName: "wl-app", Username: "u"},
			iamAllow: true, wantCalled: true, wantIAM: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setHTTPTestOptions(t)
			iamCalled := false
			old := callIAM
			callIAM = func(string, string, options.CredentialScope, string) (bool, string,
				[]authutils.ResourceAction, error) {
				iamCalled = true
				return tt.iamAllow, "", nil, nil
			}
			t.Cleanup(func() { callIAM = old })

			called := false
			h := AuthorizationMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
			ctx := context.WithValue(context.Background(), middleauth.AuthUserKey, tt.user)
			ctx = context.WithValue(ctx, contextx.ProjectCodeContextKey, "p1")
			req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
			h.ServeHTTP(httptest.NewRecorder(), req)

			if called != tt.wantCalled || iamCalled != tt.wantIAM {
				t.Fatalf("called=%v iam=%v, want called=%v iam=%v", called, iamCalled, tt.wantCalled, tt.wantIAM)
			}
		})
	}
}

func TestUserResourceTenantMiddleware(t *testing.T) {
	appUser := middleauth.AuthUser{
		SubType: "system", Gateway: jwt.GatewayBKBCS, ClientName: "wl-app", TenantId: "t1",
	}
	tests := []struct {
		name        string
		user        middleauth.AuthUser
		header      string
		projectCode string
		wantCalled  bool
		wantLookup  bool
	}{
		{name: "tenant match", user: middleauth.AuthUser{Username: "u", TenantId: "t1"},
			projectCode: "p-t1", wantCalled: true, wantLookup: true},
		{name: "tenant mismatch", user: middleauth.AuthUser{Username: "u", TenantId: "t1"},
			projectCode: "p-t2", wantLookup: true},
		{name: "header tenant wins", user: middleauth.AuthUser{Username: "u", TenantId: "t1"}, header: "t2",
			projectCode: "p-t2", wantCalled: true, wantLookup: true},
		{name: "no project code skips check", user: middleauth.AuthUser{Username: "u", TenantId: "t1"},
			wantCalled: true},
		{name: "legacy whitelist client skips check", user: middleauth.AuthUser{ClientName: "wl-app", TenantId: "t1"},
			projectCode: "p-t2", wantCalled: true},
		{name: "bk-bcs gateway ignores whitelist", user: appUser, projectCode: "p-t2", wantLookup: true},
		{name: "inner client skips check", user: middleauth.AuthUser{InnerClient: "bcs-api"},
			projectCode: "p-t2", wantCalled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setHTTPTestOptions(t)
			lookups := 0
			old := projectTenantID
			projectTenantID = func(_ context.Context, code string) (string, error) {
				lookups++
				return map[string]string{"p-t1": "t1", "p-t2": "t2"}[code], nil
			}
			t.Cleanup(func() { projectTenantID = old })

			called := false
			h := CheckUserResourceTenantMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				called = true
			}))
			ctx := context.WithValue(context.Background(), middleauth.AuthUserKey, tt.user)
			if tt.projectCode != "" {
				ctx = context.WithValue(ctx, contextx.ProjectCodeContextKey, tt.projectCode)
			}
			req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
			if tt.header != "" {
				req.Header.Set(contextx.TenantIDHeaderKey, tt.header)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)

			if called != tt.wantCalled || (lookups > 0) != tt.wantLookup {
				t.Fatalf("called=%v lookups=%d, want called=%v lookup=%v", called, lookups, tt.wantCalled, tt.wantLookup)
			}
		})
	}
}
