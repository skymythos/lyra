"""Check secret preservation and the deployment-to-native configuration boundary."""

import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from dev import component_env, runtime_env
from init_env import SECRET_KEYS, initialize, load_env


class EnvironmentTests(unittest.TestCase):
    def test_initialization_preserves_existing_encryption_keys(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            self.assertTrue(initialize(path))
            before = path.read_bytes()
            self.assertFalse(initialize(path))
            self.assertEqual(path.read_bytes(), before)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            with patch.dict(os.environ, {}, clear=True):
                values = load_env(path)
            self.assertEqual(len({values[key] for key in SECRET_KEYS}), len(SECRET_KEYS))
            self.assertTrue(all(len(bytes.fromhex(values[key])) == 32 for key in SECRET_KEYS))

    def test_missing_configuration_fails_without_creating_secrets(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            with self.assertRaises(RuntimeError):
                load_env(path)
            self.assertFalse(path.exists())

    def test_symlink_target_is_never_overwritten(self):
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / "existing"
            target.write_text("keep")
            link = Path(directory) / ".env"
            link.symlink_to(target)
            self.assertFalse(initialize(link))
            self.assertEqual(target.read_text(), "keep")

    def test_native_services_share_the_authenticated_usage_contract(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            initialize(path)
            with patch.dict(os.environ, {"CONTROL_PLANE_INTERNAL_PORT": "28989"}, clear=True):
                values = load_env(path)
                env = runtime_env(values)
            self.assertEqual(env["PLATFORM_GATEWAY_TOKEN"], env["PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN"])
            self.assertEqual(env["PLATFORM_USAGE_REPORT_URL"], "http://127.0.0.1:28989/inner/api/v1/gateway/usage/report")
            self.assertEqual(env["PLATFORM_HYDRATE_URL"], "http://127.0.0.1:28989/inner/api/v1/apikey/hydrate")
            self.assertEqual(env["REDIS_ADDR"], env["PLATFORM_DATA_REDIS_ADDR"])
            self.assertEqual(env["REDIS_PASSWORD"], env["PLATFORM_DATA_REDIS_PASSWORD"])
            engine = component_env("lyra-engine", env, values)
            self.assertEqual(engine["AI_GATEWAY_MODE"], "engine")
            self.assertEqual(engine["GATEWAY_INTERNAL_URL"], "http://127.0.0.1:8081")
            self.assertEqual(engine["LYRA_ENGINE_TOKEN"], env["LYRA_ENGINE_TOKEN"])
            self.assertNotIn("LYRA_DELEGATION_KEY", engine)
            self.assertNotIn("PLATFORM_AUTH_JWT_SECRET", engine)

    def test_upgrade_adds_only_missing_lyra_configuration(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            initialize(path)
            legacy = "\n".join(line for line in path.read_text().splitlines()
                               if not line.startswith("LYRA_")) + "\n"
            path.write_text(legacy)
            self.assertFalse(initialize(path))
            upgraded = path.read_text()
            self.assertTrue(upgraded.startswith(legacy))
            with patch.dict(os.environ, {}, clear=True):
                values = load_env(path)
            self.assertTrue(values["LYRA_DELEGATION_KEY"])
            self.assertFalse(initialize(path))
            self.assertEqual(path.read_text(), upgraded)


if __name__ == "__main__":
    unittest.main()
