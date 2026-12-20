import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).resolve().parent / "coverage_reports.py"


def lcov(source, *data):
    return "\n".join([f"SF:{source}", *data, "end_of_record", ""])


class CoverageReportsTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name) / "repository"
        (self.root / "scripts").mkdir(parents=True)
        (self.root / "control-plane").mkdir()
        shutil.copyfile(SCRIPT, self.root / "scripts/coverage_reports.py")
        (self.root / "control-plane/go.mod").write_text(
            "module example.com/custom/control\n\ngo 1.26\n", encoding="utf-8"
        )
        self.raw = self.root / "raw-report"
        self.output = self.root / "coverage"

    def run_report(self, kind, contents=None, raw=None, output=None):
        if contents is not None:
            self.raw.write_text(contents, encoding="utf-8")
        return subprocess.run(
            [
                sys.executable,
                str(self.root / "scripts/coverage_reports.py"),
                kind,
                str(raw or self.raw),
                str(output or self.output),
            ],
            cwd=self.root,
            capture_output=True,
            text=True,
            check=False,
        )

    def test_rust_splits_records_filters_test_paths_and_counts_unique_lines(self):
        contents = "TN:workspace\n" + "".join(
            [
                lcov("gateway/src/lib.rs", "DA:1,0", "DA:2,5", "LF:2", "LH:1"),
                lcov(self.root / "gateway/src/lib.rs", "DA:1,2", "DA:3,0"),
                lcov(self.root / "crates/lyra-engine/src/lib.rs", "DA:10,0", "DA:11,3"),
                lcov("gateway/src/handler/tests.rs", "DA:1,1"),
                lcov("gateway/src/handler/decision_tests.rs", "DA:1,1"),
                lcov("gateway/src/bin/llm_gateway_load_test.rs", "DA:1,1"),
                lcov("gateway/src/test_helpers/handler.rs", "DA:1,1"),
                lcov("gateway/src/tests/helper.rs", "DA:1,1"),
                lcov("tools/mock_provider.rs", "DA:1,1"),
                lcov("gateway/src/data.json", "DA:1,1"),
                lcov(self.root.parent / "dependency/gateway/src/lib.rs", "DA:1,1"),
                lcov("gateway/src/../../control-plane/foreign.rs", "DA:1,1"),
            ]
        )
        result = self.run_report("rust", contents)
        self.assertEqual(result.returncode, 0, result.stderr)
        gateway = (self.output / "gateway.info").read_text(encoding="utf-8")
        engine = (self.output / "engine.info").read_text(encoding="utf-8")
        self.assertEqual(
            gateway,
            "TN:workspace\n"
            + lcov("gateway/src/lib.rs", "DA:1,0", "DA:2,5", "LF:2", "LH:1")
            + lcov("gateway/src/lib.rs", "DA:1,2", "DA:3,0")
            + lcov("gateway/src/bin/llm_gateway_load_test.rs", "DA:1,1")
            + lcov("gateway/src/test_helpers/handler.rs", "DA:1,1"),
        )
        self.assertEqual(engine, lcov("crates/lyra-engine/src/lib.rs", "DA:10,0", "DA:11,3"))
        self.assertIn("4/5 lines covered", result.stdout)
        self.assertIn("1/2 lines covered", result.stdout)

    def test_console_normalizes_relative_absolute_and_repository_paths(self):
        contents = "".join(
            [
                lcov("src/api/client.ts", "DA:1,1", "DA:2,0"),
                lcov(self.root / "control-plane/console/src/views/page.tsx", "DA:7,1"),
                lcov("control-plane/console/src/state/store.ts", "DA:8,0"),
                lcov("./src/api/client.ts", "DA:2,1"),
                lcov("control-plane/console/tests/browser.ts", "DA:1,1"),
                lcov("src/../tests/outside.ts", "DA:1,1"),
                lcov(self.root.parent / "other/src/foreign.ts", "DA:1,1"),
            ]
        )
        result = self.run_report("console", contents)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(
            (self.output / "console.info").read_text(encoding="utf-8"),
            lcov("control-plane/console/src/api/client.ts", "DA:1,1", "DA:2,0")
            + lcov("control-plane/console/src/views/page.tsx", "DA:7,1")
            + lcov("control-plane/console/src/state/store.ts", "DA:8,0")
            + lcov("control-plane/console/src/api/client.ts", "DA:2,1"),
        )
        self.assertIn("3/4 lines covered", result.stdout)

    def test_go_normalizes_module_repository_and_absolute_paths(self):
        absolute = self.root / "control-plane/internal/third.go"
        contents = "\n".join(
            [
                "mode: atomic",
                "example.com/custom/control/api/first.go:1.1,3.2 3 1",
                "control-plane/internal/second.go:4.1,6.2 2 0",
                f"{absolute}:1.1,2.2 1 2",
                "example.com/custom/control-other/api/external.go:1.1,2.2 4 1",
                "example.com/custom/control/console/node_modules/a/extra.go:1.1,2.2 4 1",
                "control-plane/vendor/a/extra.go:1.1,2.2 4 1",
                "example.com/custom/control/../gateway/external.go:1.1,2.2 4 1",
                "",
            ]
        )
        result = self.run_report("go", contents)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(
            (self.output / "control-plane.out").read_text(encoding="utf-8"),
            "mode: atomic\n"
            "control-plane/api/first.go:1.1,3.2 3 1\n"
            "control-plane/internal/second.go:4.1,6.2 2 0\n"
            "control-plane/internal/third.go:1.1,2.2 1 2\n",
        )
        self.assertIn("4/6 statements covered", result.stdout)

    def test_missing_empty_and_unmeasurable_reports_fail(self):
        cases = [
            ("rust", None),
            ("console", ""),
            ("go", "  \n"),
            ("rust", lcov("gateway/src/lib.rs", "DA:1,1")),
            ("rust", lcov("gateway/src/tests.rs", "DA:1,1") + lcov("crates/lyra-engine/src/lib.rs", "DA:1,1")),
            ("console", lcov("src/no-lines.ts", "LF:0", "LH:0")),
            ("console", lcov("control-plane/console/tests/example.ts", "DA:1,1")),
            ("go", "mode: set\nexample.com/other/external.go:1.1,2.2 1 1\n"),
            ("go", "mode: count\nexample.com/custom/control/empty.go:1.1,2.2 0 0\n"),
        ]
        for index, (kind, contents) in enumerate(cases):
            with self.subTest(kind=kind, case=index):
                raw = self.root / f"input-{index}"
                if contents is not None:
                    raw.write_text(contents, encoding="utf-8")
                output = self.root / f"output-{index}"
                result = self.run_report(kind, raw=raw, output=output)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("coverage report error:", result.stderr)
                self.assertFalse(output.exists())

    def test_zero_coverage_is_accepted(self):
        cases = [
            (
                "rust",
                lcov("gateway/src/lib.rs", "DA:1,0")
                + lcov("crates/lyra-engine/src/lib.rs", "DA:1,0"),
                "0/1 lines covered",
            ),
            ("console", lcov("src/example.ts", "DA:1,0"), "0/1 lines covered"),
            ("go", "mode: set\ncontrol-plane/a.go:1.1,2.2 2 0\n", "0/2 statements covered"),
        ]
        for kind, contents, summary in cases:
            with self.subTest(kind=kind):
                result = self.run_report(kind, contents, output=self.root / f"zero-{kind}")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(summary, result.stdout)

    def test_malformed_reports_fail(self):
        cases = [
            ("console", "SF:src/example.ts\nDA:1,1\n"),
            ("console", "SF:src/example.ts\nSF:src/other.ts\nDA:1,1\nend_of_record\n"),
            ("console", lcov("src/example.ts", "DA:bad,1")),
            ("go", "mode: unknown\ncontrol-plane/a.go:1.1,2.2 1 1\n"),
            ("go", "mode: set\ncontrol-plane/a.go:invalid 1 1\n"),
        ]
        for index, (kind, contents) in enumerate(cases):
            with self.subTest(kind=kind, case=index):
                output = self.root / f"invalid-{index}"
                result = self.run_report(kind, contents, output=output)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("coverage report error:", result.stderr)
                self.assertFalse(output.exists())

    def test_output_cannot_overwrite_input(self):
        raw = self.root / "console.info"
        contents = lcov("src/example.ts", "DA:1,1")
        raw.write_text(contents, encoding="utf-8")
        result = self.run_report("console", raw=raw, output=self.root)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("output would overwrite input", result.stderr)
        self.assertEqual(raw.read_text(encoding="utf-8"), contents)

    def test_go_requires_module_directive(self):
        (self.root / "control-plane/go.mod").write_text("go 1.26\n", encoding="utf-8")
        result = self.run_report("go", "mode: set\ncontrol-plane/a.go:1.1,2.2 1 1\n")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("no module directive", result.stderr)
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()
