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

package auth

import (
	"context"
	"fmt"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"go-micro.dev/v4/server"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/component/project"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-helm-manager/internal/utils/contextx"
)

// CheckUserResourceTenantAttrFunc is the authorization function for go-micro
func CheckUserResourceTenantAttrFunc(fn server.HandlerFunc) server.HandlerFunc {
	return func(ctx context.Context, req server.Request, rsp interface{}) (err error) {
		if !options.GlobalOptions.IsMultiTenantEnabled() {
			return fn(ctx, req, rsp)
		}

		var (
			headerTenantId = contextx.GetHeaderTenantIDFromCtx(ctx)
			user           = GetAuthUserFromCtx(ctx)
		)

		// get tenant id
		tenantId := func() string {
			if headerTenantId != "" {
				return headerTenantId
			}
			return user.GetTenantId()
		}()
		ctx = context.WithValue(ctx, contextx.TenantIDContextKey, tenantId)

		// exempt inner user
		if user.IsInner() {
			return fn(ctx, req, rsp)
		}

		// skip method tenant validation
		if SkipHandler(ctx, req) {
			return fn(ctx, req, rsp)
		}

		// exempt client, bk-bcs 网关请求不走白名单
		if !user.FromBKBCSGateway() && SkipClient(ctx, req, user.GetUsername()) {
			return fn(ctx, req, rsp)
		}

		// 非项目维度资源无法确定资源租户
		if contextx.GetProjectCodeFromCtx(ctx) == "" {
			return fn(ctx, req, rsp)
		}

		resourceTenantId, err := GetResourceTenantId(ctx, req)
		if err != nil {
			blog.Errorf("CheckUserResourceTenantAttrFunc GetResourceTenantId failed, err: %s", err.Error())
			return err
		}
		blog.Infof("CheckUserResourceTenantAttrFunc headerTenantId[%s] userTenantId[%s] tenantId[%s] resourceTenantId[%s]",
			headerTenantId, user.GetTenantId(), tenantId, resourceTenantId)

		if tenantId != resourceTenantId {
			return fmt.Errorf("user[%s] tenant[%s] not match resource tenant[%s]",
				user.GetUsername(), tenantId, resourceTenantId)
		}

		return fn(ctx, req, rsp)
	}
}

var getProjectByCode = project.GetProjectByCode

// GetResourceTenantId get resource tenant id
func GetResourceTenantId(ctx context.Context, req server.Request) (string, error) {
	return GetProjectTenantId(ctx, contextx.GetProjectCodeFromCtx(ctx))
}

// GetProjectTenantId get project tenant id, project without tenant belongs to default tenant
func GetProjectTenantId(ctx context.Context, projectCode string) (string, error) {
	pro, err := getProjectByCode(ctx, projectCode)
	if err != nil {
		return "", err
	}
	if pro.GetTenantID() == "" {
		return contextx.DefaultTenantId, nil
	}
	return pro.GetTenantID(), nil
}
