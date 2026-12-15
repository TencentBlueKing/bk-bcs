# 5.0.4 起 sync_apigw_resources 支持 --allow-route-change（按同名 operationId 原地迁移资源路由），
# 且全部调用切到网关 v2 同步接口，目标网关需支持 v2。
FROM hub.bktencent.com/blueking/apigw-manager:5.0.4

# 基础镜像在资源版本发布成功后同步 MCP Server。
ENV ENABLE_SYNC_MCP_SERVERS=true
# 默认同步新网关 bk-bcs；同步旧网关时将这些变量覆盖为 /data/bcs-api-gateway 下的路径。
ENV BK_APIGW_NAME=bk-bcs \
    definition_file=/data/bk-bcs/definition.yaml \
    resources_file=/data/bk-bcs/resources.yaml \
    BK_APIGW_RESOURCE_DOCS_BASE_DIR=/data/bk-bcs/docs

COPY bk-bcs /data/bk-bcs
COPY bcs-api-gateway /data/bcs-api-gateway
