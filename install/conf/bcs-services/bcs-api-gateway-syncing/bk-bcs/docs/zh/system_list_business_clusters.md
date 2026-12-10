### 描述

查询业务下集群列表

查询指定 CMDB 业务下所有集群的列表，包含集群 ID、名称和状态信息。 适用于需要根据业务 ID 查找对应集群或枚举业务管理的集群的场景。 需要提供 businessID（路径参数）和 operator，按 operator 校验业务运维权限。 返回集群列表，每条包含 clusterID、名称、类型和当前状态。（应用态）

### 请求方法与路径

`GET /system/clustermanager/v1/business/{businessID}/clusters`

### 认证

只认证应用，不认证用户。

### 请求参数

| 参数名称 | 参数位置 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- | --- |
| businessID | path | string | 是 | 业务 ID |
| operator | query | string | 是 | 操作者 |

### 调用示例

```sh
curl -X GET 'http://bkapi.example.com/api/bk-bcs/prod/system/clustermanager/v1/business/{businessID}/clusters?operator={operator}' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***"}'
```
