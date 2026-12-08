### 描述

获取指定命名空间下的单个 Pod 详情。该接口需要用户认证，且用户需具备项目查看权限；独立集群需属于该项目，共享集群需已分配给该项目。

### 路径参数
| 参数名称  | 参数类型 | 必选 | 描述 |
| --------- | -------- | ---- | ---- |
| projectID | string   | 是   | 项目 ID |
| clusterID | string   | 是   | 集群 ID |
| namespace | string   | 是   | 命名空间 |
| name      | string   | 是   | Pod 名称 |

### 调用示例
```sh
curl -X GET -H 'x-bkapi-authorization: {"bk_ticket": "xxx", "bk_app_code": "xxx", "bk_app_secret": "***"}' --insecure \
'https://bcs-api-gateway.apigw.com/prod/clusterresources/v1/projects/xxx/clusters/BCS-K8S-00000/namespaces/default/workloads/pods/nginx-7d9c6b5f4-abcde'
```
