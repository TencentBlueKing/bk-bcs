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
	"fmt"
	"time"

	"github.com/Tencent/bk-bcs/bcs-common/pkg/otel/trace/constants"
	"github.com/Tencent/bk-bcs/bcs-common/pkg/otel/trace/utils"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.10.0"
	"go.opentelemetry.io/otel/trace"
)

// FileTransferMiddleware 文件传输链路追踪, 只记录状态码、字节数和耗时
// 请求和响应正文是文件内容, 不能读取或缓存, 否则大文件会占满内存且内容会写入 trace
func FileTransferMiddleware() gin.HandlerFunc {
	tracer := otel.GetTracerProvider().Tracer(constants.TracerName)
	propagator := otel.GetTextMapPropagator()

	return func(c *gin.Context) {
		startTime := time.Now()

		savedCtx := c.Request.Context()
		defer func() {
			c.Request = c.Request.WithContext(savedCtx)
		}()

		ctx := savedCtx
		if c.Request.Header.Get(constants.Traceparent) != "" {
			ctx = propagator.Extract(ctx, propagation.HeaderCarrier(c.Request.Header))
		} else {
			requestID := c.Request.Header.Get(constants.RequestIDHeaderKey)
			ctx = utils.ContextWithRequestID(ctx, requestID)
		}

		spanName := c.FullPath()
		if spanName == "" {
			spanName = fmt.Sprintf("HTTP %s route not found", c.Request.Method)
		}

		commonAttrs := semconv.NetAttributesFromHTTPRequest("tcp", c.Request)
		commonAttrs = append(commonAttrs, attribute.String("component", "http"))
		ctx, span := tracer.Start(ctx, spanName,
			trace.WithAttributes(commonAttrs...),
			trace.WithAttributes(semconv.EndUserAttributesFromHTTPRequest(c.Request)...),
			trace.WithAttributes(semconv.HTTPServerAttributesFromHTTPRequest(ServiceName, c.FullPath(), c.Request)...),
			trace.WithSpanKind(trace.SpanKindServer),
		)
		defer span.End()

		c.Request = c.Request.WithContext(ctx)
		propagator.Inject(ctx, propagation.HeaderCarrier(c.Writer.Header()))

		c.Next()

		status := c.Writer.Status()
		span.SetAttributes(semconv.HTTPAttributesFromHTTPStatusCode(status)...)
		span.SetAttributes(
			attribute.Int64("request_size", c.Request.ContentLength),
			attribute.Int("response_size", c.Writer.Size()),
			attribute.String("elapsed_time", time.Since(startTime).String()),
		)
		spanStatus, spanMessage := semconv.SpanStatusFromHTTPStatusCode(status)
		span.SetStatus(spanStatus, spanMessage)
		if len(c.Errors) > 0 {
			span.SetAttributes(attribute.String("gin.errors", c.Errors.String()))
		}
	}
}
