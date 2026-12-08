### 描述

查询业务下集群列表

查询指定 CMDB 业务下所有集群的列表，包含集群 ID、名称和状态信息。 适用于需要根据业务 ID 查找对应集群或枚举业务管理的集群的场景。 需要提供 businessID（路径参数），按当前认证用户校验业务运维权限。 返回集群列表，每条包含 clusterID、名称、类型和当前状态。

### 请求方法与路径

`GET /clustermanager/v1/business/{businessID}/clusters`

### 认证

需要认证应用和用户，支持使用个人令牌访问。

### 请求参数

| 参数名称 | 参数位置 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- | --- |
| businessID | path | string | 是 | 业务 ID |

### 调用示例

```sh
curl -X GET 'http://bkapi.example.com/api/bk-bcs/prod/clustermanager/v1/business/{businessID}/clusters' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```
