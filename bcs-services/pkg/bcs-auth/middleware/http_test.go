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
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	jwtgo "github.com/golang-jwt/jwt/v4"
)

func testPublicKey(t *testing.T) *rsa.PublicKey {
	t.Helper()
	keyBytes, err := os.ReadFile("testdata/app.rsa.pub")
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwtgo.ParseRSAPublicKeyFromPEM(keyBytes)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newTestHTTPAuth(t *testing.T) *HTTPAuth {
	t.Helper()
	key := testPublicKey(t)
	return NewHTTPAuth(NewRSAJWTDecoder(func() *rsa.PublicKey { return key }))
}

func newTestRequest(headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

func TestHTTPAuthAuthenticate(t *testing.T) {
	hsToken, err := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, &jwt.UserClaimsInfo{
		SubType: "user", UserName: "u1", StandardClaims: validStd("")}).SignedString([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	expired := validStd("")
	expired.ExpiresAt = time.Now().Add(-time.Minute).Unix()

	tests := []struct {
		name         string
		clientHeader bool
		requireToken bool
		headers      map[string]string
		want         AuthUser
		wantErr      error
		wantAnyErr   bool
	}{
		{
			name:    "client header ignored by default",
			headers: map[string]string{InnerClientHeaderKey: "app", CustomUsernameHeaderKey: "alice"},
		},
		{
			name:         "client header as legacy client name",
			clientHeader: true,
			headers:      map[string]string{InnerClientHeaderKey: "app", CustomUsernameHeaderKey: "alice"},
			want:         AuthUser{ClientName: "app", Username: "alice"},
		},
		{
			name:         "token required",
			requireToken: true,
			headers:      map[string]string{InnerClientHeaderKey: "app"},
			wantErr:      ErrTokenNotFound,
		},
		{
			name:    "not bearer token",
			headers: map[string]string{AuthorizationHeaderKey: "admin"},
			wantErr: ErrInvalidToken,
		},
		{
			name: "expired token",
			headers: map[string]string{AuthorizationHeaderKey: signClaims(t, &jwt.UserClaimsInfo{
				SubType: "user", UserName: "u1", StandardClaims: expired})},
			wantAnyErr: true,
		},
		{
			name:       "hmac token rejected",
			headers:    map[string]string{AuthorizationHeaderKey: "Bearer " + hsToken},
			wantAnyErr: true,
		},
		{
			name: "legacy app reads username header",
			headers: map[string]string{
				AuthorizationHeaderKey: signClaims(t, &jwt.UserClaimsInfo{
					SubType: "user", UserName: "u1", BKAppCode: "app", StandardClaims: validStd("")}),
				CustomUsernameHeaderKey: "alice",
			},
			want: AuthUser{SubType: "user", ClientName: "app", Username: "alice"},
		},
		{
			name:         "bk-bcs system ignores headers",
			clientHeader: true,
			headers: map[string]string{
				AuthorizationHeaderKey: signClaims(t, &jwt.UserClaimsInfo{SubType: "system", BKAppCode: "app",
					Gateway: jwt.GatewayBKBCS, StandardClaims: validStd(jwt.BCSAuthPluginIssuer)}),
				InnerClientHeaderKey:    "other",
				CustomUsernameHeaderKey: "alice",
			},
			want: AuthUser{SubType: "system", Gateway: jwt.GatewayBKBCS, ClientName: "app"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth := newTestHTTPAuth(t)
			if tt.clientHeader {
				auth.EnableClientHeader()
			}
			if tt.requireToken {
				auth.RequireToken()
			}
			got, err := auth.Authenticate(newTestRequest(tt.headers))
			if tt.wantAnyErr || tt.wantErr != nil {
				if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("user = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRSAJWTDecoderKeyNotSet(t *testing.T) {
	decode := NewRSAJWTDecoder(func() *rsa.PublicKey { return nil })
	if _, err := decode("token"); !errors.Is(err, ErrJWTPublicKeyNotSet) {
		t.Fatalf("err = %v, want %v", err, ErrJWTPublicKeyNotSet)
	}
}

func TestHTTPAuthMiddleware(t *testing.T) {
	userToken := signClaims(t, &jwt.UserClaimsInfo{SubType: "user", UserName: "u1", StandardClaims: validStd("")})
	tests := []struct {
		name          string
		headers       map[string]string
		skip          bool
		userAllow     bool
		wantStatus    int
		wantUserCheck bool
	}{
		{
			name: "system skips user perm",
			headers: map[string]string{AuthorizationHeaderKey: signClaims(t, &jwt.UserClaimsInfo{
				SubType: "system", BKAppCode: "sys", Gateway: jwt.GatewayBKBCS,
				StandardClaims: validStd(jwt.BCSAuthPluginIssuer)})},
			wantStatus: http.StatusOK,
		},
		{
			name:       "legacy whitelist client skips user perm",
			headers:    map[string]string{InnerClientHeaderKey: "app"},
			wantStatus: http.StatusOK,
		},
		{
			name: "bk-bcs user ignores whitelist",
			headers: map[string]string{AuthorizationHeaderKey: signClaims(t, &jwt.UserClaimsInfo{
				SubType: "user", UserName: "u1", BKAppCode: "app", Gateway: jwt.GatewayBKBCS,
				StandardClaims: validStd("")})},
			wantStatus:    http.StatusTeapot,
			wantUserCheck: true,
		},
		{
			name:          "user allowed",
			headers:       map[string]string{AuthorizationHeaderKey: userToken},
			userAllow:     true,
			wantStatus:    http.StatusOK,
			wantUserCheck: true,
		},
		{
			name:       "skip handler",
			headers:    map[string]string{AuthorizationHeaderKey: userToken},
			skip:       true,
			wantStatus: http.StatusOK,
		},
		{
			name:       "authentication failed",
			headers:    map[string]string{AuthorizationHeaderKey: "Bearer bad"},
			wantStatus: http.StatusUnauthorized,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userChecked := false
			auth := newTestHTTPAuth(t).EnableClientHeader().
				EnableSkipHandler(func(*http.Request) bool { return tt.skip }).
				EnableSkipClient(func(_ *http.Request, client string) bool { return client == "app" }).
				SetCheckUserPerm(func(_ *http.Request, _ AuthUser) (bool, error) {
					userChecked = true
					return tt.userAllow, nil
				}).
				SetAuthorizationErrorHandler(func(w http.ResponseWriter, _ *http.Request, err error) {
					if !errors.Is(err, ErrUserNotAuthorized) {
						t.Errorf("authorization err = %v, want %v", err, ErrUserNotAuthorized)
					}
					w.WriteHeader(http.StatusTeapot)
				})
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := GetUserFromContext(r.Context()); err != nil {
					t.Error(err)
				}
			})
			rec := httptest.NewRecorder()
			auth.AuthenticationMiddleware(auth.AuthorizationMiddleware(next)).ServeHTTP(rec, newTestRequest(tt.headers))
			if rec.Code != tt.wantStatus || userChecked != tt.wantUserCheck {
				t.Fatalf("status = %d, user checked = %v, want %d, %v", rec.Code, userChecked, tt.wantStatus,
					tt.wantUserCheck)
			}
		})
	}
}

func TestAuthorize(t *testing.T) {
	hookErr := errors.New("hook failed")
	deny := func(AuthUser) (bool, error) { return false, nil }
	tests := []struct {
		name    string
		user    AuthUser
		opts    AuthorizeOptions
		wantErr error
	}{
		{name: "inner client", user: AuthUser{InnerClient: "bcs-api"}},
		{name: "system without check", user: AuthUser{SubType: "system", ClientName: "app"}},
		{name: "system denied", user: AuthUser{SubType: "system", ClientName: "app"},
			opts: AuthorizeOptions{CheckSystemPerm: deny}, wantErr: ErrAppNotAuthorized},
		{name: "user check not set", user: AuthUser{Username: "u1"}, wantErr: ErrCheckUserPermNotSet},
		{name: "empty user", opts: AuthorizeOptions{CheckUserPerm: deny}, wantErr: ErrEmptyAuthUser},
		{name: "user denied", user: AuthUser{Username: "u1"}, opts: AuthorizeOptions{CheckUserPerm: deny},
			wantErr: ErrUserNotAuthorized},
		{name: "hook error", user: AuthUser{Username: "u1"},
			opts:    AuthorizeOptions{CheckUserPerm: func(AuthUser) (bool, error) { return false, hookErr }},
			wantErr: hookErr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := Authorize(tt.user, tt.opts); !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
