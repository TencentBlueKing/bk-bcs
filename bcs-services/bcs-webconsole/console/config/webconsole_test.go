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

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func TestFileSizeLimitMB(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    int
		wantErr bool
	}{
		{name: "default when not configured", content: "mode: internal", want: defaultFileSizeLimitMB},
		{name: "override", content: "file_size_limit_mb: 100", want: 100},
		{name: "zero is invalid", content: "file_size_limit_mb: 0", want: 0, wantErr: true},
		{name: "negative is invalid", content: "file_size_limit_mb: -1", want: -1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &WebConsoleConf{}
			require.NoError(t, c.Init())
			require.NoError(t, yaml.Unmarshal([]byte(tt.content), c))

			assert.Equal(t, tt.want, c.FileSizeLimitMB)
			assert.Equal(t, tt.wantErr, c.ValidateFileSizeLimit() != nil)
		})
	}
}
