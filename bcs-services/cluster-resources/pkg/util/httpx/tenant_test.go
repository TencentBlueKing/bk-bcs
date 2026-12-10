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

package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	middleauth "github.com/Tencent/bk-bcs/bcs-services/pkg/bcs-auth/middleware"
	"github.com/gorilla/mux"
)

func TestSkipTenantByWhiteList(t *testing.T) {
	TenantClientWhiteList["app"] = []string{"*"}
	defer delete(TenantClientWhiteList, "app")

	tests := []struct {
		name string
		user middleauth.AuthUser
		want bool
	}{
		{"legacy gateway app", middleauth.AuthUser{SubType: "user", ClientName: "app"}, true},
		{"bk-bcs system app", middleauth.AuthUser{SubType: "system", Gateway: "bk-bcs", ClientName: "app"}, false},
		{"bk-bcs user app", middleauth.AuthUser{SubType: "user", Gateway: "bk-bcs", ClientName: "app",
			Username: "u1"}, false},
		{"legacy app not in list", middleauth.AuthUser{SubType: "user", ClientName: "other"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got bool
			router := mux.NewRouter()
			router.HandleFunc("/x", func(w http.ResponseWriter, r *http.Request) {
				got = skipTenantByWhiteList(r, tt.user)
			})
			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
			if got != tt.want {
				t.Fatalf("expect %v, got %v", tt.want, got)
			}
		})
	}
}
