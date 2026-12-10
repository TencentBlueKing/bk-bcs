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
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type tarEntry struct {
	name     string
	typeflag byte
	content  string
}

func buildTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	tw := tar.NewWriter(buf)
	for _, e := range entries {
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name: e.name, Typeflag: e.typeflag, Size: int64(len(e.content)), Mode: 0644,
		}))
		_, err := tw.Write([]byte(e.content))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	// 模拟 GNU tar 按 10240 字节对齐的填充
	buf.Write(make([]byte, 10240-buf.Len()%10240))
	return buf.Bytes()
}

func TestWaitDownloadExec(t *testing.T) {
	execErr := errors.New("tar: a.txt: file changed as we read it")

	tests := []struct {
		name    string
		entries []tarEntry
		execErr error
		wantErr string
	}{
		{name: "single regular file",
			entries: []tarEntry{{name: "a.txt", typeflag: tar.TypeReg, content: "hello"}}},
		{name: "remote tar exit with error",
			entries: []tarEntry{{name: "a.txt", typeflag: tar.TypeReg, content: "hello"}},
			execErr: execErr, wantErr: execErr.Error()},
		{name: "directory",
			entries: []tarEntry{{name: "dir/", typeflag: tar.TypeDir}, {name: "dir/a.txt", typeflag: tar.TypeReg, content: "x"}},
			wantErr: "not a regular file"},
		{name: "symlink",
			entries: []tarEntry{{name: "link", typeflag: tar.TypeSymlink}},
			wantErr: "not a regular file"},
		{name: "multiple entries",
			entries: []tarEntry{{name: "a.txt", typeflag: tar.TypeReg}, {name: "b.txt", typeflag: tar.TypeReg}},
			wantErr: "multiple entries"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := bytes.NewReader(buildTar(t, tt.entries...))
			errChan := make(chan error, 1)
			errChan <- tt.execErr

			tarReader := tar.NewReader(stream)
			header, err := tarReader.Next()
			require.NoError(t, err)
			_, err = io.Copy(io.Discard, tarReader)
			require.NoError(t, err)

			err = waitDownloadExec(header, tarReader, stream, errChan)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				assert.Zero(t, stream.Len(), "tar 流需要全部读完")
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
