"""Classify Debundle source modules by their consumers, without running Lean."""

import argparse
import ast
import re
from collections import Counter
from collections.abc import Iterator
from pathlib import Path

# Each package and the `import_prefix` of its Lean targets.
PACKAGES = {"checker": "Checker", "cli": "Cli", "operation_log": "OperationLog"}
IMPORT = re.compile(
    r"^(?:(?:public|private|meta) )*import (?:all )?((?:Checker|Cli|OperationLog)\.[\w.]+)", re.MULTILINE
)


def audit_roots(build: str) -> set[str]:
    # Parse, never evaluate, the literal modules lists in this package.
    roots: set[str] = set()
    for call in ast.walk(ast.parse(build)):
        if isinstance(call, ast.Call) and isinstance(call.func, ast.Name) and call.func.id == "lean_proof_test":
            modules = next(arg.value for arg in call.keywords if arg.arg == "modules")
            roots.update(
                name for name in ast.literal_eval(modules) if name.startswith(("Checker.", "Cli.", "OperationLog."))
            )
    return roots


def closure(edges: dict[str, list[str]], roots: set[str]) -> set[str]:
    seen = set()
    todo = list(roots)
    while todo:
        name = todo.pop()
        if name not in seen:
            seen.add(name)
            todo.extend(edges[name])
    return seen


def inventory(root: Path) -> Iterator[tuple[str, str, int]]:
    source = {
        ".".join((prefix, *path.relative_to(root / package).with_suffix("").parts)): path.read_text()
        for package, prefix in PACKAGES.items()
        for path in sorted((root / package).rglob("[A-Z]*.lean"))
        if not path.is_relative_to(root / "cli/examples")
    }
    edges = {name: IMPORT.findall(text) for name, text in source.items()}
    cli = closure(edges, {"Cli.Main"})
    audit = set().union(*(audit_roots((root / package / "BUILD.bazel").read_text()) for package in PACKAGES))
    fixtures = {
        name
        for name in source
        if any(
            part.startswith(("Test", "Fixture", "Example")) or part.endswith(("Test", "Fixture"))
            for part in name.split(".")
        )
    }
    groups = {
        "cli": cli,
        "fixture/test": fixtures,
        "audit root": audit,
        "audit dependency": closure(edges, audit),
        "test support": closure(edges, fixtures),
        "other": source.keys(),
    }
    for name, text in source.items():
        scope = next(group for group, names in groups.items() if name in names)
        yield scope, name, len(text.splitlines())


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--list", action="store_true", help="Include individual modules")
    args = parser.parse_args()
    counts: Counter[str] = Counter()
    lines: Counter[str] = Counter()
    for group, name, size in inventory(Path(__file__).resolve().parent.parent):
        counts[group] += 1
        lines[group] += size
        if args.list:
            print(group, name, size, sep="\t")
    print("scope", "modules", "lines", sep="\t")
    for group in sorted(counts):
        print(group, counts[group], lines[group], sep="\t")


if __name__ == "__main__":
    main()
