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
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	jwtgo "github.com/golang-jwt/jwt/v4"
	"go-micro.dev/v4/metadata"
	"go-micro.dev/v4/server"
)

type stubRequest struct {
	server.Request
	method string
}

func (r stubRequest) Method() string    { return r.method }
func (r stubRequest) Body() interface{} { return map[string]string{} }

type authRecorder struct {
	exemptCalled    bool
	userPermCalled  bool
	systemPermCalls int
	handlerUser     AuthUser
	handlerCalled   bool
}

func newTestJWTClient(t *testing.T) *jwt.JWTClient {
	t.Helper()
	cli, err := jwt.NewJWTClient(jwt.JWTOptions{
		VerifyKeyFile: "testdata/app.rsa.pub",
		SignKeyFile:   "testdata/app.rsa",
	})
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

func signClaims(t *testing.T, claims jwtgo.Claims) string {
	t.Helper()
	keyBytes, err := os.ReadFile("testdata/app.rsa")
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwtgo.ParseRSAPrivateKeyFromPEM(keyBytes)
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwtgo.NewWithClaims(jwt.BCSJWTSigningMethod, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func validStd(issuer string) *jwtgo.StandardClaims {
	return &jwtgo.StandardClaims{ExpiresAt: time.Now().Add(time.Minute).Unix(), Issuer: issuer}
}

// runChain runs AuthenticationFunc + AuthorizationFunc with whitelist containing "app"
func runChain(t *testing.T, md map[string]string, systemPerm func(context.Context, server.Request,
	AuthUser) (bool, error), userAllow bool) (*authRecorder, error) {
	t.Helper()
	rec := &authRecorder{}
	auth := NewGoMicroAuth(newTestJWTClient(t)).
		EnableSkipClient(func(_ context.Context, _ server.Request, client string) bool {
			rec.exemptCalled = true
			return client == "app"
		}).
		SetCheckUserPerm(func(_ context.Context, _ server.Request, _ AuthUser) (bool, error) {
			rec.userPermCalled = true
			return userAllow, nil
		})
	if systemPerm != nil {
		auth.SetCheckSystemPerm(func(ctx context.Context, req server.Request, user AuthUser) (bool, error) {
			rec.systemPermCalls++
			return systemPerm(ctx, req, user)
		})
	}
	handler := func(ctx context.Context, _ server.Request, _ interface{}) error {
		rec.handlerCalled = true
		rec.handlerUser, _ = GetUserFromContext(ctx)
		return nil
	}
	ctx := metadata.NewContext(context.Background(), metadata.Metadata(md))
	err := auth.AuthenticationFunc(auth.AuthorizationFunc(handler))(ctx, stubRequest{method: "Svc.Do"}, nil)
	return rec, err
}

func TestGoMicroAuthSystemCaller(t *testing.T) {
	token := signClaims(t, &jwt.UserClaimsInfo{SubType: jwt.System.String(), BKAppCode: "other",
		TenantId: "t1", Gateway: jwt.GatewayBKBCS, StandardClaims: validStd(jwt.BCSAuthPluginIssuer)})

	rec, err := runChain(t, map[string]string{AuthorizationHeaderKey: token, CustomUsernameHeaderKey: "admin",
		InnerClientHeaderKey: "inner"}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.handlerCalled || rec.exemptCalled || rec.userPermCalled {
		t.Fatalf("system caller should bypass whitelist and iam: %+v", rec)
	}
	if rec.handlerUser.GetUsername() != "other" || rec.handlerUser.IsInner() || !rec.handlerUser.IsSystem() ||
		rec.handlerUser.GetTenantId() != "t1" {
		t.Fatalf("unexpected user in context: %+v", rec.handlerUser)
	}
}

func TestGoMicroAuthSystemPermHook(t *testing.T) {
	token := signClaims(t, &jwt.UserClaimsInfo{SubType: jwt.System.String(), BKAppCode: "app",
		Gateway: jwt.GatewayBKBCS, StandardClaims: validStd(jwt.BCSAuthPluginIssuer)})
	md := map[string]string{AuthorizationHeaderKey: token}

	rec, err := runChain(t, md, func(context.Context, server.Request, AuthUser) (bool, error) {
		return true, nil
	}, false)
	if err != nil || !rec.handlerCalled || rec.systemPermCalls != 1 {
		t.Fatalf("hook allow should pass: err=%v rec=%+v", err, rec)
	}

	rec, err = runChain(t, md, func(context.Context, server.Request, AuthUser) (bool, error) {
		return false, nil
	}, false)
	if err == nil || rec.handlerCalled {
		t.Fatalf("hook deny should reject: err=%v rec=%+v", err, rec)
	}

	hookErr := errors.New("owner mismatch")
	_, err = runChain(t, md, func(context.Context, server.Request, AuthUser) (bool, error) {
		return false, hookErr
	}, false)
	if !errors.Is(err, hookErr) {
		t.Fatalf("hook error should be returned, got %v", err)
	}
}

func TestGoMicroAuthRejectInvalidToken(t *testing.T) {
	tests := []struct {
		name   string
		claims *jwt.UserClaimsInfo
	}{
		{"forged issuer", &jwt.UserClaimsInfo{SubType: jwt.System.String(), BKAppCode: "app",
			Gateway: jwt.GatewayBKBCS, StandardClaims: validStd(jwt.JWTIssuer)}},
		{"unsupported sub type", &jwt.UserClaimsInfo{SubType: "foo", UserName: "admin",
			StandardClaims: validStd(jwt.JWTIssuer)}},
		{"expired", &jwt.UserClaimsInfo{SubType: jwt.User.String(), UserName: "admin",
			StandardClaims: &jwtgo.StandardClaims{ExpiresAt: time.Now().Add(-time.Minute).Unix()}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, err := runChain(t, map[string]string{AuthorizationHeaderKey: signClaims(t, tt.claims)},
				nil, true)
			if err == nil || rec.handlerCalled {
				t.Fatalf("expect reject, err=%v rec=%+v", err, rec)
			}
		})
	}
}

func TestGoMicroBKBCSUserSkipsWhitelist(t *testing.T) {
	token := signClaims(t, &jwt.UserClaimsInfo{SubType: jwt.User.String(), UserName: "alice", BKAppCode: "app",
		Gateway: jwt.GatewayBKBCS, StandardClaims: validStd(jwt.BCSAuthPluginIssuer)})
	md := map[string]string{AuthorizationHeaderKey: token, CustomUsernameHeaderKey: "admin",
		InnerClientHeaderKey: "inner"}

	rec, err := runChain(t, md, nil, false)
	if err == nil || rec.handlerCalled || rec.exemptCalled || !rec.userPermCalled {
		t.Fatalf("bk-bcs user without perm should be rejected by iam: err=%v rec=%+v", err, rec)
	}

	rec, err = runChain(t, md, nil, true)
	if err != nil || !rec.handlerCalled || rec.handlerUser.GetUsername() != "alice" {
		t.Fatalf("bk-bcs user with perm should pass as alice: err=%v rec=%+v", err, rec)
	}
}

func TestGoMicroLegacyGatewayWhitelist(t *testing.T) {
	token := signClaims(t, &jwt.UserClaimsInfo{SubType: jwt.User.String(), BKAppCode: "app",
		StandardClaims: validStd(jwt.JWTIssuer)})

	rec, err := runChain(t, map[string]string{AuthorizationHeaderKey: token, CustomUsernameHeaderKey: "admin"},
		nil, false)
	if err != nil || !rec.handlerCalled || !rec.exemptCalled || rec.userPermCalled {
		t.Fatalf("legacy whitelisted app should pass: err=%v rec=%+v", err, rec)
	}
	if rec.handlerUser.GetUsername() != "admin" {
		t.Fatalf("legacy app should proxy username header, got %+v", rec.handlerUser)
	}
}

func TestGoMicroAuthInnerClient(t *testing.T) {
	rec, err := runChain(t, map[string]string{InnerClientHeaderKey: "inner"}, nil, false)
	if err != nil || !rec.handlerCalled || rec.exemptCalled || rec.userPermCalled {
		t.Fatalf("inner client should pass: err=%v rec=%+v", err, rec)
	}
}
