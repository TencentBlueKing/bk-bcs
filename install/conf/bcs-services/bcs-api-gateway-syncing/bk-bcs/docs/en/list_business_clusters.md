### Description

List clusters of a business

Query all clusters of the specified CMDB business, including cluster ID, name, and status. Suitable for finding clusters by business ID or enumerating the clusters managed by a business. businessID (path parameter) is required; business maintainer permission is checked for the authenticated user. Returns the list of clusters, each with clusterID, name, type, and current status.

### Method and Path

`GET /clustermanager/v1/business/{businessID}/clusters`

### Authentication

Both the app and the user are verified. Personal access tokens are supported.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| businessID | path | string | Yes | Business ID |

### Request Example

```sh
curl -X GET 'http://bkapi.example.com/api/bk-bcs/prod/clustermanager/v1/business/{businessID}/clusters' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```
