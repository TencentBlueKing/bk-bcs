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
	"context"
	"errors"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	"go-micro.dev/v4/metadata"
	"go-micro.dev/v4/server"
)

// GoMicroAuth is the authentication middleware for go-micro
type GoMicroAuth struct {
	skipHandler   func(ctx context.Context, req server.Request) bool
	exemptClient  func(ctx context.Context, req server.Request, client string) bool
	checkUserPerm func(ctx context.Context, req server.Request, user AuthUser) (bool, error)
	// checkSystemPerm optional check for system callers, which skip whitelist and iam
	checkSystemPerm func(ctx context.Context, req server.Request, user AuthUser) (bool, error)
	jwtClient       *jwt.JWTClient
}

// NewGoMicroAuth creates a new go-micro authentication middleware
func NewGoMicroAuth(jwtClient *jwt.JWTClient) *GoMicroAuth {
	return &GoMicroAuth{
		jwtClient: jwtClient,
	}
}

// EnableSkipHandler enable skip method, if skipHandler return true, skip authorization, like Health handler
func (g *GoMicroAuth) EnableSkipHandler(skipHandler func(ctx context.Context, req server.Request) bool) *GoMicroAuth {
	g.skipHandler = skipHandler
	return g
}

// EnableSkipClient enable skip client, if skip client return true, skip authorization
// nolint
func (g *GoMicroAuth) EnableSkipClient(exemptClient func(ctx context.Context, req server.Request, client string) bool) *GoMicroAuth {
	g.exemptClient = exemptClient
	return g
}

// SetCheckUserPerm set check user permission function
func (g *GoMicroAuth) SetCheckUserPerm(checkUserPerm func(ctx context.Context,
	req server.Request, user AuthUser) (bool, error)) *GoMicroAuth {
	g.checkUserPerm = checkUserPerm
	return g
}

// SetCheckSystemPerm set check function for system callers, system callers are allowed if not set
func (g *GoMicroAuth) SetCheckSystemPerm(checkSystemPerm func(ctx context.Context,
	req server.Request, user AuthUser) (bool, error)) *GoMicroAuth {
	g.checkSystemPerm = checkSystemPerm
	return g
}

// AuthenticationFunc is the authentication function for go-micro
func (g *GoMicroAuth) AuthenticationFunc(fn server.HandlerFunc) server.HandlerFunc {
	return func(ctx context.Context, req server.Request, rsp interface{}) (err error) {
		md, ok := metadata.FromContext(ctx)
		if !ok {
			return errors.New("failed to get micro's metadata")
		}
		authUser := AuthUser{}

		// parse client token from header
		clientName, ok := md.Get(InnerClientHeaderKey)
		if ok {
			authUser.InnerClient = clientName
		}

		// parse jwt token from header
		var claims *jwt.UserClaimsInfo
		jwtToken, ok := md.Get(AuthorizationHeaderKey)
		if ok {
			claims, err = parseJwtToken(jwtToken, g.jwtClient.JWTDecode)
			if err != nil {
				return err
			}
		}

		authUser, err = ResolveAuthUser(authUser, claims, func(key string) string {
			v, _ := md.Get(key)
			return v
		})
		if err != nil {
			return err
		}

		// set auth user to context
		ctx = context.WithValue(ctx, AuthUserKey, authUser)
		return fn(ctx, req, rsp)
	}
}

// AuthorizationFunc is the authorization function for go-micro
func (g *GoMicroAuth) AuthorizationFunc(fn server.HandlerFunc) server.HandlerFunc {
	return func(ctx context.Context, req server.Request, rsp interface{}) (err error) {
		if g.skipHandler != nil && g.skipHandler(ctx, req) {
			return fn(ctx, req, rsp)
		}

		authUser, err := GetUserFromContext(ctx)
		if err != nil {
			return err
		}

		if err = Authorize(authUser, g.authorizeOptions(ctx, req)); err != nil {
			return err
		}
		return fn(ctx, req, rsp)
	}
}

func (g *GoMicroAuth) authorizeOptions(ctx context.Context, req server.Request) AuthorizeOptions {
	opts := AuthorizeOptions{}
	if g.exemptClient != nil {
		opts.ExemptClient = func(client string) bool { return g.exemptClient(ctx, req, client) }
	}
	if g.checkSystemPerm != nil {
		opts.CheckSystemPerm = func(user AuthUser) (bool, error) { return g.checkSystemPerm(ctx, req, user) }
	}
	if g.checkUserPerm != nil {
		opts.CheckUserPerm = func(user AuthUser) (bool, error) { return g.checkUserPerm(ctx, req, user) }
	}
	return opts
}
