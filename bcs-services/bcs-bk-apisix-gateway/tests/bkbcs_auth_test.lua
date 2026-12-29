--
-- Tencent is pleased to support the open source community by making Blueking Container Service available.
-- Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
-- Licensed under the MIT License (the "License"); you may not use this file except
-- in compliance with the License. You may obtain a copy of the License at
-- http://opensource.org/licenses/MIT
-- Unless required by applicable law or agreed to in writing, software distributed under
-- the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
-- either express or implied. See the License for the specific language governing permissions and
-- limitations under the License.
--
-- bkbcs-auth 插件离线测试, 用 mock 替代 apisix / openresty 依赖, 不需要启动网关
-- 用法: luajit tests/bkbcs_auth_test.lua plugins
local plugins_dir = arg[1]
package.path = plugins_dir .. "/?.lua;" .. package.path

local state
local function reset(headers, uri, method)
    state = {
        headers = headers or {},
        uri = uri or "/clusters/BCS-K8S-10001/api/v1/namespaces/default/pods",
        method = method or "GET",
        auth_reqs = {},
        allowed = true,
        jwt = {},
    }
end

-- ngx mock
local function lower_headers()
    local out = {}
    for k, v in pairs(state.headers) do out[string.lower(k)] = v end
    -- ngx.req.get_headers() is case-insensitive
    return setmetatable(out, {__index = function(t, k) return rawget(t, string.lower(k)) end})
end
_G.ngx = {
    var = setmetatable({}, {__index = function(_, k) if k == "uri" then return state.uri end end}),
    req = {
        get_method = function() return state.method end,
        get_headers = function() return lower_headers() end,
    },
    decode_base64 = function(s) return nil end,
    re = {
        find = function(s, pattern) return s:match("^[a-zA-Z0-9][a-zA-Z0-9_-]*$") and #s <= 64 and 1 or nil end,
        gmatch = function(s, pattern)
            if pattern == "BCS-K8S-([0-9]+[^/])" then
                local id, suffix = s:match("(BCS%-K8S%-(%d+[^/]))")
                return function() return id and {[0] = id, suffix} or nil end
            elseif pattern == "^/projects/([a-zA-Z0-9-]+)/" then
                local project = s:match("^/projects/([a-zA-Z0-9%-]+)/")
                return function() return project and {project} or nil end
            elseif pattern:find("earer") then
                local t = s:match("[Bb]earer%s+(.+)")
                return function() return t and {[0] = s, t} or nil end
            end
        end,
    },
}

local function set_header(_, name, value)
    for k in pairs(state.headers) do
        if string.lower(k) == string.lower(name) then state.headers[k] = nil end
    end
    if value ~= nil then state.headers[name] = value end
end

package.loaded["apisix.core"] = {
    log = {error = function() end, warn = function() end, debug = function() end},
    json = {encode = function() return "{}" end},
    lrucache = {new = function() return function(key, ver, fn, ...) return fn(...) end end},
    schema = {check = function() return true end},
    request = {
        header = function(_, name)
            for k, v in pairs(state.headers) do
                if string.lower(k) == string.lower(name) then return v end
            end
        end,
        set_header = set_header,
    },
    config = {local_conf = function() return {} end},
    table = {try_read_attr = function() return {} end},
}
package.loaded["apisix.balancer"] = {}
package.loaded["apisix.plugins.bcs-common.upstreams"] = {}
package.loaded["resty.http"] = {}
package.loaded["net.url"] = {parse = function() return {} end}
package.loaded["ngx.re"] = {}
package.loaded["apisix.plugins.bcs-auth.jwt"] = {
    get_jwt_from_redis = function() return "bcs.jwt" end,
}
package.loaded["resty.jwt"] = {
    load_jwt = function(_, s)
        local j = state.jwt[s]
        if not j then return {valid = false, verified = false, header = nil} end
        return {header = j.header, payload = j.payload, raw = s}
    end,
    verify_jwt_obj = function(_, key, obj)
        local j = state.jwt[obj.raw]
        local ok = j and j.key == key
        return {header = obj.header, payload = obj.payload, verified = ok, valid = ok, reason = "bad sig"}
    end,
}

local BKUserCli = require("bkbcs-auth.bkbcs")
package.loaded["apisix.plugins.bkbcs-auth.bkbcs"] = BKUserCli
BKUserCli.new = function(_, ctx, conf) return setmetatable({}, {__index = BKUserCli}), nil end
BKUserCli.authentication = function(_, conf, req)
    table.insert(state.auth_reqs, req)
    return state.allowed, nil
end

local plugin = require("bkbcs-auth")
local conf = {
    bkbcs_auth_endpoints = "http://usermanager", module = "kubeagent", token = "gateway-token-1234",
    bkapigw_jwt_verify_key_map = {["bk-bcs"] = "bk-bcs-pub"},
}

local failures, total = 0, 0
local function check(name, cond)
    total = total + 1
    if not cond then failures = failures + 1; print("FAIL: " .. name) end
end

local function user_jwt(name, user, key, kid, app)
    state.jwt[name] = {header = {kid = kid or "bk-bcs"}, key = key or "bk-bcs-pub",
        payload = {user = user, app = app or {app_code = "demo", verified = true}}}
end

-- 1. bk-bcs user: authenticate by username, clear untrusted headers
reset({["X-Bkapi-JWT"] = "u1", Authorization = "Bearer bcs-token", ["X-BCS-Operator"] = "admin",
    ["X-Bcs-Username"] = "admin", ["Impersonate-User"] = "system:admin", ["Impersonate-Group"] = "system:masters"})
user_jwt("u1", {username = "alice", verified = true, tenant_id = "tenant-a"})
local apictx = {var = {}}
local status = plugin.rewrite(conf, apictx)
check("bk-bcs allowed", status == nil)
local r = state.auth_reqs[1]
check("bk-bcs auth username", r and r.username == "alice" and r.tenant_id == "tenant-a" and r.gateway == "bk-bcs")
check("bk-bcs no user token", r and r.user_token == nil)
check("bk-bcs cluster", r and r.cluster_id == "BCS-K8S-10001" and r.cluster_type == "k8s" and r.project_id == "")
check("bk-bcs headers cleared", state.headers.Authorization == nil and state.headers["X-BCS-Operator"] == nil
    and state.headers["X-Bcs-Username"] == nil and state.headers["X-Bkapi-JWT"] == nil
    and state.headers["Impersonate-User"] == nil and state.headers["Impersonate-Group"] == nil)
check("bk-bcs ctx", apictx.var.bcs_username == "alice" and apictx.var.bcs_usertype == "user"
    and apictx.var.bk_app_code == "demo")

-- 2. shared cluster path carries project id
reset({["X-Bkapi-JWT"] = "u2"}, "/projects/proj-a/clusters/BCS-K8S-10002/api/v1/namespaces/ns/pods", "PATCH")
user_jwt("u2", {username = "bob", verified = true})
status = plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("shared allowed", status == nil)
check("shared project", r and r.project_id == "proj-a" and r.cluster_id == "BCS-K8S-10002" and r.action == "PATCH")
check("shared default tenant", r and r.tenant_id == nil)

-- 3. permission denied -> 403
reset({["X-Bkapi-JWT"] = "u3"})
user_jwt("u3", {username = "carol", verified = true})
state.allowed = false
status = plugin.rewrite(conf, {var = {}})
check("denied 403", status == 403)

-- 4. user not verified -> 401, no fallback to bcs token
reset({["X-Bkapi-JWT"] = "u4", Authorization = "Bearer bcs-token"})
user_jwt("u4", {username = "dave", verified = false})
status = plugin.rewrite(conf, {var = {}})
check("unverified 401", status == 401 and #state.auth_reqs == 0)

-- 5. bad signature -> 401
reset({["X-Bkapi-JWT"] = "u5", Authorization = "Bearer bcs-token"})
user_jwt("u5", {username = "eve", verified = true}, "other-key")
status = plugin.rewrite(conf, {var = {}})
check("bad signature 401", status == 401 and #state.auth_reqs == 0)

-- 6. missing bk-bcs key -> 500, never trust unverified jwt
reset({["X-Bkapi-JWT"] = "u6"})
user_jwt("u6", {username = "frank", verified = true})
status = plugin.rewrite({bkbcs_auth_endpoints = "x", module = "kubeagent", token = "gateway-token-1234"}, {var = {}})
check("no key 500", status == 500 and #state.auth_reqs == 0)

-- 7. invalid tenant -> 401
reset({["X-Bkapi-JWT"] = "u7"})
user_jwt("u7", {username = "grace", verified = true, tenant_id = "a:b"})
status = plugin.rewrite(conf, {var = {}})
check("invalid tenant 401", status == 401 and #state.auth_reqs == 0)

-- 8. legacy jwt of other gateway -> bcs token flow unchanged, operator kept
reset({["X-Bkapi-JWT"] = "u8", Authorization = "Bearer bcs-token", ["X-BCS-Operator"] = "op",
    ["X-Bcs-Client"] = "c", ["Impersonate-User"] = "x"})
user_jwt("u8", {username = "henry", verified = true}, "legacy", "bcs-api-gateway")
status = plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("legacy allowed", status == nil)
check("legacy token", r and r.user_token == "op-op:bcs-token" and r.username == nil)
check("legacy headers kept", state.headers["X-Bcs-Client"] == "c" and state.headers["Impersonate-User"] == "x")

-- 9. no jwt -> bcs token flow
reset({Authorization = "Bearer bcs-token"})
status = plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("bcs token", status == nil and r and r.user_token == "bcs-token")

reset({Authorization = "Bearer bcs-token"})
state.allowed = false
status = plugin.rewrite(conf, {var = {}})
check("legacy denied remains 401", status == 401)

reset({Authorization = "Bearer bcs-token"}, "/clusters/unknown/version")
status = plugin.rewrite(conf, {var = {}})
check("legacy missing cluster remains 400", status == 400 and #state.auth_reqs == 0)

-- 10. no credential at all -> 400 as before
reset({})
status = plugin.rewrite(conf, {var = {}})
check("no credential 400", status == 400)

-- 11. 集群必须按固定格式从路径开头解析, 否则拒绝, 不能按集群 A 鉴权而转发到集群 B
for _, uri in ipairs({
    "/clusters/x/clusters/BCS-K8S-20002/api/v1/secrets",
    "/projects/a/b/clusters/BCS-K8S-20002/api/v1/secrets",
    "/foo/clusters/BCS-K8S-20002/api/v1/secrets",
    "/clusters/BCS-K8S-20002x/api/v1/secrets",
    "/clusters/BCS-K8S-20002",
}) do
    reset({["X-Bkapi-JWT"] = "u11"}, uri)
    user_jwt("u11", {username = "ivy", verified = true})
    status = plugin.rewrite(conf, {var = {}})
    check("bk-bcs malformed uri 400: " .. uri, status == 400 and #state.auth_reqs == 0)
end

-- 旧 token 继续使用原路径解析和请求头处理，不套用 bk-bcs 的严格规则
reset({Authorization = "Bearer bcs-token", ["X-Project-Username"] = "bob"},
    "/legacy/clusters/BCS-K8S-20002/version")
status = plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("legacy prefix", status == nil and r and r.cluster_id == "BCS-K8S-20002" and r.user_token == "bcs-token")
check("token headers kept", state.headers["X-Project-Username"] == "bob")
reset({Authorization = "Bearer bcs-token"}, "/projects/old-project/clusters/BCS-K8S-20002/version")
status = plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("legacy project", status == nil and r and r.project_id == "old-project" and r.cluster_id == "BCS-K8S-20002")

-- 12. 项目或子路径中含其他集群 ID 时, 以 clusters 段的集群为准
reset({["X-Bkapi-JWT"] = "u12"}, "/projects/x_BCS-K8S-10001/clusters/BCS-K8S-20002/api/v1/secrets")
user_jwt("u12", {username = "jack", verified = true})
plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("cluster id in project", r and r.cluster_id == "BCS-K8S-20002" and r.resource == "BCS-K8S-20002"
    and r.project_id == "x_BCS-K8S-10001")
reset({["X-Bkapi-JWT"] = "u12"}, "/clusters/BCS-K8S-10001/api/v1/namespaces/clusters/pods/BCS-K8S-20002/log")
user_jwt("u12", {username = "jack", verified = true})
plugin.rewrite(conf, {var = {}})
r = state.auth_reqs[1]
check("cluster id in subpath", r and r.cluster_id == "BCS-K8S-10001")

print(string.format("%d/%d passed", total - failures, total))
os.exit(failures == 0 and 0 or 1)
