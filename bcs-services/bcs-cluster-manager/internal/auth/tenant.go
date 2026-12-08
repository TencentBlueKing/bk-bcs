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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/odm/drivers"
	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"go-micro.dev/v4/server"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/options"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/remote/project"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/store"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-cluster-manager/internal/tenant"
)

// TenantClientWhiteList tenant client white list
var TenantClientWhiteList = map[string][]string{}

// SkipMethod skip method tenant validation
func SkipMethod(ctx context.Context, req server.Request) bool {
	for _, v := range NoCheckTenantMethod {
		if v == req.Method() {
			return true
		}
	}
	return false
}

// SkipTenantValidation skip tenant validation
func SkipTenantValidation(ctx context.Context, req server.Request, client string) bool {
	if len(client) == 0 {
		return false
	}
	for _, v := range TenantClientWhiteList[client] {
		if strings.HasPrefix(v, "*") || v == req.Method() {
			return true
		}
	}
	return false
}

// skipTenantByWhiteList tenant white list only works for legacy gateway, bk-bcs gateway callers stay in their tenant
func skipTenantByWhiteList(ctx context.Context, req server.Request, user middleauth.AuthUser) bool {
	return !user.FromBKBCSGateway() && SkipTenantValidation(ctx, req, user.GetUsername())
}

// CheckUserResourceTenantAttrFunc is the authorization function for go-micro
func CheckUserResourceTenantAttrFunc(fn server.HandlerFunc) server.HandlerFunc {
	return func(ctx context.Context, req server.Request, rsp interface{}) (err error) {
		if !options.GetGlobalCMOptions().TenantConfig.IsMultiTenantEnabled() {
			return fn(ctx, req, rsp)
		}

		var (
			tenantId       string
			headerTenantId = GetHeaderTenantIdFromCtx(ctx)
			user           = GetAuthUserInfoFromCtx(ctx)
		)

		// get tenant id
		if headerTenantId == "" {
			tenantId = user.GetTenantId()
		} else {
			tenantId = headerTenantId
		}
		// 注入租户信息
		ctx = tenant.WithTenantIdFromContext(ctx, tenantId)

		// exempt inner user
		if user.IsInner() {
			blog.Infof("CheckUserResourceTenantAttrFunc user[%s] inner client",
				user.GetUsername())
			return fn(ctx, req, rsp)
		}
		// skip method tenant validation
		if SkipMethod(ctx, req) {
			blog.Infof("CheckUserResourceTenantAttrFunc skip method[%s]", req.Method())
			return fn(ctx, req, rsp)
		}
		// exempt client
		if skipTenantByWhiteList(ctx, req, user) {
			blog.Infof("CheckUserResourceTenantAttrFunc skip tenant[%s] validate", user.GetUsername())
			return fn(ctx, req, rsp)
		}

		// get resource tenant id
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

// GetResourceTenantId get resource tenant id
func GetResourceTenantId(ctx context.Context, req server.Request) (string, error) {
	body := req.Body()
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}

	blog.Infof("CheckUserResourceTenantAttrFunc method[%s], body: %s", req.Method(), string(b))

	// parse resource id
	resource := &resourceID{}
	if err = json.Unmarshal(b, resource); err != nil {
		return "", err
	}

	// 通过资源获取租户ID
	return getTenantIdByResource(ctx, *resource)
}

// getTenantIdByResource get tenant id by resource, all resources in the request must belong to the same tenant
func getTenantIdByResource(ctx context.Context, resource resourceID) (string, error) {
	return resolveResourceTenantId(ctx, store.GetStoreModel(), getProjectTenantId, resource)
}

func getProjectTenantId(ctx context.Context, projectID string) (string, error) {
	pro, err := project.GetProjectManagerClient().GetProjectInfo(ctx, projectID, true)
	if err != nil {
		return "", err
	}
	return pro.TenantID, nil
}

func resolveResourceTenantId(ctx context.Context, model store.ClusterManagerModel,
	projectTenant func(context.Context, string) (string, error), resource resourceID) (string, error) {
	projectIDs, err := resourceProjectIDs(ctx, model, resource)
	if err != nil {
		return "", err
	}

	var tenantId string
	for i, projectID := range projectIDs {
		id, err := projectTenant(ctx, projectID)
		if err != nil {
			return "", err
		}
		if i > 0 && id != tenantId {
			return "", fmt.Errorf("resources belong to different tenants[%s/%s]", tenantId, id)
		}
		tenantId = id
	}
	return tenantId, nil
}

// resourceProjectIDs returns the projects of all resources in the request, resources not found are skipped
// because they may be created by the request
func resourceProjectIDs(ctx context.Context, model store.ClusterManagerModel, resource resourceID) ([]string, error) {
	var (
		projectIDs  []string
		notFoundErr error
	)
	collect := func(projectID string, err error) error {
		if errors.Is(err, drivers.ErrTableRecordNotFound) {
			if notFoundErr == nil {
				notFoundErr = err
			}
			return nil
		}
		if err != nil {
			return err
		}
		if projectID != "" && !slices.Contains(projectIDs, projectID) {
			projectIDs = append(projectIDs, projectID)
		}
		return nil
	}

	lookups := []struct {
		enabled bool
		get     func() (string, error)
	}{
		{true, func() (string, error) { return resource.ProjectID, nil }},
		{resource.ClusterID != "", func() (string, error) { return clusterProjectID(ctx, model, resource.ClusterID) }},
		{resource.ServerKey != "", func() (string, error) { return clusterProjectID(ctx, model, resource.ServerKey) }},
		{resource.NodeGroupID != "", func() (string, error) {
			group, err := model.GetNodeGroup(ctx, resource.NodeGroupID)
			if err != nil {
				return "", err
			}
			return group.ProjectID, nil
		}},
		{resource.InnerIP != "", func() (string, error) {
			node, err := model.GetNodeByIP(ctx, resource.InnerIP)
			if err != nil {
				return "", err
			}
			return clusterProjectID(ctx, model, node.ClusterID)
		}},
		{resource.TaskID != "", func() (string, error) {
			task, err := model.GetTask(ctx, resource.TaskID)
			if err != nil {
				return "", err
			}
			return task.ProjectID, nil
		}},
		{resource.CloudID != "" && resource.AccountID != "", func() (string, error) {
			account, err := model.GetCloudAccount(ctx, resource.CloudID, resource.AccountID, false)
			if err != nil {
				return "", err
			}
			return account.ProjectID, nil
		}},
	}
	for _, lookup := range lookups {
		if !lookup.enabled {
			continue
		}
		if err := collect(lookup.get()); err != nil {
			return nil, err
		}
	}

	if len(projectIDs) == 0 {
		if notFoundErr != nil {
			return nil, notFoundErr
		}
		return nil, fmt.Errorf("projectID is empty")
	}
	return projectIDs, nil
}

func clusterProjectID(ctx context.Context, model store.ClusterManagerModel, clusterID string) (string, error) {
	cluster, err := model.GetCluster(ctx, clusterID)
	if err != nil {
		return "", err
	}
	return cluster.ProjectID, nil
}
