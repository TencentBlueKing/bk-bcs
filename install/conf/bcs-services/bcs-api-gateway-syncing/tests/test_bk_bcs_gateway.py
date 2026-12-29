"""Offline validation of the bk-bcs gateway configuration; never calls a live gateway."""

import functools
import itertools
import re
import sys
import unittest

import yaml
from jsonschema import Draft4Validator
from openapi_spec_validator import validate

from helpers import ROOT, load_operations, render_definition as render_gateway_definition, resolve

sys.path.insert(0, str(ROOT / "tools"))
import gen_bk_bcs_docs  # noqa: E402


GATEWAY = ROOT / "bk-bcs"
LEGACY_GATEWAY = ROOT / "bcs-api-gateway"
SYSTEM_PREFIX = "system_"
SYSTEM_BACKEND_PREFIX = "/bcsapi/v4/system/"
render_definition = functools.partial(render_gateway_definition, GATEWAY)
MCP_SERVER_TAGS = {
    "project": {"Project"},
    "cluster": {"Cluster", "Namespace"},
    "deploy": {"Helm", "TemplateFile"},
}
TAGS = {
    "Project", "Namespace", "Cluster", "ClusterResources", "Helm", "Addons", "TemplateFile", "Monitor",
    "Webconsole", "User", "Kubernetes",
}
# Kubernetes API 资源: 唯一允许匹配子路径的资源, 后端为 BCS 网关的 /clusters、/projects 路由, 按方法拆分授权
KUBERNETES_API_METHODS = ("get", "post", "put", "patch", "delete")
KUBERNETES_API_PATHS = {
    "kubernetes": "/clusters/{clusterID}/",
    "project_kubernetes": "/projects/{projectIDOrCode}/clusters/{clusterID}/",
}
KUBERNETES_API = {
    "%s_%s" % (prefix, method): (path, method)
    for prefix, path in KUBERNETES_API_PATHS.items()
    for method in KUBERNETES_API_METHODS
}
# 蓝鲸网关允许的后端超时最大值（MAX_BACKEND_TIMEOUT_IN_SECOND 默认 600）
MAX_BACKEND_TIMEOUT = 600
# The legacy path conflicts with GET .../template/{template_space_id}/metadatas under the gateway's path check.
RENAMED_LEGACY_PATHS = {
    "get_template": "/clusterresources/v1/projects/{project_code}/template_metadatas/{id}",
}


def path_segments(path):
    """Segments compared by the gateway's literal/parameter conflict check; None if it skips the path."""
    segments = re.sub(r"\{\w+\}", "{}", path.rstrip("/")).split("/")
    if "{}" not in segments or any(s != "{}" and ("{" in s or "}" in s) for s in segments):
        return None
    return segments


def paths_overlap(a, b):
    return len(a) == len(b) and a != b and all(x == y or "{}" in (x, y) and x and y for x, y in zip(a, b))


class BKBCSGatewayTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.resources, cls.operations = load_operations(GATEWAY)
        cls.by_name = {operation["operationId"]: operation for _, _, operation in cls.operations}
        cls.path_of = {operation["operationId"]: path for path, _, operation in cls.operations}
        _, legacy_operations = load_operations(LEGACY_GATEWAY)
        cls.legacy = {operation["operationId"]: operation for _, _, operation in legacy_operations}
        cls.legacy_path_of = {operation["operationId"]: path for path, _, operation in legacy_operations}

    def config(self, name):
        return self.by_name[name]["x-bk-apigateway-resource"]

    def test_valid_openapi_and_unique_routes(self):
        validate(self.resources)
        resolve(self.resources, self.resources)
        self.assertEqual(len(self.operations), len(self.by_name))
        routes = [(method, re.sub(r"\{[^}]+\}", "{}", path)) for path, method, _ in self.operations]
        self.assertEqual(len(routes), len(set(routes)))
        for name, operation in self.by_name.items():
            with self.subTest(operation=name):
                self.assertEqual(len(operation["tags"]), 1)
                self.assertIn(operation["tags"][0], TAGS)

    def test_no_literal_parameter_path_conflicts(self):
        routes = [(method, path, path_segments(path)) for path, method, _ in self.operations]
        routes = [route for route in routes if route[2]]
        conflicts = [(m1, p1, p2) for (m1, p1, s1), (m2, p2, s2) in itertools.combinations(routes, 2)
                     if m1 == m2 and paths_overlap(s1, s2)]
        self.assertEqual(conflicts, [])

    def test_system_resources_only_verify_app_and_stay_private(self):
        for path, method, operation in self.operations:
            name = operation["operationId"]
            config = operation["x-bk-apigateway-resource"]
            backend = config["backend"]
            is_system = name.startswith(SYSTEM_PREFIX)
            if name in KUBERNETES_API:
                continue
            with self.subTest(operation=name):
                self.assertEqual(backend["method"], method)
                self.assertTrue(backend["path"].startswith("/bcsapi/"))
                self.assertEqual(backend["path"].startswith(SYSTEM_BACKEND_PREFIX), is_system)
                self.assertEqual(path.startswith("/system/"), is_system)
                self.assertNotIn("/system/", backend["path"].replace(SYSTEM_BACKEND_PREFIX, "/", 1))
                self.assertIs(config["matchSubpath"], False)
                self.assertIs(backend["matchSubpath"], False)
                self.assertIs(config["authConfig"]["appVerifiedRequired"], True)
                self.assertIs(config["authConfig"]["resourcePermissionRequired"], True)
                self.assertIs(config["authConfig"]["userVerifiedRequired"], not is_system)
                self.assertIs(config["authConfig"].get("oauth2PersonalClientEnabled", False), not is_system)
                self.assertNotIn(config.get("descriptionEn"), (None, "", "None"))
                if is_system:
                    self.assertIs(config["isPublic"], False)
                    self.assertIs(config["allowApplyPermission"], False)

    def test_kubernetes_api_resources(self):
        """Kubernetes API 按方法拆分, 只支持用户态, 公开、可申请权限, 由 BCS 网关 bkbcs-auth 按用户鉴权。"""
        kubernetes_resources = {name for name, operation in self.by_name.items()
                                if operation["x-bk-apigateway-resource"]["matchSubpath"]
                                or operation["x-bk-apigateway-resource"]["backend"]["matchSubpath"]
                                or operation["tags"] == ["Kubernetes"]}
        self.assertEqual(kubernetes_resources, set(KUBERNETES_API))
        for name, (path, method) in KUBERNETES_API.items():
            operation = self.by_name[name]
            config = operation["x-bk-apigateway-resource"]
            backend = config["backend"]
            with self.subTest(operation=name):
                self.assertEqual(self.path_of[name], path)
                self.assertIn(method, self.resources["paths"][path])
                self.assertEqual(operation["tags"], ["Kubernetes"])
                self.assertEqual(backend["method"], method)
                self.assertEqual(backend["path"], path)
                self.assertIs(config["matchSubpath"], True)
                self.assertIs(backend["matchSubpath"], True)
                self.assertEqual(backend["timeout"], MAX_BACKEND_TIMEOUT)
                self.assertIs(config["enableWebsocket"], True)
                self.assertIs(config["isPublic"], True)
                self.assertIs(config["allowApplyPermission"], True)
                self.assertEqual(config["authConfig"], {
                    "userVerifiedRequired": True,
                    "appVerifiedRequired": True,
                    "resourcePermissionRequired": True,
                    "oauth2PersonalClientEnabled": True,
                })
                self.assertNotIn(config.get("descriptionEn"), (None, "", "None"))
        self.assertFalse([name for name in self.by_name
                          if name.startswith(SYSTEM_PREFIX) and name[len(SYSTEM_PREFIX):] in KUBERNETES_API])

    def test_legacy_resources_are_classified(self):
        for name, legacy in self.legacy.items():
            system_name = SYSTEM_PREFIX + name
            with self.subTest(operation=name):
                self.assertTrue(name in self.by_name or system_name in self.by_name)
                if name in self.by_name:
                    self.assertEqual(self.path_of[name], RENAMED_LEGACY_PATHS.get(name, self.legacy_path_of[name]))
                    self.assertEqual(self.config(name)["backend"]["path"],
                                     legacy["x-bk-apigateway-resource"]["backend"]["path"])
                if system_name in self.by_name:
                    self.assertEqual(self.by_name[system_name].get("requestBody"), legacy.get("requestBody"))
        system_names = [name for name in self.by_name if name.startswith(SYSTEM_PREFIX)]
        self.assertTrue(all(name[len(SYSTEM_PREFIX):] in self.legacy for name in system_names))

    def test_shared_resources_keep_legacy_tags(self):
        for name, legacy in self.legacy.items():
            if name not in self.by_name:
                continue
            with self.subTest(operation=name):
                self.assertEqual(self.by_name[name]["tags"], legacy["tags"])

    def test_new_resources_are_private(self):
        for name in self.by_name.keys() - self.legacy.keys():
            if name.startswith(SYSTEM_PREFIX) or name in KUBERNETES_API:
                continue
            with self.subTest(operation=name):
                self.assertIs(self.config(name)["isPublic"], False)
                self.assertIs(self.config(name)["allowApplyPermission"], False)
        for name in ("create_token", "update_token", "delete_token"):
            self.assertIn(name, self.by_name)

    def test_only_mcp_and_kubernetes_resources_are_public(self):
        exposed = {name for server in render_definition()["stages"][0]["mcp_servers"]
                   for name in server["resource_names"]} | set(KUBERNETES_API)
        for name in self.by_name:
            with self.subTest(operation=name):
                self.assertIs(self.config(name)["isPublic"], name in exposed)

    def test_path_parameters_are_declared(self):
        for path, _, operation in self.operations:
            name = operation["operationId"]
            with self.subTest(operation=name):
                parameters = resolve(self.resources, operation.get("parameters", []))
                path_parameters = [param for param in parameters if param["in"] == "path"]
                self.assertEqual({p["name"] for p in path_parameters}, set(re.findall(r"\{([^}]+)\}", path)))
                self.assertTrue(all(p["required"] for p in path_parameters))
                keys = [(p["in"], p["name"]) for p in parameters]
                self.assertEqual(len(keys), len(set(keys)))
                if "requestBody" in operation:
                    body = resolve(self.resources, operation["requestBody"]["content"]["application/json"]["schema"])
                    Draft4Validator.check_schema(body)
                    self.assertFalse({"app_secret", "bk_app_secret", "access_token"} & body["properties"].keys())
        no_schema = sorted(name for name, operation in self.by_name.items()
                           if operation["x-bk-apigateway-resource"].get("noneSchema"))
        self.assertEqual(no_schema, ["system_projects_for_iam"])

    def test_mcp_servers_only_expose_user_resources(self):
        definition = render_definition()
        self.assertEqual(definition["spec_version"], 2)
        servers = {server["name"]: server for server in definition["stages"][0]["mcp_servers"]}
        self.assertEqual(set(servers), set(MCP_SERVER_TAGS))
        exposed = []
        for name, server in servers.items():
            with self.subTest(server=name):
                names = server["resource_names"]
                self.assertEqual(len(names), len(set(names)))
                self.assertTrue(set(names) <= self.by_name.keys())
                self.assertFalse([resource for resource in names if resource.startswith(SYSTEM_PREFIX)])
                self.assertTrue({self.by_name[resource]["tags"][0] for resource in names} <= MCP_SERVER_TAGS[name])
                for resource in names:
                    operation = self.by_name[resource]
                    self.assertTrue(operation.get("parameters") or operation.get("requestBody")
                                    or self.config(resource).get("noneSchema"))
                exposed.extend(names)
        self.assertEqual(len(exposed), len(set(exposed)))
        legacy_servers = render_gateway_definition(LEGACY_GATEWAY)["stages"][0]["mcp_servers"]
        self.assertEqual({s["name"]: s["resource_names"] for s in legacy_servers},
                         {name: s["resource_names"] for name, s in servers.items()})

    def test_stage_and_gateway_grants(self):
        for apps in ((), ("bk_apigateway", "bcs-agent")):
            with self.subTest(apps=apps):
                definition = render_definition(apps, ("maintainer",), ("bk-test",))
                self.assertEqual(definition["grant_permissions"], [{"bk_app_code": app} for app in ("bcs", *apps)])
                stage = definition["stages"][0]
                self.assertEqual(stage["name"], "prod")
                self.assertEqual(stage["backends"][0]["config"]["hosts"], [{"host": "http://bcs-app.svc", "weight": 100}])
                for server in stage["mcp_servers"]:
                    self.assertEqual(server["target_app_codes"], ["bcs", *apps])
                self.assertEqual(definition["apigateway"]["maintainers"], ["admin", "maintainer"])
                self.assertEqual(definition["resource_docs"]["basedir"], "/data/docs")

    def test_stage_name_from_environ(self):
        for environ, name in (({}, "prod"), ({"BKAPI_STAGE_NAME": ""}, "prod"), ({"BKAPI_STAGE_NAME": "uat"}, "uat")):
            with self.subTest(environ=environ):
                stages = render_definition(environ=environ)["stages"]
                self.assertEqual([stage["name"] for stage in stages], [name])

    def test_resource_docs_are_generated(self):
        table = yaml.safe_load(gen_bk_bcs_docs.TRANSLATIONS.read_text())
        docs, missing = gen_bk_bcs_docs.build(table)
        self.assertEqual(sorted(missing), [], "run tools/gen_bk_bcs_docs.py --extract and translate")
        for lang in gen_bk_bcs_docs.LANGUAGES:
            with self.subTest(lang=lang):
                files = {p.stem: p.read_text() for p in (GATEWAY / "docs" / lang).glob("*.md")}
                self.assertEqual(set(files), set(self.by_name))
                stale = [name for name in files if files[name] != docs[lang, name]]
                self.assertEqual(stale, [], "run tools/gen_bk_bcs_docs.py")

    def test_mcp_server_is_public_from_environ(self):
        for value, is_public in ((None, True), ("", True), ("true", True), ("True", True),
                                 ("false", False), ("False", False), ("0", False)):
            with self.subTest(value=value):
                environ = {} if value is None else {"BKAPI_MCP_SERVER_IS_PUBLIC": value}
                servers = render_definition(environ=environ)["stages"][0]["mcp_servers"]
                self.assertEqual({server["is_public"] for server in servers}, {is_public})

    def test_route_change_preconditions(self):
        """开启 --allow-route-change 时按同名 operationId 找到已有资源原地迁移，资源名必须唯一且合法。"""
        self.assertEqual(len(self.operations), len(self.by_name))
        for name, operation in self.by_name.items():
            with self.subTest(operation=name):
                self.assertRegex(name, r"^[a-z0-9_]+$")
                backend = self.config(name)["backend"]
                self.assertTrue(backend.get("path"))
                self.assertTrue(backend.get("method"))

    def test_image_defaults_to_bk_bcs(self):
        dockerfile = (ROOT / "Dockerfile").read_text()
        self.assertIn("FROM hub.bktencent.com/blueking/apigw-manager:5.0.4", dockerfile)
        self.assertIn("ENV ENABLE_SYNC_MCP_SERVERS=true", dockerfile)
        for line in (
            "BK_APIGW_NAME=bk-bcs",
            "definition_file=/data/bk-bcs/definition.yaml",
            "resources_file=/data/bk-bcs/resources.yaml",
            "BK_APIGW_RESOURCE_DOCS_BASE_DIR=/data/bk-bcs/docs",
            "COPY bk-bcs /data/bk-bcs",
            "COPY bcs-api-gateway /data/bcs-api-gateway",
        ):
            self.assertIn(line, dockerfile)


if __name__ == "__main__":
    unittest.main()
