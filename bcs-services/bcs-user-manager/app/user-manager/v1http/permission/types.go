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

package permission

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
)

const (
	// Mesos cluster
	Mesos ClusterType = "mesos"
	// K8s cluster
	K8s ClusterType = "k8s"
)

const (
	// Cluster cluster
	Cluster ResourceType = "cluster"
	// Namespace namespace
	Namespace ResourceType = "namespace"
	// NamespaceScoped namespace scoped
	NamespaceScoped ResourceType = "namespace_scoped"
	// Storage cluster
	Storage ResourceType = "storage"
)

// ResourceType resource type
type ResourceType string

// String return  resource type string
func (rt ResourceType) String() string {
	return string(rt)
}

// ClusterType cluster type
type ClusterType string

// String to string
func (ct ClusterType) String() string {
	return string(ct)
}

var (
	// Single 独立集群
	Single ClusterType = "single"
	// Shared 共享集群
	Shared ClusterType = "shared"
)

// UserInfo userID/name
type UserInfo struct {
	UserID   uint
	UserName string
}

// ClusterResource cluster permission metadata
type ClusterResource struct {
	ClusterType  ClusterType
	ProjectID    string
	ClusterID    string
	Namespace    string
	ResourceType string
	URL          string
	usernameMode bool // 由验证后的身份模式决定，不使用请求中的 gateway 字段
}

// VerifyClusterPermissionRequest cluster request permission
type VerifyClusterPermissionRequest struct {
	UserToken string `json:"user_token"`
	// ClusterType for k8s or mesos
	ClusterType ClusterType `json:"cluster_type"`
	ClusterID   string      `json:"cluster_id"`
	Namespace   string      `json:"namespace"`
	// ResourceNames string `json:"resource_names"`
	// URL for check not namespace resource
	RequestURL string `json:"request_url"`

	// Action for (POST GET PUT PATCH DELETE)
	Action string `json:"action"`
}

// VerifyServicePermissionRequest service request permission
type VerifyServicePermissionRequest struct {
	UserToken string `json:"user_token"`

	// ResourceType for service(clustermanager/usermanager)
	ResourceType string `json:"resource_type"`
	Resource     string `json:"resource"`

	// Action for (POST GET PUT PATCH DELETE)
	Action string `json:"action"`
}

var (
	// 用户名模式的路径格式与 bkbcs-auth 的 parse_k8s_uri 一致。
	clusterURLRegex = regexp.MustCompile(`^/(?:projects/([^/]+)/)?clusters/(BCS-K8S-[0-9]+)/.*$`)
	// usernameRegex 蓝鲸用户名，网关 JWT 中的 user.username
	usernameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,127}$`)
	// tenantIDRegex 租户 ID，与 BCS 网关插件的校验一致
	tenantIDRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
)

// VerifyPermissionReq for permission v2 request
// user_token 与 username 二选一: user_token 为 BCS token; username 为 BCS 网关已认证的蓝鲸用户（如 bk-bcs 网关用户态），
// 只支持 k8s 集群资源, 直接按权限中心鉴权
type VerifyPermissionReq struct {
	UserToken string `json:"user_token"`
	Username  string `json:"username"`
	TenantID  string `json:"tenant_id"`
	// Gateway 用户的认证来源（如 bk-bcs）, 用于日志与排查
	Gateway      string       `json:"gateway"`
	ResourceType ResourceType `json:"resource_type" validate:"required"`
	// clusterType mesos/k8s when ResourceType="cluster"
	ClusterType ClusterType `json:"cluster_type"`
	ProjectID   string      `json:"project_id"`
	ClusterID   string      `json:"cluster_id"`
	RequestURL  string      `json:"request_url"`

	Resource string `json:"resource"`
	Action   string `json:"action" validate:"required"`
}

func (vpr *VerifyPermissionReq) validate() error {
	if vpr == nil {
		return errors.New("VerifyPermissionRequest is null")
	}

	if vpr.UserToken == "" && vpr.Username == "" {
		return errors.New("VerifyPermissionRequest user token is null")
	}
	if vpr.UserToken != "" && vpr.Username != "" {
		return errors.New("VerifyPermissionRequest user_token and username are mutually exclusive")
	}
	if vpr.Username != "" {
		if err := vpr.validateUsernameMode(); err != nil {
			return err
		}
	}

	switch vpr.Action {
	case http.MethodPost, http.MethodPut, http.MethodGet, http.MethodDelete, http.MethodPatch:
	default:
		return errors.New("VerifyPermissionRequest invalid action")
	}

	if vpr.ResourceType == Cluster {
		if vpr.ClusterType != K8s && vpr.ClusterType != Mesos {
			return fmt.Errorf("VerifyPermissionRequest invalid cluster_type[%s]", vpr.ClusterType)
		}

		// resourceType cluster or register system
		if vpr.ClusterID == "" {
			return fmt.Errorf("ClusterResource clusterID is null")
		}
	}

	return nil
}

// validateUsernameMode 用户名模式只支持 k8s 集群资源
func (vpr *VerifyPermissionReq) validateUsernameMode() error {
	if !usernameRegex.MatchString(vpr.Username) {
		return errors.New("VerifyPermissionRequest invalid username")
	}
	if vpr.TenantID != "" && !tenantIDRegex.MatchString(vpr.TenantID) {
		return errors.New("VerifyPermissionRequest invalid tenant_id")
	}
	if vpr.ResourceType != Cluster || vpr.ClusterType != K8s {
		return errors.New("VerifyPermissionRequest username only supports k8s cluster resource")
	}
	if vpr.RequestURL == "" {
		return errors.New("VerifyPermissionRequest request_url is null")
	}
	return nil
}

// checkRequestURL 校验 k8s 集群请求的 URL 与鉴权的集群、项目一致, 防止按集群 A 鉴权而实际访问集群 B
func (vpr *VerifyPermissionReq) checkRequestURL() error {
	matches := clusterURLRegex.FindStringSubmatch(vpr.RequestURL)
	if matches == nil {
		return fmt.Errorf("url format err: %s", vpr.RequestURL)
	}
	projectID, clusterID := matches[1], matches[2]
	if clusterID != vpr.ClusterID {
		return fmt.Errorf("cluster_id %s mismatches request_url %s", vpr.ClusterID, vpr.RequestURL)
	}
	if vpr.ProjectID != "" && projectID != vpr.ProjectID {
		return fmt.Errorf("project_id %s mismatches request_url %s", vpr.ProjectID, vpr.RequestURL)
	}
	return nil
}
