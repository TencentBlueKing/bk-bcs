### 描述

更新项目集群 Kubernetes 资源（含共享集群）

调用项目下集群（含共享集群）的 Kubernetes API 部分更新资源，如 kubectl apply 更新、edit、scale、label、annotate、rollout restart。在路径后拼接 Kubernetes API 路径，如 api/v1/namespaces/default/pods。需要用户有对应集群或命名空间的权限。共享集群必须使用该接口，只能访问项目下的命名空间。

### 请求方法与路径

`PATCH /projects/{projectIDOrCode}/clusters/{clusterID}/`

### 认证

需要认证应用和用户，支持使用个人令牌访问。

### 请求参数

| 参数名称 | 参数位置 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- | --- |
| projectIDOrCode | path | string | 是 | 项目 ID 或英文名 |
| clusterID | path | string | 是 | 集群 ID |

### 调用示例

```sh
curl -X PATCH 'http://bkapi.example.com/api/bk-bcs/prod/projects/{projectIDOrCode}/clusters/{clusterID}/' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```
