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

package tracing

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestFileTransferMiddleware 只记录字节数等元信息, 请求和响应正文原样透传且不进入 span
func TestFileTransferMiddleware(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	originProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(originProvider) })

	const reqBody = "upload-file-content"
	const respBody = "download-file-content"

	var gotReqBody string
	router := gin.New()
	router.POST("/api/sessions/:sessionId/upload/", FileTransferMiddleware(), func(c *gin.Context) {
		b, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		gotReqBody = string(b)
		c.String(http.StatusOK, respBody)
	})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/s1/upload/", strings.NewReader(reqBody)))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, reqBody, gotReqBody)
	assert.Equal(t, respBody, w.Body.String())

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	assert.Equal(t, "/api/sessions/:sessionId/upload/", spans[0].Name())

	attrs := map[string]string{}
	for _, kv := range spans[0].Attributes() {
		value := kv.Value.Emit()
		assert.NotContains(t, value, reqBody)
		assert.NotContains(t, value, respBody)
		attrs[string(kv.Key)] = value
	}
	assert.Equal(t, "19", attrs["request_size"])
	assert.Equal(t, "21", attrs["response_size"])
	assert.Equal(t, "200", attrs["http.status_code"])
}
