### Description

List clusters of a business

Query all clusters of the specified CMDB business, including cluster ID, name, and status. Suitable for finding clusters by business ID or enumerating the clusters managed by a business. businessID (path parameter) and operator are required; business maintainer permission is checked for the operator. Returns the list of clusters, each with clusterID, name, type, and current status. (App-only)

### Method and Path

`GET /system/clustermanager/v1/business/{businessID}/clusters`

### Authentication

Only the app is verified; the user is not verified.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| businessID | path | string | Yes | Business ID |
| operator | query | string | Yes | Operator |

### Request Example

```sh
curl -X GET 'http://bkapi.example.com/api/bk-bcs/prod/system/clustermanager/v1/business/{businessID}/clusters?operator={operator}' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***"}'
```
