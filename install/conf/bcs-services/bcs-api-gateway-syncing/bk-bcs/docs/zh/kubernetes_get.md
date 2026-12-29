### 描述

查询集群 Kubernetes 资源

调用集群的 Kubernetes API 查询资源，支持 list、watch、查看日志和 exec/attach（WebSocket）。在路径后拼接 Kubernetes API 路径，如 api/v1/namespaces/default/pods。需要用户有对应集群或命名空间的权限。

### 请求方法与路径

`GET /clusters/{clusterID}/`

### 认证

需要认证应用和用户，支持使用个人令牌访问。

### 请求参数

| 参数名称 | 参数位置 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- | --- |
| clusterID | path | string | 是 | 集群 ID |

### 调用示例

```sh
curl -X GET 'http://bkapi.example.com/api/bk-bcs/prod/clusters/{clusterID}/' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```
