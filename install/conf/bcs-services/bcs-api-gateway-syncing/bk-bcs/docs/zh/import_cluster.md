### 描述

导入用户Cluster任务

导入用户集群(支持多云集群导入功能: 集群ID/kubeConfig)。

### 请求方法与路径

`POST /clustermanager/v1/cluster/import`

### 认证

需要认证应用和用户，支持使用个人令牌访问。

### 请求参数

无

### 请求体

| 字段 | 类型 | 必选 | 描述 |
| --- | --- | --- | --- |
| area | object | 否 |  |
| area.bkCloudID | integer | 否 | 云区域 ID |
| area.bkCloudName | string | 否 | 云区域名称 |
| labels | map<string, string> | 否 |  |
| region | string | 否 | 集群所在地域 |
| creator | string | 是 | 创建人 |
| version | string | 否 | 导入集群版本信息 |
| provider | string | 是 | 云模版ID, 集群所属云进行流程管理 |
| accountID | string | 否 | 导入集群关联的cloud凭证信息, 可以为空; 当为空时, 可以通过cloud获取cloud凭证信息 |
| cloudMode | object | 否 | 云provider导入集群模式 |
| cloudMode.inter | boolean | 否 | 默认外网方式导入, 为true时候以内网方式导入. 该字段仅对云导入生效 |
| cloudMode.cloudID | string | 否 | 云集群ID(例如: 腾讯云: cls-xxx) |
| cloudMode.nodeIps | string[] | 否 | 集群Master或者节点IP列表, 需要提前纳管至蓝鲸平台 |
| cloudMode.kubeConfig | string | 否 | 集群kubeConfig文件 |
| cloudMode.resourceGroup | string | 否 | 集群所在的资源组(azure云) |
| clusterID | string | 否 | 集群ID，例如BCS-K8S-000000(手动录入信息时直接指定clusterID,自动导入会默认生成集群ID) |
| extraInfo | map<string, string> | 否 |  |
| is_shared | boolean | 否 | 是否为共享集群,默认false |
| projectID | string | 是 | BCS 项目唯一标识，32 位十六进制字符串（如 MD5）。与 projectCode 区别：projectID 为 API 内部标识，projectCode 为人类可读的项目英文编码。 |
| businessID | string | 是 | CMDB业务ID |
| engineType | string | 是 | 引擎类型，默认k8s |
| manageType | string | 否 | 集群管理类型，公有云时生效，MANAGED_CLUSTER(云上托管集群)，默认是 INDEPENDENT_CLUSTER(独立集群，自行维护) |
| clusterName | string | 是 | 集群名称 |
| clusterType | string | 是 | 集群类型, 例如[federation, single], federation表示为联邦集群，single表示独立集群，默认为single |
| description | string | 否 | 集群简要描述 |
| environment | string | 是 | 集群环境, 例如[prod, debug, stag] |
| isExclusive | boolean | 是 | 是否为业务独占集群,默认为true |
| networkType | string | 否 | 集群网络类型(underlay/overlay),默认是overlay |
| extraClusterID | string | 否 | 导入集群的额外集群ID标识信息,默认时空值 |
| clusterCategory | string | 否 | 集群类别，主要用于区分该集群是否是自建、导入(builder/importer), 默认是自建 |

### 调用示例

```sh
curl -X POST 'http://bkapi.example.com/api/bk-bcs/prod/clustermanager/v1/cluster/import' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}' \
  -H 'Content-Type: application/json' \
  -d '{
  "clusterName": "",
  "provider": "",
  "projectID": "",
  "businessID": "",
  "environment": "",
  "engineType": "",
  "isExclusive": false,
  "clusterType": "",
  "creator": ""
}'
```
