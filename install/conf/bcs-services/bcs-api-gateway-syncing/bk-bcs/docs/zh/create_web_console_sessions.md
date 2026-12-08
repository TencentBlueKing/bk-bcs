### 描述

以当前认证用户申请容器 webconsole session_id

### 请求方法与路径

`POST /v4/webconsole/api/portal/projects/{project_id_or_code}/clusters/{cluster_id}/web_console/sessions/`

### 认证

需要认证应用和用户，支持使用个人令牌访问。

### 请求参数

| 参数名称 | 参数位置 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- | --- |
| project_id_or_code | path | string | 是 | 项目 ID 或英文名 |
| cluster_id | path | string | 是 | 集群 ID |

### 请求体

| 字段 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- |
| container_id | string | 否 | 容器 ID，与 namespace、pod_name、container_name 组合至少提供一种 |
| namespace | string | 否 | 命名空间 |
| pod_name | string | 否 | Pod 名称 |
| container_name | string | 否 | 容器名称 |
| command | string | 否 | 自定义 WebConsole 启动命令 |
| conn_idle_timeout | integer | 否 | 空闲超时（分钟），0 或未设置时使用服务默认值 |
| session_timeout | integer | 否 | 会话有效期（分钟），0 或未设置时使用服务默认值 |
| ws_acquire | boolean | 否 | 是否返回 websocket_url |

### 调用示例

```sh
curl -X POST 'http://bkapi.example.com/api/bk-bcs/prod/v4/webconsole/api/portal/projects/{project_id_or_code}/clusters/{cluster_id}/web_console/sessions/' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}' \
  -H 'Content-Type: application/json' \
  -d '{
  "container_id": "",
  "namespace": "",
  "pod_name": "",
  "container_name": "",
  "command": "",
  "conn_idle_timeout": 0,
  "session_timeout": 0,
  "ws_acquire": false
}'
```
