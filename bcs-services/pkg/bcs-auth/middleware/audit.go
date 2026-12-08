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

const (
	// AuditAuthModeKey audit data key of caller auth mode
	AuditAuthModeKey = "auth_mode"
	// AuditAuthModeSystem auth mode of app caller without user context
	AuditAuthModeSystem = "system"
	// AuditAppCodeKey audit data key of caller app code
	AuditAppCodeKey = "bk_app_code"
)

// AuditExtra returns extra audit data for system callers, nil otherwise
func AuditExtra(user AuthUser) map[string]any {
	if !user.IsSystem() {
		return nil
	}
	return map[string]any{
		AuditAuthModeKey: AuditAuthModeSystem,
		AuditAppCodeKey:  user.ClientName,
	}
}

// MergeAuditExtra merges AuditExtra of user into data, data may be nil
func MergeAuditExtra(data map[string]any, user AuthUser) map[string]any {
	extra := AuditExtra(user)
	if extra == nil {
		return data
	}
	if data == nil {
		data = make(map[string]any, len(extra))
	}
	for k, v := range extra {
		data[k] = v
	}
	return data
}
