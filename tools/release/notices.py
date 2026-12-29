#!/usr/bin/env python3
"""Semper's third-party licenses file (DECISIONS 161). Python 3 standard library only.

Run from the repository root, through make:

    make notices                                # writes internal/licenses/THIRD_PARTY_LICENSES.txt
    python3 tools/release/notices.py --check    # make check and make release: fails when it is stale

The file lists every piece of code from others that ships in Semper, each with
its name, version and license, then the full text of each license and NOTICE
file. What ships:

- The semper program: every Go module linked into ./cmd/semper for any release
  target (release.py TARGETS, CGO_ENABLED=0, no build tags), found with
  `go list -deps`, and the Go standard library. A module's license files are the
  ones at its root and the ones in any folder between it and a package that is
  linked (modernc.org/libc carries musl's and netdb's this way).
- The web app inside it: web/package.json's dependencies, and theirs, read from
  web/node_modules. Not the dev dependencies (Vite, Vitest, TypeScript).
- The desktop apps: Electron, and apps/desktop/package.json's dependencies with
  theirs, the same way (what updates the app, DECISIONS 406). Chromium's and
  Node.js's notices come with Electron as LICENSES.chromium.html, which the
  apps carry next to this file.
- Files from others in Semper's own code: THIRD_PARTY_NOTICES.md, as it is.

A package with no license text, a license this script does not know, or a
copyleft one (GPL, LGPL, AGPL, SSPL, MPL and the like) or none at all
(UNLICENSED) stops it. Every such package is named at once, so a bad
dependency cannot ship unseen.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Callable, Iterator

ROOT = Path(__file__).resolve().parents[2]
# Where the daemon embeds it (internal/licenses) and release.py copies it from.
OUTPUT = Path("internal/licenses/THIRD_PARTY_LICENSES.txt")


class NoticesError(Exception):
    """The file cannot be made or is stale. The message says what to do."""


@dataclass(frozen=True)
class LicenseFile:
    name: str  # its path inside the package, such as LICENSE or honnef.co/go/netdb/LICENSE
    text: str
    kind: str  # the license it reads as, "NOTICE", or "" when unknown


@dataclass(frozen=True)
class Package:
    name: str
    version: str
    license: str
    files: tuple[LicenseFile, ...]
    note: str = ""  # said above its texts, when they come from somewhere unusual


# Licenses -----------------------------------------------------------------

# Permissive: their notices travel with the binary, nothing more.
ALLOWED = {
    "MIT", "MIT-0", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "0BSD", "Unlicense",
    "CC0-1.0", "Zlib", "Public domain", "PSF-2.0", "Python-2.0", "BlueOak-1.0.0",
}
_ALLOWED = {a.upper() for a in ALLOWED}
COPYLEFT = ("GPL", "LGPL", "AGPL", "SSPL", "MPL", "EPL", "CDDL", "EUPL", "CC-BY-SA", "OSL", "CPAL", "RPL", "QPL", "Sleepycat")
_DENIED = ("unlicensed", "copyleft")


def id_status(spdx: str) -> str:
    """ok, copyleft, unlicensed (no license granted) or unknown."""
    base = spdx.strip().rstrip("+").upper()
    if base in _ALLOWED:
        return "ok"
    if base == "UNLICENSED":
        return "unlicensed"
    if base.startswith(tuple(c.upper() for c in COPYLEFT)):
        return "copyleft"
    return "unknown"


def _either(statuses: list[str]) -> str:
    if "ok" in statuses:
        return "ok"
    return "unknown" if "unknown" in statuses else statuses[0]


def _both(statuses: list[str]) -> str:
    for denied in _DENIED:
        if denied in statuses:
            return denied
    return "unknown" if "unknown" in statuses else "ok"


class _Malformed(Exception):
    pass


def expression_status(expr: str) -> str:
    """An SPDX expression's status: OR needs one acceptable choice, AND needs all."""
    tokens = re.findall(r"\(|\)|[^\s()]+", expr or "")
    pos = 0

    def peek() -> str:
        return tokens[pos].upper() if pos < len(tokens) else ""

    def take() -> str:
        nonlocal pos
        if pos >= len(tokens):
            raise _Malformed
        pos += 1
        return tokens[pos - 1]

    def atom() -> str:
        t = take()
        if t == "(":
            s = either()
            if take() != ")":
                raise _Malformed
            return s
        if t == ")" or t.upper() in ("AND", "OR", "WITH"):
            raise _Malformed
        s = id_status(t)
        if peek() == "WITH":
            take()
            if take() in ("(", ")"):
                raise _Malformed
        return s

    def both() -> str:
        s = [atom()]
        while peek() == "AND":
            take()
            s.append(atom())
        return _both(s)

    def either() -> str:
        s = [both()]
        while peek() == "OR":
            take()
            s.append(both())
        return _either(s)

    try:
        s = either()
        if pos != len(tokens):
            raise _Malformed
        return s
    except _Malformed:
        return "unknown"


def _norm(text: str) -> str:
    return " ".join(re.findall(r"[a-z0-9]+", text.lower()))


# Checked first: a copyleft license text often names the GPL it is not.
_COPYLEFT_TEXTS = [
    ("gnu affero general public license", "AGPL"),
    ("gnu lesser general public license", "LGPL"),
    ("gnu library general public license", "LGPL"),
    ("gnu general public license", "GPL"),
    ("server side public license", "SSPL"),
    ("mozilla public license", "MPL"),
    ("eclipse public license", "EPL"),
    ("common development and distribution license", "CDDL"),
    ("european union public licence", "EUPL"),
]
_MIT = (
    "permission is hereby granted free of charge to any person obtaining a copy",
    "the above copyright notice and this permission notice shall be included in all copies or substantial portions",
)
_ISC = re.compile(r"permission to use copy modify (?:and or |and )?distribute this software for any purpose with or without fee is hereby granted")
_ISC_NOTICE = "provided that the above copyright notice and this permission notice appear in all copies"
_BSD = "redistribution and use in source and binary forms with or without modification are permitted provided that"


def classify(text: str) -> str | None:
    """The license a text reads as, by the words every copy of it has. None when unknown."""
    t = _norm(text)
    if not t:
        return None
    for phrase, kind in _COPYLEFT_TEXTS:
        if phrase in t:
            return kind
    if "apache license" in t and "version 2 0" in t:
        return "Apache-2.0"
    if all(p in t for p in _MIT):
        return "MIT"
    if _ISC.search(t):
        return "ISC" if _ISC_NOTICE in t else "0BSD"
    if _BSD in t:
        if "all advertising materials mentioning" in t:
            return "BSD-4-Clause"
        return "BSD-3-Clause" if "to endorse or promote products derived from this software" in t else "BSD-2-Clause"
    if "this is free and unencumbered software released into the public domain" in t:
        return "Unlicense"
    if "cc0 1 0" in t:
        return "CC0-1.0"
    if "altered source versions must be plainly marked as such" in t:
        return "Zlib"
    if "sqlite is public domain" in t or "the author disclaims copyright to this source code" in t:
        return "Public domain"
    if "python software foundation license" in t:
        return "PSF-2.0"
    if "blue oak model license" in t:
        return "BlueOak-1.0.0"
    return None


def _file_problem(name: str, kind: str) -> str | None:
    """What is wrong with one license file, if anything."""
    if not kind:
        return f"{name} is a license this script does not know"
    status = id_status(kind)
    if status == "copyleft":
        return f"{name} is {kind}, a copyleft license"
    if status == "unknown":
        return f"{name} is {kind}, which this script does not accept"
    return None


def _declared_problem(expr: str) -> str | None:
    status = expression_status(expr)
    if status == "copyleft":
        return f"{expr} is a copyleft license"
    if status == "unlicensed":
        return f"{expr} grants no license, so Semper may not ship it"
    if status == "unknown":
        return f"{expr} is a license this script does not know"
    return None


# Files --------------------------------------------------------------------

_LICENSE_START = re.compile(r"^(?:licen[cs]e|copying|copyright|notice|unlicense)", re.I)  # LICENSE-GO, COPYRIGHT-MUSL
_LICENSE_END = re.compile(r"[-_]licen[cs]e$", re.I)  # SQLITE-LICENSE
# Code and data named like a license (license.go, licenses.json) are not one.
_NOT_TEXT = {".go", ".js", ".cjs", ".mjs", ".ts", ".cts", ".mts", ".tsx", ".jsx", ".json", ".map", ".py",
             ".c", ".h", ".s", ".sh", ".yml", ".yaml", ".html", ".htm", ".css"}


def is_license_file(name: str) -> bool:
    stem, ext = os.path.splitext(name)
    if ext.lower() in _NOT_TEXT:
        return False
    return bool(_LICENSE_START.match(name) or _LICENSE_END.search(stem))


def is_notice(name: str) -> bool:
    return name.lower().startswith("notice")


def clean_text(raw: bytes) -> str:
    """The text as written, with Unix line ends and no trailing spaces, so every machine makes the same file."""
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError:
        text = raw.decode("latin-1")
    lines = text.lstrip("﻿").replace("\r\n", "\n").replace("\r", "\n").split("\n")
    return "\n".join(line.rstrip() for line in lines).strip("\n")


def _read(path: Path, name: str) -> LicenseFile:
    text = clean_text(path.read_bytes())
    return LicenseFile(name, text, "NOTICE" if is_notice(name) else (classify(text) or ""))


def _license_files_in(folder: Path) -> list[Path]:
    if not folder.is_dir():
        return []
    return sorted(e for e in folder.iterdir() if e.is_file() and is_license_file(e.name))


# Go -----------------------------------------------------------------------

Runner = Callable[[list[str], dict[str, str], Path], str]


def run_cmd(cmd: list[str], env: dict[str, str], cwd: Path) -> str:
    done = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True)
    if done.returncode != 0:
        raise NoticesError(f"{' '.join(cmd)} failed:\n{done.stderr}")
    return done.stdout


def _json_stream(text: str) -> Iterator[dict]:
    """go list -json prints one object after another, not an array."""
    dec, i, n = json.JSONDecoder(), 0, len(text)
    while True:
        while i < n and text[i].isspace():
            i += 1
        if i >= n:
            return
        obj, i = dec.raw_decode(text, i)
        yield obj


def go_toolchain(root: Path) -> str:
    """The Go in go.mod, as the Makefile pins it (DECISIONS 072)."""
    m = re.search(r"^go (\S+)\s*$", (root / "go.mod").read_text(), re.M)
    if not m:
        raise NoticesError("go.mod has no go line.")
    return "go" + m[1]


def go_modules(root: Path, targets: list[tuple[str, str]], go: str = "go", run: Runner = run_cmd) -> tuple[list[Package], list[str]]:
    """The Go standard library and every module linked into ./cmd/semper for any target."""
    env = {**os.environ, "CGO_ENABLED": "0"}
    if not env.get("GOTOOLCHAIN"):
        env["GOTOOLCHAIN"] = go_toolchain(root)
    info = json.loads(run([go, "env", "-json", "GOROOT", "GOVERSION"], env, root))
    modules: dict[str, dict] = {}
    standard, problems = False, []
    for goos, goarch in targets:
        out = run([go, "list", "-deps", "-json=ImportPath,Dir,Standard,Module", "./cmd/semper"], {**env, "GOOS": goos, "GOARCH": goarch}, root)
        for p in _json_stream(out):
            if p.get("Standard"):
                standard = True
                continue
            m = p.get("Module")
            if not m or m.get("Main"):
                continue
            mod = modules.get(m["Path"])
            if mod is None:
                rep = m.get("Replace")
                if rep and not rep.get("Version"):
                    problems.append(f"Go module {m['Path']}: replaced by a folder on this machine, which a release cannot use")
                    continue
                version = f"{rep['Path']} {rep['Version']}" if rep else m.get("Version", "")
                mod = modules[m["Path"]] = {"version": version, "dir": Path((rep or {}).get("Dir") or m["Dir"]), "pkgs": set()}
            mod["pkgs"].add(Path(p["Dir"]))

    pkgs = []
    if standard:
        goroot, version = Path(info["GOROOT"]), info["GOVERSION"]
        lic = goroot / "LICENSE"
        if lic.is_file():
            f = _read(lic, "LICENSE")
            pkgs.append(Package("Go standard library", version, f.kind, (f,)))
            if p := _file_problem("LICENSE", f.kind):
                problems.append(f"Go standard library {version}: {p}")
        else:
            problems.append(f"Go standard library {version}: no license text")
    for path in sorted(modules):
        mod = modules[path]
        files = _go_license_files(mod["dir"], mod["pkgs"])
        label = f"Go module {path} {mod['version']}"
        licenses = [f for f in files if f.kind != "NOTICE"]
        if not licenses:
            problems.append(f"{label}: no license text")
        for f in licenses:
            if p := _file_problem(f.name, f.kind):
                problems.append(f"{label}: {p}")
        kinds = sorted({f.kind for f in licenses if f.kind})
        pkgs.append(Package(path, mod["version"], " AND ".join(kinds), tuple(files)))
    return pkgs, sorted(problems)


def _go_license_files(mod_dir: Path, pkg_dirs: set[Path]) -> list[LicenseFile]:
    """The license files at the module's root and in every folder from a linked package up to it."""
    folders = {mod_dir}
    for d in pkg_dirs:
        while d != mod_dir and mod_dir in d.parents:
            folders.add(d)
            d = d.parent
    found = {}
    for folder in folders:
        for f in _license_files_in(folder):
            found[f.relative_to(mod_dir).as_posix()] = f
    return [_read(found[name], name) for name in sorted(found)]


# npm ----------------------------------------------------------------------

# npm packages that ship no license file: their repository has one at its root,
# which npm never packs. Each of their files starts with its license header
# instead, which is read from the files named here (a missing file or header is
# "no license text" again). For Apache 2.0 the license's full text follows: the
# one in Semper's own LICENSE, which is the same license word for word.
HEADERS = {
    "@bufbuild/protobuf": ["dist/esm/index.js", "dist/esm/wire/varint.js"],  # Apache 2.0, and Google's BSD for varint
    "@connectrpc/connect": ["dist/esm/index.js"],
    "@connectrpc/connect-web": ["dist/esm/index.js"],
}
APACHE_TITLE = "The Apache License 2.0"


def comment_header(raw: bytes) -> str:
    """The // comment a JavaScript file opens with, without the slashes."""
    lines = clean_text(raw).split("\n")
    if lines and lines[0].strip() in ('"use strict";', "'use strict';"):
        lines = lines[1:]
    out = []
    for line in lines:
        s = line.lstrip()
        if not s.startswith("//"):
            break
        out.append(s[2:].removeprefix(" ").rstrip())
    return "\n".join(out).strip("\n")


def _header_files(real: Path, paths: list[str], apache: Callable[[], str]) -> list[LicenseFile]:
    files = []
    for rel in paths:
        f = real / rel
        text = comment_header(f.read_bytes()) if f.is_file() else ""
        if text:
            files.append(LicenseFile(f"{rel}, its header", text, classify(text) or ""))
    if any(f.kind == "Apache-2.0" for f in files):
        files.append(LicenseFile(APACHE_TITLE, apache(), "Apache-2.0"))
    return files


def _resolve(name: str, base: Path, app: Path) -> Path | None:
    """Where Node finds name from base: node_modules in base and each folder above it, up to the app."""
    d = base
    while True:
        if d.name != "node_modules":
            candidate = d / "node_modules" / name
            if (candidate / "package.json").is_file():
                return candidate
        if d == app or d == d.parent:
            return None
        d = d.parent


def _declared(meta: dict) -> str:
    lic = meta.get("license")
    if isinstance(lic, dict):
        lic = lic.get("type")
    if not lic and isinstance(meta.get("licenses"), list):
        lic = " OR ".join(x["type"] for x in meta["licenses"] if isinstance(x, dict) and x.get("type"))
    return lic or ""


def _npm_package(real: Path, meta: dict, label: str, headers: dict[str, list[str]], apache: Callable[[], str]) -> tuple[Package, list[str]]:
    files = [_read(f, f.name) for f in _license_files_in(real)]
    note = ""
    if not [f for f in files if f.kind != "NOTICE"] and meta.get("name") in headers:
        files += _header_files(real, headers[meta["name"]], apache)
        note = "The npm package has no license file. These are the license headers its files carry."
    licenses = [f for f in files if f.kind != "NOTICE"]
    problems = []
    if not licenses:
        problems.append(f"{label}: no license text")
    declared = _declared(meta)
    if declared:
        if p := _declared_problem(declared):
            problems.append(f"{label}: {p}")
        else:  # it says one thing: check its text does not say a copyleft other
            problems += [f"{label}: {_file_problem(f.name, f.kind)}" for f in licenses if id_status(f.kind) in _DENIED]
    else:
        for f in licenses:
            if p := _file_problem(f.name, f.kind):
                problems.append(f"{label}: {p}")
        declared = " AND ".join(sorted({f.kind for f in licenses if f.kind}))
    return Package(meta["name"], meta.get("version", ""), declared, tuple(files), note), problems


def _semper_license() -> str:
    return clean_text((ROOT / "LICENSE").read_bytes())


def npm_packages(app: Path, headers: dict[str, list[str]] | None = None, apache: str | None = None) -> tuple[list[Package], list[str]]:
    """The app's dependencies and theirs, as installed: dependencies, optional ones that are
    installed, and peers that are not optional. Never devDependencies."""
    headers = HEADERS if headers is None else headers
    full_apache = (lambda: apache) if apache is not None else _semper_license
    app = app.resolve()
    root = json.loads((app / "package.json").read_text())
    queue = [(name, app, False) for name in sorted(root.get("dependencies", {}))]
    seen: dict[Path, dict] = {}
    problems = []
    while queue:
        name, base, optional = queue.pop(0)
        found = _resolve(name, base, app)
        if found is None:
            if not optional:
                problems.append(f"npm package {name}: not installed in {app.name}/node_modules. Run make check, or pnpm install in {app.name}.")
            continue
        real = found.resolve()
        if real in seen:
            continue
        meta = seen[real] = json.loads((real / "package.json").read_text())
        queue += [(d, real, False) for d in sorted(meta.get("dependencies") or {})]
        queue += [(d, real, True) for d in sorted(meta.get("optionalDependencies") or {})]
        optional_peers = {k for k, v in (meta.get("peerDependenciesMeta") or {}).items() if isinstance(v, dict) and v.get("optional")}
        queue += [(d, real, True) for d in sorted(meta.get("peerDependencies") or {}) if d not in optional_peers]

    pkgs: dict[tuple[str, str], Package] = {}
    for real, meta in seen.items():
        key = (meta["name"], meta.get("version", ""))
        if key in pkgs:  # the same version, linked again for other peers
            continue
        pkgs[key], more = _npm_package(real, meta, f"npm package {key[0]} {key[1]}", headers, full_apache)
        problems += more
    return [pkgs[k] for k in sorted(pkgs)], sorted(problems)


def electron(desktop: Path) -> tuple[Package | None, list[str]]:
    """Electron, from the desktop app's node_modules: its version and its own license."""
    d = desktop / "node_modules" / "electron"
    if not (d / "package.json").is_file():
        return None, ["Electron: not installed in apps/desktop/node_modules. Run make check, or pnpm install in apps/desktop."]
    meta = json.loads((d / "package.json").read_text())
    p, problems = _npm_package(d, meta, f"Electron {meta.get('version', '')}", {}, _semper_license)
    return Package("Electron", p.version, p.license, p.files), problems


# The file -----------------------------------------------------------------

RULE = "=" * 80
THIN = "-" * 80
_LIST_TITLE = "Every package"

SECTIONS = (
    "1. Files from others in Semper's own code",
    "2. Go modules in the semper program",
    "3. npm packages in the web app, inside the semper program",
    "4. Electron and npm packages, in the desktop apps only",
)


def _block(p: Package) -> list[str]:
    out = [THIN, f"{p.name} {p.version}", f"License: {p.license}", THIN]
    if p.note:
        out += ["", p.note]
    for f in p.files:
        out += ["", f"File: {f.name}", "", f.text]
    return out + [""]


def render(go_pkgs: list[Package], web_pkgs: list[Package], desktop_pkgs: list[Package], own: str) -> str:
    """The whole file. The same packages always give the same bytes. Electron is desktop_pkgs' first."""
    everything = [*go_pkgs, *web_pkgs, *desktop_pkgs]
    w_name = max(len(p.name) for p in everything)
    w_version = max(len(p.version) for p in everything)

    def rows(pkgs: list[Package]) -> list[str]:
        return [f"  {p.name:<{w_name}}  {p.version:<{w_version}}  {p.license}".rstrip() for p in pkgs]

    out = [
        "Third-party licenses in Semper",
        "",
        "Semper is under the Apache License 2.0: see LICENSE and NOTICE. It is built",
        "with code from others, under their own licenses. This file names each piece",
        "that ships in Semper, with the full text of its licenses and notices.",
        "",
        "Made by tools/release/notices.py: run make notices. Do not edit it by hand.",
        "",
        *SECTIONS,
        "",
        _LIST_TITLE,
        "",
        "The semper program, Go:",
        *rows(go_pkgs),
        "",
        "The semper program, the web app:",
        *rows(web_pkgs),
        "",
        "The desktop apps:",
        *rows(desktop_pkgs),
        "",
        RULE, SECTIONS[0], RULE, "",
        own, "",
        RULE, SECTIONS[1], RULE, "",
        "Every module linked into semper for macOS, Linux and Windows, and the Go",
        "standard library, which is in every Go program.",
        "",
    ]
    for p in go_pkgs:
        out += _block(p)
    out += [
        RULE, SECTIONS[2], RULE, "",
        "The web app's runtime dependencies and theirs. The program serves the app.",
        "",
    ]
    for p in web_pkgs:
        out += _block(p)
    out += [
        RULE, SECTIONS[3], RULE, "",
        "Electron's own license is below. Chromium and Node.js, inside Electron, come",
        "with their own notices in LICENSES.chromium.html, which every Semper desktop",
        "app carries next to this file, with Electron's license as LICENSE.electron.txt.",
        "After it: the desktop app's own runtime dependencies and theirs.",
        "",
    ]
    for p in desktop_pkgs:
        out += _block(p)
    return "\n".join(out).rstrip("\n") + "\n"


def _listed(text: str) -> list[str]:
    """The package rows of a file, spaces squeezed, so a wider column is no change."""
    lines = text.split("\n")
    try:
        start = lines.index(_LIST_TITLE)
    except ValueError:
        return []
    rows = []
    for line in lines[start + 1:]:
        if line == RULE:
            break
        if line.startswith("  "):
            rows.append(" ".join(line.split()))
    return rows


def stale(path: Path, new: str) -> str | None:
    """None when the file at path is new; else what changed and what to do."""
    todo = "Run make notices, then commit it."
    try:
        old = path.read_text(encoding="utf-8")
    except FileNotFoundError:
        return f"{OUTPUT} is missing. {todo}"
    if old == new:
        return None
    before, after = _listed(old), _listed(new)
    changes = [f"  - {r}" for r in before if r not in after] + [f"  + {r}" for r in after if r not in before]
    what = "\n".join(changes) if changes else "  A license text or a note changed."
    return f"{OUTPUT} is out of date with the Go modules, the lockfiles or THIRD_PARTY_NOTICES.md. {todo}\n{what}"


def generate(root: Path, targets: list[tuple[str, str]], go: str = "go", run: Runner = run_cmd) -> tuple[str, str]:
    """The file's text, and one line on what is in it."""
    go_pkgs, problems = go_modules(root, targets, go, run)
    web_pkgs, more = npm_packages(root / "web")
    problems += more
    electron_pkg, more = electron(root / "apps" / "desktop")
    problems += more
    desktop_pkgs, more = npm_packages(root / "apps" / "desktop")
    problems += more
    if problems or electron_pkg is None:
        raise NoticesError(
            "Semper cannot ship these as they are:\n"
            + "\n".join(f"  {p}" for p in problems)
            + "\nReplace the dependency, or ask the owner and write down why it is fine in docs/DECISIONS.md "
            "before teaching tools/release/notices.py to accept it."
        )
    own = clean_text((root / "THIRD_PARTY_NOTICES.md").read_bytes())
    modules = len(go_pkgs) - (1 if go_pkgs and go_pkgs[0].name == "Go standard library" else 0)
    summary = f"{modules} Go modules and the Go standard library, {len(web_pkgs)} npm packages in the web app, Electron {electron_pkg.version} and {len(desktop_pkgs)} npm packages in the desktop apps"
    return render(go_pkgs, web_pkgs, [electron_pkg, *desktop_pkgs], own), summary


def check(root: Path, targets: list[tuple[str, str]], go: str = "go", run: Runner = run_cmd) -> str:
    """Raises NoticesError when the committed file is not what generate makes now."""
    text, summary = generate(root, targets, go, run)
    msg = stale(root / OUTPUT, text)
    if msg:
        raise NoticesError(msg)
    return summary


def write(root: Path, targets: list[tuple[str, str]], go: str = "go", run: Runner = run_cmd) -> str:
    text, summary = generate(root, targets, go, run)
    path = root / OUTPUT
    path.parent.mkdir(parents=True, exist_ok=True)
    with open(path, "w", encoding="utf-8", newline="\n") as f:
        f.write(text)
    return summary


def main(argv: list[str]) -> int:
    from release import TARGETS  # one list of release targets

    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("--check", action="store_true", help="fail if the committed file is stale; write nothing")
    p.add_argument("--go", default=os.environ.get("GO", "go"), help="the go command")
    args = p.parse_args(argv)
    try:
        if args.check:
            print(f"{OUTPUT} is up to date: {check(ROOT, TARGETS, args.go)}.")
        else:
            print(f"Wrote {OUTPUT}: {write(ROOT, TARGETS, args.go)}.")
        return 0
    except NoticesError as e:
        print(e, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
