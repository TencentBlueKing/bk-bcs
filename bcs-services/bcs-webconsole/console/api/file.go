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
	"io"
	"mime"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	logger "github.com/Tencent/bk-bcs/bcs-common/common/blog"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/i18n"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/rest"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/types"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/route"
)

const (
	fileTransferUpload   = "upload"
	fileTransferDownload = "download"

	// defaultDownloadFileName 下载路径无法解析出文件名时使用
	defaultDownloadFileName = "download"
)

// UploadHandler 上传文件
//
// @Summary      上传文件到容器
// @Description  通过 websocket session 将文件上传到容器内指定路径（multipart/form-data），仅凭 session 鉴权，不依赖用户登入态
// @Tags         FileTransfer
// @Accept       multipart/form-data
// @Produce      json
// @Param        sessionId    path       string              true  "WebSocket Session ID"
// @Param        upload_path  formData   string              true  "容器内目标目录路径"
// @Param        file         formData   file                true  "要上传的文件"
// @Success      200          {object}   types.APIResponse   "上传成功"
// @Failure      400          {object}   types.APIResponse   "参数错误或上传失败"
// @Failure      401          {object}   types.APIResponse   "session 不存在或已过期"
// @Failure      500          {object}   types.APIResponse   "session 读取失败"
// @Router       /api/sessions/{sessionId}/upload/ [post]
// NOCC:golint/fnsize(设计如此:)
// nolint
func (s *service) UploadHandler(c *gin.Context) {
	podCtx := route.MustGetAuthContext(c).BindSession
	uploadPath := c.PostForm("upload_path")

	record := newFileTransferRecord(fileTransferUpload, podCtx, uploadPath)
	defer record.log()

	if uploadPath == "" {
		record.fail(errors.New("upload path is empty"))
		rest.APIError(c, i18n.T(c, "请先输入上传路径"))
		return
	}
	if err := checkTarExists(podCtx); err != nil {
		record.fail(err)
		rest.APIError(c, i18n.T(c, "目标容器未安装 tar，无法上传或下载文件"))
		return
	}
	err := checkFileExists(podCtx, uploadPath)
	if err != nil {
		record.fail(err)
		rest.APIError(c, i18n.T(c, "目标路径不存在"))
		return
	}
	err = checkPathIsDir(podCtx, uploadPath)
	if err != nil {
		record.fail(err)
		rest.APIError(c, i18n.T(c, "目标路径不存在"))
		return
	}
	file, err := c.FormFile("file")
	if err != nil {
		record.fail(err)
		logger.Errorf("get file from request failed, err: %s", err.Error())
		rest.APIError(c, i18n.T(c, "解析上传文件失败"))
		return
	}

	safeFileName, err := validateUploadFileName(file.Filename)
	if err != nil {
		record.fail(err)
		logger.Errorf("invalid upload file name %s, err: %s", file.Filename, err.Error())
		rest.APIError(c, i18n.T(c, "文件名不合法"))
		return
	}
	record.path = path.Join(uploadPath, safeFileName)
	record.size = file.Size

	opened, err := file.Open()
	if err != nil {
		record.fail(err)
		logger.Errorf("open file from request failed, err: %s", err.Error())
		rest.APIError(c, i18n.T(c, "解析上传文件失败"))
		return
	}
	defer opened.Close()

	reader, writer := io.Pipe()
	pe, err := podCtx.NewPodExec()
	if err != nil {
		record.fail(err)
		logger.Errorf("new pod exec failed, err: %s", err.Error())
		rest.APIError(c, i18n.T(c, "执行上传命令失败"))
		return
	}
	errChan := make(chan error, 1)
	// nolint
	go func(r io.Reader, pw *io.PipeWriter) {
		tarWriter := tar.NewWriter(writer)
		defer func() {
			tarWriter.Close() // nolint
			writer.Close()    // nolint
			close(errChan)
		}()
		e := tarWriter.WriteHeader(&tar.Header{
			Name: safeFileName,
			Size: file.Size,
			Mode: 0644,
		})
		if e != nil {
			logger.Errorf("writer tar header failed, err: %s", e.Error())
			errChan <- e
			return
		}
		_, e = io.Copy(tarWriter, opened)
		if e != nil {
			logger.Errorf("writer tar from opened file failed, err: %s", e.Error())
			errChan <- e
			return
		}
		errChan <- nil
	}(opened, writer)

	pe.Stdin = reader
	// 需要同时读取 stdout/stderr, 否则可能会 block 住
	pe.Stdout = &bytes.Buffer{}
	pe.Stderr = &bytes.Buffer{}

	pe.Command = []string{"tar", "-xmf", "-", "-C", uploadPath}
	pe.Tty = false

	if err = pe.Exec(); err != nil {
		record.fail(err)
		logger.Errorf("pod exec failed, err: %s", err.Error())
		rest.APIError(c, i18n.T(c, "执行上传命令失败"))
		return
	}

	err, ok := <-errChan
	if ok && err != nil {
		record.fail(err)
		logger.Errorf("writer to tar failed, err: %s", err.Error())
		rest.APIError(c, i18n.T(c, "文件上传失败"))
		return
	}

	rest.APIOK(c, i18n.T(c, "文件上传成功"), gin.H{})
}

// DownloadHandler 下载文件
//
// @Summary      从容器下载文件
// @Description  通过 websocket session 从容器内指定路径下载文件，返回文件流，仅凭 session 鉴权，不依赖用户登入态
// @Tags         FileTransfer
// @Accept       json
// @Produce      application/octet-stream
// @Param        sessionId      path      string  true  "WebSocket Session ID"
// @Param        download_path  query     string  true  "容器内文件路径"
// @Success      200            {file}    binary  "文件内容"
// @Failure      400            {object}  types.APIResponse  "参数错误或下载失败"
// @Failure      401            {object}  types.APIResponse  "session 不存在或已过期"
// @Failure      500            {object}  types.APIResponse  "session 读取失败"
// @Router       /api/sessions/{sessionId}/download/ [get]
func (s *service) DownloadHandler(c *gin.Context) {
	podCtx := route.MustGetAuthContext(c).BindSession
	downloadPath := c.Query("download_path")

	record := newFileTransferRecord(fileTransferDownload, podCtx, downloadPath)
	defer record.log()

	reader, writer := io.Pipe()
	// 提前返回时关闭读端, 避免容器内 tar 写入阻塞导致 goroutine 泄漏
	defer reader.Close() // nolint
	errChan := make(chan error, 1)
	go func() {
		defer close(errChan)
		pe, err := podCtx.NewPodExec()
		if err == nil {
			pe.Stdout = writer
			pe.Command = []string{"tar", "cf", "-", "--", downloadPath}
			pe.Stderr = &bytes.Buffer{}
			pe.Tty = false
			err = pe.Exec()
		}
		// 把执行错误透传给读端, err 为 nil 时读端收到 EOF
		writer.CloseWithError(err) // nolint
		errChan <- err
	}()
	tarReader := tar.NewReader(reader)
	header, err := tarReader.Next()
	if err != nil {
		record.fail(err)
		rest.APIError(c, i18n.T(c, "复制文件流失败"))
		return
	}
	fileName := downloadPath[strings.LastIndex(downloadPath, "/")+1:]
	if fileName == "" {
		fileName = defaultDownloadFileName
	}
	c.Header("Access-Control-Expose-Headers", "Content-Disposition")
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName}))
	c.Header("X-File-Name", fileName)
	c.Header("Content-Transfer-Encoding", "binary")
	c.Header("Cache-Control", "no-cache")
	size, err := io.Copy(c.Writer, tarReader)
	record.size = size
	if err != nil {
		record.fail(err)
		return
	}
	// 响应头已发出, 远端失败只能记录到日志
	if err = waitDownloadExec(header, tarReader, reader, errChan); err != nil {
		record.fail(err)
	}
}

// waitDownloadExec 读完 tar 流剩余部分, 返回远端 tar 命令的执行结果
// 只有单个普通文件才算下载成功, 目录、软链接等只会下载到空文件
func waitDownloadExec(header *tar.Header, tarReader *tar.Reader, stream io.Reader, errChan <-chan error) error {
	if header.Typeflag != tar.TypeReg {
		return errors.Errorf("download path is not a regular file, type=%c", header.Typeflag)
	}
	if _, err := tarReader.Next(); err != io.EOF {
		if err == nil {
			return errors.New("download path contains multiple entries")
		}
		return err
	}
	// tar 结束块之后还有对齐填充, 读完才能让远端命令正常退出
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return err
	}
	return <-errChan
}

// CheckDownloadHandler 下载文件预检查
//
// @Summary      下载文件预检查
// @Description  在正式下载前检查容器内文件是否存在、是否为目录、是否超过大小限制（webconsole.file_size_limit_mb，默认 30MB），仅凭 websocket session 鉴权
// @Tags         FileTransfer
// @Accept       json
// @Produce      json
// @Param        sessionId      path      string              true  "WebSocket Session ID"
// @Param        download_path  query     string              true  "容器内文件路径"
// @Success      200            {object}  types.APIResponse   "检查结果（passed=true 表示可下载）"
// @Failure      400            {object}  types.APIResponse   "请求失败"
// @Failure      401            {object}  types.APIResponse   "session 不存在或已过期"
// @Failure      500            {object}  types.APIResponse   "session 读取失败"
// @Router       /api/sessions/{sessionId}/download/check/ [get]
func (s *service) CheckDownloadHandler(c *gin.Context) {
	podCtx := route.MustGetAuthContext(c).BindSession
	downloadPath := c.Query("download_path")

	// 检查都返回200, 具体错误在 CheckPassed 中处理
	msg := "check done"

	if err := checkTarExists(podCtx); err != nil {
		rest.APIOK(c, msg, types.CheckPassed{
			Passed: false,
			Detail: err.Error(),
			Reason: i18n.T(c, "目标容器未安装 tar，无法上传或下载文件"),
		})
		return
	}

	if err := checkFileExists(podCtx, downloadPath); err != nil {
		rest.APIOK(c, msg, types.CheckPassed{
			Passed: false,
			Detail: err.Error(),
			Reason: i18n.T(c, "目标文件不存在"),
		})
		return
	}

	if err := checkPathIsDir(podCtx, downloadPath); err == nil {
		rest.APIOK(c, msg, types.CheckPassed{
			Passed: false,
			Detail: "",
			Reason: i18n.T(c, "暂不支持文件夹下载"),
		})
		return
	}

	sizeLimitMB := config.G.WebConsole.FileSizeLimitMB
	if err := checkFileSize(podCtx, downloadPath, int64(sizeLimitMB)*FileSizeUnitMb); err != nil {
		rest.APIOK(c, msg, types.CheckPassed{
			Passed: false,
			Detail: err.Error(),
			Reason: i18n.T(c, "文件不能超过%dMB", sizeLimitMB),
		})
		return
	}

	data := types.CheckPassed{Passed: true}
	rest.APIOK(c, msg, data)
}

// fileTransferRecord 文件传输日志
type fileTransferRecord struct {
	action string
	podCtx *types.PodContext
	path   string
	size   int64
	start  time.Time
	err    error
}

func newFileTransferRecord(action string, podCtx *types.PodContext, filePath string) *fileTransferRecord {
	return &fileTransferRecord{action: action, podCtx: podCtx, path: filePath, start: time.Now()}
}

func (r *fileTransferRecord) fail(err error) {
	r.err = err
}

func (r *fileTransferRecord) log() {
	result, errMsg := "success", ""
	if r.err != nil {
		result, errMsg = "failed", r.err.Error()
	}
	logger.Infof("webconsole file transfer, action=%s, result=%s, username=%s, session_id=%s, project_id=%s, "+
		"cluster_id=%s, namespace=%s, pod_name=%s, container_name=%s, path=%q, size=%d, duration=%s, err=%q",
		r.action, result, r.podCtx.Username, maskSessionId(r.podCtx.SessionId), r.podCtx.ProjectId,
		r.podCtx.ClusterId, r.podCtx.Namespace, r.podCtx.PodName, r.podCtx.ContainerName, r.path, r.size,
		time.Since(r.start), errMsg)
}

// maskSessionId session id 是文件传输与 ws 连接的凭证, 日志中只保留前缀
func maskSessionId(sessionId string) string {
	const visibleLen = 8
	if len(sessionId) <= visibleLen {
		return "***"
	}
	return sessionId[:visibleLen] + "***"
}

func validateUploadFileName(fileName string) (string, error) {
	if fileName == "" || !utf8.ValidString(fileName) {
		return "", errors.Errorf("invalid file name")
	}
	if filepath.IsAbs(fileName) || strings.Contains(fileName, "/") || strings.Contains(fileName, "\\") ||
		strings.Contains(fileName, "..") {
		return "", errors.Errorf("invalid file name %s", fileName)
	}
	for _, r := range fileName {
		if unicode.IsControl(r) {
			return "", errors.Errorf("invalid file name %s", fileName)
		}
	}
	baseName := filepath.Base(fileName)
	if baseName != fileName || baseName == "." || baseName == string(filepath.Separator) {
		return "", errors.Errorf("invalid file name %s", fileName)
	}
	return baseName, nil
}

func checkTarExists(podCtx *types.PodContext) error {
	pe, err := podCtx.NewPodExec()
	if err != nil {
		return err
	}
	if len(podCtx.Commands) == 0 || podCtx.Commands[0] == "" {
		return errors.New("shell command is empty")
	}
	pe.Command = []string{podCtx.Commands[0], "-c", "command -v tar >/dev/null 2>&1"}
	pe.Stdout = &bytes.Buffer{}
	pe.Stderr = &bytes.Buffer{}
	pe.Tty = false
	return pe.Exec()
}

// test 命令不支持 "--", 一元操作符后的参数固定按操作数解析, 不存在选项注入
func checkPathIsDir(podCtx *types.PodContext, filePath string) error {
	pe, err := podCtx.NewPodExec()
	if err != nil {
		return err
	}
	pe.Command = []string{"test", "-d", filePath}
	pe.Stdout = &bytes.Buffer{}
	pe.Stderr = &bytes.Buffer{}
	pe.Tty = false
	return pe.Exec()
}

func checkFileExists(podCtx *types.PodContext, filePath string) error {
	pe, err := podCtx.NewPodExec()
	if err != nil {
		return err
	}
	pe.Command = []string{"test", "-e", filePath}
	pe.Stdout = &bytes.Buffer{}
	pe.Stderr = &bytes.Buffer{}
	pe.Tty = false
	return pe.Exec()
}

func checkFileSize(podCtx *types.PodContext, filePath string, sizeLimit int64) error {
	pe, err := podCtx.NewPodExec()
	if err != nil {
		return err
	}
	pe.Command = []string{"stat", "-c", "%s", "--", filePath}
	stdout := &bytes.Buffer{}
	pe.Stdout = stdout
	pe.Stderr = &bytes.Buffer{}
	pe.Tty = false
	err = pe.Exec()
	if err != nil {
		return err
	}
	// 解析文件大小, stdout 会返回 \r\n 或者 \n
	sizeText := strings.TrimSuffix(stdout.String(), "\n")
	sizeText = strings.TrimSuffix(sizeText, "\r")
	size, err := strconv.ParseInt(sizeText, 10, 64)
	if err != nil {
		return err
	}
	if size > sizeLimit {
		return errors.Errorf("file size %d > %d", size, sizeLimit)
	}
	return nil
}
