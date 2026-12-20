#!/usr/bin/env python3
"""Check public-source language and documentation conventions."""

from __future__ import annotations

import argparse
import hashlib
import os
import re
import subprocess
import sys
from pathlib import Path

from check_schema import check_schema


ROOT = Path(__file__).resolve().parent.parent
LICENSE_SHA256 = "0d96a4ff68ad6d4b6f1f30f713b18d5184912ba8dd389f86aa7710db079abcb0"
CJK = re.compile(r"[\u3400-\u9fff]")
EXCLUDED_PARTS = {".git", ".codegraph", ".worktree", ".handoff", "target", "__pycache__", "control-plane", "node_modules", "artifacts", ".local"}
SOURCE_SUFFIXES = {".rs", ".py", ".sh", ".toml", ".yaml", ".yml"}
DOC_PAIRS = (
    ("README.md", "README.zh-CN.md"),
    ("gateway/README.md", "gateway/README.zh-CN.md"),
    ("crates/lyra-engine/README.md", "crates/lyra-engine/README.zh-CN.md"),
    ("context-kg/business/lyra.md", "context-kg/business/lyra.zh-CN.md"),
    ("context-kg/technical/operations/deployment.md", "context-kg/technical/operations/deployment.zh-CN.md"),
    ("context-kg/technical/operations/kubernetes.md", "context-kg/technical/operations/kubernetes.zh-CN.md"),
    ("context-kg/technical/contracts/model-catalog.md", "context-kg/technical/contracts/model-catalog.zh-CN.md"),
    ("context-kg/technical/contracts/platform-integration.md", "context-kg/technical/contracts/platform-integration.zh-CN.md"),
    ("context-kg/technical/research/provider-endpoint-survey.md", "context-kg/technical/research/provider-endpoint-survey.zh-CN.md"),
)
BILINGUAL_DOCS = (
    "CONTRIBUTING.md",
    "AGENTS.md",
    "LICENSING.md",
    "context-kg/tasks/lessons.md",
    "context-kg/business/platform-console.md",
    "context-kg/technical/adr/workspace-supply-console.md",
    "context-kg/technical/operations/gateway-build-storage.md",
    "tools/mock-llm-provider/README.md",
)


def source_files() -> list[Path]:
    files: list[Path] = []
    for root, directories, names in os.walk(ROOT):
        directories[:] = [name for name in directories if name not in EXCLUDED_PARTS]
        directory = Path(root)
        for name in names:
            path = directory / name
            if path.name == "Dockerfile" or path.suffix in SOURCE_SUFFIXES:
                files.append(path)
    return files


def comment_lines(path: Path) -> list[tuple[int, str]]:
    text = path.read_text(encoding="utf-8")
    comments: list[tuple[int, str]] = []
    if path.suffix == ".rs":
        tokens = re.compile(
            r'(?:br|cr|r)(?P<hashes>\#*)".*?"(?P=hashes)'
            r'|"(?:\\.|[^"\\])*"'
            r"|'(?:\\.|[^'\\\n])'"
            r'|(?P<line>//[^\n]*)|(?P<block>/\*)',
            re.DOTALL,
        )
        position = 0
        while match := tokens.search(text, position):
            start = match.start()
            position = match.end()
            if match.group("block"):
                depth = 1
                while depth and position < len(text):
                    delimiter = re.search(r"/\*|\*/", text[position:])
                    if delimiter is None:
                        position = len(text)
                        break
                    depth += 1 if delimiter.group() == "/*" else -1
                    position += delimiter.end()
            elif not match.group("line"):
                continue
            comment = text[start:position]
            if CJK.search(comment):
                comments.append((text.count("\n", 0, start) + 1, comment.strip()))
        return comments
    # Skip quoted data before checking hash comments in configuration and scripts.
    tokens = re.compile(r"\"(?:\\.|[^\"\\])*\"|'(?:\\.|[^'\\])*'|(?P<comment>\#[^\n]*)")
    for match in tokens.finditer(text):
        if match.group("comment") and CJK.search(match.group()):
            comments.append((text.count("\n", 0, match.start()) + 1, match.group().strip()))
    return comments


def check_docs(errors: list[str]) -> None:
    for english, chinese in DOC_PAIRS:
        english_path = ROOT / english
        chinese_path = ROOT / chinese
        if not english_path.is_file() or not chinese_path.is_file():
            errors.append(f"missing paired documentation: {english} and {chinese}")
            continue
        chinese_link = os.path.relpath(chinese_path, english_path.parent)
        english_link = os.path.relpath(english_path, chinese_path.parent)
        if f"]({chinese_link})" not in english_path.read_text(encoding="utf-8"):
            errors.append(f"{english} must link to {chinese_link}")
        if f"]({english_link})" not in chinese_path.read_text(encoding="utf-8"):
            errors.append(f"{chinese} must link to {english_link}")
    for document in BILINGUAL_DOCS:
        path = ROOT / document
        if not path.is_file():
            errors.append(f"missing bilingual documentation: {document}")
            continue
        content = path.read_text(encoding="utf-8")
        if "## English" not in content or "## 中文" not in content:
            errors.append(f"{document} must contain ## English and ## 中文 sections")


def check_commits(errors: list[str], base_ref: str | None) -> None:
    def git(*args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(["git", *args], cwd=ROOT, text=True, capture_output=True)

    head = git("rev-parse", "--verify", "HEAD")
    if head.returncode:
        if base_ref:
            errors.append("cannot check a commit range without HEAD")
        else:
            print("No commits yet; commit-language check has no messages to inspect.")
        return
    revision = "HEAD"
    if base_ref and set(base_ref) != {"0"}:
        base = git("rev-parse", "--verify", "--end-of-options", base_ref + "^{commit}")
        if base.returncode:
            errors.append("commit base does not resolve; fetch full history before checking")
            return
        revision = base.stdout.strip() + "..HEAD"
    commits = git("rev-list", revision)
    if commits.returncode:
        errors.append("cannot enumerate introduced commits")
        return
    for commit in commits.stdout.splitlines():
        message = git("show", "-s", "--format=%B", commit)
        if message.returncode or not message.stdout.strip() or CJK.search(message.stdout):
            errors.append(f"commit {commit}: expected an English subject and body")


def check_license(errors: list[str]) -> None:
    license_path = ROOT / "LICENSE"
    if not license_path.is_file() or hashlib.sha256(license_path.read_bytes()).hexdigest() != LICENSE_SHA256:
        errors.append("LICENSE must be the unmodified official AGPL v3 text")
    for manifest in (
        "gateway/Cargo.toml",
        "crates/lyra-engine/Cargo.toml",
        "tools/mock-llm-provider/Cargo.toml",
        "tools/usage-outbox-migrate/Cargo.toml",
    ):
        content = (ROOT / manifest).read_text().split("[package]", 1)[1]
        package = content.split("\n[", 1)[0]
        if not re.search(r'^license\s*=\s*"AGPL-3.0-only"\s*$', package, re.MULTILINE):
            errors.append(f"{manifest}: expected AGPL-3.0-only")
    for document in ("README.md", "README.zh-CN.md", "CONTRIBUTING.md", "AGENTS.md", "LICENSING.md"):
        if "AGPL-3.0-only" not in (ROOT / document).read_text():
            errors.append(f"{document}: missing approved license identifier")
    for dockerfile in ("gateway/Dockerfile", "tools/mock-llm-provider/Dockerfile"):
        content = (ROOT / dockerfile).read_text()
        if 'org.opencontainers.image.licenses="AGPL-3.0-only"' not in content or "COPY LICENSE " not in content:
            errors.append(f"{dockerfile}: missing license label or license copy")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-ref", default=os.environ.get("CHECK_BASE_REF") or None)
    options = parser.parse_args()
    errors: list[str] = []
    errors.extend(check_schema(ROOT))
    check_docs(errors)
    check_license(errors)
    check_commits(errors, options.base_ref)
    for path in source_files():
        for number, comment in comment_lines(path):
            errors.append(f"Chinese source comment: {path.relative_to(ROOT)}:{number}: {comment}")
    if errors:
        print("Open-source checks failed:", file=sys.stderr)
        print("\n".join(f"- {error}" for error in errors), file=sys.stderr)
        return 1
    print("Open-source checks passed.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
