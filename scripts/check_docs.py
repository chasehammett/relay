#!/usr/bin/env python3
"""Check that the docs only reference code that exists.

Usage: python3 scripts/check_docs.py   (from the repository root)

For README.md and every file under docs/, it verifies:
  - relative markdown links point at files that exist
  - backticked repository paths (internal/..., cmd/..., examples/..., docs/...,
    scripts/...) exist
  - backticked Go file names (`workers.go`) exist somewhere in the repository
  - "`Name` in `file.go`" and "`Name` (`file.go`)" name a func, method, type,
    var or const that is declared in that file
  - every TestXxx name is a real test function

Exits non-zero and lists every broken reference, so a doc can't silently
drift away from the code it explains.
"""
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
DOCS = [ROOT / "README.md", *sorted((ROOT / "docs").rglob("*.md"))]

go_files = [p for p in ROOT.rglob("*.go") if ".git" not in p.parts]
by_name = {}
for p in go_files:
    by_name.setdefault(p.name, []).append(p)

def declared(path: pathlib.Path, name: str) -> bool:
    src = path.read_text()
    pats = [
        rf"^func {name}\b",                      # func Name / func Name[T]
        rf"^func \([^)]*\) {name}\(",            # method
        rf"^type {name}\b",
        rf"^(var|const) {name}\b",
        rf"^\t{name}\b.*=",                      # inside a var/const block
        rf"^\t{name}\s+[A-Za-z]",                # const block entry with a type
    ]
    return any(re.search(p, src, re.M) for p in pats)

all_tests = set()
for p in go_files:
    if p.name.endswith("_test.go"):
        all_tests.update(re.findall(r"^func (Test\w+)\(", p.read_text(), re.M))

PATH_PREFIXES = ("internal/", "cmd/", "examples/", "docs/", "scripts/")
errors = []
checked = {"links": 0, "paths": 0, "files": 0, "symbols": 0, "tests": 0}

for doc in DOCS:
    text = doc.read_text()
    rel = doc.relative_to(ROOT)
    # drop fenced code blocks for name checks; paths in prose matter most
    prose = re.sub(r"```.*?```", "", text, flags=re.S)

    for link in re.findall(r"\]\(([^)#\s]+)(?:#[^)]*)?\)", text):
        if re.match(r"[a-z]+://", link) or link.startswith("mailto:"):
            continue
        checked["links"] += 1
        if not (doc.parent / link).resolve().exists():
            errors.append(f"{rel}: broken link {link}")

    for tok in re.findall(r"`([^`\s]+)`", prose):
        tok = tok.rstrip(".,:;")
        if tok.startswith(PATH_PREFIXES):
            path = tok.split(":")[0]
            if "<" in path or "*" in path:
                continue
            checked["paths"] += 1
            if not (ROOT / path).exists():
                errors.append(f"{rel}: missing path {tok}")
        elif re.fullmatch(r"[a-z0-9_]+\.go", tok):
            checked["files"] += 1
            if tok not in by_name:
                errors.append(f"{rel}: no Go file named {tok}")

    for name, file in re.findall(r"`([A-Za-z_][A-Za-z0-9_]*)`\s*(?:in|\()\s*`([^`]+\.go)`", prose):
        checked["symbols"] += 1
        candidates = [ROOT / file] if "/" in file else by_name.get(file, [])
        candidates = [c for c in candidates if c.exists()]
        if not candidates:
            errors.append(f"{rel}: {name} refers to missing file {file}")
        elif not any(declared(c, name) for c in candidates):
            errors.append(f"{rel}: {name} is not declared in {file}")

    # tests the doc itself defines (exercise solutions) are allowed
    defined_here = set(re.findall(r"func (Test\w+)\(", text))
    for t in set(re.findall(r"\b(Test[A-Z]\w+)\b", text)) - defined_here:
        checked["tests"] += 1
        if t not in all_tests:
            errors.append(f"{rel}: no test named {t}")

if errors:
    print("\n".join(sorted(set(errors))))
    sys.exit(f"{len(set(errors))} broken doc reference(s)")
print(f"docs ok: {len(DOCS)} files; " + ", ".join(f"{n} {k}" for k, n in checked.items()) + " verified")
