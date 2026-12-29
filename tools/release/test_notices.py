"""Tests for notices.py. Standard library only: make check runs them."""

import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import notices  # noqa: E402

MIT = """MIT License

Copyright (c) 2020 Someone

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND.
"""

BSD3 = """Copyright (c) 2009 The Go Authors. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Neither the name of Google Inc. nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.
"""

BSD2 = """Copyright (c) 2013, Someone
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice.
2. Redistributions in binary form must reproduce the above copyright notice.
"""

APACHE = """
                                 Apache License
                           Version 2.0, January 2004
                        http://www.apache.org/licenses/

   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION
"""

ISC = """ISC License

Copyright (c) Someone

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.
"""

ZERO_BSD = """Copyright (C) Someone

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted.
"""

UNLICENSE = """This is free and unencumbered software released into the public domain.

Anyone is free to copy, modify, publish, use, compile, sell, or
distribute this software.
"""

SQLITE = """SQLite Is Public Domain

All of the code and documentation in SQLite has been dedicated to the public
domain by the authors.
"""

GPL3 = """                    GNU GENERAL PUBLIC LICENSE
                       Version 3, 29 June 2007
"""

LGPL = """                  GNU LESSER GENERAL PUBLIC LICENSE
                       Version 3, 29 June 2007
"""

AGPL = """                    GNU AFFERO GENERAL PUBLIC LICENSE
                       Version 3, 19 November 2007
"""

SSPL = """                     Server Side Public License
                     VERSION 1, OCTOBER 16, 2018
"""

MPL = """Mozilla Public License Version 2.0
==================================
"""


class ClassifyTest(unittest.TestCase):
    def test_known_texts(self):
        for text, want in [
            (MIT, "MIT"),
            (BSD3, "BSD-3-Clause"),
            (BSD2, "BSD-2-Clause"),
            (APACHE, "Apache-2.0"),
            (ISC, "ISC"),
            (ZERO_BSD, "0BSD"),
            (UNLICENSE, "Unlicense"),
            (SQLITE, "Public domain"),
            (GPL3, "GPL"),
            (LGPL, "LGPL"),
            (AGPL, "AGPL"),
            (SSPL, "SSPL"),
            (MPL, "MPL"),
        ]:
            with self.subTest(want=want):
                self.assertEqual(notices.classify(text), want)

    def test_an_unknown_text_is_none(self):
        self.assertIsNone(notices.classify("You may use this if you are nice to cats."))
        self.assertIsNone(notices.classify(""))

    def test_musl_s_preamble_still_reads_as_mit(self):
        self.assertEqual(notices.classify("musl as a whole is licensed under the following standard MIT license:\n\n" + MIT), "MIT")


class ExpressionTest(unittest.TestCase):
    def test_statuses(self):
        for expr, want in [
            ("MIT", "ok"),
            ("Apache-2.0", "ok"),
            ("(Apache-2.0 AND BSD-3-Clause)", "ok"),
            ("Unlicense", "ok"),
            ("PSF-2.0", "ok"),
            ("MIT OR GPL-3.0-only", "ok"),
            ("(MIT OR Apache-2.0) AND BSD-2-Clause", "ok"),
            ("Apache-2.0 WITH LLVM-exception", "ok"),
            ("GPL-3.0-only", "copyleft"),
            ("GPL-2.0+", "copyleft"),
            ("LGPL-2.1-or-later", "copyleft"),
            ("AGPL-3.0", "copyleft"),
            ("SSPL-1.0", "copyleft"),
            ("MPL-2.0", "copyleft"),
            ("MIT AND GPL-2.0", "copyleft"),
            ("UNLICENSED", "unlicensed"),
            ("MIT AND UNLICENSED", "unlicensed"),
            ("SEE LICENSE IN LICENSE.md", "unknown"),
            ("WTFPL", "unknown"),
            ("MIT AND (", "unknown"),
            ("", "unknown"),
        ]:
            with self.subTest(expr=expr):
                self.assertEqual(notices.expression_status(expr), want)


class Fixture(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.tmp = Path(self._tmp.name)

    def tearDown(self):
        self._tmp.cleanup()

    def write(self, path: Path, text: str) -> Path:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
        return path


# Go ----------------------------------------------------------------------


class FakeGo:
    """A go command that answers go env and go list -deps from a table per GOOS."""

    def __init__(self, goroot: Path, by_os: dict, version: str = "go1.27.4"):
        self.goroot, self.by_os, self.version = goroot, by_os, version
        self.calls = []

    def __call__(self, cmd, env, cwd):
        self.calls.append((cmd, {k: env.get(k) for k in ("GOOS", "GOARCH", "CGO_ENABLED", "GOTOOLCHAIN")}))
        if cmd[1] == "env":
            return json.dumps({"GOROOT": str(self.goroot), "GOVERSION": self.version})
        if cmd[1] == "list":
            assert "-deps" in cmd and cmd[-1] == "./cmd/semper", cmd
            return "\n".join(json.dumps(p, indent="\t") for p in self.by_os[env["GOOS"]])
        raise AssertionError(cmd)


def std(path):
    return {"ImportPath": path, "Standard": True, "Dir": "/goroot/src/" + path}


def pkg(import_path, pkg_dir, mod_path, version, mod_dir, **extra):
    return {"ImportPath": import_path, "Dir": str(pkg_dir), "Module": {"Path": mod_path, "Version": version, "Dir": str(mod_dir), **extra}}


class GoTest(Fixture):
    def setUp(self):
        super().setUp()
        self.goroot = self.tmp / "goroot"
        self.write(self.goroot / "LICENSE", BSD3)
        self.write(self.tmp / "repo" / "go.mod", "module github.com/dalton-hq/semper\n\ngo 1.27.4\n")
        self.cache = self.tmp / "mod"
        self.main = {"ImportPath": "github.com/dalton-hq/semper/cmd/semper", "Dir": "/repo/cmd/semper",
                     "Module": {"Path": "github.com/dalton-hq/semper", "Main": True, "Dir": "/repo"}}

    def module(self, name, files):
        d = self.cache / name
        for rel, text in files.items():
            self.write(d / rel, text)
        return d

    def test_every_module_linked_for_any_target_once_with_the_standard_library(self):
        keyring = self.module("keyring@v0.2.8", {"LICENSE": MIT, "internal/shellescape/LICENSE": MIT, "internal/shellescape/x.go": "", "license.go": ""})
        libc = self.module("libc@v1.61.13", {"LICENSE": BSD3, "LICENSE-GO": BSD3, "COPYRIGHT-MUSL": "musl:\n" + MIT, "AUTHORS": "x",
                                             "honnef.co/go/netdb/LICENSE": MIT, "unused/LICENSE": GPL3})
        wincred = self.module("wincred@v1.2.3", {"LICENSE": MIT, "NOTICE": "Wincred\nCopyright Someone\n"})
        go = FakeGo(self.goroot, {
            "darwin": [std("fmt"), pkg("example.com/keyring/internal/shellescape", keyring / "internal/shellescape", "example.com/keyring", "v0.2.8", keyring),
                       pkg("example.com/libc", libc, "modernc.org/libc", "v1.61.13", libc),
                       pkg("example.com/libc/netdb", libc / "honnef.co/go/netdb", "modernc.org/libc", "v1.61.13", libc), self.main],
            "linux": [std("fmt"), pkg("example.com/libc", libc, "modernc.org/libc", "v1.61.13", libc), self.main],
            "windows": [std("fmt"), pkg("example.com/wincred", wincred, "github.com/danieljoos/wincred", "v1.2.3", wincred), self.main],
        })
        targets = [("darwin", "arm64"), ("linux", "amd64"), ("windows", "amd64")]
        pkgs, problems = notices.go_modules(self.tmp / "repo", targets, "go", go)
        self.assertEqual(problems, [])
        self.assertEqual([(p.name, p.version, p.license) for p in pkgs], [
            ("Go standard library", "go1.27.4", "BSD-3-Clause"),
            ("example.com/keyring", "v0.2.8", "MIT"),
            ("github.com/danieljoos/wincred", "v1.2.3", "MIT"),
            ("modernc.org/libc", "v1.61.13", "BSD-3-Clause AND MIT"),
        ])
        keyring_pkg, wincred_pkg, libc_pkg = pkgs[1], pkgs[2], pkgs[3]
        # The module's own license, and the one beside a linked package inside it.
        self.assertEqual([f.name for f in keyring_pkg.files], ["LICENSE", "internal/shellescape/LICENSE"])
        # Every license file at the root, and nested ones only where a linked package is: not unused/.
        self.assertEqual([f.name for f in libc_pkg.files], ["COPYRIGHT-MUSL", "LICENSE", "LICENSE-GO", "honnef.co/go/netdb/LICENSE"])
        # A NOTICE file is passed on, as Apache 2.0 asks.
        self.assertEqual([(f.name, f.kind) for f in wincred_pkg.files], [("LICENSE", "MIT"), ("NOTICE", "NOTICE")])
        # Each release target, as release builds are made: no cgo, the Go in go.mod.
        lists = [env for cmd, env in go.calls if cmd[1] == "list"]
        self.assertEqual([(e["GOOS"], e["GOARCH"], e["CGO_ENABLED"]) for e in lists], [("darwin", "arm64", "0"), ("linux", "amd64", "0"), ("windows", "amd64", "0")])
        self.assertTrue(all(e["GOTOOLCHAIN"] for e in lists))

    def test_a_replaced_module_is_listed_with_the_version_used(self):
        d = self.module("fork@v1.1.0", {"LICENSE": MIT})
        go = FakeGo(self.goroot, {"linux": [pkg("example.com/a", d, "example.com/a", "v1.0.0", d, Replace={"Path": "example.com/fork", "Version": "v1.1.0", "Dir": str(d)}), self.main]})
        pkgs, problems = notices.go_modules(self.tmp / "repo", [("linux", "amd64")], "go", go)
        self.assertEqual(problems, [])
        self.assertEqual([(p.name, p.version) for p in pkgs], [("example.com/a", "example.com/fork v1.1.0")])

    def test_bad_modules_are_all_named_at_once(self):
        none = self.module("none@v1.0.0", {"README.md": "no license here"})
        gpl = self.module("gpl@v1.0.0", {"COPYING": GPL3})
        odd = self.module("odd@v1.0.0", {"LICENSE": "Be nice to cats."})
        notice_only = self.module("noticeonly@v1.0.0", {"NOTICE": "Someone"})
        go = FakeGo(self.goroot, {"linux": [
            pkg("example.com/none", none, "example.com/none", "v1.0.0", none),
            pkg("example.com/gpl", gpl, "example.com/gpl", "v1.0.0", gpl),
            pkg("example.com/odd", odd, "example.com/odd", "v1.0.0", odd),
            pkg("example.com/noticeonly", notice_only, "example.com/noticeonly", "v1.0.0", notice_only),
        ]})
        _, problems = notices.go_modules(self.tmp / "repo", [("linux", "amd64")], "go", go)
        self.assertEqual(problems, [
            "Go module example.com/gpl v1.0.0: COPYING is GPL, a copyleft license",
            "Go module example.com/none v1.0.0: no license text",
            "Go module example.com/noticeonly v1.0.0: no license text",
            "Go module example.com/odd v1.0.0: LICENSE is a license this script does not know",
        ])

    def test_the_standard_library_needs_its_license_too(self):
        (self.goroot / "LICENSE").unlink()
        go = FakeGo(self.goroot, {"linux": [std("fmt"), self.main]})
        _, problems = notices.go_modules(self.tmp / "repo", [("linux", "amd64")], "go", go)
        self.assertEqual(problems, ["Go standard library go1.27.4: no license text"])

    def test_go_s_version_is_the_one_in_go_mod_unless_set(self):
        go = FakeGo(self.goroot, {"linux": [self.main]})
        old = os.environ.pop("GOTOOLCHAIN", None)
        try:
            notices.go_modules(self.tmp / "repo", [("linux", "amd64")], "go", go)
        finally:
            if old is not None:
                os.environ["GOTOOLCHAIN"] = old
        self.assertEqual({env["GOTOOLCHAIN"] for _, env in go.calls}, {"go1.27.4"})


# npm ---------------------------------------------------------------------


class NpmTest(Fixture):
    """A pnpm layout: each package's real folder in .pnpm, its dependencies linked beside it."""

    def setUp(self):
        super().setUp()
        self.app = self.tmp / "web"
        self.store = self.app / "node_modules" / ".pnpm"

    def package(self, name, version, license="MIT", deps=None, files=None, peers=None, optional_peers=()):
        real = self.store / f"{name.replace('/', '+')}@{version}" / "node_modules" / name
        meta = {"name": name, "version": version, "dependencies": deps or {}}
        if license is not None:
            meta["license"] = license
        if peers:
            meta["peerDependencies"] = peers
            meta["peerDependenciesMeta"] = {p: {"optional": True} for p in optional_peers}
        self.write(real / "package.json", json.dumps(meta))
        for rel, text in (files if files is not None else {"LICENSE": MIT}).items():
            self.write(real / rel, text)
        return real

    def link(self, at: Path, real: Path):
        at.parent.mkdir(parents=True, exist_ok=True)
        os.symlink(os.path.relpath(real, at.parent), at, target_is_directory=True)

    def root(self, deps, dev=None):
        self.write(self.app / "package.json", json.dumps({"name": "semper-web", "dependencies": deps, "devDependencies": dev or {}}))

    def test_production_dependencies_and_theirs_but_not_dev_ones(self):
        react = self.package("react", "19.3.1")
        scheduler = self.package("scheduler", "0.28.0")
        react_dom = self.package("react-dom", "19.3.1", deps={"scheduler": "0.28.0"}, peers={"react": "19"})
        self.link(react_dom.parent / "scheduler", scheduler)
        self.link(react_dom.parent / "react", react)
        query = self.package("@tanstack/react-query", "5.105.0", deps={}, peers={"react": "19", "@types/react": "19"}, optional_peers=("@types/react",))
        self.link(query.parent.parent / "react", react)
        types = self.package("@types/react", "19.3.0")
        self.link(query.parent.parent / "@types" / "react", types)  # pnpm links an optional peer it has
        vite = self.package("vite", "8.3.5")
        nm = self.app / "node_modules"
        for name, real in [("react", react), ("react-dom", react_dom), ("@tanstack/react-query", query), ("vite", vite), ("@types/react", types)]:
            self.link(nm / name, real)
        self.root({"react": "19.3.1", "react-dom": "19.3.1", "@tanstack/react-query": "5.105.0"}, dev={"vite": "8.3.5", "@types/react": "19.3.0"})
        pkgs, problems = notices.npm_packages(self.app)
        self.assertEqual(problems, [])
        self.assertEqual([(p.name, p.version, p.license) for p in pkgs], [
            ("@tanstack/react-query", "5.105.0", "MIT"),
            ("react", "19.3.1", "MIT"),
            ("react-dom", "19.3.1", "MIT"),
            ("scheduler", "0.28.0", "MIT"),
        ])

    def test_license_and_notice_files_are_read(self):
        real = self.package("@bufbuild/protobuf", "2.16.0", license="(Apache-2.0 AND BSD-3-Clause)",
                            files={"LICENSE": APACHE + "\n" + BSD3, "NOTICE.md": "Protobuf-ES\r\nCopyright Buf   \r\n", "license.js": "x"})
        self.link(self.app / "node_modules" / "@bufbuild" / "protobuf", real)
        self.root({"@bufbuild/protobuf": "2.16.0"})
        pkgs, problems = notices.npm_packages(self.app)
        self.assertEqual(problems, [])
        self.assertEqual(pkgs[0].license, "(Apache-2.0 AND BSD-3-Clause)")
        self.assertEqual([(f.name, f.kind) for f in pkgs[0].files], [("LICENSE", "Apache-2.0"), ("NOTICE.md", "NOTICE")])
        # Windows line ends and trailing spaces go; the words stay.
        self.assertEqual(pkgs[0].files[1].text, "Protobuf-ES\nCopyright Buf")

    def test_the_old_licenses_field_is_read(self):
        real = self.package("old", "1.0.0", license=None)
        meta = json.loads((real / "package.json").read_text())
        meta["licenses"] = [{"type": "MIT"}, {"type": "Apache-2.0"}]
        (real / "package.json").write_text(json.dumps(meta))
        self.link(self.app / "node_modules" / "old", real)
        self.root({"old": "1.0.0"})
        pkgs, problems = notices.npm_packages(self.app)
        self.assertEqual(problems, [])
        self.assertEqual(pkgs[0].license, "MIT OR Apache-2.0")

    def test_no_license_field_falls_back_to_the_text(self):
        real = self.package("quiet", "1.0.0", license=None, files={"LICENSE.md": ISC})
        self.link(self.app / "node_modules" / "quiet", real)
        self.root({"quiet": "1.0.0"})
        pkgs, problems = notices.npm_packages(self.app)
        self.assertEqual(problems, [])
        self.assertEqual(pkgs[0].license, "ISC")

    def test_a_package_without_a_license_file_gives_its_files_headers_and_apache_s_full_text(self):
        apache_header = "// Copyright 2021-2026 The Connect Authors\n//\n// Licensed under the Apache License, Version 2.0 (the \"License\");\n//      http://www.apache.org/licenses/LICENSE-2.0\n"
        bsd_header = "".join(f"// {line}\n" if line else "//\n" for line in BSD3.split("\n")).rstrip("/\n") + "\n"
        real = self.package("@connectrpc/connect", "2.3.0", license="(Apache-2.0 AND BSD-3-Clause)", files={
            "README.md": "Connect",
            "dist/esm/index.js": apache_header + 'export { ConnectError } from "./connect-error.js";\n',
            "dist/cjs/varint.js": '"use strict";\n' + bsd_header + "exports.x = 1;\n",
        })
        self.link(self.app / "node_modules" / "@connectrpc" / "connect", real)
        self.root({"@connectrpc/connect": "2.3.0"})
        headers = {"@connectrpc/connect": ["dist/esm/index.js", "dist/cjs/varint.js"]}
        pkgs, problems = notices.npm_packages(self.app, headers, apache="The Apache License 2.0, in full.")
        self.assertEqual(problems, [])
        p = pkgs[0]
        self.assertIn("no license file", p.note)
        self.assertEqual([(f.name, f.kind) for f in p.files], [
            ("dist/esm/index.js, its header", "Apache-2.0"),
            ("dist/cjs/varint.js, its header", "BSD-3-Clause"),
            ("The Apache License 2.0", "Apache-2.0"),
        ])
        self.assertEqual(p.files[0].text.split("\n")[:4], [
            "Copyright 2021-2026 The Connect Authors", "", 'Licensed under the Apache License, Version 2.0 (the "License");',
            "     http://www.apache.org/licenses/LICENSE-2.0"])
        self.assertTrue(p.files[1].text.startswith("Copyright (c) 2009 The Go Authors."))
        self.assertEqual(p.files[2].text, "The Apache License 2.0, in full.")

    def test_a_header_that_is_gone_is_no_license_text(self):
        real = self.package("@connectrpc/connect", "2.4.0", license="Apache-2.0", files={"dist/esm/index.js": "export {};\n"})
        self.link(self.app / "node_modules" / "@connectrpc" / "connect", real)
        self.root({"@connectrpc/connect": "2.4.0"})
        _, problems = notices.npm_packages(self.app, {"@connectrpc/connect": ["dist/esm/index.js", "dist/esm/gone.js"]}, apache="x")
        self.assertEqual(problems, ["npm package @connectrpc/connect 2.4.0: no license text"])

    def test_bad_packages_are_all_named_at_once(self):
        nm = self.app / "node_modules"
        for name, license, files in [
            ("no-text", "MIT", {"README.md": "MIT"}),
            ("gpl", "GPL-3.0-only", {"LICENSE": GPL3}),
            ("secret", "UNLICENSED", {"LICENSE": "All rights reserved."}),
            ("custom", "SEE LICENSE IN EULA.txt", {"LICENSE": "Be nice to cats."}),
            ("liar", "MIT", {"LICENSE": AGPL}),
            ("unsaid", None, {"LICENSE": "Be nice to cats."}),
        ]:
            self.link(nm / name, self.package(name, "1.0.0", license=license, files=files))
        self.root({n: "1.0.0" for n in ["no-text", "gpl", "secret", "custom", "liar", "unsaid", "missing"]})
        _, problems = notices.npm_packages(self.app)
        self.assertEqual(problems, [
            "npm package custom 1.0.0: SEE LICENSE IN EULA.txt is a license this script does not know",
            "npm package gpl 1.0.0: GPL-3.0-only is a copyleft license",
            "npm package liar 1.0.0: LICENSE is AGPL, a copyleft license",
            "npm package missing: not installed in web/node_modules. Run make check, or pnpm install in web.",
            "npm package no-text 1.0.0: no license text",
            "npm package secret 1.0.0: UNLICENSED grants no license, so Semper may not ship it",
            "npm package unsaid 1.0.0: LICENSE is a license this script does not know",
        ])

    def test_electron_comes_from_the_desktop_app(self):
        desktop = self.tmp / "desktop"
        self.write(desktop / "node_modules" / "electron" / "package.json", json.dumps({"name": "electron", "version": "44.10.1", "license": "MIT"}))
        self.write(desktop / "node_modules" / "electron" / "LICENSE", MIT)
        p, problems = notices.electron(desktop)
        self.assertEqual(problems, [])
        self.assertEqual((p.name, p.version, p.license, [f.name for f in p.files]), ("Electron", "44.10.1", "MIT", ["LICENSE"]))

    def test_electron_not_installed_says_how(self):
        p, problems = notices.electron(self.tmp / "desktop")
        self.assertIsNone(p)
        self.assertEqual(problems, ["Electron: not installed in apps/desktop/node_modules. Run make check, or pnpm install in apps/desktop."])


# The file ----------------------------------------------------------------


def lf(name, text, kind):
    return notices.LicenseFile(name, text, kind)


GO_PKGS = [
    notices.Package("Go standard library", "go1.27.4", "BSD-3-Clause", (lf("LICENSE", "Go license", "BSD-3-Clause"),)),
    notices.Package("connectrpc.com/connect", "v1.18.1", "Apache-2.0", (lf("LICENSE", "Apache text", "Apache-2.0"),)),
]
WEB_PKGS = [notices.Package("react", "19.3.1", "MIT", (lf("LICENSE", "React's MIT", "MIT"), lf("NOTICE", "React notice", "NOTICE")))]
ELECTRON = notices.Package("Electron", "44.10.1", "MIT", (lf("LICENSE", "Electron's MIT", "MIT"),))
DESKTOP_PKGS = [ELECTRON, notices.Package("electron-updater", "6.8.11", "MIT", (lf("LICENSE", "The updater's MIT", "MIT"),))]


class RenderTest(unittest.TestCase):
    def render(self):
        return notices.render(GO_PKGS, WEB_PKGS, DESKTOP_PKGS, "# Third-party notices\n\nLobeHub MIT.\n")

    def test_lists_every_package_then_each_text_in_full(self):
        out = self.render()
        self.assertTrue(out.startswith("Third-party licenses in Semper\n"))
        self.assertIn("make notices", out)
        # The list up front: name, version, license.
        self.assertRegex(out, r"Go standard library +go1\.27\.4 +BSD-3-Clause\n")
        self.assertRegex(out, r"connectrpc\.com/connect +v1\.18\.1 +Apache-2\.0\n")
        self.assertRegex(out, r"react +19\.3\.1 +MIT\n")
        self.assertRegex(out, r"Electron +44\.10\.1 +MIT\n")
        self.assertRegex(out, r"electron-updater +6\.8\.11 +MIT\n")
        for text in ["Go license", "Apache text", "React's MIT", "React notice", "Electron's MIT", "The updater's MIT", "LobeHub MIT."]:
            self.assertIn(text, out)
        # Sections in order: Semper's own files from others, Go, the web app, Electron.
        order = [out.index(s) for s in ["1. Files from others in Semper's own code", "2. Go modules", "3. npm packages", "4. Electron"]]
        self.assertEqual(order, sorted(order))
        self.assertIn("LICENSES.chromium.html", out)
        self.assertTrue(out.endswith("\n") and not out.endswith("\n\n"))

    def test_the_same_input_gives_the_same_bytes(self):
        self.assertEqual(self.render(), self.render())


class CheckTest(Fixture):
    def test_a_stale_file_names_the_packages_that_changed(self):
        new = notices.render(GO_PKGS, WEB_PKGS, DESKTOP_PKGS, "notes")
        old = notices.render(GO_PKGS[:1], WEB_PKGS, DESKTOP_PKGS, "notes")
        path = self.write(self.tmp / "THIRD_PARTY_LICENSES.txt", old)
        msg = notices.stale(path, new)
        self.assertIn("is out of date", msg)
        self.assertIn("make notices", msg)
        self.assertIn("+ connectrpc.com/connect", msg)
        self.assertIsNone(notices.stale(self.write(self.tmp / "same.txt", new), new))

    def test_a_missing_file_is_stale(self):
        self.assertIn("make notices", notices.stale(self.tmp / "nope.txt", "x\n"))

    def test_a_text_only_change_is_stale_too(self):
        new = notices.render(GO_PKGS, WEB_PKGS, DESKTOP_PKGS, "notes v2")
        old = self.write(self.tmp / "old.txt", notices.render(GO_PKGS, WEB_PKGS, DESKTOP_PKGS, "notes v1"))
        self.assertIn("make notices", notices.stale(old, new))


class TextTest(unittest.TestCase):
    def test_clean(self):
        self.assertEqual(notices.clean_text(b"\n\nA  \r\nB\t\r\n\r\n\n"), "A\nB")
        self.assertEqual(notices.clean_text("Copyright © Rich Felker".encode("utf-8")), "Copyright © Rich Felker")
        self.assertEqual(notices.clean_text("Copyright ©".encode("latin-1")), "Copyright ©")

    def test_license_file_names(self):
        for name in ["LICENSE", "LICENSE.txt", "LICENSE.md", "license", "LICENCE", "COPYING", "COPYRIGHT-MUSL", "LICENSE-GO",
                     "SQLITE-LICENSE", "LICENSE-MIT", "LICENSE.APACHE2", "UNLICENSE", "NOTICE", "NOTICE.md"]:
            with self.subTest(name=name):
                self.assertTrue(notices.is_license_file(name))
        for name in ["license.go", "license.js", "licenses.json", "README.md", "AUTHORS", "PATENTS", "notice.ts", "LICENSES.chromium.html"]:
            with self.subTest(name=name):
                self.assertFalse(notices.is_license_file(name))


class RepoTest(unittest.TestCase):
    """The committed file is where the daemon embeds it, and starts as the generator writes it."""

    def test_the_committed_file_is_where_the_daemon_embeds_it(self):
        path = notices.ROOT / notices.OUTPUT
        self.assertEqual(notices.OUTPUT, Path("internal/licenses/THIRD_PARTY_LICENSES.txt"))
        self.assertTrue(path.is_file(), "run make notices")
        self.assertTrue(path.read_text().startswith("Third-party licenses in Semper\n"))
        self.assertIn("//go:embed THIRD_PARTY_LICENSES.txt", (path.parent / "licenses.go").read_text())


if __name__ == "__main__":
    unittest.main()
