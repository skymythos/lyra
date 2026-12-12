"""Check local file initialization, layout isolation and legacy migration preparation."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from dev import compose_files, native_specs
from init_env import LEGACY_SECRETS, active_config, initialize, load_yaml, required_credentials
from upgrade_lyra import convert_candidate, load_legacy_env, normalize_legacy_redis


class EnvironmentTests(unittest.TestCase):
    def test_initialization_is_idempotent_and_preserves_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            self.assertTrue(initialize(path))
            config = active_config(path)
            store = config / "secrets"
            before = {item.name: item.read_bytes() for item in store.iterdir()}
            self.assertFalse(initialize(path))
            self.assertEqual(active_config(path), config)
            self.assertEqual({item.name: item.read_bytes() for item in store.iterdir()}, before)
            for name in required_credentials("all"):
                self.assertEqual((store / name).stat().st_mode & 0o777, 0o600)
            self.assertEqual(len({before[name] for name in required_credentials("all")}), len(required_credentials("all")))

    def test_initialization_refuses_to_rotate_missing_active_key(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            initialize(path)
            jwt = active_config(path) / "secrets/jwt"
            jwt.unlink()
            with self.assertRaisesRegex(RuntimeError, "Recover missing deployment credentials"):
                initialize(path)
            self.assertFalse(jwt.exists())

    def test_layout_uses_only_relevant_configs_and_secrets(self):
        for layout in ("all", "split", "gateway-only"):
            with self.subTest(layout=layout), tempfile.TemporaryDirectory() as directory:
                path = Path(directory)
                initialize(path, layout)
                config = active_config(path)
                gateway = load_yaml(config / "compose/gateway.yaml")
                self.assertEqual("remote" in gateway, layout == "split")
                self.assertEqual("engine" in gateway, layout == "all")
                project, selected, paths, options = compose_files(config)
                self.assertEqual(project, "ai-gateway")
                self.assertEqual(selected, layout)
                self.assertEqual("lyra-engine" in options["services"], layout == "split")
                mounts = options["services"]["prepare-secrets"]["volumes"]
                self.assertEqual("lyra-data:/ready/reports" in mounts, layout != "gateway-only")
                command = options["services"]["prepare-secrets"]["command"]
                self.assertNotIn("postgres-dsn", command[1].split(","))
                if layout == "split":
                    self.assertNotIn("delegation-key", command[3].split(","))
                self.assertEqual(any(path.name == "compose.split.yaml" for path in paths), layout == "split")
                with patch.dict(os.environ, {"AI_GATEWAY_MODE": "conflict", "VITE_PORT": "8999"}, clear=True):
                    native = native_specs("all", config)
                self.assertEqual("lyra-engine" in native, layout == "split")
                self.assertEqual(native["console"][2], [5173])
                self.assertEqual(native["gateway"][0][1], "--config")

    def test_compose_role_files_are_readable_by_container_uid_under_private_umask(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            old = os.umask(0o077)
            try:
                initialize(path, "split")
            finally:
                os.umask(old)
            root = active_config(path)
            for name in ("control-plane.yaml", "gateway.yaml", "engine.yaml"):
                self.assertEqual((root / "compose" / name).stat().st_mode & 0o777, 0o644)
                self.assertEqual((root / "native" / name).stat().st_mode & 0o777, 0o600)
            self.assertEqual((root / "compose").stat().st_mode & 0o777, 0o700)
            self.assertEqual((root / "secrets/jwt").stat().st_mode & 0o777, 0o600)

    def test_native_console_proxy_and_api_have_different_destinations(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            initialize(path, settings={"VITE_PORT": "5101", "CONTROL_PLANE_PORT": "18081"})
            native = active_config(path) / "native"
            control = load_yaml(native / "control-plane.yaml")
            vite = json.loads((native / "console.dev.json").read_text())
            self.assertEqual(control["console"]["dev_proxy_url"], "http://127.0.0.1:5101")
            self.assertEqual(vite["platformProxyTarget"], "http://127.0.0.1:18081")

    def test_migration_keeps_redis_tls_and_rejects_ambiguous_seeds(self):
        config = {"addr": "rediss://one:6380,rediss://two", "tls": False}
        normalize_legacy_redis(config)
        self.assertEqual(config, {"addr": "one:6380,two:6379", "tls": True})
        for addr in ("rediss://one,redis://two", "rediss://:password@one:6380", "rediss://one/1"):
            with self.assertRaises(RuntimeError):
                normalize_legacy_redis({"addr": addr})

    def test_render_compose_has_no_application_environment_and_no_engine_dependency(self):
        for layout in ("all", "split", "gateway-only"):
            with self.subTest(layout=layout), tempfile.TemporaryDirectory() as directory:
                path = Path(directory)
                initialize(path, layout)
                config = active_config(path)
                command = [sys.executable, str(Path(__file__).parent / "dev.py"), "compose",
                           "--deployment", str(path), "config", "--format", "json"]
                result = subprocess.run(command, check=True, text=True, capture_output=True)
                services = json.loads(result.stdout)["services"]
                for role in ("gateway", "control-plane", "lyra-engine"):
                    if role in services:
                        self.assertNotIn("environment", services[role])
                self.assertNotIn("lyra-engine", services["gateway"]["depends_on"])
                self.assertNotIn((config / "secrets/jwt").read_text().strip(), result.stdout)

    def test_migration_preserves_keys_ports_and_effective_control_config(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            env = path / "legacy.env"
            contents = {key: f"legacy-test-{idx}" for idx, key in enumerate(LEGACY_SECRETS)}
            contents.update(GATEWAY_PORT="18080", CONSOLE_ORIGIN="http://localhost:24240", TRUSTED_XFF_HOPS="1")
            env.write_text("".join(f"{key}={value}\n" for key, value in contents.items()))
            candidate, layout = convert_candidate(path, load_legacy_env(env), {}, {}, {
                "gateway_internal": {"base_url": "http://old-effective-gateway:8080"},
                "web_security": {"allowed_origins": ["http://old.example.test"]},
            })
            self.assertEqual(layout, "split")
            self.assertEqual(load_yaml(candidate / "compose/settings.yaml")["ports"]["GATEWAY_PORT"], 18080)
            self.assertEqual(load_yaml(candidate / "native/gateway.yaml")["gateway"]["listen"], "127.0.0.1:18080")
            self.assertEqual(load_yaml(candidate / "compose/gateway.yaml")["gateway"]["trusted_xff_hops"], 1)
            control = load_yaml(candidate / "compose/control-plane.yaml")
            self.assertEqual(control["data"]["gateway_internal"]["base_url"], "http://old-effective-gateway:8080")
            self.assertEqual(control["server"]["public_http"]["cors_allowed_origins"], "http://old.example.test")
            self.assertEqual((candidate / "secrets/config-encryption").read_text().strip(),
                             contents["PLATFORM_CONFIG_ENCRYPT_KEY"])
            self.assertFalse((path / "current").exists())
            self.assertEqual(load_legacy_env(env), contents)

    def test_migration_rejects_conflicting_credentials_and_masked_exports(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            inputs = {key: f"legacy-test-{idx}" for idx, key in enumerate(LEGACY_SECRETS)}
            with self.assertRaisesRegex(RuntimeError, "conflicting.*PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN"):
                convert_candidate(path, inputs, {"PLATFORM_GATEWAY_TOKEN": "different"}, {}, {})
            for key in ("***", "enc:v1:legacy-ciphertext"):
                with self.assertRaisesRegex(RuntimeError, "original credential for data.llm_gateway.api_key_file"):
                    convert_candidate(path, inputs, {}, {}, {"llm_gateway": {"api_key": key}})
            with self.assertRaisesRegex(RuntimeError, "Unmapped field"):
                convert_candidate(path, inputs, {}, {}, {"llm_gateway": {"unrecognized": "value"}})


if __name__ == "__main__":
    unittest.main()
