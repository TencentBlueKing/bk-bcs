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

package route

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/assert"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/config"
)

func systemUser(appCode, tenantId string) *middleauth.AuthUser {
	return &middleauth.AuthUser{SubType: "system", ClientName: appCode, TenantId: tenantId, Gateway: "bk-bcs"}
}

func bkbcsUser(username, appCode string) *middleauth.AuthUser {
	return &middleauth.AuthUser{SubType: "user", Username: username, ClientName: appCode, Gateway: "bk-bcs"}
}

func TestInitContextWithBCSJwt(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	assert.NoError(t, err)
	origin := config.G.BCS.JWTPubKeyObj
	config.G.BCS.JWTPubKeyObj = &key.PublicKey
	defer func() { config.G.BCS.JWTPubKeyObj = origin }()

	sign := func(claims jwt.MapClaims) string {
		claims["exp"] = time.Now().Add(time.Hour).Unix()
		token, signErr := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		assert.NoError(t, signErr)
		return token
	}

	tests := []struct {
		name         string
		claims       jwt.MapClaims
		headers      map[string]string
		ok           bool
		wantUsername string
		wantSystem   bool
	}{
		{name: "legacy user", claims: jwt.MapClaims{"sub_type": "user", "username": "u1"}, ok: true,
			wantUsername: "u1"},
		{name: "legacy app reads username header", claims: jwt.MapClaims{"sub_type": "user", "username": "u1",
			"bk_app_code": "app1"}, headers: map[string]string{middleauth.CustomUsernameHeaderKey: "u2"}, ok: true,
			wantUsername: "u2"},
		{name: "legacy user without username", claims: jwt.MapClaims{"sub_type": "user", "bk_app_code": "app1"},
			ok: true},
		{name: "bk-bcs user", claims: jwt.MapClaims{"sub_type": "user", "username": "u1", "gateway": "bk-bcs"},
			headers: map[string]string{middleauth.CustomUsernameHeaderKey: "u2"}, ok: true, wantUsername: "u1"},
		{name: "bk-bcs user without username", claims: jwt.MapClaims{"sub_type": "user", "gateway": "bk-bcs"}},
		{name: "system ignores username", claims: jwt.MapClaims{"sub_type": "system", "username": "u1",
			"bk_app_code": "app1", "iss": "bcs-auth-plugin", "gateway": "bk-bcs"}, ok: true, wantSystem: true},
		{name: "system tenant mismatch", claims: jwt.MapClaims{"sub_type": "system", "bk_app_code": "app1",
			"tenant_id": "t1", "iss": "bcs-auth-plugin", "gateway": "bk-bcs"},
			headers: map[string]string{HeaderTenantId: "t2"}},
		{name: "system forged issuer", claims: jwt.MapClaims{"sub_type": "system", "bk_app_code": "app1",
			"iss": "other"}},
		{name: "system without app code", claims: jwt.MapClaims{"sub_type": "system", "iss": "bcs-auth-plugin"}},
		{name: "unknown sub_type", claims: jwt.MapClaims{"sub_type": "foo", "username": "u1"}},
		{name: "empty sub_type", claims: jwt.MapClaims{"username": "u1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestGinContext()
			c.Request = httptest.NewRequest("POST", "/", nil)
			c.Request.Header.Set("Authorization", "Bearer "+sign(tt.claims))
			for k, v := range tt.headers {
				c.Request.Header.Set(k, v)
			}
			authCtx := &AuthContext{}
			assert.Equal(t, tt.ok, initContextWithBCSJwt(c, authCtx))
			if !tt.ok {
				assert.Nil(t, authCtx.BindBCS)
				return
			}
			assert.Equal(t, tt.wantUsername, authCtx.Username)
			assert.Equal(t, tt.wantSystem, authCtx.IsSystem())
		})
	}
}

func TestRequestTenantId(t *testing.T) {
	assert.Equal(t, "t2", requestTenantId("t2", &middleauth.AuthUser{SubType: "user", TenantId: "t1"}))
	assert.Equal(t, "t1", requestTenantId("", &middleauth.AuthUser{SubType: "user", TenantId: "t1"}))
	assert.Equal(t, DefaultTenantId, requestTenantId("", &middleauth.AuthUser{SubType: "user"}))
	assert.Equal(t, "t1", requestTenantId("t2", systemUser("app1", "t1")))
	assert.Equal(t, DefaultTenantId, requestTenantId("t2", systemUser("app1", "")))
}

func TestPortalSessionUser(t *testing.T) {
	bkbcs := &AuthContext{Username: "a", BindBCS: bkbcsUser("a", "")}
	system := &AuthContext{BindBCS: systemUser("app1", "")}
	legacy := &AuthContext{Username: "a", BindBCS: &middleauth.AuthUser{SubType: "user", Username: "a",
		ClientName: "app1"}}

	tests := []struct {
		name     string
		authCtx  *AuthContext
		operator string
		want     string
		wantErr  bool
	}{
		{name: "bk-bcs user ignores operator", authCtx: bkbcs, operator: "b", want: "a"},
		{name: "bk-bcs user without operator", authCtx: bkbcs, want: "a"},
		{name: "system uses operator", authCtx: system, operator: "b", want: "b"},
		{name: "system requires operator", authCtx: system, wantErr: true},
		{name: "legacy uses operator", authCtx: legacy, operator: "b", want: "b"},
		{name: "legacy requires operator", authCtx: legacy, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PortalSessionUser(tt.authCtx, tt.operator)
			assert.Equal(t, tt.wantErr, err != nil, "err: %v", err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFromBKBCSGateway(t *testing.T) {
	assert.False(t, (&AuthContext{}).FromBKBCSGateway())
	assert.False(t, (&AuthContext{BindBCS: &middleauth.AuthUser{SubType: "user", Username: "a"}}).FromBKBCSGateway())
	assert.True(t, (&AuthContext{BindBCS: bkbcsUser("a", "")}).FromBKBCSGateway())
	assert.True(t, (&AuthContext{BindBCS: systemUser("app1", "")}).FromBKBCSGateway())
	assert.False(t, (&AuthContext{BindBCS: systemUser("app1", "")}).IsBKBCSUser())
}

func readTestCred(t *testing.T, name string) {
	t.Helper()
	err := config.G.ReadCred(name, []byte(`
- credential_type: app_code
  credential: ns-app
  enabled: true
  scopes:
    - cluster_id: `+testClusterId+`
      namespace: EQ_ns-a
`))
	assert.NoError(t, err)
	t.Cleanup(func() { delete(config.G.Credentials, name) })
}

func TestPortalAuthorize(t *testing.T) {
	readTestCred(t, "test-cred-portal-authorize")
	userErr := errors.New("user check failed")

	tests := []struct {
		name          string
		user          *middleauth.AuthUser
		namespace     string
		wantErr       error
		wantAnyErr    bool
		wantUserCheck bool
	}{
		{name: "legacy app in whitelist", user: &middleauth.AuthUser{ClientName: "ns-app"}, namespace: "ns-a"},
		{name: "legacy app out of scope", user: &middleauth.AuthUser{ClientName: "ns-app"}, namespace: "kube-system",
			wantAnyErr: true},
		{name: "legacy user without app", user: &middleauth.AuthUser{SubType: "user", Username: "u1"},
			namespace: "ns-a", wantErr: errNotBKAPIGWRequest},
		{name: "system ignores whitelist", user: systemUser("other-app", ""), namespace: "kube-system"},
		{name: "bk-bcs user ignores whitelist", user: bkbcsUser("u1", "ns-app"), namespace: "ns-a",
			wantErr: userErr, wantUserCheck: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authCtx := newTestAuthContext("")
			authCtx.BindBCS = tt.user
			userChecked := false
			err := middleauth.Authorize(*tt.user, portalAuthorizeOptions(authCtx, tt.namespace, func() error {
				userChecked = true
				return userErr
			}))
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.Equal(t, tt.wantAnyErr, err != nil, "err: %v", err)
			}
			assert.Equal(t, tt.wantUserCheck, userChecked)
		})
	}
}

func TestPortalContainerNamespace(t *testing.T) {
	readTestCred(t, "test-cred-portal-namespace")

	// 旧网关应用按应用白名单校验
	legacy := newTestAuthContext("ns-app")
	assert.NoError(t, ValidatePortalContainerNamespace(newTestGinContext(), legacy, "ns-a"))
	assert.Error(t, ValidatePortalContainerNamespace(newTestGinContext(), legacy, "kube-system"))
	assert.Error(t, ValidatePortalContainerNamespace(newTestGinContext(), legacy, ""))
	assert.Error(t, ValidatePortalContainerNamespace(newTestGinContext(), newTestAuthContext("other-app"), "ns-a"))

	// bk-bcs 网关应用态不认应用白名单
	system := newTestAuthContext("other-app")
	system.Username = ""
	system.BindBCS = systemUser("other-app", "")
	assert.NoError(t, ValidatePortalContainerNamespace(newTestGinContext(), system, "kube-system"))
	assert.Error(t, ValidatePortalContainerNamespace(newTestGinContext(), system, ""))

	// 用户态不认应用白名单, 只认用户权限
	user := newTestAuthContext("ns-app")
	user.BindBCS = bkbcsUser(user.Username, "ns-app")
	assert.Error(t, ValidatePortalContainerNamespace(newTestGinContext(), user, ""))
	config.G.Base.ManagerMap[user.Username] = struct{}{}
	err := ValidatePortalContainerNamespace(newTestGinContext(), user, "kube-system")
	delete(config.G.Base.ManagerMap, user.Username)
	assert.NoError(t, err, "manager skips permission check")
}

func TestCheckUserClusterPermSkip(t *testing.T) {
	authCtx := newTestAuthContext("")

	config.G.Base.ManagerMap[authCtx.Username] = struct{}{}
	err := checkUserClusterPerm(newTestGinContext(), authCtx, "")
	delete(config.G.Base.ManagerMap, authCtx.Username)
	assert.NoError(t, err, "manager skips permission check")

	config.G.Auth.Disable = true
	err = checkUserClusterPerm(newTestGinContext(), authCtx, "ns-a")
	config.G.Auth.Disable = false
	assert.NoError(t, err, "auth disabled skips permission check")
}

func TestPortalAudit(t *testing.T) {
	tests := []struct {
		name     string
		authCtx  *AuthContext
		wantData map[string]any
		wantUser string
	}{
		{name: "system", authCtx: &AuthContext{ProjectCode: "proj1", ClusterId: testClusterId, Operator: "b",
			BindBCS: systemUser("app1", "")},
			wantData: map[string]any{"ProjectCode": "proj1", "ClusterID": testClusterId, "BKAppCode": "app1",
				"System": true}, wantUser: "b"},
		{name: "bk-bcs user", authCtx: &AuthContext{ProjectCode: "proj1", ClusterId: testClusterId, Username: "a",
			Operator: "a", BindBCS: bkbcsUser("a", "app1")},
			wantData: map[string]any{"ProjectCode": "proj1", "ClusterID": testClusterId, "BKAppCode": "app1"},
			wantUser: "a"},
		{name: "web session keeps username", authCtx: &AuthContext{ProjectCode: "proj1", ClusterId: testClusterId,
			Username: "a"},
			wantData: map[string]any{"ProjectCode": "proj1", "ClusterID": testClusterId}, wantUser: "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestGinContext()
			c.Set("auth_context", tt.authCtx)
			assert.Equal(t, tt.wantData, portalResourceData(c, getResourceID(c)))
			assert.Equal(t, tt.wantUser, auditUsername(tt.authCtx))
		})
	}
}
