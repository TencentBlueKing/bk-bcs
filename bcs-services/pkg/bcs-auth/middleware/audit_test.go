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

package middleware

import (
	"testing"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
)

func TestAuditExtra(t *testing.T) {
	system := AuthUser{SubType: jwt.System.String(), Gateway: jwt.GatewayBKBCS, ClientName: "app"}
	user := AuthUser{SubType: jwt.User.String(), Gateway: jwt.GatewayBKBCS, Username: "alice", ClientName: "app"}

	if AuditExtra(user) != nil {
		t.Fatal("user caller should have no audit extra")
	}
	extra := AuditExtra(system)
	if extra[AuditAuthModeKey] != AuditAuthModeSystem || extra[AuditAppCodeKey] != "app" {
		t.Fatalf("unexpected audit extra: %v", extra)
	}

	if got := MergeAuditExtra(nil, user); got != nil {
		t.Fatalf("merge for user caller should keep nil, got %v", got)
	}
	got := MergeAuditExtra(nil, system)
	if got[AuditAuthModeKey] != AuditAuthModeSystem {
		t.Fatalf("merge into nil map failed: %v", got)
	}
	data := map[string]any{"projectID": "p1"}
	got = MergeAuditExtra(data, system)
	if got["projectID"] != "p1" || got[AuditAppCodeKey] != "app" {
		t.Fatalf("merge into existing map failed: %v", got)
	}
}
