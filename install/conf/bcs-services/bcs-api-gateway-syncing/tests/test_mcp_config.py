"""Offline validation of the legacy bcs-api-gateway configuration; never calls a live gateway."""

import functools
import re
import unittest

from jsonschema import Draft4Validator, ValidationError
from openapi_spec_validator import validate

from helpers import ROOT, load_operations, render_definition as render_gateway_definition


GATEWAY = ROOT / "bcs-api-gateway"
FROZEN_RESOURCES = ROOT / "tests" / "data" / "bcs-api-gateway-frozen-resources.txt"
render_definition = functools.partial(render_gateway_definition, GATEWAY)
# MCP servers are split by resource domain; each may only expose resources with these tags.
MCP_SERVER_TAGS = {
    "project": {"Project"},
    "cluster": {"Cluster", "Namespace"},
    "deploy": {"Helm", "TemplateFile"},
}


class MCPConfigTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.resources, cls.operations = load_operations(GATEWAY)
        cls.by_name = {operation["operationId"]: operation for _, _, operation in cls.operations}

    def test_legacy_gateway_is_frozen(self):
        # New resources go to bk-bcs; the legacy gateway may only shrink until it is removed.
        frozen = set(FROZEN_RESOURCES.read_text().split())
        self.assertTrue(set(self.by_name) <= frozen, sorted(set(self.by_name) - frozen))

    def resolve(self, value):
        if isinstance(value, dict):
            if "$ref" in value:
                self.assertTrue(value["$ref"].startswith("#/components/"))
                target = self.resources
                for key in value["$ref"][2:].split("/"):
                    target = target[key]
                return self.resolve(target)
            return {key: self.resolve(item) for key, item in value.items()}
        if isinstance(value, list):
            return [self.resolve(item) for item in value]
        return value

    def parameters(self, name):
        return self.resolve(self.by_name[name].get("parameters", []))

    def body(self, name):
        return self.resolve(self.by_name[name]["requestBody"]["content"]["application/json"]["schema"])

    def test_valid_openapi_and_local_references(self):
        validate(self.resources)
        self.resolve(self.resources)

    def test_resources_have_docs_and_mcp_servers_split_by_domain(self):
        self.assertEqual(len(self.operations), len(self.by_name))
        self.assertEqual(set(self.by_name), {p.stem for p in (GATEWAY / "docs/zh").glob("*.md")})
        definition = render_definition()
        self.assertEqual(definition["spec_version"], 2)
        self.assertNotIn("stage", definition)
        self.assertEqual(len(definition["stages"]), 1)
        servers = {server["name"]: server for server in definition["stages"][0]["mcp_servers"]}
        self.assertEqual(set(servers), set(MCP_SERVER_TAGS))
        exposed = []
        for name, server in servers.items():
            with self.subTest(server=name):
                names = server["resource_names"]
                self.assertEqual(len(names), len(set(names)))
                self.assertNotIn("tool_names", server)
                self.assertTrue(set(names) <= self.by_name.keys())
                tags = {self.by_name[resource]["tags"][0] for resource in names}
                self.assertTrue(tags <= MCP_SERVER_TAGS[name])
                exposed.extend(names)
        self.assertEqual(len(exposed), len(set(exposed)))
        methods = {operation["operationId"]: method for _, method, operation in self.operations}
        self.assertEqual({methods[name] for name in servers["project"]["resource_names"]}, {"get"})

    def test_stage_and_authorization(self):
        for apps in ((), ("bk_apigateway", "bcs-agent")):
            with self.subTest(apps=apps):
                definition = render_definition(apps, ("maintainer",), ("bk-test",))
                stage = definition["stages"][0]
                self.assertEqual(stage["name"], "prod")
                self.assertEqual(stage["vars"], {})
                self.assertEqual(stage["backends"], [{
                    "name": "default",
                    "config": {
                        "timeout": 60,
                        "loadbalance": "roundrobin",
                        "hosts": [{"host": "http://bcs-app.svc", "weight": 100}],
                    },
                }])
                self.assertFalse(stage["rate_limit"]["enabled"])
                self.assertEqual([server["name"] for server in stage["mcp_servers"]],
                                 ["project", "cluster", "deploy"])
                # Chinese titles follow the BlueKing AI naming rule: {产品名称}-{资源名称}.
                self.assertEqual([server["title"] for server in stage["mcp_servers"]],
                                 ["蓝鲸容器平台-项目查询", "蓝鲸容器平台-集群管理", "蓝鲸容器平台-部署服务"])
                self.assertEqual([server["category_names"] for server in stage["mcp_servers"]], [
                    ["Official", "ConfigManagement"], ["Official", "Automation"], ["Official", "DevOps"],
                ])
                for server in stage["mcp_servers"]:
                    self.assertEqual(server["status"], 1)
                    self.assertEqual(server["protocol_type"], "streamable_http")
                    self.assertIs(server["is_public"], True)
                    self.assertIs(server["oauth2_public_client_enabled"], True)
                    self.assertIs(server["oauth2_personal_client_enabled"], True)
                    self.assertEqual(server["target_app_codes"], ["bcs", *apps])
                    self.assertEqual(server["target_app_codes"], [
                        grant["bk_app_code"] for grant in definition["grant_permissions"]
                    ])
                self.assertEqual(definition["apigateway"]["api_type"], 1)
                self.assertEqual(definition["apigateway"]["maintainers"], ["admin", "maintainer"])
                self.assertEqual(definition["apply_permissions"], [{"api_name": "bk-test"}])

    def test_every_resource_has_confirmed_request_parameters(self):
        no_schema = []
        for path, _, operation in self.operations:
            with self.subTest(operation=operation["operationId"]):
                parameters = self.resolve(operation.get("parameters", []))
                path_parameters = [param for param in parameters if param["in"] == "path"]
                self.assertEqual({p["name"] for p in path_parameters}, set(re.findall(r"\{([^}]+)\}", path)))
                self.assertTrue(all(p["required"] for p in path_parameters))
                keys = [(p["in"], p["name"]) for p in parameters]
                self.assertEqual(len(keys), len(set(keys)))
                config = operation["x-bk-apigateway-resource"]
                has_schema = bool(parameters or operation.get("requestBody"))
                self.assertNotEqual(has_schema, config.get("noneSchema", False))
                if config.get("noneSchema"):
                    no_schema.append(operation["operationId"])
                # Do not weaken gateway app verification when adding MCP schemas.
                self.assertTrue(config["authConfig"]["appVerifiedRequired"])
        self.assertEqual(no_schema, ["projects_for_iam"])

    def test_monitor_post_uses_supported_query_parameters(self):
        for name in ("query", "query_range", "labels", "series"):
            with self.subTest(operation=name):
                self.assertEqual(self.parameters(name), self.parameters(name + "_by_post"))
                self.assertNotIn("requestBody", self.by_name[name + "_by_post"])
                headers = {p["name"]: p for p in self.parameters(name) if p["in"] == "header"}
                self.assertTrue(headers["X-Tenant-Project-Code"]["required"])
        for name in ("query_range", "query_range_by_post"):
            required = {p["name"] for p in self.parameters(name) if p.get("required")}
            self.assertTrue({"query", "start", "end", "step"} <= required)
        for name in ("series", "series_by_post", "labels", "labels_by_post", "label_values"):
            match = next(p for p in self.parameters(name) if p["name"] == "match[]")
            self.assertEqual(match["schema"]["type"], "array")
            self.assertEqual(match["style"], "form")
            self.assertTrue(match["explode"])

    def test_resource_tags(self):
        allowed = {"Project", "Namespace", "Cluster", "ClusterResources", "Helm", "Addons", "TemplateFile",
                   "Monitor", "Webconsole", "User"}
        for _, _, operation in self.operations:
            with self.subTest(operation=operation["operationId"]):
                self.assertEqual(len(operation["tags"]), 1)
                self.assertIn(operation["tags"][0], allowed)

    def test_private_resources_require_user_verification(self):
        exposed = {name for server in render_definition()["stages"][0]["mcp_servers"]
                   for name in server["resource_names"]}
        for name in ("get_user_tokens", "get_events", "get_events_by_post", "list_po", "get_po",
                     "fetch_multi_cluster_resource"):
            with self.subTest(operation=name):
                config = self.by_name[name]["x-bk-apigateway-resource"]
                self.assertIs(config["isPublic"], False)
                self.assertIs(config["allowApplyPermission"], False)
                self.assertIs(config["authConfig"]["userVerifiedRequired"], True)
                self.assertNotIn(name, exposed)

    def test_activity_filters_match_handler(self):
        query_names = {p["name"] for p in self.parameters("get_activity_logs") if p["in"] == "query"}
        self.assertEqual(query_names, {
            "resource_type", "activity_type", "status", "start_time", "end_time", "limit", "offset",
        })

    def test_json_bodies_and_webconsole_constraints(self):
        for path, _, operation in self.operations:
            name = operation["operationId"]
            if "requestBody" in operation:
                with self.subTest(operation=name):
                    body = self.body(name)
                    Draft4Validator.check_schema(body)
                    self.assertEqual(body["type"], "object")
                    self.assertTrue(body["properties"])
                    self.assertFalse(set(re.findall(r"\{([^}]+)\}", path)) & body["properties"].keys())
                    self.assertTrue(set(body.get("required", [])) <= body["properties"].keys())
                    self.assertFalse({"app_secret", "bk_app_secret", "access_token"} & body["properties"].keys())
        console = Draft4Validator(self.body("create_web_console_sessions"))
        console.validate({"operator": "test-user", "container_id": "container-id"})
        console.validate({"operator": "test-user", "namespace": "default", "pod_name": "pod", "container_name": "app"})
        for invalid in (
            {"operator": "test-user"},
            {"container_id": "container-id"},
            {"operator": "test-user", "container_id": ""},
            {"operator": "test-user", "container_id": "container-id", "session_timeout": 1440},
        ):
            with self.subTest(invalid=invalid), self.assertRaises(ValidationError):
                console.validate(invalid)


if __name__ == "__main__":
    unittest.main()
