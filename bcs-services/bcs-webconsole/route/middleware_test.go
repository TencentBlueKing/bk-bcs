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

package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/sessions"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/storage"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/types"
)

func setupRedis(t *testing.T) *redis.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	origin := storage.GlobalRedisSession
	storage.GlobalRedisSession = &storage.RedisSession{Client: client}
	t.Cleanup(func() { storage.GlobalRedisSession = origin })
	return client
}

func TestWebSocketSessionRequired(t *testing.T) {
	client := setupRedis(t)
	ctx := context.Background()

	podCtx := &types.PodContext{
		Username:    "user1",
		ProjectId:   "p1",
		ProjectCode: "proj1",
		ClusterId:   testClusterId,
	}
	wsSessionId, err := sessions.NewStore().WebSocketScope().Set(ctx, podCtx)
	require.NoError(t, err)
	openAPISessionId, err := sessions.NewStore().OpenAPIScope().Set(ctx, podCtx)
	require.NoError(t, err)

	// 直接写入一个已过期的 websocket session
	expiredSessionId := "expired"
	payload, err := json.Marshal(types.TimestampPodContext{
		PodContext: *podCtx,
		Timestamp:  time.Now().Add(-time.Hour).Unix(),
	})
	require.NoError(t, err)
	key := fmt.Sprintf("bcs::webconsole::sessions::%s", config.G.Base.RunEnv)
	require.NoError(t, client.HSet(ctx, key, "websocket:"+expiredSessionId, payload).Err())
	brokenSessionId := "broken"
	require.NoError(t, client.HSet(ctx, key, "websocket:"+brokenSessionId, "not-json").Err())

	var gotAuthCtx *AuthContext
	router := gin.New()
	router.POST("/api/sessions/:sessionId/upload/", WebSocketSessionRequired(), func(c *gin.Context) {
		gotAuthCtx = MustGetAuthContext(c)
		c.Status(http.StatusOK)
	})

	tests := []struct {
		name      string
		sessionId string
		wantCode  int
	}{
		{name: "valid websocket session", sessionId: wsSessionId, wantCode: http.StatusOK},
		{name: "openapi session not accepted", sessionId: openAPISessionId, wantCode: http.StatusUnauthorized},
		{name: "expired session", sessionId: expiredSessionId, wantCode: http.StatusUnauthorized},
		{name: "unknown session", sessionId: "not-exist", wantCode: http.StatusUnauthorized},
		{name: "broken session data", sessionId: brokenSessionId, wantCode: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotAuthCtx = nil
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+tt.sessionId+"/upload/", nil)
			router.ServeHTTP(w, req)

			assert.Equal(t, tt.wantCode, w.Code)
			if tt.wantCode == http.StatusUnauthorized {
				assert.Contains(t, w.Body.String(), "session_id不合法或已经过期")
			}
			if tt.wantCode != http.StatusOK {
				assert.Nil(t, gotAuthCtx, "未通过鉴权时不能进入 handler")
				return
			}
			require.NotNil(t, gotAuthCtx)
			require.NotNil(t, gotAuthCtx.BindSession)
			assert.Equal(t, tt.sessionId, gotAuthCtx.BindSession.SessionId)
			assert.Equal(t, "user1", gotAuthCtx.Username)
			assert.Equal(t, "p1", gotAuthCtx.ProjectId)
			assert.Equal(t, "proj1", gotAuthCtx.ProjectCode)
			assert.Equal(t, testClusterId, gotAuthCtx.ClusterId)
		})
	}
}

// TestWSSessionRequiredStoreDown Redis 不可用时不能返回 401, 避免客户端误以为需要重新获取 session
func TestWSSessionRequiredStoreDown(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	mr.Close()
	origin := storage.GlobalRedisSession
	storage.GlobalRedisSession = &storage.RedisSession{Client: redis.NewClient(&redis.Options{Addr: addr})}
	t.Cleanup(func() { storage.GlobalRedisSession = origin })

	called := false
	router := gin.New()
	router.POST("/api/sessions/:sessionId/upload/", WebSocketSessionRequired(), func(c *gin.Context) {
		called = true
	})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/any/upload/", nil))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.False(t, called)
}
