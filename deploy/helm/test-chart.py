#!/usr/bin/env python3
"""Render the independent chart without contacting a Kubernetes cluster."""
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
import yaml

CHART = Path(__file__).resolve().parent / "ai-gateway"


def values():
    return {"images": {"controlPlane": "registry.example/control-plane@sha256:" + "a" * 64,
                       "gateway": "registry.example/gateway@sha256:" + "b" * 64,
                       "migrations": "registry.example/migrations@sha256:" + "c" * 64},
            "existingSecret": "gateway-runtime", "consoleOrigin": "https://maas.example.test",
            "postgresql": {"existingSecret": "gateway-database"},
            "redis": {"address": "redis:6379", "existingSecret": "gateway-redis"}}


def render(overrides=None, upgrade=False, failure=False):
    with tempfile.TemporaryDirectory() as directory:
        override = Path(directory) / "values.json"
        override.write_text(json.dumps(values() if overrides is None else overrides))
        command = ["helm", "template", "maas", str(CHART), "-f", str(override)]
        if upgrade:
            command.append("--is-upgrade")
        result = subprocess.run(command, capture_output=True, text=True)
    if failure:
        if result.returncode == 0:
            raise AssertionError("invalid configuration rendered successfully")
        return result.stderr
    if result.returncode:
        raise AssertionError(result.stderr)
    return {(item["kind"], item["metadata"]["name"]): item
            for item in yaml.safe_load_all(result.stdout) if item}


def pod_spec(objects, component):
    return objects["Deployment", "maas-ai-gateway-" + component]["spec"]["template"]["spec"]


def configuration(objects, component, filename=None):
    data = objects["ConfigMap", "maas-ai-gateway-" + component + "-config"]["data"]
    return yaml.safe_load(data[filename or component + ".yaml"])


def projected_items(pod, volume):
    data = next(item["projected"] for item in pod["volumes"] if item["name"] == volume)
    assert data["defaultMode"] == 0o440
    return {item["path"]: (source["secret"]["name"], item["key"]) for source in data["sources"]
            for item in source["secret"]["items"]}


class IndependentChartTests(unittest.TestCase):
    def test_default_has_no_sso_integration_or_migration(self):
        objects = render()
        self.assertFalse(any(kind in ("Secret", "Job", "StatefulSet") for kind, _ in objects))
        config = configuration(objects, "control-plane")
        self.assertNotIn("oidc", config)
        self.assertNotIn("integration", config)
        self.assertNotIn("env", pod_spec(objects, "control-plane")["containers"][0])
        self.assertEqual(objects["Service", "maas-ai-gateway-internal"]["spec"]["type"], "ClusterIP")
        policy = objects["NetworkPolicy", "maas-ai-gateway-control-plane"]["spec"]
        internal = next(rule for rule in policy["ingress"] if rule["ports"][0]["port"] == 18889)
        self.assertEqual(internal["from"], [{"podSelector": {"matchLabels": {"app.kubernetes.io/instance": "maas", "app.kubernetes.io/component": "gateway"}}}])

    def test_configuration_requires_persistent_secrets_and_digest_images(self):
        for field in ("existingSecret", "consoleOrigin"):
            item = values()
            item[field] = ""
            self.assertIn(field, render(item, failure=True))
        item = values()
        item["images"]["gateway"] = "gateway:latest"
        self.assertIn("digest", render(item, failure=True))

    def test_integration_and_oidc_have_distinct_secret_references(self):
        item = values()
        item["integration"] = {"enabled": True, "installationID": "platform-test", "issuer": "https://identity.example.test/oidc", "existingSecret": "integration"}
        item["oidc"] = {"enabled": True, "issuer": "https://identity.example.test/oidc", "clientID": "maas", "redirectURL": "https://maas.example.test/api/v1/auth/oidc/callback", "existingSecret": "oidc"}
        objects = render(item)
        config = configuration(objects, "control-plane")
        self.assertEqual(config["integration"]["token_file"], "/run/secrets/lyra/integration-token")
        self.assertEqual(config["oidc"]["client_secret_file"], "/run/secrets/lyra/oidc-client-secret")
        secrets = projected_items(pod_spec(objects, "control-plane"), "credentials")
        self.assertEqual(secrets["integration-token"], ("integration", "integration-token"))
        self.assertEqual(secrets["oidc-client-secret"], ("oidc", "client-secret"))
        item["oidc"]["issuer"] = "https://different.example.test/oidc"
        self.assertIn("must match", render(item, failure=True))
        item["integration"]["enabled"] = False
        self.assertIn("oidc.enabled requires integration.enabled", render(item, failure=True))

    def test_control_plane_preserves_explicit_outbound_and_cors_settings(self):
        item = values()
        item["consoleOrigin"] += "/"
        item["controlPlane"] = {
            "corsAllowedOrigins": ["https://console.example.test/", "http://localhost:5173"],
            "gatewayBaseURL": "http://preserved-gateway:8081",
            "llmGateway": {"baseURL": "http://external-gateway:8080", "existingSecret": "gateway-config",
                           "apiKeySecretKey": "gateway-api-key"},
            "modelCatalog": {"baseURL": "http://10.2.3.4:8090/model-catalog", "existingSecret": "catalog-config",
                             "assumeTextOutputWhenMissing": True},
        }
        objects = render(item)
        config = configuration(objects, "control-plane")
        self.assertEqual(config["console"]["site_url"], "https://maas.example.test")
        self.assertEqual(config["server"]["public_http"]["cors_allowed_origins"],
                         "https://console.example.test,http://localhost:5173")
        self.assertEqual(config["data"]["gateway_internal"]["base_url"], "http://preserved-gateway:8081")
        self.assertEqual(config["data"]["llm_gateway"], {
            "base_url": "http://external-gateway:8080", "api_key_file": "/run/secrets/lyra/llm-gateway-api-key",
        })
        self.assertEqual(config["data"]["model_catalog"], {
            "base_url": "http://10.2.3.4:8090/model-catalog",
            "api_key_file": "/run/secrets/lyra/model-catalog-api-key",
            "assume_text_output_when_missing": True,
        })
        pod = pod_spec(objects, "control-plane")
        self.assertEqual(projected_items(pod, "credentials")["llm-gateway-api-key"], ("gateway-config", "gateway-api-key"))
        self.assertEqual(projected_items(pod, "credentials")["model-catalog-api-key"], ("catalog-config", "api-key"))
        mount = next(item for item in pod["containers"][0]["volumeMounts"] if item["name"] == "credentials")
        self.assertTrue(mount["readOnly"])
        self.assertNotIn("gateway-config", json.dumps(config))

    def test_cors_uses_console_origin_by_default_and_can_be_disabled(self):
        item = values()
        item["consoleOrigin"] += "/"
        config = configuration(render(item), "control-plane")
        self.assertEqual(config["server"]["public_http"]["cors_allowed_origins"], "https://maas.example.test")
        self.assertNotIn("llm_gateway", config["data"])
        self.assertNotIn("model_catalog", config["data"])
        item["controlPlane"] = {"corsAllowedOrigins": []}
        config = configuration(render(item), "control-plane")
        self.assertEqual(config["server"]["public_http"]["cors_allowed_origins"], "")

    def test_outbound_and_cors_values_reject_invalid_shapes(self):
        for section, values_override, expected in (
            ("llmGateway", {"baseURL": "http://gateway"}, "existingSecret"),
            ("llmGateway", {"existingSecret": "keys"}, "baseURL"),
            ("llmGateway", {"baseURL": "http://gateway/path", "existingSecret": "keys"}, "baseURL"),
            ("llmGateway", {"baseURL": "https://user:pass@gateway", "existingSecret": "keys"}, "baseURL"),
            ("llmGateway", {"baseURL": "http://gateway:65536", "existingSecret": "keys"}, "valid port"),
            ("llmGateway", {"baseURL": "http://gateway", "existingSecret": "keys", "apiKeySecretKey": "../key"}, "apiKeySecretKey"),
            ("llmGateway", {"baseURL": "http://gateway", "existingSecret": "keys", "apiKey": "plaintext"}, "apiKey"),
            ("modelCatalog", {"baseURL": "http://catalog", "existingSecret": "keys"}, "baseURL"),
            ("modelCatalog", {"baseURL": "http://10.20.300.40:8080", "existingSecret": "keys"}, "baseURL"),
            ("modelCatalog", {"baseURL": "https://catalog/path#fragment", "existingSecret": "keys"}, "baseURL"),
            ("modelCatalog", {"assumeTextOutputWhenMissing": True}, "baseURL"),
            ("corsAllowedOrigins", ["https://console.example.test/path"], "corsAllowedOrigins"),
            ("corsAllowedOrigins", "https://console.example.test", "corsAllowedOrigins"),
        ):
            with self.subTest(section=section, expected=expected):
                item = values()
                item["controlPlane"] = {section: values_override}
                error = render(item, failure=True)
                self.assertIn(expected, error)
                self.assertNotIn("user:pass", error)
                self.assertNotIn("plaintext", error)

    def test_upgrade_preserves_claim_and_external_datastores(self):
        before, after = render(), render(upgrade=True)
        claim = ("PersistentVolumeClaim", "maas-ai-gateway-reports")
        self.assertEqual(before[claim], after[claim])
        self.assertEqual(after[claim]["metadata"]["annotations"]["helm.sh/resource-policy"], "keep")
        item = values()
        item["persistence"] = {"existingClaim": "prior-reports"}
        objects = render(item, upgrade=True)
        self.assertFalse(any(kind == "PersistentVolumeClaim" for kind, _ in objects))
        pod = objects["Deployment", "maas-ai-gateway-gateway"]["spec"]["template"]["spec"]
        self.assertEqual(pod["volumes"][0]["persistentVolumeClaim"]["claimName"], "prior-reports")

    def test_layout_controls_configs_ports_and_secret_mounts(self):
        for layout, upgrade, expected in (("", False, "all"), ("", True, "split"),
                                          ("all", True, "all"), ("gateway-only", False, "gateway-only"),
                                          ("split", False, "split")):
            with self.subTest(layout=layout, upgrade=upgrade):
                item = values()
                item["layout"] = layout
                objects = render(item, upgrade=upgrade)
                config = configuration(objects, "gateway")
                pod = pod_spec(objects, "gateway")
                self.assertEqual(config["mode"], "all" if expected == "all" else "ai-gateway")
                self.assertEqual("engine" in config, expected == "all")
                self.assertEqual("remote" in config, expected == "split")
                for container in pod["containers"]:
                    self.assertNotIn("env", container)
                gateway = pod["containers"][0]
                mounted = {volume["name"] for volume in gateway["volumeMounts"]}
                self.assertEqual("reports" in mounted, expected == "all")
                self.assertEqual(gateway["ports"], [{"name": "public", "containerPort": 8080}])
                secrets = projected_items(pod, "gateway-credentials")
                self.assertEqual("delegation-key" in secrets, expected != "gateway-only")
                self.assertEqual("engine-token" in secrets, expected == "split")
                self.assertEqual("internal-api" in secrets, expected == "all")
                self.assertEqual(len(pod["containers"]), 2 if expected == "split" else 1)
                if expected == "split":
                    engine = configuration(objects, "gateway", "engine.yaml")
                    self.assertEqual(engine["mode"], "lyra-engine")
                    self.assertEqual(engine["engine"]["listen"], "127.0.0.1:8082")
                    self.assertEqual(config["remote"]["callback_listen"], "127.0.0.1:8081")
                    self.assertNotIn("delegation-key", projected_items(pod, "engine-credentials"))
                    self.assertNotIn("readinessProbe", pod["containers"][1])
                if expected == "gateway-only":
                    self.assertFalse(any(kind == "PersistentVolumeClaim" for kind, _ in objects))

    def test_lyra_content_capture_is_opt_in_and_shared(self):
        engine_key = "content_capture_ttl_seconds"
        control_key = "lyra_content_capture_ttl_seconds"
        defaults = render()
        self.assertNotIn(engine_key, configuration(defaults, "gateway")["engine"])
        self.assertNotIn(control_key, configuration(defaults, "control-plane")["data"])
        for layout in ("split", "all", "gateway-only"):
            item = values()
            item.update(layout=layout, engine={"contentCaptureTTLSeconds": 86400})
            objects = render(item)
            data = configuration(objects, "control-plane")["data"]
            gateway = configuration(objects, "gateway")
            if layout == "gateway-only":
                self.assertNotIn(control_key, data)
                self.assertNotIn("engine", gateway)
                continue
            config = configuration(objects, "gateway", "engine.yaml") if layout == "split" else gateway
            self.assertEqual(config["engine"][engine_key], 86400)
            self.assertEqual(data[control_key], 86400)
        for invalid in (-1, 1.5, 86401, True):
            item = values()
            item["engine"] = {"contentCaptureTTLSeconds": invalid}
            render(item, failure=True)

    def test_deprecated_tool_candidate_limit_is_ignored(self):
        key = "composition_tool_candidate_max_output_tokens"
        legacy_key = "compositionToolCandidateMaxOutputTokens"
        for layout in ("all", "split", "gateway-only"):
            item = values()
            item["layout"] = layout
            defaults = render(item)
            self.assertNotIn(key, json.dumps(list(defaults.values())))
            for limit in (0, 512, 4294967295):
                with self.subTest(layout=layout, limit=limit):
                    item["engine"] = {legacy_key: limit}
                    objects = render(item)
                    self.assertNotIn(key, json.dumps(list(objects.values())))
                    self.assertNotIn(legacy_key, json.dumps(list(objects.values())))
                    self.assertEqual(objects, defaults)
            for invalid in (-1, 1.5, 4294967296, True, "512"):
                with self.subTest(layout=layout, invalid=invalid):
                    item["engine"] = {legacy_key: invalid}
                    self.assertIn(legacy_key, render(item, failure=True))

    def test_configuration_change_updates_probe_port_and_pod_checksum(self):
        item = values()
        before = render()
        item["ports"] = {"internal": 28889}
        after = render(item)
        key = "Deployment", "maas-ai-gateway-gateway"
        def checksum(objects):
            return objects[key]["spec"]["template"]["metadata"]["annotations"]["checksum/configuration"]
        self.assertNotEqual(checksum(before), checksum(after))
        self.assertEqual(after["Service", "maas-ai-gateway-internal"]["spec"]["ports"][0]["port"], 28889)
        self.assertTrue(configuration(after, "gateway")["control_plane"]["base_url"].endswith(":28889"))
        item["ports"]["controlPlane"] = 28889
        self.assertIn("must differ", render(item, failure=True))

    def test_migration_is_explicit_and_never_retries_failed_sql(self):
        item = values()
        item["migration"] = {"enabled": True}
        self.assertIn("migration.mode", render(item, failure=True))
        for mode in ("initialize", "upgrade"):
            item["migration"]["mode"] = mode
            job = render(item)["Job", "maas-ai-gateway-migrate"]
            self.assertEqual(job["spec"]["backoffLimit"], 0)
            pod = job["spec"]["template"]["spec"]
            container = pod["containers"][0]
            self.assertEqual(container["args"], [mode])
            self.assertNotIn("env", container)
            database = next(volume["secret"] for volume in pod["volumes"] if volume["name"] == "database")
            self.assertEqual(database["secretName"], "gateway-database")
            self.assertEqual(database["items"], [{"key": "database-url", "path": "postgres-dsn"}])
            self.assertIn("pre-upgrade", job["metadata"]["annotations"]["helm.sh/hook"])

    def test_pod_labels_and_optional_tls_trust(self):
        default_objects = render()
        for component in ("control-plane", "gateway"):
            metadata = default_objects["Deployment", "maas-ai-gateway-" + component]["spec"]["template"]["metadata"]
            self.assertEqual(metadata["labels"]["app.kubernetes.io/name"], "ai-gateway")
            pod = pod_spec(default_objects, component)
            self.assertNotIn("hostAliases", pod)
            self.assertFalse(any(v["name"] == "tls-trust" for v in pod["volumes"]))
            self.assertNotIn("env", pod["containers"][0])

        item = values()
        item["migration"] = {"enabled": True, "mode": "upgrade"}
        item["tlsTrust"] = {
            "configMapName": "custom-ca",
            "key": "ca.pem",
            "hostAliases": [{"ip": "10.0.0.2", "hostnames": ["id.example.test"]}],
        }
        item["layout"] = "split"
        trusted = render(item)
        job_labels = trusted["Job", "maas-ai-gateway-migrate"]["spec"]["template"]["metadata"]["labels"]
        self.assertEqual(job_labels["app.kubernetes.io/name"], "ai-gateway")
        self.assertEqual(job_labels["app.kubernetes.io/component"], "migration")

        for component in ("control-plane", "gateway"):
            pod = pod_spec(trusted, component)
            self.assertEqual(pod["hostAliases"], [{"ip": "10.0.0.2", "hostnames": ["id.example.test"]}])
            volume = next(v for v in pod["volumes"] if v["name"] == "tls-trust")
            self.assertEqual(volume["configMap"], {"name": "custom-ca"})
            for container in pod["containers"]:
                self.assertEqual(container["env"], [{"name": "SSL_CERT_FILE", "value": "/etc/lyra-tls-trust/ca.pem"}])
                mount = next(m for m in container["volumeMounts"] if m["name"] == "tls-trust")
                self.assertEqual(mount, {"name": "tls-trust", "mountPath": "/etc/lyra-tls-trust", "readOnly": True})
            before_sum = default_objects["Deployment", "maas-ai-gateway-" + component]["spec"]["template"]["metadata"]["annotations"]["checksum/configuration"]
            after_sum = trusted["Deployment", "maas-ai-gateway-" + component]["spec"]["template"]["metadata"]["annotations"]["checksum/configuration"]
            self.assertNotEqual(before_sum, after_sum)


if __name__ == "__main__":
    unittest.main()
