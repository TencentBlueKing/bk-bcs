### Description

Update Kubernetes resources of a project cluster (including shared clusters)

Calls the Kubernetes API of a project cluster (including shared clusters). Partially updates resources, such as kubectl apply updates, edit, scale, label, annotate, and rollout restart. Append the Kubernetes API path to the request path, such as api/v1/namespaces/default/pods. The user needs permissions on the cluster or namespace. Shared clusters must use this API and can only access namespaces of the project.

### Method and Path

`PATCH /projects/{projectIDOrCode}/clusters/{clusterID}/`

### Authentication

Both the app and the user are verified. Personal access tokens are supported.

### Request Parameters

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| projectIDOrCode | path | string | Yes | Project ID or project code |
| clusterID | path | string | Yes | Cluster ID |

### Request Example

```sh
curl -X PATCH 'http://bkapi.example.com/api/bk-bcs/prod/projects/{projectIDOrCode}/clusters/{clusterID}/' \
  -H 'X-Bkapi-Authorization: {"bk_app_code": "xxx", "bk_app_secret": "***", "bk_ticket": "***"}'
```
