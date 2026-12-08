### 描述

查询集群事件（POST 传参）

### 请求方法与路径

`POST /clusterresources/api/v1/projects/{projectCode}/clusters/{clusterID}/events`

### 认证

需要认证应用和用户，支持使用个人令牌访问。

### 请求参数

| 参数名称 | 参数位置 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- | --- |
| projectCode | path | string | 是 | 项目英文名 |
| clusterID | path | string | 是 | 集群 ID |

### 调用示例

```sh
curl -X POST 'http://bkapi.example.com/api/bk-bcs/prod/clusterresources/api/v1/projects/{projectCode}/clusters/{clusterID}/events' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```

### 响应示例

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
