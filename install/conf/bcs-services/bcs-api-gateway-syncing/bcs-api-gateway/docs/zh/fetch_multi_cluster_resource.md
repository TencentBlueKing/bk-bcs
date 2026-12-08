### 描述

跨集群获取指定类型（`kind`）的原生资源列表，用于集群总览、多集群资源检索等场景。该接口需要用户认证，且只返回用户有项目权限的集群数据。

### 路径参数
| 参数名称    | 参数类型 | 必选 | 描述 |
| ----------- | -------- | ---- | ---- |
| projectCode | string   | 是   | 项目英文名 |
| kind        | string   | 是   | 资源类型，如 `Pod`、`Deployment`、`Node` |

### 调用示例
```sh
curl -X POST -H 'x-bkapi-authorization: {"bk_ticket": "xxx", "bk_app_code": "xxx", "bk_app_secret": "***"}' --insecure \
'https://bcs-api-gateway.apigw.com/prod/clusterresources/v1/projects/testproject/multi_cluster_resources/Pod'
```
