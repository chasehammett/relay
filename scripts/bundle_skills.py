#!/usr/bin/env python3
"""Builds internal/skills/bundle.zip: the skill packs relay ships with.

    python3 scripts/bundle_skills.py <zstack checkout> <gstack checkout> <icm-architect checkout>

Only Markdown is taken: relay gives a station a skill's instructions, never
its scripts. Each pack is MIT licensed and its license is in the zip. The
gstack and icm-architect checkouts must be at the commits pinned here; zstack
pins its own upstreams in profiles/upstreams.json.
"""
import json, pathlib, subprocess, sys, zipfile

OUT = pathlib.Path(__file__).resolve().parent.parent / "internal/skills/bundle.zip"
ICM = "8bc2f5610d3843b3ffa31a142effe6b6337fef3c"
EPOCH = (2026, 1, 1, 0, 0, 0)  # a fixed time, so the same input gives the same zip


def head(repo):
    return subprocess.run(["git", "-C", str(repo), "rev-parse", "HEAD"], capture_output=True, text=True, check=True).stdout.strip()


def main():
    zstack, gstack, icm = map(pathlib.Path, sys.argv[1:4])
    kept = json.loads((zstack / "profiles/gstack-skills.json").read_text())
    for repo, want in ((gstack, kept["ref"]), (icm, ICM)):
        if head(repo) != want:
            sys.exit(f"{repo} is at {head(repo)}, want {want}")
    files = {}

    def take(pack, name, folder):
        for p in sorted(folder.rglob("*.md")):
            if "node_modules" not in p.parts:
                files[f"{pack}/{name}/{p.relative_to(folder).as_posix()}"] = p.read_bytes()

    for pack, letter in (("pstack", "p"), ("astack", "a"), ("mstack", "m")):
        for d in sorted((zstack / "skills" / letter).iterdir()):
            if (d / "SKILL.md").exists():
                take(pack, d.name, d)
    take("zstack", "stack", zstack / "skills/stack")
    cut = {c.split(":")[1] for k in json.loads((zstack / "profiles/dedupe.json").read_text())["clusters"] for c in k["cut"] if c.startswith("gstack:")}
    for name in kept["skills"]:
        if name not in cut and (gstack / name / "SKILL.md").exists():
            files[f"gstack/{name}/SKILL.md"] = (gstack / name / "SKILL.md").read_bytes()
    for name in ("SKILL.md",):
        files[f"icm/icm-architect/{name}"] = (icm / name).read_bytes()
    for p in sorted((icm / "references").glob("*.md")):
        files[f"icm/icm-architect/references/{p.name}"] = p.read_bytes()
    for pack in ("pstack", "astack", "mstack", "gstack"):
        files[f"licenses/{pack}.txt"] = (zstack / f"licenses/{pack}.LICENSE").read_bytes()
    files["licenses/icm.txt"] = (icm / "LICENSE").read_bytes()
    files["licenses/zstack.txt"] = (zstack / "LICENSE").read_bytes()
    files["pins.json"] = json.dumps({"zstack": head(zstack), "gstack": kept["ref"], "icm": ICM}, indent=1).encode()
    with zipfile.ZipFile(OUT, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
        for name in sorted(files):
            z.writestr(zipfile.ZipInfo(name, EPOCH), files[name], zipfile.ZIP_DEFLATED, 9)
    skills = [n for n in files if n.count("/") == 2 and n.endswith("/SKILL.md")]
    count = {}
    for n in skills:
        count[n.split("/")[0]] = count.get(n.split("/")[0], 0) + 1
    print(f"{len(skills)} skills {count}, {OUT.stat().st_size // 1024} KB")


if __name__ == "__main__":
    main()
