### Description

Apply for a container web console session_id as the authenticated user

### Method and Path

`POST /v4/webconsole/api/portal/projects/{project_id_or_code}/clusters/{cluster_id}/web_console/sessions/`

### Authentication

Both the app and the user are verified. Personal access tokens are supported.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| project_id_or_code | path | string | Yes | Project ID or project code |
| cluster_id | path | string | Yes | Cluster ID |

### Request Body

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| container_id | string | No | Container ID; provide at least one of this or the combination of namespace, pod_name, and container_name |
| namespace | string | No | Namespace |
| pod_name | string | No | Pod name |
| container_name | string | No | Container name |
| command | string | No | Custom WebConsole startup command |
| conn_idle_timeout | integer | No | Idle timeout (minutes); the service default is used when 0 or not set |
| session_timeout | integer | No | Session validity period (minutes); the service default is used when 0 or not set |
| ws_acquire | boolean | No | Whether to return websocket_url |

### Request Example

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
