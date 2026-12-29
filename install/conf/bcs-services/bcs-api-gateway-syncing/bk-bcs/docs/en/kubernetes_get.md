### Description

Query Kubernetes resources of a cluster

Calls the Kubernetes API of a cluster. Queries resources, including list, watch, logs, and exec/attach (WebSocket). Append the Kubernetes API path to the request path, such as api/v1/namespaces/default/pods. The user needs permissions on the cluster or namespace.

### Method and Path

`GET /clusters/{clusterID}/`

### Authentication

Both the app and the user are verified. Personal access tokens are supported.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| clusterID | path | string | Yes | Cluster ID |

### Request Example

```sh
curl -X GET 'http://bkapi.example.com/api/bk-bcs/prod/clusters/{clusterID}/' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```
