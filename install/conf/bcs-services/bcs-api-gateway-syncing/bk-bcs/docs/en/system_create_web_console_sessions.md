### Description

Apply for a container web console session_id on behalf of the operator

### Method and Path

`POST /system/webconsole/api/portal/projects/{project_id_or_code}/clusters/{cluster_id}/web_console/sessions/`

### Authentication

Only the app is verified; the user is not verified.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| project_id_or_code | path | string | Yes | Project ID or project code |
| cluster_id | path | string | Yes | Cluster ID |

### Request Body

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| operator | string | Yes | User of the terminal session |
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
curl -X POST 'http://bkapi.example.com/api/bk-bcs/prod/system/webconsole/api/portal/projects/{project_id_or_code}/clusters/{cluster_id}/web_console/sessions/' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***"}' \
  -H 'Content-Type: application/json' \
  -d '{
  "operator": ""
}'
```
