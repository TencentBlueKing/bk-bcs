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
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"net/http"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/component/cluster"
	projectClient "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/component/project"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/config"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/i18n"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/iam"
	projectAuth "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/iam/perm/resource/project"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/util/contextx"
)

// BasicInfo basic info, projectId && clusterId
type BasicInfo struct {
	ProjectId string `json:"projectId,omitempty"`
	ClusterId string `json:"clusterId,omitempty"`
}

// LoggingMiddleware log http request
func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), contextx.LangContectKey, i18n.GetLangFromReqCookies(r))
		r = r.WithContext(ctx)
		blog.Infof("request_id %s, method %s, url %s", getRequestID(r), r.Method, r.URL.String())
		next.ServeHTTP(w, r)
	})
}

// 应用态只开放给受信任的 app_code，不校验权限中心
var httpAuth = middleauth.NewHTTPAuth(middleauth.NewRSAJWTDecoder(func() *rsa.PublicKey {
	return config.G.Auth.JWTPubKeyObj
})).
	EnableClientHeader().
	EnableSkipHandler(func(*http.Request) bool { return config.G.Auth.Disabled }).
	SetCheckUserPerm(checkProjectView).
	SetAuthenticationErrorHandler(ResponseAuthError).
	SetAuthorizationErrorHandler(ResponseAuthError)

// AuthenticationMiddleware authentication
func AuthenticationMiddleware(next http.Handler) http.Handler {
	return httpAuth.AuthenticationMiddleware(next)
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
		// X-Lane往下透传
		ctx := contextx.WithLaneIdCtx(r.Context(), r.Header)
		pj, err := projectClient.GetProjectInfo(ctx, projectCode)
		if err != nil {
			msg := fmt.Errorf("ParseProjectID get projectID error, projectCode: %s, err: %s", projectCode, err.Error())
			ResponseSystemError(w, r, msg)
			return
		}

		ctx = context.WithValue(ctx, contextx.ProjectCodeContextKey, pj.Code)
		ctx = context.WithValue(ctx, contextx.ProjectIDContextKey, pj.ID)
		r = r.WithContext(ctx)
		next.ServeHTTP(w, r)
	})
}

// ParseClusterIDMiddleware parse clusterID
func ParseClusterIDMiddleware(next http.Handler, checkValidate bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)
		clusterID := vars["clusterID"]
		if clusterID == "" {
			blog.Warn("clusterID error: clusterID is empty")
			next.ServeHTTP(w, r)
			return
		}

		localCluster, err := cluster.GetClusterInfo(r.Context(), clusterID)
		if err != nil {
			msg := fmt.Errorf("ParseClusterID get clusterID error, clusterID: %s, err: %s", clusterID, err.Error())
			ResponseSystemError(w, r, msg)
			return
		}

		if checkValidate {
			bytesBody, errLocal := ioutil.ReadAll(r.Body)
			if errLocal != nil {
				msg := fmt.Errorf("ParseRequest bosy error, clusterID: %s, err: %s", clusterID, errLocal.Error())
				ResponseSystemError(w, r, msg)
				return
			}
			// 重新构造请求体
			r.Body = ioutil.NopCloser(bytes.NewReader(bytesBody))

			basicInfo := &BasicInfo{}
			errLocal = json.Unmarshal(bytesBody, basicInfo)
			if errLocal != nil {
				msg := fmt.Errorf("ParseRequest bosy error, clusterID: %s, err: %s", clusterID, errLocal.Error())
				ResponseSystemError(w, r, msg)
				return
			}

			if basicInfo.ClusterId != clusterID {
				msg := fmt.Errorf("url[%s] and body[%s] clusterId is inconsistent",
					basicInfo.ClusterId, clusterID)
				ResponseSystemError(w, r, msg)
				return
			}
		}

		projectID := contextx.GetProjectIDFromCtx(r.Context())
		// 独立集群: 校验集群项目所属关系；共享集群：校验项目查看权限
		if !localCluster.IsShared && localCluster.ProjID != projectID {
			msg := fmt.Errorf("cluster is invalid")
			ResponseSystemError(w, r, msg)
			return
		}

		ctx := context.WithValue(r.Context(), contextx.ClusterIDContextKey, localCluster.ID)
		r = r.WithContext(ctx)
		next.ServeHTTP(w, r)
	})
}

// AuthorizationMiddleware authorization
func AuthorizationMiddleware(next http.Handler) http.Handler {
	return httpAuth.AuthorizationMiddleware(next)
}

// checkProjectView 权限控制为项目查看
func checkProjectView(r *http.Request, user middleauth.AuthUser) (bool, error) {
	permCtx := &projectAuth.PermCtx{
		Username:  user.Username,
		TenantID:  user.TenantId,
		ProjectID: contextx.GetProjectIDFromCtx(r.Context()),
	}
	allow, err := iam.NewProjectPerm().CanView(permCtx)
	if err != nil {
		return false, err
	}
	if !allow {
		return false, errors.New(i18n.GetMsg(r.Context(), "无项目查看权限"))
	}
	return true, nil
}

// getRequestID 获取 request id
func getRequestID(req *http.Request) string {
	// 当request id不存在或者为空时，生成id
	requestID := req.Header.Get(contextx.RequestIDHeaderKey)
	if requestID == "" {
		return uuid.New().String()
	}

	return requestID
}
