import argparse
import re
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent
RUST_ROOTS = {
    "gateway.info": Path("gateway/src"),
    "engine.info": Path("crates/lyra-engine/src"),
}
CONSOLE_ROOT = Path("control-plane/console/src")
GO_ROOT = Path("control-plane")


class CoverageError(Exception):
    pass


def relative_source(source, console=False):
    path = Path(source)
    if not path.is_absolute():
        base = ROOT / "control-plane/console" if console and path.parts[:1] == ("src",) else ROOT
        path = base / path
    try:
        return path.resolve().relative_to(ROOT.resolve())
    except (OSError, ValueError):
        return None


def within(path, directory):
    return path is not None and directory in path.parents


def rust_source_group(path):
    if path is None or path.suffix != ".rs":
        return None
    if "tests" in path.parts or path.name == "tests.rs" or path.name.endswith("_tests.rs"):
        return None
    for output, directory in RUST_ROOTS.items():
        if within(path, directory):
            return output
    return None


def lcov_records(contents):
    record = []
    for line in contents.splitlines():
        if line == "end_of_record":
            sources = [item[3:] for item in record if item.startswith("SF:")]
            if len(sources) != 1 or not sources[0]:
                raise CoverageError("LCOV record must contain exactly one source file")
            yield sources[0], record
            record = []
        else:
            record.append(line)
    if any(line.strip() for line in record):
        raise CoverageError("LCOV record is missing end_of_record")


def lcov_coverage(record, source, coverage):
    for line in record:
        if not line.startswith("DA:"):
            continue
        parts = line[3:].split(",")
        if len(parts) not in (2, 3):
            raise CoverageError(f"invalid LCOV line data in {source}: {line}")
        try:
            number, hits = int(parts[0]), int(parts[1])
        except ValueError as error:
            raise CoverageError(f"invalid LCOV line data in {source}: {line}") from error
        if number <= 0 or hits < 0:
            raise CoverageError(f"invalid LCOV line data in {source}: {line}")
        key = (source, number)
        coverage[key] = coverage.get(key, False) or hits > 0


def convert_lcov(contents, kind):
    names = list(RUST_ROOTS) if kind == "rust" else ["console.info"]
    reports = {name: [] for name in names}
    coverage = {name: {} for name in names}
    for original, record in lcov_records(contents):
        path = relative_source(original, console=kind == "console")
        if kind == "rust":
            group = rust_source_group(path)
        else:
            group = "console.info" if within(path, CONSOLE_ROOT) else None
        if group is None:
            continue
        source = path.as_posix()
        lcov_coverage(record, source, coverage[group])
        reports[group].extend(f"SF:{source}" if line.startswith("SF:") else line for line in record)
        reports[group].append("end_of_record")
    for name in names:
        if not coverage[name]:
            raise CoverageError(f"{name} has no measurable source lines")
    return {
        name: ("\n".join(reports[name]) + "\n", sum(coverage[name].values()), len(coverage[name]), "lines")
        for name in names
    }


def go_module():
    contents = (ROOT / GO_ROOT / "go.mod").read_text(encoding="utf-8")
    match = re.search(r"^module[ \t]+(\S+)", contents, re.MULTILINE)
    if not match:
        raise CoverageError("control-plane/go.mod has no module directive")
    return match.group(1)


def go_source(source, module):
    prefix = module + "/"
    if source.startswith(prefix):
        path = relative_source((GO_ROOT / source[len(prefix):]).as_posix())
    else:
        path = relative_source(source)
    if within(path, GO_ROOT) and path.suffix == ".go" and not {"node_modules", "vendor"}.intersection(path.parts):
        return path.as_posix()
    return None


def convert_go(contents):
    lines = contents.splitlines()
    if not lines or lines[0] not in {"mode: set", "mode: count", "mode: atomic"}:
        raise CoverageError("invalid Go coverprofile mode")
    module = go_module()
    report = [lines[0]]
    total = 0
    covered = 0
    for line in lines[1:]:
        if not line.strip():
            continue
        try:
            location, statements_text, hits_text = line.rsplit(None, 2)
            source, separator, positions = location.rpartition(":")
            statements, hits = int(statements_text), int(hits_text)
        except ValueError as error:
            raise CoverageError(f"invalid Go coverprofile entry: {line}") from error
        if (
            not source
            or not separator
            or not re.fullmatch(r"\d+\.\d+,\d+\.\d+", positions)
            or statements < 0
            or hits < 0
        ):
            raise CoverageError(f"invalid Go coverprofile entry: {line}")
        source = go_source(source, module)
        if source is None:
            continue
        total += statements
        if hits > 0:
            covered += statements
        report.append(f"{source}:{positions} {statements} {hits}")
    if total == 0:
        raise CoverageError("control-plane.out has no measurable statements")
    return {"control-plane.out": ("\n".join(report) + "\n", covered, total, "statements")}


def main():
    parser = argparse.ArgumentParser(description="Normalize coverage reports to repository-relative paths")
    parser.add_argument("kind", choices=("rust", "console", "go"))
    parser.add_argument("input", type=Path)
    parser.add_argument("output_dir", type=Path)
    args = parser.parse_args()

    try:
        contents = args.input.read_text(encoding="utf-8")
        if not contents.strip():
            raise CoverageError(f"coverage report is empty: {args.input}")
        reports = convert_go(contents) if args.kind == "go" else convert_lcov(contents, args.kind)
        for name in reports:
            if args.input.resolve() == (args.output_dir / name).resolve():
                raise CoverageError(f"output would overwrite input: {args.input}")
        args.output_dir.mkdir(parents=True, exist_ok=True)
        for name, (report, covered, total, unit) in reports.items():
            output = args.output_dir / name
            output.write_text(report, encoding="utf-8")
            print(f"{output}: {covered}/{total} {unit} covered ({covered / total:.2%})")
    except (CoverageError, OSError, UnicodeError) as error:
        print(f"coverage report error: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
