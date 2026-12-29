-- * Tencent is pleased to support the open source community by making Blueking Container Service available.
-- Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
-- Licensed under the MIT License (the "License"); you may not use this file except
-- in compliance with the License. You may obtain a copy of the License at
-- http://opensource.org/licenses/MIT
-- Unless required by applicable law or agreed to in writing, software distributed under
-- the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
-- either express or implied. See the License for the specific language governing permissions and
-- limitations under the License.
--
local BKUserCli = require("apisix.plugins.bkbcs-auth.bkbcs")
local bcs_jwt = require("apisix.plugins.bcs-auth.jwt")
local resty_jwt = require("resty.jwt")
local core = require("apisix.core")
local ngx = ngx
local ngx_decode_base64 = ngx.decode_base64
local attr = {}

local APIGW_JWT_HEADER = "X-Bkapi-JWT"
-- bk-bcs 蓝鲸网关 JWT 的 kid, 只支持用户态
local BKBCS_GATEWAY = "bk-bcs"
local TENANT_ID_REGEX = "^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$"
-- 仅清理 bk-bcs 用户态请求，身份只来自已验签的网关 JWT
local BKBCS_UNTRUSTED_HEADERS = {
    "X-Bcs-Username", "X-Bcs-Client", "X-Project-Username", "X-BCS-Operator", "Authorization", APIGW_JWT_HEADER,
}
-- k8s apiserver 身份模拟请求头前缀, 转发时使用集群管理员凭证, 必须清除
local IMPERSONATE_HEADER_PREFIX = "impersonate-"
local token_user_map_cache = core.lrucache.new(
    {
        ttl = 300,
        count = 1000,
    }
)

local schema = {
    type = "object",
    properties = {
        bkbcs_auth_endpoints = {
            description = "bkbcs auth endpoint",
            type = "string",
            minLength = 1,
            maxLength = 125,
        },
        module = {
            description = "bk bcs module name",
            type = "string",
            minLength = 2,
            maxLength = 64,
        },
        token = {
            description = "token for auth module api request",
            type = "string",
            minLength = 16,
            maxLength = 64,
            pattern = "^[0-9a-zA-Z-.]+$",
        },
        retry_count = {
            description = "auth retry time when http request failed",
            type = "number",
            minimum = 1,
            maxnum = 3,
        },
        timeout = {
            description = "timeout seconds for request to auth module",
            type = "number",
            minimum = 1,
            maxnum = 10,
            default = 10,
        },
        keepalive = {
            description = "keepalive seconds for request to auth module",
            type = "number",
            minimum = 1,
            maxnum = 60,
            default = 60,
        },
        redis_host = {
            type = "string",
            description = "redis for bcs-auth plugin: host",
        },
        redis_port = {
            type = "integer",
            default = 6379,
            description = "redis for bcs-auth plugin: port",
        },
        redis_password = {
            type = "string",
            description = "redis for bcs-auth plugin: password",
        },
        redis_database = {
            type = "integer",
            default = 0,
            description = "redis for bcs-auth plugin: database num",
        },
        bkapigw_jwt_verify_key_map = {
            type = "object",
            description = "jwt verify keys for bkapigw, indexed by gateway name (jwt kid)",
        },
    },
    required = {
        "bkbcs_auth_endpoints",
        "module",
    },
    additionalProperties = false,
}

local attr_schema = {
    type = "object",
    properties = {
        gateway_token = {
            type = "string",
            description = "token for auth module api request",
        },
        usermanager_upstream_name = {
            type = "string",
            default = "usermanager",
            description = "upstream name for usermanager",
        },
    },
}

local plugin_name = "bkbcs-auth"

local _M = {
    version = 0.1,
    priority = 2788,
    name = plugin_name,
    schema = schema,
}

function _M.check_schema(conf)
    local ok, err = core.schema.check(schema, conf)
    if not ok then
        return false, err
    end
    return true, nil
end

local function get_username_from_redis(token, conf, ctx)
    local jwt_str = bcs_jwt:get_jwt_from_redis(
        {
            user_token = token,
        }, conf, ctx, "bcs_auth:token:", false
    )
    if not jwt_str then
        return nil, ""
    end
    local jwt_obj = resty_jwt:load_jwt(jwt_str)
    if not jwt_obj then
        core.log.error("load jwt from jwt token failed, jwt token:" .. jwt_str)
        return nil, ""
    end
    return jwt_obj.payload
end

-- 清除外部请求不允许设置的请求头
local function clear_untrusted_headers(apictx, headers)
    for _, header in ipairs(headers) do
        core.request.set_header(apictx, header, nil)
    end
end

local function clear_impersonate_headers(apictx)
    for name, _ in pairs(ngx.req.get_headers(0, true)) do
        if string.lower(name):sub(1, #IMPERSONATE_HEADER_PREFIX) == IMPERSONATE_HEADER_PREFIX then
            core.request.set_header(apictx, name, nil)
        end
    end
end

-- 校验 bk-bcs 蓝鲸网关 JWT, 返回已认证的用户信息
-- 只处理 kid=bk-bcs 的 JWT, 其他网关或没有 JWT 时返回 nil, 走原有 BCS token 逻辑
-- @return userinfo, status, body: userinfo 为 nil 且 status 非空时直接返回错误
local function verify_bkbcs_jwt(conf, apictx)
    local jwt_str = core.request.header(apictx, APIGW_JWT_HEADER)
    if not jwt_str then
        return nil
    end
    local jwt_obj = resty_jwt:load_jwt(jwt_str)
    if not jwt_obj or not jwt_obj.header or jwt_obj.header.kid ~= BKBCS_GATEWAY then
        return nil
    end

    -- bk-bcs 网关只用自己的公钥校验, 不退回默认公钥
    local key = conf.bkapigw_jwt_verify_key_map and conf.bkapigw_jwt_verify_key_map[BKBCS_GATEWAY]
    if not key or key == "" then
        core.log.error("no verify key for bk-bcs gateway jwt")
        return nil, 500, {code = 500, result = false, message = "BCS Auth Plugin Error"}
    end
    local decoded_key = ngx_decode_base64(key)
    if decoded_key ~= nil then
        key = decoded_key
    end
    jwt_obj = resty_jwt:verify_jwt_obj(key, jwt_obj)
    if not jwt_obj or not jwt_obj.verified or not jwt_obj.valid then
        core.log.warn("verify bk-bcs gateway jwt failed, reason: ", jwt_obj and jwt_obj.reason)
        return nil, 401, {code = 401, result = false, message = "Bad Bkapi JWT token"}
    end

    local payload = jwt_obj.payload or {}
    local user = payload.user or {}
    local app = payload.app or {}
    if not user.verified or type(user.username) ~= "string" or user.username == "" then
        return nil, 401, {code = 401, result = false, message = "user is not verified by bk-bcs gateway"}
    end
    local tenant_id = user.tenant_id
    if tenant_id ~= nil and tenant_id ~= "" then
        if type(tenant_id) ~= "string" or not ngx.re.find(tenant_id, TENANT_ID_REGEX, "jo") then
            return nil, 401, {code = 401, result = false, message = "invalid tenant of bk-bcs gateway user"}
        end
    else
        tenant_id = nil
    end
    return {
        username = user.username,
        tenant_id = tenant_id,
        bk_app_code = app.app_code,
    }
end

-- bk-bcs 网关用户态: 用网关认证的用户名在 user-manager 鉴权, 忽略 BCS token
local function rewrite_bkbcs_user(conf, apictx, userc, userinfo)
    clear_untrusted_headers(apictx, BKBCS_UNTRUSTED_HEADERS)
    clear_impersonate_headers(apictx)

    local req, err = userc:construct_resource(conf, ngx.req)
    if err then
        core.log.error("construct auth request for [", ngx.req.get_method(), "]", ngx.var.uri, ", err:", err)
        return 400, {
            code = 400,
            result = false,
            message = "Bad Request: " .. err,
        }
    end
    req.username = userinfo.username
    req.tenant_id = userinfo.tenant_id
    req.gateway = BKBCS_GATEWAY

    apictx.var["bcs_usertype"] = "user"
    apictx.var["bcs_username"] = userinfo.username
    apictx.var["bk_app_code"] = userinfo.bk_app_code

    local ok, err = userc:authentication(conf, req)
    if err then
        return 503, {
            code = 503,
            result = false,
            message = "An unexpected error occurred in verify: " .. err,
        }
    end
    if not ok then
        core.log.warn("bk-bcs gateway user ", userinfo.username, " is not allow to access to [",
            ngx.req.get_method(), "]", ngx.var.uri)
        return 403, {
            code = 403,
            result = false,
            message = "Resource is Forbidden",
        }
    end
end

-- * rewrite stage: authentication before request to Service
function _M.rewrite(conf, apictx)
    if conf == nil then
        return 503, {
            code = 503,
            result = false,
            message = "no plugin conf",
        }
    end
    if conf.token == nil then
        conf.token = attr.token
    end
    conf["usermanager_upstream_name"] = attr.usermanager_upstream_name
    if conf.bkbcs_auth_endpoints == nil or conf.token == nil then
        core.log.error("bkbcs auth rewrite configuration: ", core.json.encode(conf))
        return 503, {
            code = 503,
            result = false,
            message = "plugin configuration fatal",
        }
    end
    -- ready to creat bkbcs userclient for authentication
    local userc, err = BKUserCli:new(apictx, conf)
    if err then
        core.log.error("create user-manager client with endpoint failed: ", err)
        -- response internal error
        return 503, {
            code = 503,
            result = false,
            message = "An unexpected error occurred when authentication",
        }
    end

    -- bk-bcs 蓝鲸网关用户态
    local userinfo, status, body = verify_bkbcs_jwt(conf, apictx)
    if status then
        return status, body
    end
    if userinfo then
        return rewrite_bkbcs_user(conf, apictx, userc, userinfo)
    end

    -- construct request according configuration
    local req, err = userc:construct_identity(conf, ngx.req)
    if err then
        core.log.error("construct auth request for [", ngx.req.get_method(), "]", ngx.var.uri, ", err:", err)
        return 400, {
            code = 400,
            result = false,
            message = "Bad Request: " .. err,
        }
    end
    local payload, err = token_user_map_cache(req.user_token, nil, get_username_from_redis, req.user_token, conf, ctx)
    if not payload or not payload.sub_type then
        core.log.warn(
            "no username can be found for token " .. req.user_token .. ",payload: " .. core.json.encode(payload, true)
        )
    else
        apictx.var["bcs_usertype"] = payload.sub_type
        if payload.username and #payload.username > 0 then
            apictx.var["bcs_username"] = payload.username
        else
            apictx.var["bcs_username"] = payload.client_id
        end
    end
    -- init success, try to anthentication
    local ok, err = userc:authentication(conf, req)
    if err then
        return 503, {
            code = 503,
            result = false,
            message = "An unexpected error occurred in verify: " .. err,
        }
    end
    if not ok then
        core.log.warn("token is not allow to access to [", ngx.req.get_method(), "]", ngx.var.uri)
        return 401, {
            code = 401,
            result = false,
            message = "Resource is Unauthorized",
        }
    end
end

function _M.init()
    local local_conf = core.config.local_conf()
    attr = core.table.try_read_attr(local_conf, "plugin_attr", plugin_name)
    local ok, err = core.schema.check(attr_schema, attr)
    if not ok then
        core.log.error("failed to check the plugin_attr[", plugin_name, "]", ": ", err)
        return
    end
end

return _M
