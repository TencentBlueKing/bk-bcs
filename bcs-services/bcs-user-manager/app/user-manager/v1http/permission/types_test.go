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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restful "github.com/emicklei/go-restful/v3"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/app/user-manager/models"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-user-manager/config"
)

func k8sReq() VerifyPermissionReq {
	return VerifyPermissionReq{
		ResourceType: Cluster,
		ClusterType:  K8s,
		ClusterID:    "BCS-K8S-10000",
		RequestURL:   "/clusters/BCS-K8S-10000/api/v1/namespaces/default/pods",
		Action:       http.MethodGet,
	}
}

func TestVerifyPermissionReqValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(r *VerifyPermissionReq)
		wantErr bool
	}{
		{"user token", func(r *VerifyPermissionReq) { r.UserToken = "token" }, false},
		{"username", func(r *VerifyPermissionReq) { r.Username = "admin"; r.Gateway = "bk-bcs" }, false},
		{"username with tenant", func(r *VerifyPermissionReq) { r.Username = "u@x.com"; r.TenantID = "t-1" }, false},
		{"shared cluster username", func(r *VerifyPermissionReq) {
			r.Username = "admin"
			r.ProjectID = "proj"
			r.RequestURL = "/projects/proj/clusters/BCS-K8S-10000/api/v1/namespaces/ns/pods"
		}, false},
		{"username patch", func(r *VerifyPermissionReq) { r.Username = "admin"; r.Action = http.MethodPatch }, false},
		{"neither", func(r *VerifyPermissionReq) {}, true},
		{"both", func(r *VerifyPermissionReq) { r.UserToken = "token"; r.Username = "admin" }, true},
		{"invalid username", func(r *VerifyPermissionReq) { r.Username = "a b" }, true},
		{"invalid tenant", func(r *VerifyPermissionReq) { r.Username = "admin"; r.TenantID = "t:1" }, true},
		{"username non k8s", func(r *VerifyPermissionReq) { r.Username = "admin"; r.ClusterType = Mesos }, true},
		{"username storage", func(r *VerifyPermissionReq) {
			r.Username = "admin"
			r.ResourceType = Storage
		}, true},
		{"username without request_url", func(r *VerifyPermissionReq) { r.Username = "admin"; r.RequestURL = "" }, true},
		{"invalid action", func(r *VerifyPermissionReq) { r.Username = "admin"; r.Action = "OPTIONS" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := k8sReq()
			tt.mutate(&req)
			err := req.validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestUserFromVerifiedUsername(t *testing.T) {
	old := getBCSAdminUser
	defer func() { getBCSAdminUser = old }()

	tests := []struct {
		name      string
		tenantID  string
		userInDB  *models.BcsUser
		wantAdmin bool
	}{
		{"not in db", "", nil, false},
		{"admin of default tenant", "", &models.BcsUser{Name: "admin", TenantID: "default",
			UserType: models.AdminUser}, true},
		{"admin of same tenant", "tenant-a", &models.BcsUser{Name: "admin", TenantID: "tenant-a",
			UserType: models.AdminUser}, true},
		{"admin of other tenant", "tenant-a", &models.BcsUser{Name: "admin", TenantID: "default",
			UserType: models.AdminUser}, false},
		{"case mismatch", "", &models.BcsUser{Name: "Admin", TenantID: "default", UserType: models.AdminUser}, false},
		{"saas user", "", &models.BcsUser{Name: "admin", TenantID: "default", UserType: models.SaasUser}, false},
		{"plain user", "", &models.BcsUser{Name: "admin", TenantID: "default", UserType: models.PlainUser}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantTenant := tt.tenantID
			if wantTenant == "" {
				wantTenant = "default"
			}
			getBCSAdminUser = func(name, tenantID string) *models.BcsUser {
				if name != "admin" || tenantID != wantTenant {
					t.Fatalf("unexpected query name %s, tenant %s", name, tenantID)
				}
				return tt.userInDB
			}
			req := k8sReq()
			req.Username = "admin"
			req.TenantID = tt.tenantID
			user := userFromVerifiedUsername(req)
			if user.IsAdmin() != tt.wantAdmin || user.TenantID != wantTenant || user.Name != "admin" {
				t.Fatalf("unexpected user %+v, want admin %t", user, tt.wantAdmin)
			}
		})
	}
}

func TestCheckRequestURL(t *testing.T) {
	tests := []struct {
		name      string
		projectID string
		url       string
		wantErr   bool
	}{
		{"cluster", "", "/clusters/BCS-K8S-10000/api/v1/pods", false},
		{"cluster root", "", "/clusters/BCS-K8S-10000/", false},
		{"project cluster", "proj", "/projects/proj/clusters/BCS-K8S-10000/api/v1/pods", false},
		{"username without url", "", "", true},
		{"cluster mismatch", "", "/clusters/BCS-K8S-20002/api/v1/pods", true},
		{"project mismatch", "proj", "/projects/other/clusters/BCS-K8S-10000/api/v1/pods", true},
		{"nested clusters", "", "/clusters/x/clusters/BCS-K8S-10000/api/v1/secrets", true},
		{"extra project segment", "a", "/projects/a/b/clusters/BCS-K8S-10000/api/v1/secrets", true},
		{"cluster id in project", "", "/projects/x_BCS-K8S-10000/clusters/BCS-K8S-20002/api/v1/secrets", true},
		{"not anchored", "", "/foo/clusters/BCS-K8S-10000/api/v1/secrets", true},
		{"newline", "", "/clusters/BCS-K8S-10000/api/v1/secrets\n/x", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := k8sReq()
			req.ProjectID = tt.projectID
			req.RequestURL = tt.url
			if err := req.checkRequestURL(); (err != nil) != tt.wantErr {
				t.Fatalf("checkRequestURL() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// 管理员也不能绕过 URL 校验
func TestVerifyPermissionV2RequestURL(t *testing.T) {
	old := getBCSAdminUser
	defer func() { getBCSAdminUser = old }()
	getBCSAdminUser = func(name, tenantID string) *models.BcsUser {
		return &models.BcsUser{Name: name, TenantID: tenantID, UserType: models.AdminUser}
	}

	for url, want := range map[string]bool{
		"/clusters/BCS-K8S-10000/api/v1/secrets":                               true,
		"/clusters/x/clusters/BCS-K8S-10000/api/v1/secrets":                    false,
		"/projects/x_BCS-K8S-10000/clusters/BCS-K8S-20002/api/v1/secrets":      false,
		"/clusters/BCS-K8S-20002/api/v1/namespaces/default/pods/BCS-K8S-10000": false,
	} {
		body := k8sReq()
		body.Username = "admin"
		body.RequestURL = url
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		httpReq := httptest.NewRequest(http.MethodGet, "/v2/permissions/verify", strings.NewReader(string(data)))
		httpReq.Header.Set("Content-Type", restful.MIME_JSON)
		recorder := httptest.NewRecorder()
		NewPermVerifyClient(false).VerifyPermissionV2(restful.NewRequest(httpReq), restful.NewResponse(recorder))

		var resp struct {
			Data VerifyPermissionResponse `json:"data"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
			t.Fatalf("url %s, body %s: %v", url, recorder.Body.String(), err)
		}
		if resp.Data.Allowed != want {
			t.Errorf("url %s allowed = %t, want %t, message %s", url, resp.Data.Allowed, want, resp.Data.Message)
		}
	}
}

func TestNonResourceRequest(t *testing.T) {
	for path, want := range map[string]bool{
		"/": true, "/version": true, "/api": true, "/api/v1": true, "/apis/apps/v1": true, "/openapi/v3/apis/apps/v1": true,
		"/healthz": true, "/readyz/etcd": true,
		"/metrics": false, "/logs/kube-apiserver.log": false, "/debug/pprof": false, "/apix": false,
		"/clusters/BCS-K8S-20002/api/v1/secrets": false,
	} {
		if got := isPublicNonResourceRequest(http.MethodGet, path); got != want {
			t.Errorf("GET %s public = %t, want %t", path, got, want)
		}
	}
	if isPublicNonResourceRequest(http.MethodPost, "/version") {
		t.Error("only GET can skip permission check")
	}

	// 同一请求经 token 和用户名模式时分别遵循旧策略和 bk-bcs 策略。
	oldConfig := config.GetGlobalConfig()
	defer config.SetGlobalConfig(oldConfig)
	config.SetGlobalConfig(&config.UserMgrConfig{})
	user := &models.BcsUser{Name: "nobody", UserType: models.PlainUser, TenantID: "default"}
	cli := NewPermVerifyClient(false)
	for _, tt := range []struct {
		name, username, token, url string
		want                       bool
	}{
		{"gateway discovery", "nobody", "", "/projects/proj/clusters/BCS-K8S-10000/version", true},
		{"gateway metrics", "nobody", "", "/projects/proj/clusters/BCS-K8S-10000/metrics", false},
		{"token metrics", "", "token", "/projects/proj/clusters/BCS-K8S-10000/metrics", true},
		{"token legacy path", "", "token", "/projects/proj/clusters/legacy/version", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := k8sReq()
			req.Username, req.UserToken = tt.username, tt.token
			req.ProjectID, req.RequestURL = "proj", tt.url
			rec := httptest.NewRecorder()
			cli.verifyV2Permission(context.Background(), req, user, restful.NewResponse(rec))
			var resp struct {
				Data VerifyPermissionResponse `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Data.Allowed != tt.want {
				t.Fatalf("allowed = %t, want %t: %s", resp.Data.Allowed, tt.want, resp.Data.Message)
			}
		})
	}
}
