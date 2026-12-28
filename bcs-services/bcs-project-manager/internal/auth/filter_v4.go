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
	"strings"
	"time"

	bcsIAM "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/iam"
	iamv4 "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/iamv4"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-project-manager/internal/config"
)

const (
	// unrestrictedResourceID IAM V4 用资源 ID "*" 表示对该资源类型全部实例的无限制授权
	unrestrictedResourceID = "*"
	v4ListTimeout          = 60 * time.Second
)

// listAuthorizedProjectIDsV4 用 IAM V4 计算用户可查看的项目。
// project_view 直接关联顶层资源 project，调用 list_authorized_resource 一次拿到授权项目 ID；
// 返回 "*" 表示全部项目，由调用方按租户在本地项目表中过滤。
func listAuthorizedProjectIDsV4(ctx context.Context, username, tenantID string) ([]string, bool, error) {
	if strings.TrimSpace(username) == "" {
		return nil, false, fmt.Errorf("username is required")
	}
	cli, err := newProjectIAMV4Client(tenantID)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := withIAMTimeout(ctx)
	defer cancel()

	data, err := cli.ListAuthorizedResource(ctx, bcsIAM.SystemIDBKBCS, iamv4.ListAuthorizedResourceRequest{
		Subject:  iamv4.Subject{Type: iamv4.SubjectUser, ID: username},
		ActionID: ProjectView,
	})
	if err != nil {
		return nil, false, fmt.Errorf("list authorized projects: %w", err)
	}
	ids, any := parseAuthorizedProjects(data)
	return ids, any, nil
}

// parseAuthorizedProjects 只取 project 类型；任一 ID 为 "*" 即视为全部项目
func parseAuthorizedProjects(data []iamv4.AuthorizedResource) ([]string, bool) {
	var ids []string
	for _, item := range data {
		if item.Type != iamv4.SysProject.String() {
			continue
		}
		for _, id := range item.IDs {
			if strings.TrimSpace(id) == unrestrictedResourceID {
				return nil, true
			}
		}
		ids = append(ids, item.IDs...)
	}
	return compactIDs(ids), false
}

func newProjectIAMV4Client(tenantID string) (*iamv4.Client, error) {
	if config.GlobalConf == nil {
		return nil, fmt.Errorf("iam config is not initialized")
	}
	host := strings.TrimSpace(config.GlobalConf.IAM.V4GatewayHost)
	if host == "" {
		return nil, fmt.Errorf("iam v4 gateway host is required")
	}
	return iamv4.NewClient(&iamv4.Options{
		SystemID:    bcsIAM.SystemIDBKBCS,
		AppCode:     config.GlobalConf.App.Code,
		AppSecret:   config.GlobalConf.App.Secret,
		GateWayHost: host,
		TenantID:    tenantID,
	})
}

func withIAMTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, v4ListTimeout)
}

func compactIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
