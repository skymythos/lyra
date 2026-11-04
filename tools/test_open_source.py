"""Regression tests for license and publication checks."""

import importlib.util
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

os.environ["PYTHONDONTWRITEBYTECODE"] = "1"
spec = importlib.util.spec_from_file_location("checks", Path(__file__).with_name("check_open_source.py"))
checks = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checks)


class PublicationChecks(unittest.TestCase):
    def test_comments_skip_literals_and_detect_inline_and_nested_comments(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "fixture.rs"
            source.write_text('let s = r##"中文 // data /* data */"##;\nlet x = 1; // 中文\n/* outer /* 中文 */ end */\n')
            self.assertEqual([line for line, _ in checks.comment_lines(source)], [2, 3])

    def test_configuration_comments_skip_quoted_data(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "fixture.toml"
            source.write_text('label = "中文 # data"\nnumber = 1 # 中文\n')
            self.assertEqual([line for line, _ in checks.comment_lines(source)], [2])

    def test_commit_body_and_range_are_checked(self):
        with tempfile.TemporaryDirectory() as directory:
            original = checks.ROOT
            checks.ROOT = Path(directory)
            try:
                def git(*args):
                    return subprocess.check_output(["git", *args], cwd=directory, text=True, stderr=subprocess.DEVNULL)
                git("init", "-b", "main")
                git("config", "user.name", "Fixture")
                git("config", "user.email", "fixture@example.invalid")
                git("-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "Initial source")
                baseline = git("rev-parse", "HEAD").strip()
                errors = []
                checks.check_commits(errors, None)
                self.assertEqual(errors, [])
                git("-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "English subject", "-m", "中文正文")
                checks.check_commits(errors, baseline)
                self.assertEqual(len(errors), 1)
                errors = []
                checks.check_commits(errors, "missing-base")
                self.assertEqual(len(errors), 1)
            finally:
                checks.ROOT = original

    def test_license_and_package_metadata_cannot_drift(self):
        errors = []
        checks.check_license(errors)
        self.assertEqual(errors, [])
        with tempfile.TemporaryDirectory() as directory:
            original = checks.ROOT
            for name in ["LICENSE", "gateway/Cargo.toml", "crates/lyra-engine/Cargo.toml", "tools/mock-llm-provider/Cargo.toml", "tools/usage-outbox-migrate/Cargo.toml", "README.md", "README.zh-CN.md", "CONTRIBUTING.md", "AGENTS.md", "LICENSING.md", "docs/gateway-build-storage.md", "gateway/Dockerfile", "tools/mock-llm-provider/Dockerfile"]:
                target = Path(directory) / name
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(original / name, target)
            checks.ROOT = Path(directory)
            try:
                (checks.ROOT / "LICENSE").write_text("Modified license")
                manifest = checks.ROOT / "gateway/Cargo.toml"
                manifest.write_text(manifest.read_text().replace("AGPL-3.0-only", "MIT"))
                checks.check_license(errors)
                self.assertEqual(len(errors), 2)
                shutil.copyfile(original / "LICENSE", checks.ROOT / "LICENSE")
                shutil.copyfile(original / "gateway/Cargo.toml", manifest)
                lyra_manifest = checks.ROOT / "crates/lyra-engine/Cargo.toml"
                lyra_manifest.write_text(lyra_manifest.read_text().replace("AGPL-3.0-only", "MIT"))
                errors = []
                checks.check_license(errors)
                self.assertEqual(len(errors), 1)
                self.assertIn("crates/lyra-engine/Cargo.toml", errors[0])
            finally:
                checks.ROOT = original


if __name__ == "__main__":
    unittest.main()
