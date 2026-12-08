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

package sessions

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/storage"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/types"
)

func setupRedis(t *testing.T) {
	t.Helper()
	mr := miniredis.RunT(t)
	origin := storage.GlobalRedisSession
	storage.GlobalRedisSession = &storage.RedisSession{Client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	t.Cleanup(func() { storage.GlobalRedisSession = origin })
}

// putSession 直接写入指定时间戳的 session, 用于构造过期数据
func putSession(t *testing.T, rs *redisStore, id string, podCtx types.PodContext, timestamp time.Time) {
	t.Helper()
	payload, err := json.Marshal(types.TimestampPodContext{PodContext: podCtx, Timestamp: timestamp.Unix()})
	require.NoError(t, err)
	require.NoError(t, rs.client.HSet(context.Background(), rs.key, rs.cacheKey(id), payload).Err())
}

func TestGet(t *testing.T) {
	setupRedis(t)
	ctx := context.Background()

	id, err := NewStore().WebSocketScope().Set(ctx, &types.PodContext{Username: "user1", SessionTimeout: 10})
	require.NoError(t, err)

	podCtx, err := NewStore().WebSocketScope().Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "user1", podCtx.Username)

	_, err = NewStore().OpenAPIScope().Get(ctx, id)
	assert.ErrorIs(t, err, redis.Nil, "session 不能跨作用域读取")

	_, err = NewStore().WebSocketScope().Get(ctx, "not-exist")
	assert.ErrorIs(t, err, redis.Nil)
}

func TestGetExpired(t *testing.T) {
	setupRedis(t)
	ctx := context.Background()
	rs := NewStore().WebSocketScope()

	tests := []struct {
		name    string
		podCtx  types.PodContext
		age     time.Duration
		wantErr error
	}{
		{name: "custom timeout not expired", podCtx: types.PodContext{SessionTimeout: 10}, age: 5 * time.Minute},
		{name: "custom timeout expired", podCtx: types.PodContext{SessionTimeout: 10}, age: 11 * time.Minute,
			wantErr: ErrSessionExpired},
		{name: "default timeout not expired", podCtx: types.PodContext{}, age: 20 * time.Minute},
		{name: "default timeout expired", podCtx: types.PodContext{}, age: 31 * time.Minute,
			wantErr: ErrSessionExpired},
		{name: "max timeout not expired", podCtx: types.PodContext{SessionTimeout: types.MaxSessionTimeout},
			age: 23 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			putSession(t, rs, tt.name, tt.podCtx, time.Now().Add(-tt.age))

			_, err := rs.Get(ctx, tt.name)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
		})
	}
}
