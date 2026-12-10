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

// Package middleware Authorization
package middleware

import (
	"crypto/rsa"
	"fmt"
	"net/http"
	"os"

	jwtauth "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	authutils "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/utils"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	"github.com/golang-jwt/jwt/v4"
	"github.com/pkg/errors"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/component/bcs"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/component/iam"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-monitor/pkg/rest"
)

var bcsAuth = middleauth.NewHTTPAuth(middleauth.NewRSAJWTDecoder(func() *rsa.PublicKey {
	return config.G.BCS.JWTPubKeyObj
})).RequireToken()

// AuthenticationRequired API类型, 兼容多种认证模式
func AuthenticationRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restContext := rest.InitRestContext(w, r)
		r = restContext.Request

		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}

		switch {
		case initContextWithAPIGW(r, restContext):
		case initContextWithBCSJwt(r, restContext):
		case initContextWithDevEnv(r, restContext):
		default:
			_ = render.Render(w, r, rest.AbortWithUnauthorizedError(restContext, rest.ErrorUnauthorized))
			return
		}

		next.ServeHTTP(w, r)
	})
}

// ProjectAuthorization project 鉴权
func ProjectAuthorization(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restContext, err := rest.GetRestContext(r.Context())
		if err != nil {
			_ = render.Render(w, r, rest.AbortWithWithForbiddenError(restContext, err))
			return
		}
		projectID := restContext.ProjectId
		if err = checkClusterProject(restContext.ClusterId, projectID); err != nil {
			_ = render.Render(w, r, rest.AbortWithWithForbiddenError(restContext, err))
			return
		}

		// 应用态只开放给受信任的 app_code，不校验权限中心
		err = middleauth.Authorize(restContext.AuthUser(), middleauth.AuthorizeOptions{
			CheckUserPerm: func(user middleauth.AuthUser) (bool, error) {
				client, errLocal := iam.GetProjectPermClient(restContext.TenantId)
				if errLocal != nil {
					return false, errLocal
				}
				return permResult(client.CanViewProject(user.GetUsername(), projectID))
			},
		})
		if err != nil {
			renderAuthorizationError(w, r, restContext, err)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// ClusterAuthorization 集群鉴权
func ClusterAuthorization(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restContext, err := rest.GetRestContext(r.Context())
		if err != nil {
			_ = render.Render(w, r, rest.AbortWithWithForbiddenError(restContext, err))
			return
		}
		projectID := restContext.ProjectId
		clusterID := restContext.ClusterId
		if err = checkClusterProject(clusterID, projectID); err != nil {
			_ = render.Render(w, r, rest.AbortWithWithForbiddenError(restContext, err))
			return
		}

		// 应用态只开放给受信任的 app_code，不校验权限中心
		err = middleauth.Authorize(restContext.AuthUser(), middleauth.AuthorizeOptions{
			CheckUserPerm: func(user middleauth.AuthUser) (bool, error) {
				client, errLocal := iam.GetClusterPermClient(restContext.TenantId)
				if errLocal != nil {
					return false, errLocal
				}
				return permResult(client.CanViewCluster(user.GetUsername(), projectID, clusterID))
			},
		})
		if err != nil {
			renderAuthorizationError(w, r, restContext, err)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// checkClusterProject 独立集群必须属于当前项目
func checkClusterProject(clusterID, projectID string) error {
	cls, err := bcs.GetCluster(clusterID)
	if err != nil {
		return err
	}
	if !cls.IsShared && cls.ProjectID != projectID {
		return fmt.Errorf("cluster is invalid")
	}
	return nil
}

// permResult 权限中心无权限时返回需要申请的权限
func permResult(allow bool, url string, resources []authutils.ResourceAction, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	if !allow {
		return false, &authutils.PermDeniedError{Perms: authutils.PermData{ApplyURL: url, ActionList: resources}}
	}
	return true, nil
}

func renderAuthorizationError(w http.ResponseWriter, r *http.Request, c *rest.Context, err error) {
	var permErr *authutils.PermDeniedError
	if errors.As(err, &permErr) {
		if perms := setResourceActions(permErr.Perms.ActionList, permErr.Perms.ApplyURL); perms != nil {
			_ = render.Render(w, r, rest.AbortWithForbiddenWithPerms(c, perms))
			return
		}
	}
	_ = render.Render(w, r, rest.AbortWithWithForbiddenError(c, err))
}

// setResourceActions 设置需要申请的权限
func setResourceActions(resources []authutils.ResourceAction, url string) *rest.Perms {
	if len(resources) == 0 {
		return nil
	}
	actionList := make([]rest.ResourceAction, len(resources))
	for i, r := range resources {
		actionList[i] = rest.ResourceAction{
			Resource: r.Resource,
			Type:     r.Type,
			Action:   r.Action,
		}
	}
	perms := &rest.Perms{
		ActionList: actionList,
		ApplyURL:   url,
	}
	return perms
}

// initContextWithDevEnv Dev环境, 可以设置环境变量
func initContextWithDevEnv(r *http.Request, c *rest.Context) bool {
	if config.G.Base.RunEnv != config.DevEnv {
		return false
	}

	// 本地用户认证
	username := os.Getenv("BCS_MONITOR_USERNAME")
	if username != "" {
		c.BindEnv = &rest.EnvToken{Username: username}
		c.Username = username
	}

	// AppCode 认证
	appCode := r.Header.Get("X-BKAPI-JWT-APPCODE")
	if appCode != "" {
		c.BindAPIGW = &rest.APIGWToken{
			App: &rest.APIGWApp{AppCode: appCode, Verified: true},
		}
	}

	if username != "" || appCode != "" {
		return true
	}

	return false
}

// BKAPIGWJWTDecode 蓝鲸APIGW JWT 解析
func BKAPIGWJWTDecode(jwtToken string) (*rest.APIGWToken, error) {
	if config.G.BKAPIGW.JWTPubKeyObj == nil {
		return nil, errors.New("jwt public key not set")
	}

	token, err := jwt.ParseWithClaims(jwtToken, &rest.APIGWToken{}, func(token *jwt.Token) (interface{}, error) {
		return config.G.BKAPIGW.JWTPubKeyObj, nil
	})
	if err != nil {
		return nil, err
	}

	if !token.Valid {
		return nil, errors.New("jwt token not valid")
	}

	claims, ok := token.Claims.(*rest.APIGWToken)
	if !ok {
		return nil, errors.New("jwt token not BKAPIGW issuer")

	}
	return claims, nil
}

// initContextWithBCSJwt BCS 网关 JWT 认证
func initContextWithBCSJwt(r *http.Request, c *rest.Context) bool {
	user, err := bcsAuth.Authenticate(r)
	if err != nil {
		return false
	}

	c.BindBCS = &user
	c.TenantId = user.TenantId
	c.Username = user.GetUsername()
	return true
}

// IsBKBCSGatewayRequest 请求是否携带 bk-bcs 网关签发的有效 jwt
func IsBKBCSGatewayRequest(r *http.Request) bool {
	user, err := bcsAuth.Authenticate(r)
	if err != nil || !user.FromBKBCSGateway() {
		return false
	}
	// bk-bcs 网关只签发用户态和应用态 jwt
	return user.SubType == jwtauth.User.String() || user.IsSystem()
}

func initContextWithAPIGW(r *http.Request, c *rest.Context) bool {
	// get jwt info from headers
	tokenString := r.Header.Get("X-Bkapi-Jwt")
	if tokenString == "" {
		return false
	}

	token, err := BKAPIGWJWTDecode(tokenString)
	if err != nil {
		return false
	}

	c.BindAPIGW = token

	return true
}

// GetProjectIdOrCode :
func GetProjectIdOrCode(r *http.Request) string {
	if chi.URLParam(r, "projectId") != "" {
		return chi.URLParam(r, "projectId")
	}
	return ""
}

// GetProjectCode 获取 projectCode 参数
func GetProjectCode(r *http.Request) string {
	if chi.URLParam(r, "projectCode") != "" {
		return chi.URLParam(r, "projectCode")
	}
	return ""
}

// GetClusterId :
func GetClusterId(r *http.Request) string {
	if chi.URLParam(r, "clusterId") != "" {
		return chi.URLParam(r, "clusterId")
	}
	return ""
}

// GetSessionId :
func GetSessionId(r *http.Request) string {
	if chi.URLParam(r, "sessionId") != "" {
		return chi.URLParam(r, "sessionId")
	}
	return ""
}

// ServiceEnable 服务是否可用，如果不可用则直接返回空数据
func ServiceEnable(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if config.G.Base.ServiceEnable {
			next.ServeHTTP(w, r)
			return
		}
		w.Write([]byte(`{"code": 0, "data": {}, "message": "service is not available"}`))
		w.WriteHeader(http.StatusOK)
	})
}
