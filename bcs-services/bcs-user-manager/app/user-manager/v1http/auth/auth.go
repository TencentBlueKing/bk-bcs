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

// Package auth xxx
package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/common"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/iam"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	restful "github.com/emicklei/go-restful/v3"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/component"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/constant"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/errors"
	jwt2 "github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/jwt"
	blog "github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/pkg/log"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/user-manager/models"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/user-manager/storages/sqlstore"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/utils"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/config"
)

// TokenAuthenticater wrapper for http request
type TokenAuthenticater struct {
	req    *http.Request
	config *TokenAuthConfig
}

// TokenAuthConfig configuration
type TokenAuthConfig struct {
	SourceBearerEnabled    bool
	sourceBasicAuthEnabled bool
	// Only token in this type will be considered as valid
	ValidTokenType uint
	// SystemEnabled 是否接受 bk-bcs 网关应用态 jwt
	SystemEnabled bool
}

// GetUser get specified user according token
func (ta *TokenAuthenticater) GetUser() *models.BcsUser {
	tokenString := ta.ParseTokenString()
	if tokenString == "" {
		return nil
	}

	// get user from 32 bytes token
	if len(tokenString) == constant.DefaultTokenLength {
		return ta.GetUserFromToken(tokenString)
	}
	// get user from jwt
	return ta.GetJWTUser()
}

// GetUserFromToken returns a user object if the given token is valid
func (ta *TokenAuthenticater) GetUserFromToken(s string) *models.BcsUser {
	u := models.BcsUser{
		UserToken: s,
	}
	return sqlstore.GetUserByCondition(&u)
}

// ParseTokenString parses token string from incoming request, currently supports authorization header and basicauth
func (ta *TokenAuthenticater) ParseTokenString() string {
	var token string
	if ta.config.SourceBearerEnabled {
		token = ta.ParseTokenBearer()
	}
	if token == "" && ta.config.sourceBasicAuthEnabled {
		token = ta.ParseTokenBasicAuth()
	}
	return token
}

// ParseTokenBearer extra token information from http authorization header
func (ta *TokenAuthenticater) ParseTokenBearer() string {
	authHeaderList := ta.req.Header["Authorization"]

	if len(authHeaderList) > 0 {
		authHeader := strings.Split(authHeaderList[0], " ")
		if len(authHeader) == 2 && authHeader[0] == "Bearer" {
			return strings.TrimSpace(authHeader[1])
		}
	}
	return ""
}

// ParseTokenBasicAuth extra password information from http header
func (ta *TokenAuthenticater) ParseTokenBasicAuth() string {
	_, password, ok := ta.req.BasicAuth()
	if ok && password != "" {
		return password
	}
	return ""
}

// GetJWTUser get specified user according jwt token
func (ta *TokenAuthenticater) GetJWTUser() *models.BcsUser {
	// resolve jwt token
	tokenString := ta.ParseTokenBearer()
	if tokenString == "" {
		return nil
	}

	jwtUser, err := jwt2.JWTClient.JWTDecode(tokenString)
	if err != nil {
		blog.Log(ta.req.Context()).Errorf("decode jwt user failed: %s", err.Error())
		return nil
	}

	// check expired time
	if time.Now().Unix() > jwtUser.ExpiresAt {
		return nil
	}

	// normal user or client
	var username string
	switch jwtUser.SubType {
	case jwt.User.String():
		if jwtUser.UserName == "" {
			blog.Log(ta.req.Context()).Errorf("invalid jwt user: %v", jwtUser)
			return nil
		}
		username = jwtUser.UserName
	case jwt.Client.String():
		if jwtUser.ClientID == "" {
			blog.Log(ta.req.Context()).Errorf("invalid jwt user: %v", jwtUser)
			return nil
		}
		username = jwtUser.ClientID
	case jwt.System.String():
		return ta.systemUser(jwtUser)
	default:
		blog.Log(ta.req.Context()).Errorf("invalid jwt user: %v", jwtUser)
		return nil
	}

	// get user from db
	u := models.BcsUser{
		Name: username,
	}
	user := sqlstore.GetUserByCondition(&u)
	// user is not exist in db, it means the jwt user is from browser client.
	// we need to create a new plain user.
	if user == nil {
		user = &models.BcsUser{
			Name:     username,
			UserType: models.PlainUser,
			TenantID: jwtUser.TenantId,
		}
	}
	user.ExpiresAt = time.Unix(jwtUser.ExpiresAt, 0)
	return user
}

// systemUser 应用态以 bk_app_code 作为操作人；不查 DB，避免与同名用户的类型混用
func (ta *TokenAuthenticater) systemUser(jwtUser *jwt.UserClaimsInfo) *models.BcsUser {
	ctx := ta.req.Context()
	if !ta.config.SystemEnabled {
		blog.Log(ctx).Errorf("system jwt is not allowed, bk_app_code: %s", jwtUser.BKAppCode)
		return nil
	}
	if jwtUser.GetIssuer() != jwt.BCSAuthPluginIssuer || jwtUser.BKAppCode == "" {
		blog.Log(ctx).Errorf("invalid system jwt, issuer: %s, bk_app_code: %s",
			jwtUser.GetIssuer(), jwtUser.BKAppCode)
		return nil
	}
	tenantID := jwtUser.TenantId
	if tenantID == "" {
		tenantID = utils.DefaultTenantID
	}
	if headerTenantID := ta.req.Header.Get(utils.HeaderTenantID); headerTenantID != "" && headerTenantID != tenantID {
		blog.Log(ctx).Errorf("system jwt tenant %s mismatch header tenant %s", tenantID, headerTenantID)
		return nil
	}
	return &models.BcsUser{
		Name:      jwtUser.BKAppCode,
		UserType:  models.PlainUser,
		TenantID:  tenantID,
		SubType:   jwt.System.String(),
		ExpiresAt: time.Unix(jwtUser.ExpiresAt, 0),
	}
}

// AdminAuthFunc auth filter
func AdminAuthFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(AdminTokenAuthenticate)
	return rb
}

// AuthFunc token filter
// nolint
func AuthFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(TokenAuthenticate)
	return rb
}

// TokenAuthFunc user token auth filter
func TokenAuthFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(TokenAuthAuthenticate)
	return rb
}

// ProjectViewFunc project view filter
func ProjectViewFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(ProjectViewAuthorization)
	return rb
}

// ProjectEditFunc project edit filter
func ProjectEditFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(ProjectEditAuthorization)
	return rb
}

// TokenAuthenticateV2Func token filter
func TokenAuthenticateV2Func(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(TokenAuthenticateV2)
	return rb
}

// ManagerAuthFunc token filter
func ManagerAuthFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(ManagerAuth)
	return rb
}

// SystemTokenAuthenticateV2Func token filter, accept bk-bcs gateway system jwt
func SystemTokenAuthenticateV2Func(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(SystemTokenAuthenticateV2)
	return rb
}

// TokenAuthenticateV2 uesr token verification
func TokenAuthenticateV2(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	tokenAuthenticateV2(request, response, chain, false)
}

// SystemTokenAuthenticateV2 user token verification, accept bk-bcs gateway system jwt
func SystemTokenAuthenticateV2(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	tokenAuthenticateV2(request, response, chain, true)
}

func tokenAuthenticateV2(request *restful.Request, response *restful.Response, chain *restful.FilterChain,
	systemEnabled bool) {
	authenticater := newTokenAuthenticater(request.Request, &TokenAuthConfig{
		SourceBearerEnabled: true,
		SystemEnabled:       systemEnabled,
	})
	user := authenticater.GetUser()
	if user == nil || user.HasExpired() {
		utils.ResponseAuthError(response)
		return
	}

	request.SetAttribute(constant.CurrentUserAttr, user)
	request.SetAttribute(constant.CurrentTenantID, getTenantID(user.TenantID, request))
	// nolint:staticcheck
	ctx := context.WithValue(request.Request.Context(), constant.CurrentTenantID, getTenantID(user.TenantID, request))
	request.Request = request.Request.WithContext(ctx)
	chain.ProcessFilter(request, response)
}

// PermsAuthFunc perms auth filter
func PermsAuthFunc(actionID string, permCtx *PermCtx) func(request *restful.Request, response *restful.Response,
	chain *restful.FilterChain) {
	return func(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
		user := utils.GetUserFromAttribute(request)
		if user == nil {
			utils.ResponseAuthError(response)
			return
		}
		blog.Log(request.Request.Context()).Infof("check user %s permission", user.Name)

		// get perm
		permReq := iam.PermissionRequest{
			SystemID: config.GetGlobalConfig().IAMConfig.SystemID,
			UserName: user.Name,
		}
		var allow bool
		var applyURL string
		node := GetResourceNodeFromPermCtx(permCtx)
		allow, err := config.GloablIAMClient(utils.GetTenantIDFromAttribute(request)).
			IsAllowedWithResource(actionID, permReq, []iam.ResourceNode{node}, true)
		if err != nil {
			utils.ResponseSystemError(response, fmt.Errorf("get perm failed, err %s", err.Error()))
			return
		}

		if !allow {
			applyURL, err = GetApplyURL(GetApplicationsFromPermCtx(permCtx, actionID),
				utils.GetTenantIDFromAttribute(request))
			if err != nil {
				utils.ResponseSystemError(response, fmt.Errorf("get apply url failed, err %s", err.Error()))
				return
			}
			utils.ResponsePermissionError(response, &utils.PermDeniedError{Perms: utils.PermData{
				ApplyURL:   applyURL,
				ActionList: []utils.ResourceAction{{Type: permCtx.ResourceType, Action: actionID}},
			}})
			return
		}
		chain.ProcessFilter(request, response)
	}
}

// ProjectViewAuthorization project view authorization
func ProjectViewAuthorization(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	project := component.GetProjectFromAttribute(request)
	if project == nil {
		utils.ResponseParamsError(response, errors.ErrProjectNotFound)
		return
	}
	if systemProjectAuthorization(request, response, chain, project) {
		return
	}
	permCtx := &PermCtx{ResourceType: "project", ProjectID: project.ProjectID}
	PermsAuthFunc("project_view", permCtx)(request, response, chain)
}

// ProjectEditAuthorization project edit authorization
func ProjectEditAuthorization(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	project := component.GetProjectFromAttribute(request)
	if project == nil {
		utils.ResponseParamsError(response, errors.ErrProjectNotFound)
		return
	}
	if systemProjectAuthorization(request, response, chain, project) {
		return
	}
	permCtx := &PermCtx{ResourceType: "project", ProjectID: project.ProjectID}
	PermsAuthFunc("project_edit", permCtx)(request, response, chain)
}

// systemProjectAuthorization 应用态不走权限中心，只校验项目租户；返回 true 表示已处理请求
func systemProjectAuthorization(request *restful.Request, response *restful.Response, chain *restful.FilterChain,
	project *component.Project) bool {
	user := utils.GetUserFromAttribute(request)
	if user == nil || !user.IsSystem() {
		return false
	}
	if err := checkSystemProjectTenant(project, utils.GetTenantIDFromAttribute(request)); err != nil {
		blog.Log(request.Request.Context()).Errorf("system caller %s denied: %s", user.Name, err.Error())
		utils.ResponsePermissionError(response, err)
		return true
	}
	chain.ProcessFilter(request, response)
	return true
}

// checkSystemProjectTenant 多租户模式下项目租户（为空按 default）必须与请求租户一致
func checkSystemProjectTenant(project *component.Project, tenantID string) error {
	if !config.GetGlobalConfig().Tenant.IsMultiTenantEnabled() {
		return nil
	}
	projectTenantID := project.TenantID
	if projectTenantID == "" {
		projectTenantID = utils.DefaultTenantID
	}
	if projectTenantID != tenantID {
		return fmt.Errorf("project %s belongs to tenant %s, request tenant %s",
			project.ProjectCode, projectTenantID, tenantID)
	}
	return nil
}

// ManagerAuth manager token verification
func ManagerAuth(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	authenticater := newTokenAuthenticater(request.Request, &TokenAuthConfig{
		SourceBearerEnabled: true,
	})
	user := authenticater.GetUser()
	if user == nil || user.HasExpired() {
		utils.ResponseAuthError(response)
		return
	}
	if user.UserType != models.AdminUser && user.UserType != models.SaasUser {
		utils.ResponsePermissionError(response, fmt.Errorf("access denied"))
		return
	}
	request.SetAttribute(constant.CurrentUserAttr, user)
	chain.ProcessFilter(request, response)
}

// AdminTokenAuthenticate admin token verification
func AdminTokenAuthenticate(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	authenticater := newTokenAuthenticater(request.Request, &TokenAuthConfig{
		SourceBearerEnabled: true,
	})
	user := authenticater.GetUser()
	if user != nil && !user.HasExpired() && user.UserType == models.AdminUser {
		request.SetAttribute(constant.CurrentUserAttr, user)
		chain.ProcessFilter(request, response)
		return
	}

	message := fmt.Sprintf("errcode: %d,  anonymous requests is forbidden, please provide a valid token",
		common.BcsErrApiUnauthorized)
	utils.WriteUnauthorizedError(response, common.BcsErrApiUnauthorized, message)
}

// TokenAuthenticate uesr token verification
func TokenAuthenticate(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	authenticater := newTokenAuthenticater(request.Request, &TokenAuthConfig{
		SourceBearerEnabled: true,
	})
	user := authenticater.GetUser()
	if user != nil && !user.HasExpired() && (user.UserType == models.AdminUser || user.UserType == models.SaasUser) {
		chain.ProcessFilter(request, response)
		return
	}

	message := fmt.Sprintf("errcode: %d,  anonymous requests is forbidden, please provide a valid token",
		common.BcsErrApiUnauthorized)
	utils.WriteUnauthorizedError(response, common.BcsErrApiUnauthorized, message)
}

// TokenAuthAuthenticate verify user token permission, when user is admin, it will bypass this filter.
// if user is not admin, it will check whether user has permission to access token service.
func TokenAuthAuthenticate(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	authenticater := newTokenAuthenticater(request.Request, &TokenAuthConfig{
		SourceBearerEnabled: true,
	})
	user := authenticater.GetUser()
	if user == nil || user.HasExpired() {
		message := fmt.Sprintf("errcode: %d,  anonymous requests is forbidden, please provide a valid token",
			common.BcsErrApiUnauthorized)
		utils.WriteUnauthorizedError(response, common.BcsErrApiUnauthorized, message)
		return
	}

	request.SetAttribute(constant.CurrentUserAttr, user)
	request.SetAttribute(constant.CurrentTenantID, getTenantID(user.TenantID, request))
	// nolint:staticcheck
	ctx := context.WithValue(request.Request.Context(), constant.CurrentTenantID, getTenantID(user.TenantID, request))
	request.Request = request.Request.WithContext(ctx)
	chain.ProcessFilter(request, response)
}

func newTokenAuthenticater(req *http.Request, config *TokenAuthConfig) *TokenAuthenticater {
	return &TokenAuthenticater{req: req, config: config}
}

// GetUser get CurrentUser from request object
func GetUser(req *restful.Request) *models.BcsUser {
	user := req.Attribute(constant.CurrentUserAttr)
	ret, ok := user.(*models.BcsUser)
	if ok {
		return ret
	}

	return nil
}

var (
	// iam system token
	iamToken    = ""
	iamInstance = sync.Once{}
)

func getIAMToken() (string, error) {
	var err error
	iamInstance.Do(func() {
		iamToken, err = config.GloablIAMClient(utils.SystemTenantID).GetToken()
	})
	return iamToken, err
}

// BKIAMAuthFunc bkiam auth filter
func BKIAMAuthFunc(rb *restful.RouteBuilder) *restful.RouteBuilder {
	rb.Filter(BKIAMAuthenticate)
	return rb
}

// BKIAMAuthenticate bkiam authenication
func BKIAMAuthenticate(request *restful.Request, response *restful.Response, chain *restful.FilterChain) {
	_, password, ok := request.Request.BasicAuth()
	if !ok {
		message := fmt.Sprintf("errcode: %d, no basic auth info", common.BcsErrApiUnauthorized)
		utils.WriteUnauthorizedError(response, common.BcsErrApiUnauthorized, message)
		return
	}

	// validate system token
	token, err := getIAMToken()
	if err != nil {
		message := fmt.Sprintf("errcode: %d, get token from bkiam failed: %s", common.BcsErrApiUnauthorized,
			err.Error())
		utils.WriteUnauthorizedError(response, common.BcsErrApiUnauthorized, message)
		return
	}
	if token != password {
		message := fmt.Sprintf("errcode: %d, invalid token", common.BcsErrApiUnauthorized)
		utils.WriteUnauthorizedError(response, common.BcsErrApiUnauthorized, message)
		return
	}

	chain.ProcessFilter(request, response)
}

// getTenantID get tenant id from request header or user info
func getTenantID(userTenantID string, request *restful.Request) string {
	if request.HeaderParameter(utils.HeaderTenantID) != "" {
		return request.HeaderParameter(utils.HeaderTenantID)
	}
	if userTenantID != "" {
		return userTenantID
	}
	return utils.DefaultTenantID
}
