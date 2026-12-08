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

package wrapper

import (
	"testing"

	bcsJwt "github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
)

func TestSkipTenantByWhiteList(t *testing.T) {
	TenantClientWhiteList["app"] = []string{"*"}
	defer delete(TenantClientWhiteList, "app")

	req := stubRequest{method: "Basic.Ping"}
	tests := []struct {
		name string
		user *bcsJwt.UserClaimsInfo
		want bool
	}{
		{"legacy gateway app", &bcsJwt.UserClaimsInfo{SubType: "user", BKAppCode: "app"}, true},
		{"bk-bcs system app", &bcsJwt.UserClaimsInfo{SubType: "system", BKAppCode: "app",
			Gateway: bcsJwt.GatewayBKBCS}, false},
		{"bk-bcs user named app", &bcsJwt.UserClaimsInfo{SubType: "user", UserName: "app",
			Gateway: bcsJwt.GatewayBKBCS}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := skipTenantByWhiteList(req, tt.user, "app"); got != tt.want {
				t.Fatalf("expect %v, got %v", tt.want, got)
			}
		})
	}
}
