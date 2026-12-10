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
	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
)

// ResolveAuthUser fills authUser with jwt claims and request headers.
// authUser carries values the caller parsed from transport, e.g. inner client; they are discarded for
// requests from bk-bcs gateway, whose identity only comes from the jwt.
func ResolveAuthUser(authUser AuthUser, claims *jwt.UserClaimsInfo, header func(string) string) (AuthUser, error) {
	if header == nil {
		header = func(string) string { return "" }
	}
	if claims != nil {
		switch claims.SubType {
		case jwt.User.String(), jwt.Client.String(), jwt.System.String():
		default:
			return AuthUser{}, ErrUnsupportedSubType
		}
		if claims.SubType == jwt.System.String() || claims.Gateway == jwt.GatewayBKBCS {
			return resolveBKBCSUser(claims, header)
		}

		authUser.SubType = claims.SubType
		authUser.Gateway = claims.Gateway
		// !NOTO: bk-apigw would set SubType to "user" even if use client's app code and secret
		if claims.SubType == jwt.User.String() {
			authUser.Username = claims.UserName
		}
		if claims.SubType == jwt.Client.String() {
			authUser.ClientName = claims.ClientID
		}
		if len(claims.BKAppCode) != 0 {
			authUser.ClientName = claims.BKAppCode
		}
		if len(claims.TenantId) != 0 {
			authUser.TenantId = claims.TenantId
		}
	}

	// If and only if client name is not empty, we will check username in header
	if authUser.ClientName != "" {
		if username := header(CustomUsernameHeaderKey); username != "" {
			authUser.Username = username
		}
	}
	return authUser, nil
}

func resolveBKBCSUser(claims *jwt.UserClaimsInfo, header func(string) string) (AuthUser, error) {
	authUser := AuthUser{
		SubType:    claims.SubType,
		Gateway:    claims.Gateway,
		ClientName: claims.BKAppCode,
		TenantId:   claims.TenantId,
	}
	switch claims.SubType {
	case jwt.System.String():
		if claims.GetIssuer() != jwt.BCSAuthPluginIssuer {
			return AuthUser{}, ErrInvalidIssuer
		}
		if claims.BKAppCode == "" {
			return AuthUser{}, ErrEmptyAppCode
		}
		if tenant := header(TenantIdHeaderKey); tenant != "" && tenant != authUser.GetTenantId() {
			return AuthUser{}, ErrTenantMismatch
		}
	case jwt.User.String():
		// GetUsername falls back to bk_app_code, an empty username must not reach iam
		if claims.UserName == "" {
			return AuthUser{}, ErrEmptyUsername
		}
		authUser.Username = claims.UserName
	case jwt.Client.String():
		if authUser.ClientName == "" {
			authUser.ClientName = claims.ClientID
		}
	}
	return authUser, nil
}
