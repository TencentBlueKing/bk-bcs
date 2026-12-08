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
	"errors"
	"strings"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
)

var (
	// ErrTokenNotFound authorization header is absent
	ErrTokenNotFound = errors.New("authorization token not found")
	// ErrInvalidToken authorization header is not a bearer token
	ErrInvalidToken = errors.New("authorization token error")
	// ErrTokenExpired jwt is expired or has no expiration
	ErrTokenExpired = errors.New("authorization token expired")
	// ErrAppNotAuthorized system caller is denied by CheckSystemPerm
	ErrAppNotAuthorized = errors.New("app not authorized")
	// ErrUserNotAuthorized user is denied by CheckUserPerm
	ErrUserNotAuthorized = errors.New("user not authorized")
	// ErrEmptyAuthUser neither username nor client name is present
	ErrEmptyAuthUser = errors.New("username & clientName is empty")
	// ErrCheckUserPermNotSet CheckUserPerm is required for user callers
	ErrCheckUserPermNotSet = errors.New("check user permission function is not set")
)

// JWTDecodeFunc decodes jwt token without the "Bearer " prefix
type JWTDecodeFunc func(token string) (*jwt.UserClaimsInfo, error)

// AuthorizeOptions hooks of Authorize
type AuthorizeOptions struct {
	// ExemptClient returns true if the legacy gateway client is in whitelist, not used for bk-bcs gateway requests
	ExemptClient func(client string) bool
	// CheckSystemPerm optional check for system callers, system callers are allowed if not set
	CheckSystemPerm func(user AuthUser) (bool, error)
	// CheckUserPerm checks permission of user callers, usually by iam
	CheckUserPerm func(user AuthUser) (bool, error)
}

// Authorize is the authorization flow shared by go-micro and http services: inner clients are allowed, system
// callers are allowed unless CheckSystemPerm denies, legacy gateway clients in whitelist are allowed, others must
// pass CheckUserPerm
func Authorize(user AuthUser, opts AuthorizeOptions) error {
	if user.IsInner() {
		return nil
	}

	if user.IsSystem() {
		if opts.CheckSystemPerm == nil {
			return nil
		}
		return checkPerm(opts.CheckSystemPerm, user, ErrAppNotAuthorized)
	}

	// app whitelist only works for legacy gateway, bk-bcs gateway users must pass iam
	if !user.FromBKBCSGateway() && opts.ExemptClient != nil && opts.ExemptClient(user.ClientName) {
		return nil
	}

	if opts.CheckUserPerm == nil {
		return ErrCheckUserPermNotSet
	}

	if len(user.GetUsername()) == 0 {
		return ErrEmptyAuthUser
	}

	return checkPerm(opts.CheckUserPerm, user, ErrUserNotAuthorized)
}

func checkPerm(check func(user AuthUser) (bool, error), user AuthUser, denied error) error {
	allow, err := check(user)
	if err != nil {
		return err
	}
	if !allow {
		return denied
	}
	return nil
}

// parseJwtToken decodes the bearer token in authorization header
func parseJwtToken(authorization string, decode JWTDecodeFunc) (*jwt.UserClaimsInfo, error) {
	if len(authorization) == 0 || !strings.HasPrefix(authorization, "Bearer ") {
		return nil, ErrInvalidToken
	}
	claims, err := decode(authorization[7:])
	if err != nil {
		return nil, err
	}
	if claims.StandardClaims == nil || claims.ExpiresAt < time.Now().Unix() {
		return nil, ErrTokenExpired
	}
	return claims, nil
}
