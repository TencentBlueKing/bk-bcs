### Description

Query cluster events (parameters passed via POST)

### Method and Path

`POST /clusterresources/api/v1/projects/{projectCode}/clusters/{clusterID}/events`

### Authentication

Both the app and the user are verified. Personal access tokens are supported.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| projectCode | path | string | Yes | Project code |
| clusterID | path | string | Yes | Cluster ID |

### Request Example

```sh
curl -X POST 'http://bkapi.example.com/api/bk-bcs/prod/clusterresources/api/v1/projects/{projectCode}/clusters/{clusterID}/events' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```

### Response Example

```json
{
    "result": true,
    "code": 0,
    "message": "success",
    "data": [
        {
            "env": "k8s",
            "kind": "Pod",
            "level": "Warning",
            "component": "kubelet",
            "type": "BackOff",
            "describe": "Back-off restarting failed container",
            "clusterId": "BCS-K8S-00000",
            "eventTime": "2026-01-01T00:00:00Z",
            "extraInfo": {
                "name": "nginx-7d9c6b5f4-abcde",
                "namespace": "default",
                "kind": "Pod"
            }
        }
    ],
    "total": 1
}
```
