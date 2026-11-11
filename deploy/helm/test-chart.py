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


class IndependentChartTests(unittest.TestCase):
    def test_default_has_no_sso_integration_or_migration(self):
        objects = render()
        self.assertFalse(any(kind in ("Secret", "Job", "StatefulSet") for kind, _ in objects))
        pod = objects["Deployment", "maas-ai-gateway-control-plane"]["spec"]["template"]["spec"]
        env = pod["containers"][0]["env"]
        self.assertFalse(any(item["name"].startswith(("PLATFORM_OIDC_", "PLATFORM_INTEGRATION_")) for item in env))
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
        pod = render(item)["Deployment", "maas-ai-gateway-control-plane"]["spec"]["template"]["spec"]
        env = {value["name"]: value for value in pod["containers"][0]["env"]}
        self.assertEqual(env["PLATFORM_INTEGRATION_TOKEN"]["valueFrom"]["secretKeyRef"]["name"], "integration")
        self.assertEqual(env["PLATFORM_OIDC_CLIENT_SECRET"]["valueFrom"]["secretKeyRef"]["name"], "oidc")
        item["oidc"]["issuer"] = "https://different.example.test/oidc"
        self.assertIn("must match", render(item, failure=True))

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

    def test_migration_is_explicit_and_never_retries_failed_sql(self):
        item = values()
        item["migration"] = {"enabled": True}
        self.assertIn("migration.mode", render(item, failure=True))
        for mode in ("initialize", "upgrade"):
            item["migration"]["mode"] = mode
            job = render(item)["Job", "maas-ai-gateway-migrate"]
            self.assertEqual(job["spec"]["backoffLimit"], 0)
            self.assertEqual(job["spec"]["template"]["spec"]["containers"][0]["args"], [mode])
            self.assertIn("pre-upgrade", job["metadata"]["annotations"]["helm.sh/hook"])


if __name__ == "__main__":
    unittest.main()
