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
	"net/http"
	"net/http/httptest"
	"testing"

	bcsIAM "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/iam"
	iamv4 "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/iamv4"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-project-manager/internal/config"
)

const authorizedResourcePath = "/api/v1/open/rbac/authorization/systems/" + bcsIAM.SystemIDBKBCS +
	"/relation/authorized-resources/"

// authorizedResourceServer 模拟 list_authorized_resource，校验请求后返回 data
func authorizedResourceServer(t *testing.T, data interface{}, calls *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != authorizedResourcePath {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get(iamv4.HeaderTenantID) != "tenant-a" {
			t.Errorf("tenant = %s", r.Header.Get(iamv4.HeaderTenantID))
		}
		var req iamv4.ListAuthorizedResourceRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Subject.Type != iamv4.SubjectUser || req.Subject.ID != "alice" || req.ActionID != ProjectView {
			t.Errorf("req = %+v", req)
		}
		if calls != nil {
			*calls++
		}
		writeIAMData(w, data)
	}))
}

func TestV4UnrestrictedProjectView(t *testing.T) {
	var calls int
	srv := authorizedResourceServer(t, []map[string]interface{}{
		{"type": "project", "ids": []string{"p1", unrestrictedResourceID}},
	}, &calls)
	defer srv.Close()
	useIAMV4(t, srv.URL)

	ids, any, err := ListAuthorizedProjectIDs(context.Background(), "alice", "tenant-a")
	if err != nil {
		t.Fatalf("ListAuthorizedProjectIDs: %v", err)
	}
	if !any || len(ids) != 0 {
		t.Fatalf("ids=%v any=%v", ids, any)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestV4AuthorizedProjectIDs(t *testing.T) {
	srv := authorizedResourceServer(t, []map[string]interface{}{
		{"type": "project", "ids": []string{"p1", "", "p3", "p1"}},
		// 非 project 类型（含 "*"）必须忽略
		{"type": "cluster", "ids": []string{"*"}},
	}, nil)
	defer srv.Close()
	useIAMV4(t, srv.URL)

	ids, any, err := ListAuthorizedProjectIDs(context.Background(), "alice", "tenant-a")
	if err != nil {
		t.Fatalf("ListAuthorizedProjectIDs: %v", err)
	}
	if any {
		t.Fatal("instance grant should not be unrestricted")
	}
	if len(ids) != 2 || ids[0] != "p1" || ids[1] != "p3" {
		t.Fatalf("ids = %v", ids)
	}
}

func TestV4NoAuthorizedProjects(t *testing.T) {
	for name, data := range map[string]interface{}{
		"empty list": []map[string]interface{}{},
		"null data":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			srv := authorizedResourceServer(t, data, nil)
			defer srv.Close()
			useIAMV4(t, srv.URL)

			ids, any, err := ListAuthorizedProjectIDs(context.Background(), "alice", "tenant-a")
			if err != nil {
				t.Fatalf("ListAuthorizedProjectIDs: %v", err)
			}
			if any || len(ids) != 0 {
				t.Fatalf("ids=%v any=%v", ids, any)
			}
		})
	}
}

func TestV4AuthorizedResourceError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]string{"code": "TOO_MANY_REQUESTS", "message": "rate limited"},
		})
	}))
	defer srv.Close()
	useIAMV4(t, srv.URL)

	if _, _, err := ListAuthorizedProjectIDs(context.Background(), "alice", "tenant-a"); err == nil {
		t.Fatal("iam error should be returned")
	}
}

func TestV4MissingGatewayHost(t *testing.T) {
	prev := config.GlobalConf
	config.GlobalConf = &config.ProjectConfig{
		App: config.AppConfig{Code: "bk-bcs", Secret: "test-secret"},
		IAM: config.IAMConfig{EnableV4: true},
	}
	t.Cleanup(func() { config.GlobalConf = prev })

	_, _, err := ListAuthorizedProjectIDs(context.Background(), "alice", "tenant-a")
	if err == nil {
		t.Fatal("missing v4 gateway host should fail")
	}
}

func useIAMV4(t *testing.T, host string) {
	t.Helper()
	prev := config.GlobalConf
	config.GlobalConf = &config.ProjectConfig{
		App: config.AppConfig{Code: "bk-bcs", Secret: "test-secret"},
		IAM: config.IAMConfig{EnableV4: true, V4GatewayHost: host},
	}
	t.Cleanup(func() { config.GlobalConf = prev })
}

func writeIAMData(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"data":       data,
		"request_id": "rid-test",
	})
}
