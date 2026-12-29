# BCS 网关资源同步镜像

该镜像打包 BCS 网关资源、文档及 MCP Server 配置，在部署时注册网关、发布资源版本，并同步 MCP Server。

镜像内有两个网关的定义，镜像默认同步新网关：

| 目录 | 网关 | 说明 |
| ---- | ---- | ---- |
| `/data/bk-bcs/` | `bk-bcs`（默认） | 新网关，按资源区分用户态与应用态；新接口只加到这里 |
| `/data/bcs-api-gateway/` | `bcs-api-gateway` | 旧网关，资源冻结（只减不增），只有社区版 1.31 同步，1.32 移除 |

旧网关冻结的例外：为兼容仍走旧网关的调用方，把 `bk-bcs` 中调用方需要的 cluster-resources 用户态接口同步补到了旧网关 —— `get_events_by_post`（POST 查集群事件）、`list_po`、`get_po`、`fetch_multi_cluster_resource`，逐个与 `bk-bcs` 同名资源的对外路径、后端路径、tag 保持一致（用户态、不公开、不可申请）。除这几个资源外旧网关不再新增资源。

事件与多集群资源接口的 tag 两个网关统一为 `ClusterResources`：`get_events` / `get_events_by_post` 从 `Cluster` 改为 `ClusterResources`（旧网关因此新增 `ClusterResources` 分组，目前含上述 5 个资源），两个网关共享资源的 tag 保持一致（测试 `test_shared_resources_keep_legacy_tags` 校验）。

## 环境变量依赖


| 变量名                        | 说明                            | 样例                                    |
| ----------------------------- | ------------------------------- | --------------------------------------- |
| BK_APIGW_NAME                 | 网关名称（也用于生成 MCP Server 名称），镜像默认 `bk-bcs` | bk-bcs |
| definition_file               | 网关定义文件，镜像默认 `/data/bk-bcs/definition.yaml` | /data/bcs-api-gateway/definition.yaml |
| resources_file                | 网关资源文件，镜像默认 `/data/bk-bcs/resources.yaml` | /data/bcs-api-gateway/resources.yaml |
| BK_APIGW_RESOURCE_DOCS_BASE_DIR | 资源文档目录，镜像默认 `/data/bk-bcs/docs` | /data/bcs-api-gateway/docs |
| SYNC_APIGW_RESOURCES_ARGS     | 同步资源的参数，为空时默认 `--delete`（删除镜像内没有的资源）；保留存量资源时设为不含 `--delete` 的非空值；需要原地迁移资源路由时追加 `--allow-route-change` | -v 1 / --delete --allow-route-change |
| BKAPI_DESCRIPTION             | 网关描述                        |                                         |
| BK_API_URL_TMPL               | 网关 API 地址模板               | http://bkapi.example.com/api/{api_name} |
| BK_APP_CODE                   | 应用                            | bcs                                     |
| BK_APP_SECRET                 | 应用密钥                        |                                         |
| BKAPI_RELEASE_VERSION         | 网关版本号(推荐使用 appVersion) | 1.0.0                                   |
| BKAPI_RELEASE_COMMENT         | 网关版本说明                    |                                         |
| BKAPI_STAGE_NAME              | 网关环境（stage）名称，仅 `bk-bcs` 网关支持，为空时默认 `prod` | uat |
| BKAPI_STAGE_HOST              | 网关环境的后端地址，网关把请求转发到该地址 | http://bcs-app.svc                      |
| CREATE_VERSION_AND_RELEASE_APIGW_ARGS | 发布版本的参数，为空时不带 `--generate-sdks` 并发布到网关下全部环境（5.0.4 起不再有 `--generate-sdks` 默认值）；多环境共用网关时需加 `--generate-sdks -s <环境名>` | --generate-sdks -s uat |
| BK_API_GRANT_PERMISSIONS_APPS | 资源和 MCP 主动授权应用，多个以逗号分隔；按网关维度授权，包括 `system_` 应用态资源 | bk_apigateway,bcs-agent |
| BK_APP_TENANT_ID              | 【多租户】租户ID                 | system or ""                           |
| ENABLE_SYNC_MCP_SERVERS       | 是否同步 MCP，镜像默认 `true`；设为 `false` 仅跳过同步，不关闭已存在的 MCP | true |
| BK_APIGW_MANAGER_ENABLE_SSL_VERIFY | 是否校验网关 HTTPS 证书（基础镜像 5.0.4 起），默认开启；显式设为 `false` 时关闭 | false |
| BKAPI_MCP_SERVER_IS_PUBLIC    | MCP Server 是否公开，仅 `bk-bcs` 网关支持；为空时公开，非 `true` 时不公开 | false |

## Helm chart 集成

声明一个 Job，在部署时通过镜像拉起容器，使用镜像默认命令 `sync-apigateway.sh`（或显式指定该命令）进行同步，每个 Job 同步一个网关：

- 新网关 `bk-bcs`：使用镜像默认值，不需要设置 `BK_APIGW_NAME` 和文件路径。
- 旧网关 `bcs-api-gateway`（社区版 1.31 并存期间）：设置 `BK_APIGW_NAME=bcs-api-gateway`，并把 `definition_file`、`resources_file`、`BK_APIGW_RESOURCE_DOCS_BASE_DIR` 设为 `/data/bcs-api-gateway/` 下的路径。

`bcs-api-gateway` chart 中两个网关分别在 `migration.bk-bcs`、`migration.bcs-api-gateway` 下配置，各自用 `enabled` 控制是否同步。

升级镜像时必须同时升级 chart：旧 chart 的 Job 只设置了 `BK_APIGW_NAME=bcs-api-gateway`，会把新网关的资源同步到旧网关，同步默认带 `--delete`，会删除旧网关上的其他资源。
同步资源默认带 `--delete`，以镜像内资源为准，删除网关上镜像内没有的资源。网关资源由部署侧维护、比仓库多的环境，需将 `SYNC_APIGW_RESOURCES_ARGS` 设为不含 `--delete` 的非空值（如 `-v 1`；为空时基础脚本仍默认带 `--delete`），保留存量资源，只新增或更新镜像内的资源。`bcs-api-gateway` chart 通过 `migration.<网关名>.overrideResources: false` 设置。
**运行成功后，会在 /data/apigateway.pub 中生成网关公钥，可以验证网关请求。**

### 资源路由迁移（--allow-route-change）

基础镜像 5.0.4 起，`sync_apigw_resources` 新增默认关闭的 `--allow-route-change`：允许按同名 `operationId` 原地修改资源的请求方法或路径，并保留资源 ID 与已有授权。镜像通过 `SYNC_APIGW_RESOURCES_ARGS` 传入该参数，`bcs-api-gateway` chart 对应 `migration.<网关名>.allowRouteChange`。

- 开启顺序不能反：先在目标环境部署支持 `allow_route_change` 请求字段与 `data.route_changes` 响应的服务端，再开启开关。服务端不支持时，SDK 会先标记待发版再以错误退出，Job 直接失败。
- 保留 `--delete` 时需显式写出：`SYNC_APIGW_RESOURCES_ARGS="--delete --allow-route-change"`（`overrideResources: true` 时 chart 会自动带上 `--delete`）；只迁移不删除时可设为 `--allow-route-change`。
- 只有 `operationId` 相同才被识别为同一资源，同名仅用于查找候选；资源名由 `operationId` 中的连字符转下划线得到。迁移前确认新旧操作的业务含义与授权范围一致——资源级授权按资源 ID 查询，复用 ID 会让已有授权延续到新操作。
- 新 `method + path` 已被其他资源占用、或同批另一条记录已精确匹配同一旧资源时，服务端在写入前拒绝整批请求（HTTP 400），即使同时带 `--delete`。
- 导入只更新编辑态资源，发版到目标环境后才生效。资源都显式配置了 `backend.method` / `backend.path`，后端调用不受前端路由变更影响；但调用方需改用新的请求方法和路径。
- 同步日志会输出 `API gateway resource route changed: {name}: {old_method} {old_path} -> {new_method} {new_path}`，据此核对实际迁移的资源。
- 旧网关 `bcs-api-gateway` 资源冻结（只减不增），默认不开启该开关。

### 多环境共用 bk-bcs 网关

多套 BCS 环境可以共用一个 `bk-bcs` 网关，每套环境对应网关下的一个环境（stage）：

- 设置 `BKAPI_STAGE_NAME`（如 `uat`、`debug`、`prod`）和 `BKAPI_STAGE_HOST`（该环境 BCS 网关对网关可达的地址），同步时只创建或更新该环境的后端地址和 MCP Server，不影响其他环境。
- 发布时必须设置 `CREATE_VERSION_AND_RELEASE_APIGW_ARGS="--generate-sdks -s <环境名>"`；不带 `-s` 时会把版本发布到网关下全部环境。`bcs-api-gateway` chart 按 `migration.bk-bcs.BKAPI_STAGE_NAME` 自动设置。
- 资源、授权和网关公钥是网关级的，各环境共享：只应由一个环境（通常是正式环境）以 `overrideResources: true` 同步资源，其他环境设为 `false`，避免带 `--delete` 互相删除资源。资源版本是发布时网关上全部资源的快照，某个环境发布时也会带上其他环境已同步到网关的资源。

## bk-bcs 网关资源

| 类型 | 资源名 | 对外路径 | 后端路径 | 网关配置 |
| ---- | ------ | -------- | -------- | -------- |
| 用户态 | `xxx` | 与旧网关一致 | `/bcsapi/v4/{module}/...` | 校验应用和用户（`userVerifiedRequired: true`） |
| 应用态 | `system_xxx` | `/system/...` | `/bcsapi/v4/system/{module}/...` | 只校验应用；不公开、不可申请 |

- 旧网关的资源按接口归类为用户态、应用态或双态（同时注册 `xxx` 和 `system_xxx`）：系统回调、平台级全量数据、无用户上下文的自动化接口为应用态；有用户上下文的周边系统一律走用户态。
- webconsole 开放接口为双态：用户态 `create_web_console_sessions` 以网关认证的用户创建会话，请求体没有 `operator`、`viewers`；应用态 `system_create_web_console_sessions` 以 `operator` 指定会话用户，不校验 webconsole 应用白名单。两者都不支持 `viewers`。
- bcs-ui 调用而旧网关没有的接口注册为用户态资源，不公开、不可申请。只声明了路径参数，请求参数后续补充。
- 只有 MCP Server 引用的资源和 Kubernetes API 资源公开（`isPublic: true`）且可申请权限（`allowApplyPermission: true`），其余资源（包括旧网关迁来的公开资源）都不公开；MCP 增减资源时需同步调整 `isPublic`。
- 不注册整模块转发资源，除下文 Kubernetes API 资源外，所有资源 `matchSubpath: false`。federation-manager、mesh-manager、platform-manager 的接口暂不加入。
- 每个资源都有中英文文档（`bk-bcs/docs/zh`、`bk-bcs/docs/en`），由 `tools/gen_bk_bcs_docs.py` 根据 `resources.yaml` 生成，不要手工修改。文档包含描述、请求参数、请求体字段和调用示例；旧网关文档中有响应示例的资源会带上该示例。资源的 `descriptionEn` 为英文标题。
- 新增或修改资源后：先执行 `python tools/gen_bk_bcs_docs.py --extract` 列出未翻译的中文文本，把译文加入 `tools/bk_bcs_docs_en.yaml`，再执行 `python tools/gen_bk_bcs_docs.py` 重新生成文档。测试会校验文档与资源定义一致、没有缺少翻译。

### Kubernetes API 资源

以网关认证的用户身份访问集群的 Kubernetes 原生 API（如 client-go、kubectl 使用个人令牌调用），按请求方法拆成资源，分别授权：

| 对外路径 | 资源名 | 适用集群 |
| -------- | ------ | -------- |
| `/clusters/{clusterID}/` | `kubernetes_{get,post,put,patch,delete}` | 集群 |
| `/projects/{projectIDOrCode}/clusters/{clusterID}/` | `project_kubernetes_{get,post,put,patch,delete}` | 项目下集群，**共享集群必须使用该路径** |

- 只有用户态：`userVerifiedRequired: true`，不提供 `system_` 应用态资源；公开、可申请权限，可由 BCS 管理员按资源授权，只读应用只授权 `*_get`。不接入 MCP。
- `matchSubpath: true`，子路径为 Kubernetes API 路径（如 `api/v1/namespaces/default/pods`），后端路径与对外路径一致，对应 BCS 网关的 `/clusters/*`、`/projects/*` 路由（`bkbcs-auth` + `bcs-dynamic-route`）。
- 全部方法都开启 WebSocket（exec、attach 等升级请求；kubectl 等客户端可能用 GET 或 POST 发起升级）；`kubectl apply` 更新、`edit`、`scale` 等使用 PATCH。
- 后端超时取网关允许的最大值 600 秒；watch、`logs -f` 超时或网关断开 WebSocket 空闲连接后由客户端重连。
- 鉴权：BCS 网关 `bkbcs-auth` 插件只接受 `kid=bk-bcs` 并用 `bk-bcs` 公钥验签的 `X-Bkapi-JWT`，要求 `user.verified`，忽略请求中的 BCS token，以 JWT 中的用户名和租户调用 user-manager 按权限中心鉴权（共享集群按 URL 中的项目校验命名空间归属）。用户名和租户都与 BCS 管理员一致时直接放行。请求路径必须严格符合上表格式，否则拒绝；`/version`、`/api`、`/apis`、`/openapi`、`/healthz` 等只读非资源请求不鉴权，`/metrics`、`/logs` 等其他非资源请求按集群域权限鉴权。BCS 网关需在 `bkbcs-auth` 插件配置 `bkapigw_jwt_verify_key_map.bk-bcs`（网关公钥）。

### 授权

- 与旧网关相同，`grant_permissions` 按网关维度授权给 `BK_APP_CODE` 和 `BK_API_GRANT_PERMISSIONS_APPS`，这些应用可访问全部资源，包括 `system_` 应用态资源。只把可信的平台应用配置到该变量。
- 其他应用的应用态授权由 BCS 管理员评审后在网关管理端按资源处理，并设置有效期。

## MCP Server

- `definition.yaml` 使用 `spec_version: 2`，在 `stages[].mcp_servers` 下声明 MCP。两个网关声明相同的三个服务；`bk-bcs` 的 MCP 只能引用用户态资源。
- 每个环境按资源域创建三个服务，最终名称为 `{BK_APIGW_NAME}-{stage}-{name}`；新网关 `prod` 环境为 `bk-bcs-prod-project`、`bk-bcs-prod-cluster`、`bk-bcs-prod-deploy`（`bcs-bkai-syncing` 已引用这三个名称），其他环境把 `prod` 换成对应环境名；在网关管理端获取实际访问地址：
  - `project`（`蓝鲸容器平台-项目查询`，**3 个工具**，只读）：有权限的项目列表、项目详情、项目关联业务。
  - `cluster`（`蓝鲸容器平台-集群管理`，**26 个工具**）：项目集群与共享集群、命名空间查询、节点查询及上下架/驱逐/标签/污点/注解、节点池查询/创建及弹性伸缩开关、集群任务查询与重试/跳过。
  - `deploy`（`蓝鲸容器平台-部署服务`，**26 个工具**）：Helm 仓库/Chart/Release 查询与安装/升级/回滚/卸载，模板文件查询、预览与部署。
- `resources.yaml` 中的其余资源（创建/导入集群、节点增删、项目与变量管理、集群组件、监控、操作记录、WebConsole 等）不接入 MCP。新增资源时需判断归属哪个服务；测试按资源 `tags` 校验每个服务只包含本域资源（`MCP_SERVER_TAGS`）。
- 使用 `streamable_http` 协议，默认启用、**公开**（网关用户可在 MCP 市场看到并申请；`bk-bcs` 网关可将 `BKAPI_MCP_SERVER_IS_PUBLIC` 设为 `false` 改为不公开），分类均含 `Official`（官方资源），另按资源域分别为 `ConfigManagement`（配置管理，项目查询）、`Automation`（运维自动化，集群管理）、`DevOps`（持续交付，部署服务）；中文名遵循 `{产品名称}-{资源名称}` 规范；写操作工具也会对外展示。
- 开启 OAuth2 公开客户端（`bk_app_code=public`）和个人客户端（个人 token，`bk_app_code=personal`）授权，用户可直接以个人身份调用，需 API 网关 >= 1.23.2。后端仍需校验调用方身份与项目/集群权限。
- 工具名与 `resources.yaml` 中的 `operationId` 一致，包括现有的 `list_template_vaiables` 拼写；新增或删除资源时需同步维护清单。
- 集群管理包含节点上下架/驱逐/标签/污点/注解、创建节点池、弹性伸缩开关、任务重试/跳过等**写操作**；部署服务包含部署模板、安装/升级/回滚/卸载 Release 等**写操作**。智能体接入时应按需选择工具并为高风险操作设置人工确认，不能仅依赖提示词限制。
- MCP 授权与 API 资源授权是两个独立步骤，配置为两者都授权给 `BK_APP_CODE` 和 `BK_API_GRANT_PERMISSIONS_APPS` 中的应用。后端仍需校验调用方身份与项目/集群权限。
- AIDEV 等调用方需使用上述最终 MCP 名称，并单独完成平台侧所需授权。

### 发布前检查

1. 目标 API 网关需支持 MCP Server 同步及 `streamable_http` 协议。
2. **更新 `BKAPI_RELEASE_VERSION`**，使新增的请求 Schema 发布到目标环境的生效版本。不要使用 `--no-pub` 跳过发布后仍开启 MCP 同步。
3. 基础镜像为 `apigw-manager:5.0.4`（5.0 起全部同步接口切到网关 v2，目标网关需支持 v2），其默认脚本在 `create_version_and_release_apigw` 成功后执行 `sync_apigw_stage_mcp_servers`，无需自定义同步脚本。MCP 同步失败会使 Job 失败。
4. 同步后在网关管理端确认项目查询、集群管理、部署服务的工具数量分别为 3、26、26，授权应用列表正确，再使用已授权调用方进行联调。同步配置本身不保证目标部署中的每个后端接口可用。
5. 同步只创建或更新 `definition.yaml` 中声明的服务，旧的 `{BK_APIGW_NAME}-prod-mcp`、`{BK_APIGW_NAME}-prod-mcp-readonly` 如已存在，需在网关管理端手动停用或删除，并通知调用方切换。

### 请求参数维护

- Project、Cluster、Cluster Resources 和 Helm 的参数依据仓库内对应服务的 Swagger/proto 补齐；路径参数名保留网关现有占位符，JSON body 不重复要求路径字段。
- 从网关 MCP 导出版本补充的项目、命名空间、变量、集群管理、集群组件及 Helm 接口，资源名统一为 snake_case，文档来自对应导出文档；公共路径参数引用 `components.parameters`，请求体定义放在 `components.schemas`。
- 监控工具声明 `X-Tenant-Project-Code`、`X-Operator` 和 Prometheus 查询参数；GET/POST 均通过 URL 查询参数传值（后端支持 `ParseForm`），不将 POST 查询误声明为 JSON body。`match[]` 使用可重复的数组参数。
- 只有确实无业务请求参数的 `projects_for_iam`（新网关为 `system_projects_for_iam`）设置 `noneSchema: true`。不能用该字段绕过有参数接口的 Schema 配置。
- 操作记录过滤参数以 `SearchActivitiesForm` 为准（如 `resource_type`、`activity_type`）。WebConsole 请求体依据已有接口文档及 `OpenQuery` 定义，不把应用密钥或 token 暴露为模型输入参数。

## 本地构建与校验

在仓库根目录执行（校验不会访问线上网关）：

```bash
make api-gateway-syncing

docker build -t bcs-api-gateway-syncing:local \
  install/conf/bcs-services/bcs-api-gateway-syncing

python3.11 -m venv /tmp/bcs-apigw-check
/tmp/bcs-apigw-check/bin/pip install \
  -r install/conf/bcs-services/bcs-api-gateway-syncing/tests/requirements.txt
PYTHONDONTWRITEBYTECODE=1 /tmp/bcs-apigw-check/bin/python -m unittest discover \
  -s install/conf/bcs-services/bcs-api-gateway-syncing/tests -v
```

测试覆盖：

- 旧网关（`test_mcp_config.py`）：OpenAPI 格式与引用、资源与文档的一致性、MCP 按资源域拆分、路径参数、无参声明、监控参数、请求体、默认授权策略，以及资源名集合不超出 `tests/data/bcs-api-gateway-frozen-resources.txt`。
- 新网关（`test_bk_bcs_gateway.py`）：后端路径 `/bcsapi/v4/system/` 只出现在 `system_` 资源上，`system_` 资源不公开、不可申请、不验用户，其余资源必须验用户并开启个人令牌访问；除 Kubernetes API 资源外禁止 `matchSubpath`，Kubernetes API 资源按方法齐全、只验用户态、公开、可申请权限、超时取最大值；请求路径无网关判定的路径冲突；旧网关资源都已归类，后端路径不变；新增资源不公开、不可申请；只有 MCP 引用的资源和 Kubernetes API 资源公开且可申请；每个资源都有英文描述，中英文文档与生成结果一致；MCP 只引用用户态资源；授权应用与 MCP 授权一致；环境名取自 `BKAPI_STAGE_NAME`，为空时为 `prod`；MCP 是否公开取自 `BKAPI_MCP_SERVER_IS_PUBLIC`，为空时公开；镜像默认同步新网关。

## 参考

- [apigw-manager](https://github.com/TencentBlueKing/bkpaas-python-sdk/tree/master/sdks/apigw-manager)
- [MCP Server 配置说明](https://github.com/TencentBlueKing/bkpaas-python-sdk/blob/master/sdks/apigw-manager/docs/sync_apigateway.md#14-mcp-server-配置说明)
