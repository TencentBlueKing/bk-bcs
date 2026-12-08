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
	"crypto/rsa"
	"errors"
	"net/http"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/auth/jwt"
	jwtgo "github.com/golang-jwt/jwt/v4"
)

var (
	// ErrJWTPublicKeyNotSet jwt public key is not loaded
	ErrJWTPublicKeyNotSet = errors.New("jwt public key not set")
	// ErrJWTInvalid jwt signature or claims is invalid
	ErrJWTInvalid = errors.New("jwt token invalid")
)

// HTTPErrorHandler writes the response when authentication or authorization fails
type HTTPErrorHandler func(w http.ResponseWriter, r *http.Request, err error)

// HTTPAuth is the authentication and authorization middleware for net/http, the counterpart of GoMicroAuth
type HTTPAuth struct {
	jwtDecode JWTDecodeFunc
	// clientHeader uses X-Bcs-Client header as legacy gateway client name for whitelist
	clientHeader bool
	// requireToken rejects requests without authorization header
	requireToken    bool
	skipHandler     func(r *http.Request) bool
	exemptClient    func(r *http.Request, client string) bool
	checkUserPerm   func(r *http.Request, user AuthUser) (bool, error)
	checkSystemPerm func(r *http.Request, user AuthUser) (bool, error)
	authnErrHandler HTTPErrorHandler
	authzErrHandler HTTPErrorHandler
}

// NewHTTPAuth creates a new http authentication middleware
func NewHTTPAuth(jwtDecode JWTDecodeFunc) *HTTPAuth {
	return &HTTPAuth{
		jwtDecode:       jwtDecode,
		authnErrHandler: statusErrorHandler(http.StatusUnauthorized),
		authzErrHandler: statusErrorHandler(http.StatusForbidden),
	}
}

// NewRSAJWTDecoder decodes RS256 jwt, key is called on every decode so that it can be loaded after start
func NewRSAJWTDecoder(key func() *rsa.PublicKey) JWTDecodeFunc {
	return func(token string) (*jwt.UserClaimsInfo, error) {
		pubKey := key()
		if pubKey == nil {
			return nil, ErrJWTPublicKeyNotSet
		}
		claims := &jwt.UserClaimsInfo{StandardClaims: &jwtgo.StandardClaims{}} // nolint
		parsed, err := jwtgo.ParseWithClaims(token, claims, func(t *jwtgo.Token) (interface{}, error) {
			if _, ok := t.Method.(*jwtgo.SigningMethodRSA); !ok {
				return nil, ErrJWTInvalid
			}
			return pubKey, nil
		})
		if err != nil {
			return nil, err
		}
		if !parsed.Valid {
			return nil, ErrJWTInvalid
		}
		return claims, nil
	}
}

// EnableClientHeader uses X-Bcs-Client header as legacy gateway client name, which is matched by EnableSkipClient
func (h *HTTPAuth) EnableClientHeader() *HTTPAuth {
	h.clientHeader = true
	return h
}

// RequireToken rejects requests without authorization header with ErrTokenNotFound
func (h *HTTPAuth) RequireToken() *HTTPAuth {
	h.requireToken = true
	return h
}

// EnableSkipHandler enable skip handler, if skipHandler return true, skip authorization
func (h *HTTPAuth) EnableSkipHandler(skipHandler func(r *http.Request) bool) *HTTPAuth {
	h.skipHandler = skipHandler
	return h
}

// EnableSkipClient enable skip client, if exemptClient return true, skip authorization for legacy gateway
func (h *HTTPAuth) EnableSkipClient(exemptClient func(r *http.Request, client string) bool) *HTTPAuth {
	h.exemptClient = exemptClient
	return h
}

// SetCheckUserPerm set check user permission function
func (h *HTTPAuth) SetCheckUserPerm(checkUserPerm func(r *http.Request, user AuthUser) (bool, error)) *HTTPAuth {
	h.checkUserPerm = checkUserPerm
	return h
}

// SetCheckSystemPerm set check function for system callers, system callers are allowed if not set
func (h *HTTPAuth) SetCheckSystemPerm(checkSystemPerm func(r *http.Request, user AuthUser) (bool, error)) *HTTPAuth {
	h.checkSystemPerm = checkSystemPerm
	return h
}

// SetAuthenticationErrorHandler set response writer for authentication errors, default 401 with error message
func (h *HTTPAuth) SetAuthenticationErrorHandler(handler HTTPErrorHandler) *HTTPAuth {
	h.authnErrHandler = handler
	return h
}

// SetAuthorizationErrorHandler set response writer for authorization errors, default 403 with error message
func (h *HTTPAuth) SetAuthorizationErrorHandler(handler HTTPErrorHandler) *HTTPAuth {
	h.authzErrHandler = handler
	return h
}

// Authenticate resolves the caller of request, for frameworks which can not use AuthenticationMiddleware
func (h *HTTPAuth) Authenticate(r *http.Request) (AuthUser, error) {
	authUser := AuthUser{}
	if h.clientHeader {
		authUser.ClientName = r.Header.Get(InnerClientHeaderKey)
	}

	var claims *jwt.UserClaimsInfo
	if authorization := r.Header.Get(AuthorizationHeaderKey); authorization != "" {
		var err error
		if claims, err = parseJwtToken(authorization, h.jwtDecode); err != nil {
			return AuthUser{}, err
		}
	} else if h.requireToken {
		return AuthUser{}, ErrTokenNotFound
	}

	return ResolveAuthUser(authUser, claims, r.Header.Get)
}

// AuthenticationMiddleware sets the caller of request to context, which can be got by GetUserFromContext
func (h *HTTPAuth) AuthenticationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authUser, err := h.Authenticate(r)
		if err != nil {
			h.authnErrHandler(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), AuthUserKey, authUser)))
	})
}

// AuthorizationMiddleware authorizes the caller set by AuthenticationMiddleware
func (h *HTTPAuth) AuthorizationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.skipHandler != nil && h.skipHandler(r) {
			next.ServeHTTP(w, r)
			return
		}

		authUser, err := GetUserFromContext(r.Context())
		if err == nil {
			err = Authorize(authUser, h.authorizeOptions(r))
		}
		if err != nil {
			h.authzErrHandler(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *HTTPAuth) authorizeOptions(r *http.Request) AuthorizeOptions {
	opts := AuthorizeOptions{}
	if h.exemptClient != nil {
		opts.ExemptClient = func(client string) bool { return h.exemptClient(r, client) }
	}
	if h.checkSystemPerm != nil {
		opts.CheckSystemPerm = func(user AuthUser) (bool, error) { return h.checkSystemPerm(r, user) }
	}
	if h.checkUserPerm != nil {
		opts.CheckUserPerm = func(user AuthUser) (bool, error) { return h.checkUserPerm(r, user) }
	}
	return opts
}

func statusErrorHandler(status int) HTTPErrorHandler {
	return func(w http.ResponseWriter, _ *http.Request, err error) {
		http.Error(w, err.Error(), status)
	}
}
