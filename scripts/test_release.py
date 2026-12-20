"""Check the contents of the standalone installation archives without a registry."""

from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import yaml

from init_env import ROOT


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.images = {
            name: "ghcr.io/example/lyra-" + component + "@sha256:" + str(index) * 64
            for index, (name, component) in enumerate([
                ("controlPlane", "control-plane"), ("gateway", "gateway"), ("migrations", "migrations")
            ], 1)
        }

    def package(self, layout, target):
        source = self.root / "images.yaml"
        source.write_text(yaml.safe_dump({"images": self.images}))
        return subprocess.run([sys.executable, str(ROOT / "deploy/package.py"), "--images", str(source),
                               "--output", str(target), "--layout", layout], cwd=self.root, capture_output=True,
                              text=True)

    def test_release_tags(self):
        def classify(tag):
            return subprocess.run(["bash", str(ROOT / "deploy/release-version.sh"), tag],
                                  capture_output=True, text=True)

        for tag, flag in [("v1.0.0", "false"), ("v1.0.0-ALPHA.0", "true"), ("v2.12.3-ALPHA.10", "true")]:
            with self.subTest(tag=tag):
                result = classify(tag)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout.strip(), "prerelease=" + flag)
        for tag in ["1.0.0", "v01.0.0", "v1.0.0-ALPHA", "v1.0.0-ALPHA.01",
                    "v1.0.0-alpha.0", "v1.0.0-ALPHA.0+build", "v1x0x0"]:
            with self.subTest(tag=tag):
                self.assertNotEqual(classify(tag).returncode, 0)

    def test_archives_are_portable_and_secret_free(self):
        for layout in ("all", "split", "gateway-only"):
            with self.subTest(layout=layout):
                target = self.root / layout
                result = self.package(layout, target)
                self.assertEqual(result.returncode, 0, result.stderr)
                manifest = (target / "compose.yaml").read_text()
                self.assertNotIn(str(ROOT), manifest)
                self.assertNotIn(str(self.root), manifest)
                services = yaml.safe_load(manifest)["services"]
                self.assertEqual(services["gateway"]["image"], self.images["gateway"])
                self.assertEqual(services["control-plane"]["image"], self.images["controlPlane"])
                self.assertEqual("lyra-engine" in services, layout == "split")
                if layout == "split":
                    self.assertEqual(services["lyra-engine"]["image"], self.images["gateway"])
                for service in services.values():
                    self.assertNotIn("build", service)
                self.assertEqual(yaml.safe_load((target / "gateway.yaml").read_text())["mode"],
                                 {"all": "all", "split": "ai-gateway", "gateway-only": "ai-gateway"}[layout])
                for path in target.rglob("*"):
                    self.assertFalse(path.is_symlink())
                    if path.is_file():
                        self.assertNotRegex(path.read_text(), r"postgres://controlplane:[0-9a-f]{64}@", path.name)
                self.assertEqual((target / "LICENSE").read_bytes(), (ROOT / "LICENSE").read_bytes())

    def test_rejects_unpinned_images(self):
        for name, image in list(self.images.items()):
            with self.subTest(name=name):
                self.images[name] = image.split("@")[0] + ":latest"
                result = self.package("all", self.root / name)
                self.assertNotEqual(result.returncode, 0)
                self.images[name] = image
