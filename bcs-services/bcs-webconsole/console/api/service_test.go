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

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/sessions"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/storage"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/types"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/route"
)

func setupRedis(t *testing.T) {
	t.Helper()
	mr := miniredis.RunT(t)
	origin := storage.GlobalRedisSession
	storage.GlobalRedisSession = &storage.RedisSession{Client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	t.Cleanup(func() { storage.GlobalRedisSession = origin })
}

func newTestRouter() *gin.Engine {
	router := gin.New()
	NewRouteRegistrar(&route.Options{}).RegisterRoute(router.Group(""))
	return router
}

// TestFileRoutesUseWebSocketSession 文件接口无登入态时仅凭 websocket session 鉴权, 其他接口仍需登入态
func TestFileRoutesUseWebSocketSession(t *testing.T) {
	setupRedis(t)
	sessionId, err := sessions.NewStore().WebSocketScope().Set(context.Background(), &types.PodContext{Username: "user1"})
	require.NoError(t, err)

	router := newTestRouter()

	tests := []struct {
		name     string
		method   string
		path     string
		wantCode int
	}{
		// upload_path 为空, 鉴权通过后在 handler 参数校验处返回 400, 不会执行容器命令
		{name: "upload with websocket session", method: http.MethodPost,
			path: "/api/sessions/" + sessionId + "/upload/", wantCode: http.StatusBadRequest},
		{name: "upload with unknown session", method: http.MethodPost,
			path: "/api/sessions/not-exist/upload/", wantCode: http.StatusUnauthorized},
		{name: "download with unknown session", method: http.MethodGet,
			path: "/api/sessions/not-exist/download/?download_path=/tmp/a", wantCode: http.StatusUnauthorized},
		{name: "download check with unknown session", method: http.MethodGet,
			path: "/api/sessions/not-exist/download/check/?download_path=/tmp/a", wantCode: http.StatusUnauthorized},
		{name: "create session still requires login", method: http.MethodGet,
			path: "/api/projects/p1/clusters/c1/session/", wantCode: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(""))
			router.ServeHTTP(w, req)
			assert.Equal(t, tt.wantCode, w.Code, w.Body.String())
		})
	}
}

func TestMaskSessionId(t *testing.T) {
	assert.Equal(t, "abcdef12***", maskSessionId("abcdef1234567890"))
	assert.Equal(t, "***", maskSessionId("abc"))
	assert.Equal(t, "***", maskSessionId(""))
}
