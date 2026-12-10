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

package web

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	gintrace "github.com/Tencent/bk-bcs/bcs-common/pkg/otel/trace/gin"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"

	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/config"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/i18n"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/metrics"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/podmanager"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/repository"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/rest"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/console/tracing"
	"github.com/Tencent/bk-bcs/bcs-services/bcs-webconsole/route"
)

type service struct {
	opts *route.Options
}

// NewRouteRegistrar xxx
func NewRouteRegistrar(opts *route.Options) route.Registrar {
	return service{opts: opts}
}

// RegisterRoute xxx
func (s service) RegisterRoute(router gin.IRouter) {
	web := router.Use(route.WebAuthRequired(), gintrace.Middleware(tracing.ServiceName))

	// 跳转 URL
	web.GET("/user/perm_request/", metrics.RequestCollect("UserPermRequestRedirect"), route.APIAuthRequired(),
		route.TenantCheck(), s.UserPermRequestRedirect)

	// html 页面
	web.GET("/projects/:projectId/clusters/:clusterId/*action", metrics.RequestCollect("IndexPage"), s.IndexPageHandler)
	web.GET("/projects/:projectId/mgr/", metrics.RequestCollect("MgrPage"), s.MgrPageHandler)
	web.GET("/portal/container/", metrics.RequestCollect("ContainerGatePage"), s.ContainerGatePageHandler)
	web.GET("/portal/cluster/", metrics.RequestCollect("ClusterGatePage"), s.ClusterGatePageHandler)
	web.GET("/replay/files", metrics.RequestCollect("ReplayFilesPage"),
		route.APIAuthRequired(), route.ManagersRequired(), s.ReplayFoldersPageHandler)
	web.GET("/replay/files/:folder", metrics.RequestCollect("ReplayFilesPage"),
		route.APIAuthRequired(), route.ManagersRequired(), s.ReplayFilesPageHandler)
	web.GET("/replay/:folderName/:fileName", metrics.RequestCollect("ReplayDetailPage"),
		route.APIAuthRequired(), route.ManagersRequired(), s.ReplayDetailPageHandler)
	web.GET("/play", s.PlayHandler)
	// 公共接口, 如 metrics, healthy, ready, pprof 等
	web.GET("/-/healthy", s.HealthyHandler)
	web.GET("/-/ready", s.ReadyHandler)
	web.GET("/metrics", metrics.PromMetricHandler())
}

// ReplayFilesPageHandler 回放文件
func (s *service) ReplayFilesPageHandler(c *gin.Context) {
	folderName := c.Param("folder")
	storage, err := repository.NewProvider(config.G.Repository.StorageType)
	if err != nil {
		rest.APIError(c, fmt.Sprintf("Init storage err: %v\n", err))
		return
	}
	fileNames, err := storage.ListFile(c, folderName)
	if err != nil {
		rest.APIError(c, fmt.Sprintf("List storage files err: %v\n", err))
		return
	}
	// 按照时间逆序排
	sort.Slice(fileNames, func(i, j int) bool {
		return fileNames[i].FileName > fileNames[j].FileName
	})
	data := gin.H{
		"folder_name":     folderName,
		"file_names":      fileNames,
		"SITE_STATIC_URL": s.opts.RoutePrefix,
	}
	c.HTML(http.StatusOK, "replay.html", data)
}

// ReplayFoldersPageHandler 回放文件目录
func (s *service) ReplayFoldersPageHandler(c *gin.Context) {
	storage, err := repository.NewProvider(config.G.Repository.StorageType)
	if err != nil {
		rest.APIError(c, fmt.Sprintf("Init storage err: %v", err))
		return
	}
	folderNames, err := storage.ListFolders(c, "")
	if err != nil {
		rest.APIError(c, fmt.Sprintf("List storage folder err: %v", err))
		return
	}

	// 根据日期倒序排，无效的日期排最后
	folderNames = sortByDateDesc(folderNames)

	data := gin.H{
		"folder_names":    folderNames,
		"SITE_STATIC_URL": s.opts.RoutePrefix,
	}
	c.HTML(http.StatusOK, "replay.html", data)
}

// ReplayDetailPageHandler 回放终端记录文件
func (s service) ReplayDetailPageHandler(c *gin.Context) {
	folder := c.Param("folderName")
	file := c.Param("fileName")

	data := fmt.Sprintf("%s%s/play?folderName=%s&fileName=%s", config.G.Web.Host, s.opts.RoutePrefix, folder, file)

	res := gin.H{
		"data":            data,
		"SITE_STATIC_URL": s.opts.RoutePrefix,
	}
	c.HTML(http.StatusOK, "asciinema.html", res)
}

func (s *service) PlayHandler(c *gin.Context) {
	folder := c.Query("folderName")
	file := c.Query("fileName")
	filePath := path.Join(folder, file)
	storage, err := repository.NewProvider(config.G.Repository.StorageType)
	if err != nil {
		rest.APIError(c, fmt.Sprintf("Init storage err: %v\n", err))
		return
	}
	resp, err := storage.DownloadFile(c, filePath)
	if err != nil {
		rest.APIError(c, fmt.Sprintf("Download storage file err: %v\n", err))
		return
	}

	defer resp.Close()
	c.Writer.Header().Set("Content-Type", "application/x-asciicast")
	c.Writer.Header().Set("Cache-Control", "max-age=0, private, must-revalidate")
	io.Copy(c.Writer, resp)
}

// IndexPageHandler index 页面
func (s *service) IndexPageHandler(c *gin.Context) {
	// action 参数解析成url，取里面的参数
	action := c.Param("action")
	if action != "" && action != "/" {
		rawQuery, errParse := url.Parse(action)
		// url parse err为空的情况进行参数处理，不为空的则不处理
		if errParse == nil {
			c.Request.URL.RawQuery = rawQuery.RawQuery
		}
	}
	projectId := c.Param("projectId")
	clusterId := c.Param("clusterId")
	consoleQuery := new(podmanager.ConsoleQuery)
	_ = c.BindQuery(consoleQuery)

	// 权限申请Url
	promRequestQuery := url.Values{}
	promRequestQuery.Set("project_id", projectId)
	promRequestQuery.Set("cluster_id", clusterId)
	promRequestQuery.Set("namespace", route.GetNamespace(c))
	promRequestUrl := path.Join(s.opts.RoutePrefix, "/user/perm_request") + "/" + "?" + promRequestQuery.Encode()

	// webconsole Url
	sessionUrl := path.Join(s.opts.RoutePrefix, fmt.Sprintf("/api/projects/%s/clusters/%s/session", projectId,
		clusterId)) + "/"

	encodedQuery := consoleQuery.MakeEncodedQuery()
	if encodedQuery != "" {
		sessionUrl = fmt.Sprintf("%s?%s", sessionUrl, encodedQuery)
	}

	settings := map[string]string{
		"SITE_STATIC_URL":      s.opts.RoutePrefix,
		"COMMON_EXCEPTION_MSG": "",
	}
	language, download := i18n.T(c, "zh"), i18n.T(c, "下载")

	data := gin.H{
		"title":            clusterId,
		"session_url":      sessionUrl,
		"perm_request_url": promRequestUrl,
		"guide_doc_links":  config.G.WebConsole.GuideDocLinks,
		"project_id":       projectId,
		"cluster_id":       clusterId,
		"settings":         settings,
		"Language":         language,
		"download":         download,
		"file_size_limit":  config.G.WebConsole.FileSizeLimitMB,
	}

	c.HTML(http.StatusOK, "index.html", data)
}

// MgrPageHandler 多集群页面
func (s *service) MgrPageHandler(c *gin.Context) {
	projectId := c.Param("projectId")
	lang := c.Query("lang")

	settings := map[string]string{"SITE_URL": s.opts.RoutePrefix}

	// 权限申请Url
	promRequestQuery := url.Values{}
	promRequestQuery.Set("project_id", projectId)
	promRequestUrl := path.Join(s.opts.RoutePrefix, "/user/perm_request") + "/" + "?" + promRequestQuery.Encode()

	data := gin.H{
		"settings":         settings,
		"project_id":       projectId,
		"perm_request_url": promRequestUrl,
		"Language":         lang,
	}

	c.HTML(http.StatusOK, "mgr.html", data)
}

// ContainerGatePageHandler 开放的页面WebConsole页面
func (s *service) ContainerGatePageHandler(c *gin.Context) {
	sessionId := c.Query("session_id")
	containerName := c.Query("container_name")

	if containerName == "" {
		containerName = "--"
	}

	sessionUrl := path.Join(s.opts.RoutePrefix, fmt.Sprintf("/api/portal/sessions/%s/", sessionId)) + "/"
	lang, download := i18n.T(c, "zh"), i18n.T(c, "下载")
	sessionUrl = fmt.Sprintf("%s?lang=%s", sessionUrl, lang)

	settings := map[string]string{
		"SITE_STATIC_URL":      s.opts.RoutePrefix,
		"COMMON_EXCEPTION_MSG": "",
	}

	data := gin.H{
		"title":           containerName,
		"session_url":     sessionUrl,
		"settings":        settings,
		"Language":        lang,
		"download":        download,
		"file_size_limit": config.G.WebConsole.FileSizeLimitMB,
	}

	c.HTML(http.StatusOK, "index.html", data)
}

// ClusterGatePageHandler 开放的页面WebConsole页面
func (s *service) ClusterGatePageHandler(c *gin.Context) {

}

// HealthyHandler xxx
//
// @Summary      健康检查
// @Description  服务存活探针，返回 OK 表示服务正常运行
// @Tags         System
// @Produce      plain
// @Success      200  {string}  string  "OK"
// @Router       /-/healthy [get]
func (s *service) HealthyHandler(c *gin.Context) {
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte("OK"))
}

// ReadyHandler xxx
//
// @Summary      就绪检查
// @Description  服务就绪探针，返回 OK 表示服务已就绪可接收流量
// @Tags         System
// @Produce      plain
// @Success      200  {string}  string  "OK"
// @Router       /-/ready [get]
func (s *service) ReadyHandler(c *gin.Context) {
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte("OK"))
}

// 根据日期倒序排，无效的日期排最后
func sortByDateDesc(folderNames []string) []string {
	type folder struct {
		date time.Time
		name string
	}

	folers := lo.Map(folderNames, func(item string, _ int) folder {
		v := strings.Trim(item, "/")
		date, err := time.Parse(time.DateOnly, v)
		if err != nil {
			date = time.Time{}
		}
		return folder{date: date, name: v}
	})

	// 按照时间逆序排
	sort.Slice(folers, func(i, j int) bool {
		// 时间一致, 按名称排序
		if folers[i].date.Equal(folers[j].date) {
			return folers[i].name > folers[j].name
		}

		return folers[i].date.After(folers[j].date)
	})

	names := lo.Map(folers, func(item folder, _ int) string {
		return item.name
	})
	return names
}
