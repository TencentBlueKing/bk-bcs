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

// Package httpx xxx
package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/project"
	authutils "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/utils"
	"github.com/gorilla/mux"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/auth"
	projectClient "github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/component/project"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/i18n"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/utils/contextx"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/utils/stringx"
)

// LoggingMiddleware log http request
func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), contextx.LangContectKey, i18n.GetLangFromReqCookies(r))
		r = r.WithContext(ctx)
		blog.Infof("request_id %s, method %s, url %s", getRequestID(r), r.Method, r.URL.String())
		next.ServeHTTP(w, r)
	})
}

// http 链路的 X-Bcs-Client 作为白名单 client 名称，而非内部调用方
var httpAuth = middleauth.NewHTTPAuth(func(token string) (*jwt.UserClaimsInfo, error) {
	return auth.GetJWTClient().JWTDecode(token)
}).
	EnableClientHeader().
	EnableSkipHandler(func(*http.Request) bool { return !options.GlobalOptions.JWT.Enable }).
	EnableSkipClient(func(r *http.Request, client string) bool { return skipClient(client, credentialScope(r)) }).
	SetCheckUserPerm(checkUserPerm).
	SetAuthenticationErrorHandler(ResponseAuthError).
	SetAuthorizationErrorHandler(responseAuthorizationError)

// AuthenticationMiddleware authentication
func AuthenticationMiddleware(next http.Handler) http.Handler {
	return httpAuth.AuthenticationMiddleware(tenantIDMiddleware(next))
}

// tenantIDMiddleware 租户优先取请求头，其次 JWT，供后续 IAM 按租户选客户端
func tenantIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get(contextx.TenantIDHeaderKey)
		if tenantID == "" {
			authUser, _ := middleauth.GetUserFromContext(r.Context())
			tenantID = authUser.TenantId
		}
		if tenantID == "" {
			tenantID = contextx.DefaultTenantId
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextx.TenantIDContextKey, tenantID)))
	})
}

// ParseProjectIDMiddleware parse projectID
func ParseProjectIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)
		projectCode := vars["projectCode"]
		if len(projectCode) == 0 {
			blog.Warn("ParseProjectID error: projectCode is empty")
			next.ServeHTTP(w, r)
			return
		}

		pj, err := projectClient.GetProjectByCode(r.Context(), projectCode)
		if err != nil {
			msg := fmt.Errorf("ParseProjectID get projectID error, projectCode: %s, err: %s", projectCode, err.Error())
			ResponseSystemError(w, r, msg)
			return
		}

		ctx := context.WithValue(r.Context(), contextx.ProjectCodeContextKey, pj.ProjectCode)
		if options.GlobalOptions.IsMultiTenantEnabled() {
			ctx = context.WithValue(ctx, contextx.TenantProjectCodeContextKey,
				strings.SplitN(pj.ProjectCode, "-", 2)[1])
		}
		ctx = context.WithValue(ctx, contextx.ProjectIDContextKey, pj.ProjectID)
		r = r.WithContext(ctx)
		next.ServeHTTP(w, r)
	})
}

// AuthorizationMiddleware authorization, 应用态由租户校验约束资源范围，不调用权限中心
func AuthorizationMiddleware(next http.Handler) http.Handler {
	return httpAuth.AuthorizationMiddleware(next)
}

func credentialScope(r *http.Request) options.CredentialScope {
	return options.CredentialScope{
		ProjectID:   contextx.GetProjectIDFromCtx(r.Context()),
		ProjectCode: contextx.GetProjectCodeFromCtx(r.Context()),
	}
}

// checkUserPerm 校验项目查看权限
func checkUserPerm(r *http.Request, user middleauth.AuthUser) (bool, error) {
	allow, url, resources, err := callIAM(user.GetUsername(), project.CanViewProjectOperation, credentialScope(r),
		auth.TenantIDFromCtx(r.Context()))
	if err != nil {
		return false, err
	}
	if !allow {
		return false, &authutils.PermDeniedError{Perms: authutils.PermData{ApplyURL: url, ActionList: resources}}
	}
	return true, nil
}

func responseAuthorizationError(w http.ResponseWriter, r *http.Request, err error) {
	var permErr *authutils.PermDeniedError
	if errors.As(err, &permErr) {
		ResponsePermissionError(w, r, permErr)
		return
	}
	ResponseAuthError(w, r, err)
}

// getRequestID 获取 request id
func getRequestID(req *http.Request) string {
	// 当request id不存在或者为空时，生成id
	requestID := req.Header.Get(contextx.RequestIDHeaderKey)
	if requestID == "" {
		return stringx.GenUUID()
	}

	return requestID
}

// SkipClient skip client
func skipClient(client string, resourceID options.CredentialScope) bool {
	creds := options.GlobalOptions.Credentials
	for _, v := range creds {
		if !v.Enable {
			continue
		}
		if v.Name != client {
			continue
		}
		if match, _ := regexp.MatchString(v.Scopes.ProjectCode, resourceID.ProjectCode); match &&
			len(v.Scopes.ProjectCode) != 0 {
			return true
		}
	}
	return false
}

var (
	callIAM         = auth.CallIAM
	projectTenantID = auth.GetProjectTenantId
)

// CheckUserResourceTenantMiddleware check user resource tenant
func CheckUserResourceTenantMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !options.GlobalOptions.IsMultiTenantEnabled() {
			next.ServeHTTP(w, r)
			return
		}

		authUser, err := middleauth.GetUserFromContext(r.Context())
		if err != nil {
			ResponseAuthError(w, r, err)
			return
		}

		if authUser.IsInner() {
			next.ServeHTTP(w, r)
			return
		}

		projectCode := contextx.GetProjectCodeFromCtx(r.Context())

		// client 白名单，bk-bcs 网关请求不走白名单
		if !authUser.FromBKBCSGateway() && skipClient(authUser.ClientName, options.CredentialScope{
			ProjectID:   contextx.GetProjectIDFromCtx(r.Context()),
			ProjectCode: projectCode,
		}) {
			next.ServeHTTP(w, r)
			return
		}

		// 非项目维度资源无法确定资源租户
		if projectCode == "" {
			next.ServeHTTP(w, r)
			return
		}

		// get tenant id
		tenantId := r.Header.Get(contextx.TenantIDHeaderKey)
		if tenantId == "" {
			tenantId = authUser.GetTenantId()
		}

		resourceTenantId, err := projectTenantID(r.Context(), projectCode)
		if err != nil {
			msg := fmt.Errorf("CheckUserResourceTenantAttrFunc GetResourceTenantId failed, err: %s", err.Error())
			ResponseSystemError(w, r, msg)
			return
		}

		if tenantId != resourceTenantId {
			msg := fmt.Errorf("user[%s] tenant[%s] not match resource tenant[%s]",
				authUser.GetUsername(), tenantId, resourceTenantId)
			ResponseSystemError(w, r, msg)
			return
		}

		next.ServeHTTP(w, r)
	})
}
