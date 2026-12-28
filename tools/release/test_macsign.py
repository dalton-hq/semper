"""Tests for macsign.py. Standard library only: make check runs them, on any OS.

Nothing here runs codesign, notarytool or security: a fake runner answers like
them and records every command, so the tests read the order and the flags.
"""

import json
import os
import plistlib
import re
import shutil
import sys
import tempfile
import time
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import macsign  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
ENTITLEMENTS = ROOT / "apps" / "desktop" / "build" / "entitlements.mac.plist"

DEV_ID = "Developer ID Application: Dalton AI, Inc. (ABCDE12345)"
DEV_ID_HASH = "A" * 40
OTHER_DEV_ID = "Developer ID Application: Someone Else (ZYXWV98765)"
APPLE_DEV = "Apple Development: Robin Hale (QWERTY1234)"
SELF_SIGNED = "Semper Signing Check (throwaway)"

KEY_ID = "KEYID12345"
ISSUER = "69a6de7e-0000-47e3-e053-5b8c7c11a4d1"


def listing(*identities):
    """What `security find-identity -p codesigning` prints for (hash, name, problem) triples."""
    lines = ["Policy: Code Signing", "  Matching identities"]
    for i, (h, name, problem) in enumerate(identities, 1):
        lines.append(f'  {i}) {h} "{name}"' + (f" ({problem})" if problem else ""))
    lines.append(f"     {len(identities)} identities found")
    lines += ["", "  Valid identities only"]
    valid = [(h, n) for h, n, p in identities if not p]
    for i, (h, name) in enumerate(valid, 1):
        lines.append(f'  {i}) {h} "{name}"')
    lines.append(f"     {len(valid)} valid identities found")
    return "\n".join(lines) + "\n"


class Fake:
    """A runner that answers like macOS's tools and records each command."""

    def __init__(self, identities=(), notary_status="Accepted", fail=None, spctl_source="Notarized Developer ID", runtime=True, entitlements=None):
        self.identities = listing(*identities)
        self.notary_status = notary_status
        self.fail = fail  # a predicate on argv: that command fails
        self.spctl_source = spctl_source
        self.runtime = runtime
        self.entitlements = entitlements  # None: what each signature was given, as codesign reports
        self.signed = {}
        self.calls = []

    def __call__(self, argv):
        argv = [str(a) for a in argv]
        self.calls.append(argv)
        if self.fail and self.fail(argv):
            return macsign.Result(1, "", f"{argv[-1]}: something went wrong")
        if argv[0] == "codesign" and "--sign" in argv:
            ent = Path(argv[argv.index("--entitlements") + 1]) if "--entitlements" in argv else None
            self.signed[argv[-1]] = ent.read_bytes() if ent and ent.is_file() else plistlib.dumps({})
        if argv[:2] == ["security", "find-identity"]:
            return macsign.Result(0, self.identities, "")
        if argv[:2] == ["xcrun", "notarytool"] and argv[2] == "submit":
            return macsign.Result(0, json.dumps({"id": "11111111-2222", "status": self.notary_status, "message": "Processing complete"}), "")
        if argv[:2] == ["xcrun", "notarytool"] and argv[2] == "log":
            return macsign.Result(0, json.dumps({"issues": [{"message": "The binary is not signed with a valid Developer ID certificate.", "path": "Semper.zip/Semper.app/Contents/Resources/bin/semper"}]}), "")
        if argv[:1] == ["spctl"]:
            ok = self.spctl_source.startswith("Notarized")
            return macsign.Result(0 if ok else 3, "", f"{argv[-1]}: {'accepted' if ok else 'rejected'}\nsource={self.spctl_source}\n")
        if argv[:2] == ["codesign", "-d"] and "--entitlements" in argv:
            return macsign.Result(0, (self.entitlements or self.signed.get(argv[-1], b"")).decode(), "")
        if argv[:2] == ["codesign", "-d"]:
            flags = "flags=0x10000(runtime)" if self.runtime else "flags=0x0(none)"
            return macsign.Result(0, "", f"Executable={argv[-1]}\nCodeDirectory v=20500 size=446 {flags} hashes=3+7 location=embedded\n")
        return macsign.Result(0, "", "")

    def commands(self, tool):
        return [c for c in self.calls if c[0] == tool or c[:2] == ["xcrun", tool]]


def env_with(**kw):
    return {k: v for k, v in kw.items() if v is not None}


def write_macho(path):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(bytes.fromhex("cffaedfe0c000001") + b"\0" * 24)  # MH_MAGIC_64, arm64
    path.chmod(0o755)


def write_bundle_plist(bundle, executable):
    (bundle / "Contents").mkdir(parents=True, exist_ok=True)
    with open(bundle / "Contents" / "Info.plist", "wb") as f:
        plistlib.dump({"CFBundleExecutable": executable}, f)


def fake_app(root):
    """A Semper.app shaped like the one package-mac.sh assembles from Electron 44."""
    app = root / "Semper.app"
    write_bundle_plist(app, "Semper")
    write_macho(app / "Contents/MacOS/Semper")
    write_macho(app / "Contents/Resources/bin/semper")
    (app / "Contents/Resources/app/dist").mkdir(parents=True)
    (app / "Contents/Resources/app/dist/main.js").write_text("// not code to sign\n")
    (app / "Contents/Resources/semper.icns").write_bytes(b"icns")
    fw = app / "Contents/Frameworks"
    for name in ("Electron Framework", "Mantle", "ReactiveObjC", "Squirrel"):
        f = fw / f"{name}.framework"
        write_macho(f / "Versions/A" / name)
        (f / "Versions/A/Resources").mkdir(parents=True, exist_ok=True)
        (f / "Versions/A/Resources/Info.plist").write_bytes(b"<plist/>")
        os.symlink("A", f / "Versions/Current")
        os.symlink(f"Versions/Current/{name}", f / name)
        os.symlink("Versions/Current/Resources", f / "Resources")
    ef = fw / "Electron Framework.framework/Versions/A"
    for lib in ("libffmpeg.dylib", "libvk_swiftshader.dylib"):
        write_macho(ef / "Libraries" / lib)
    write_macho(ef / "Helpers/chrome_crashpad_handler")
    write_macho(ef / "Helpers/app_shim_loader")
    write_macho(fw / "Squirrel.framework/Versions/A/Resources/ShipIt")
    for kind in ("", " (GPU)", " (Plugin)", " (Renderer)"):
        h = fw / f"Semper Helper{kind}.app"
        write_bundle_plist(h, f"Semper Helper{kind}")
        write_macho(h / "Contents/MacOS" / f"Semper Helper{kind}")
    return app


class TempDir(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.tmp)


class IdentityTest(TempDir):
    def plan(self, env, *identities):
        return macsign.plan_from_env(env, Fake(identities))

    def test_reads_names_hashes_and_problems(self):
        text = listing((DEV_ID_HASH, DEV_ID, None), ("B" * 40, SELF_SIGNED, "CSSMERR_TP_NOT_TRUSTED"))
        self.assertEqual(macsign.parse_identities(text), [
            macsign.Identity(DEV_ID_HASH, DEV_ID, None),
            macsign.Identity("B" * 40, SELF_SIGNED, "CSSMERR_TP_NOT_TRUSTED"),
        ])

    def test_nothing_set_and_no_developer_id_stays_ad_hoc(self):
        for identities in [(), (("C" * 40, APPLE_DEV, None),)]:
            with self.subTest(identities=identities):
                p = self.plan({}, *identities)
                self.assertIsNone(p.identity)
                self.assertIsNone(p.notary)

    def test_the_one_developer_id_in_the_keychain_is_found(self):
        p = self.plan({}, (DEV_ID_HASH, DEV_ID, None), ("C" * 40, APPLE_DEV, None))
        self.assertEqual(p.identity, DEV_ID_HASH)
        self.assertEqual(p.label, DEV_ID)

    def test_two_developer_ids_ask_which_one(self):
        with self.assertRaises(macsign.SignError) as e:
            self.plan({}, (DEV_ID_HASH, DEV_ID, None), ("D" * 40, OTHER_DEV_ID, None))
        self.assertIn("SEMPER_MAC_SIGN_IDENTITY", str(e.exception))
        self.assertIn(DEV_ID, str(e.exception))
        self.assertIn(OTHER_DEV_ID, str(e.exception))

    def test_a_developer_id_macos_does_not_trust_stops_the_build(self):
        # Most often Apple's Developer ID G2 intermediate is missing. Never ad hoc without a word.
        with self.assertRaises(macsign.SignError) as e:
            self.plan({}, (DEV_ID_HASH, DEV_ID, "CSSMERR_TP_NOT_TRUSTED"))
        self.assertIn("CSSMERR_TP_NOT_TRUSTED", str(e.exception))
        self.assertIn("SEMPER_MAC_SIGN_IDENTITY=-", str(e.exception))

    def test_a_dash_is_ad_hoc_even_with_a_developer_id(self):
        p = self.plan({"SEMPER_MAC_SIGN_IDENTITY": "-"}, (DEV_ID_HASH, DEV_ID, None))
        self.assertIsNone(p.identity)

    def test_a_named_identity_is_used_by_its_hash(self):
        for asked in (DEV_ID, DEV_ID_HASH, DEV_ID_HASH.lower()):
            with self.subTest(asked=asked):
                p = self.plan({"SEMPER_MAC_SIGN_IDENTITY": asked}, (DEV_ID_HASH, DEV_ID, None), ("D" * 40, OTHER_DEV_ID, None))
                self.assertEqual((p.identity, p.label), (DEV_ID_HASH, DEV_ID))

    def test_a_named_identity_that_is_not_there_stops_the_build(self):
        with self.assertRaises(macsign.SignError) as e:
            self.plan({"SEMPER_MAC_SIGN_IDENTITY": DEV_ID})
        self.assertIn(DEV_ID, str(e.exception))
        self.assertIn("not in the keychain", str(e.exception))

    def test_a_named_identity_macos_does_not_trust_still_signs(self):
        # The self-signed check (scripts/check-signing.sh) signs this way.
        p = self.plan({"SEMPER_MAC_SIGN_IDENTITY": SELF_SIGNED}, ("B" * 40, SELF_SIGNED, "CSSMERR_TP_NOT_TRUSTED"))
        self.assertEqual(p.identity, "B" * 40)
        self.assertEqual(p.problem, "CSSMERR_TP_NOT_TRUSTED")

    def test_a_keychain_file_narrows_the_search_and_reaches_codesign(self):
        kc = self.tmp / "signing.keychain-db"
        kc.write_bytes(b"")
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)])
        p = macsign.plan_from_env({"SEMPER_MAC_KEYCHAIN": str(kc)}, fake)
        self.assertEqual(fake.calls, [["security", "find-identity", "-p", "codesigning", str(kc)]])
        self.assertEqual(p.keychain, str(kc))
        cmd = macsign.sign_command(p, Path("/x/Semper.app"), None)
        self.assertEqual(cmd[cmd.index("--keychain") + 1], str(kc))

    def test_a_missing_keychain_file_stops_the_build(self):
        with self.assertRaises(macsign.SignError) as e:
            self.plan({"SEMPER_MAC_KEYCHAIN": str(self.tmp / "nope.keychain-db")})
        self.assertIn("SEMPER_MAC_KEYCHAIN", str(e.exception))


class NotaryTest(TempDir):
    def setUp(self):
        super().setUp()
        self.key = self.tmp / "AuthKey_KEYID12345.p8"
        self.key.write_text("not a real key")
        self.key_env = {"SEMPER_NOTARY_KEY_PATH": str(self.key), "SEMPER_NOTARY_KEY_ID": KEY_ID, "SEMPER_NOTARY_ISSUER": ISSUER}

    def plan(self, env, *identities):
        return macsign.plan_from_env(env, Fake(identities or [(DEV_ID_HASH, DEV_ID, None)]))

    def test_nothing_set_signs_without_notarizing(self):
        self.assertIsNone(self.plan({}).notary)

    def test_an_api_key_notarizes(self):
        n = self.plan(self.key_env).notary
        self.assertEqual(n.auth, ("--key", str(self.key), "--key-id", KEY_ID, "--issuer", ISSUER))

    def test_a_keychain_profile_notarizes(self):
        n = self.plan({"SEMPER_NOTARY_PROFILE": "semper-notary"}).notary
        self.assertEqual(n.auth, ("--keychain-profile", "semper-notary"))

    def test_half_an_api_key_names_what_is_missing(self):
        env = dict(self.key_env)
        del env["SEMPER_NOTARY_ISSUER"]
        with self.assertRaises(macsign.SignError) as e:
            self.plan(env)
        self.assertIn("SEMPER_NOTARY_ISSUER", str(e.exception))
        self.assertNotIn(KEY_ID, str(e.exception))

    def test_a_key_file_that_is_not_there_stops_the_build(self):
        env = {**self.key_env, "SEMPER_NOTARY_KEY_PATH": str(self.tmp / "missing.p8")}
        with self.assertRaises(macsign.SignError) as e:
            self.plan(env)
        self.assertIn("SEMPER_NOTARY_KEY_PATH", str(e.exception))

    def test_a_key_and_a_profile_is_one_too_many(self):
        with self.assertRaises(macsign.SignError) as e:
            self.plan({**self.key_env, "SEMPER_NOTARY_PROFILE": "semper-notary"})
        self.assertIn("not both", str(e.exception))

    def test_notarizing_needs_a_developer_id(self):
        cases = [
            ({**self.key_env, "SEMPER_MAC_SIGN_IDENTITY": "-"}, [(DEV_ID_HASH, DEV_ID, None)]),
            (self.key_env, [("C" * 40, APPLE_DEV, None)]),  # nothing found: would be ad hoc
            ({**self.key_env, "SEMPER_MAC_SIGN_IDENTITY": SELF_SIGNED}, [("B" * 40, SELF_SIGNED, "CSSMERR_TP_NOT_TRUSTED")]),
        ]
        for env, identities in cases:
            with self.subTest(env=env.get("SEMPER_MAC_SIGN_IDENTITY")), self.assertRaises(macsign.SignError) as e:
                self.plan(env, *identities)
            self.assertIn("Developer ID Application", str(e.exception))


class EntitlementsTest(unittest.TestCase):
    """apps/desktop/build/entitlements.mac.plist: the least Electron needs under the hardened runtime (DECISIONS 144)."""

    def test_only_allow_jit(self):
        with open(ENTITLEMENTS, "rb") as f:
            ents = plistlib.load(f)
        self.assertEqual(ents, {"com.apple.security.cs.allow-jit": True})

    def test_every_entitlement_says_why(self):
        with open(ENTITLEMENTS, "rb") as f:
            ents = plistlib.load(f)
        self.assertEqual(set(ents), set(macsign.ENTITLEMENT_REASONS))
        text = ENTITLEMENTS.read_text()
        for key in ents:
            self.assertRegex(text, rf"<!--[^>]*-->\s*<key>{re.escape(key)}</key>", f"{key} has no comment saying why")

    def test_nothing_apple_refuses_or_that_weakens_the_runtime(self):
        with open(ENTITLEMENTS, "rb") as f:
            ents = plistlib.load(f)
        for key in ("com.apple.security.get-task-allow", "com.apple.security.cs.disable-library-validation",
                    "com.apple.security.cs.allow-unsigned-executable-memory", "com.apple.security.cs.allow-dyld-environment-variables",
                    "com.apple.security.cs.disable-executable-page-protection", "com.apple.security.app-sandbox"):
            self.assertNotIn(key, ents)


class CodeTest(TempDir):
    def test_every_piece_of_code_inside_out(self):
        app = fake_app(self.tmp)
        got = [p.relative_to(self.tmp).as_posix() for p in macsign.code_in(app)]
        fw = "Semper.app/Contents/Frameworks"
        self.assertEqual(got, [
            f"{fw}/Electron Framework.framework/Versions/A/Helpers/app_shim_loader",
            f"{fw}/Electron Framework.framework/Versions/A/Helpers/chrome_crashpad_handler",
            f"{fw}/Electron Framework.framework/Versions/A/Libraries/libffmpeg.dylib",
            f"{fw}/Electron Framework.framework/Versions/A/Libraries/libvk_swiftshader.dylib",
            f"{fw}/Squirrel.framework/Versions/A/Resources/ShipIt",
            "Semper.app/Contents/Resources/bin/semper",
            f"{fw}/Electron Framework.framework",
            f"{fw}/Mantle.framework",
            f"{fw}/ReactiveObjC.framework",
            f"{fw}/Semper Helper (GPU).app",
            f"{fw}/Semper Helper (Plugin).app",
            f"{fw}/Semper Helper (Renderer).app",
            f"{fw}/Semper Helper.app",
            f"{fw}/Squirrel.framework",
            "Semper.app",
        ])

    def test_a_piece_comes_before_the_bundle_that_holds_it(self):
        order = macsign.code_in(fake_app(self.tmp))
        for i, piece in enumerate(order):
            for earlier in order[:i]:
                self.assertNotIn(earlier, piece.parents, f"{earlier} is signed before {piece}, which it holds")

    def test_the_daemon_is_signed(self):
        app = fake_app(self.tmp)
        self.assertIn(app / "Contents/Resources/bin/semper", macsign.code_in(app))

    def test_fat_and_32_bit_headers_are_code_too(self):
        for magic in ("cafebabe", "cafebabf", "cefaedfe", "cffaedfe"):
            p = self.tmp / magic
            p.write_bytes(bytes.fromhex(magic) + b"\0" * 8)
            self.assertTrue(macsign.is_macho(p), magic)
        (self.tmp / "text").write_text("#!/bin/sh\n")
        self.assertFalse(macsign.is_macho(self.tmp / "text"))


class CommandTest(TempDir):
    def setUp(self):
        super().setUp()
        self.plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=None)

    def test_developer_id_signs_with_the_hardened_runtime_and_a_timestamp(self):
        cmd = macsign.sign_command(self.plan, Path("/x/Semper.app/Contents/Resources/bin/semper"), None)
        self.assertEqual(cmd, ["codesign", "--force", "--sign", DEV_ID_HASH, "--options", "runtime", "--timestamp",
                               "/x/Semper.app/Contents/Resources/bin/semper"])

    def test_entitlements_go_to_apps_only(self):
        app = fake_app(self.tmp)
        ent = Path("/e.plist")
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)])
        macsign.sign_app(self.plan, app, ent, fake)
        signed = fake.commands("codesign")
        with_ent = sorted(Path(c[-1]).name for c in signed if "--entitlements" in c)
        self.assertEqual(with_ent, ["Semper Helper (GPU).app", "Semper Helper (Plugin).app", "Semper Helper (Renderer).app",
                                    "Semper Helper.app", "Semper.app"])
        for c in signed:
            self.assertNotIn("--deep", c, "Developer ID signing names each piece; --deep is for ad hoc only")
            self.assertEqual(c[c.index("--sign") + 1], DEV_ID_HASH)


class PackagingCase(TempDir):
    """A fake Semper.app to package, and the commands that packaging it ran."""

    def setUp(self):
        super().setUp()
        self.app = fake_app(self.tmp)
        self.dmg = self.tmp / "Semper.dmg"
        self.said = []
        key = self.tmp / "AuthKey.p8"
        key.write_text("not a real key")
        self.notary = macsign.Notary(auth=("--key", str(key), "--key-id", KEY_ID, "--issuer", ISSUER), label="an App Store Connect API key")

    def package(self, plan, fake):
        macsign.package(plan, self.app, self.dmg, ENTITLEMENTS, fake, self.said.append, self.tmp)

    def steps(self, fake):
        """Each command, shortened to what the order is about."""
        out = []
        for c in fake.calls:
            target = Path(c[-1]).name
            if c[0] == "codesign" and "--sign" in c:
                out.append(f"sign {target}")
            elif c[:2] == ["codesign", "--verify"]:
                out.append(f"verify {target}")
            elif c[0] == "codesign":
                out.append(f"read {target}")
            elif c[:3] == ["xcrun", "notarytool", "submit"]:
                out.append(f"notarize {Path(c[3]).name}")
            elif c[:3] == ["xcrun", "stapler", "staple"]:
                out.append(f"staple {target}")
            elif c[:3] == ["xcrun", "stapler", "validate"]:
                out.append(f"validate {target}")
            elif c[0] == "spctl":
                out.append(f"spctl {c[c.index('-t') + 1]} {target}")
            else:
                out.append(f"{c[0]} {target}")
        return out


class PackageTest(PackagingCase):
    def test_ad_hoc_is_exactly_what_it_was(self):
        fake = Fake()
        self.package(macsign.Plan(identity=None, label="ad hoc", keychain=None, notary=None), fake)
        self.assertEqual(fake.calls, [
            ["codesign", "--force", "--sign", "-", str(self.app / "Contents/Resources/bin/semper")],
            ["codesign", "--force", "--deep", "--sign", "-", str(self.app)],
            ["hdiutil", "create", "-quiet", "-volname", "Semper", "-srcfolder", str(self.app), "-ov", "-format", "UDZO", str(self.dmg)],
        ])
        self.assertTrue(any("ad hoc" in s for s in self.said))

    def test_the_app_has_the_date_it_was_built(self):
        """Electron's app is from 1980. With the same date on every build, macOS keeps showing the icon of the one before."""
        os.utime(self.app, (315525600, 315525600))
        before = time.time()
        self.package(macsign.Plan(identity=None, label="ad hoc", keychain=None, notary=None), Fake())
        self.assertGreaterEqual(self.app.stat().st_mtime, before - 2)

    def test_signed_but_not_notarized(self):
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)])
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=None)
        self.package(plan, fake)
        steps = self.steps(fake)
        self.assertEqual(steps[:15], [f"sign {p.name}" for p in macsign.code_in(self.app)])
        self.assertEqual(steps[15:], [
            "verify Semper.app",
            *[f"read {p.name}" for p in macsign.code_in(self.app)],
            "read Semper.app",  # the entitlements
            "hdiutil Semper.dmg",
            "sign Semper.dmg",
            "verify Semper.app",
            "verify Semper.dmg",
        ])
        self.assertFalse(fake.commands("notarytool") or fake.commands("spctl"))
        self.assertTrue(any("Not notarized" in s for s in self.said), self.said)

    def test_notarized_app_then_dmg_each_stapled_and_checked(self):
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)])
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=self.notary)
        self.package(plan, fake)
        steps = [s for s in self.steps(fake) if not s.startswith(("sign Semper Helper", "sign Electron", "sign Mantle", "sign Reactive",
                                                                      "sign Squirrel", "sign lib", "sign chrome", "sign app_shim",
                                                                      "sign ShipIt", "sign semper", "read "))]
        self.assertEqual(steps, [
            "sign Semper.app",
            "verify Semper.app",
            "ditto Semper.zip",
            "notarize Semper.zip",
            "staple Semper.app",
            "hdiutil Semper.dmg",
            "sign Semper.dmg",
            "notarize Semper.dmg",
            "staple Semper.dmg",
            "verify Semper.app",
            "verify Semper.dmg",
            "validate Semper.app",
            "validate Semper.dmg",
            "spctl exec Semper.app",
            "spctl open Semper.dmg",
        ])
        spctl_open = [c for c in fake.calls if c[0] == "spctl" and "open" in c][0]
        self.assertIn("context:primary-signature", spctl_open)
        submit = fake.commands("notarytool")[0]
        self.assertIn("--wait", submit)
        self.assertTrue(any("Notarized" in s for s in self.said), self.said)

    def test_a_rejected_notarization_stops_before_stapling_and_shows_apples_log(self):
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)], notary_status="Invalid")
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=self.notary)
        with self.assertRaises(macsign.SignError) as e:
            self.package(plan, fake)
        self.assertIn("Invalid", str(e.exception))
        self.assertIn(["xcrun", "notarytool", "log", "11111111-2222", *self.notary.auth], fake.calls)
        self.assertFalse(fake.commands("stapler"))
        self.assertFalse(fake.commands("hdiutil"))
        self.assertTrue(any("not signed with a valid Developer ID" in s for s in self.said), self.said)

    def test_a_failed_signature_stops_and_never_goes_ad_hoc(self):
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)], fail=lambda c: c[0] == "codesign" and c[-1].endswith("Semper Helper (Renderer).app"))
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=None)
        with self.assertRaises(macsign.SignError) as e:
            self.package(plan, fake)
        self.assertIn("Semper Helper (Renderer).app", str(e.exception))
        self.assertEqual(fake.calls[-1][-1], str(self.app / "Contents/Frameworks/Semper Helper (Renderer).app"), "nothing runs after the failure")
        for c in fake.calls:
            if "--sign" in c:
                self.assertNotEqual(c[c.index("--sign") + 1], "-", "never ad hoc once a Developer ID was asked for")
        self.assertFalse(fake.commands("hdiutil"))

    def test_code_without_the_hardened_runtime_stops_the_build(self):
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)], runtime=False)
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=None)
        with self.assertRaises(macsign.SignError) as e:
            self.package(plan, fake)
        self.assertIn("hardened runtime", str(e.exception))

    def test_entitlements_that_differ_from_the_file_stop_the_build(self):
        other = plistlib.dumps({"com.apple.security.get-task-allow": True})
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)], entitlements=other)
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=None)
        with self.assertRaises(macsign.SignError) as e:
            self.package(plan, fake)
        self.assertIn("entitlements", str(e.exception))

    def test_gatekeeper_refusing_the_notarized_app_stops_the_build(self):
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)], spctl_source="Unnotarized Developer ID")
        plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=self.notary)
        with self.assertRaises(macsign.SignError) as e:
            self.package(plan, fake)
        self.assertIn("Gatekeeper", str(e.exception))

    def test_the_api_key_never_shows(self):
        # Every line said, and every error, leaves out the key id and the issuer.
        fail_log = Fake([(DEV_ID_HASH, DEV_ID, None)], notary_status="Invalid")
        fail_submit = Fake([(DEV_ID_HASH, DEV_ID, None)], fail=lambda c: c[:3] == ["xcrun", "notarytool", "submit"])
        for fake in (Fake([(DEV_ID_HASH, DEV_ID, None)]), fail_log, fail_submit):
            self.said.clear()
            plan = macsign.Plan(identity=DEV_ID_HASH, label=DEV_ID, keychain=None, notary=self.notary)
            try:
                self.package(plan, fake)
                err = ""
            except macsign.SignError as e:
                err = str(e)
            for text in (*self.said, err):
                self.assertNotIn(KEY_ID, text)
                self.assertNotIn(ISSUER, text)


class CheckTest(PackagingCase):
    """--check: the release's hardened signing with an ad hoc identity, for scripts/check-signing.sh."""

    def test_hardened_ad_hoc_without_a_timestamp(self):
        fake = Fake()
        self.package(macsign.check_plan(), fake)
        signs = [c for c in fake.calls if c[0] == "codesign" and "--sign" in c]
        self.assertEqual(len(signs), len(macsign.code_in(self.app)) + 1, "every piece, then the DMG")
        for c in signs:
            self.assertEqual(c[c.index("--sign") + 1], "-")
            self.assertIn("--timestamp=none", c, "Apple timestamps only signatures from its certificates")
            if not c[-1].endswith(".dmg"):
                self.assertEqual(c[c.index("--options") + 1], "runtime")
        self.assertFalse(fake.commands("notarytool") or fake.commands("spctl") or fake.commands("security"))

    def test_library_validation_is_off_only_in_the_check(self):
        # An ad hoc or self-signed signature has no Team ID, so library validation would
        # refuse Electron's own framework. A Developer ID gives every piece one Team ID.
        ent = macsign.check_entitlements(ENTITLEMENTS, self.tmp)
        with open(ent, "rb") as f:
            got = plistlib.load(f)
        with open(ENTITLEMENTS, "rb") as f:
            release = plistlib.load(f)
        self.assertEqual(got, {**release, "com.apple.security.cs.disable-library-validation": True})
        self.assertNotIn("com.apple.security.cs.disable-library-validation", release)

    def test_the_check_ignores_the_signing_environment(self):
        out, err = [], []
        fake = Fake([(DEV_ID_HASH, DEV_ID, None)])
        code = macsign.main([str(self.app), str(self.dmg), "--entitlements", str(ENTITLEMENTS), "--check"],
                            env={"SEMPER_MAC_SIGN_IDENTITY": DEV_ID, "SEMPER_NOTARY_PROFILE": "semper-notary"},
                            run=fake, out=out.append, err=err.append)
        self.assertEqual((code, err), (0, []))
        self.assertFalse(fake.commands("security") or fake.commands("notarytool"))
        self.assertTrue(any("signing check" in s for s in out), out)


class MainTest(TempDir):
    def test_a_failure_is_one_line_and_exit_1(self):
        app = fake_app(self.tmp)
        out, err = [], []
        code = macsign.main([str(app), str(self.tmp / "Semper.dmg"), "--entitlements", str(ENTITLEMENTS)],
                            env={"SEMPER_MAC_SIGN_IDENTITY": DEV_ID}, run=Fake(), out=out.append, err=err.append)
        self.assertEqual(code, 1)
        self.assertEqual(len(err), 1)
        self.assertIn("not in the keychain", err[0])


class WorkflowTest(unittest.TestCase):
    """The release workflow's Mac job and docs/RELEASING.md name the same secrets."""

    def test_every_secret_the_workflow_reads_is_in_releasing(self):
        workflow = (ROOT / ".github" / "workflows" / "release.yml").read_text()
        releasing = (ROOT / "docs" / "RELEASING.md").read_text()
        secrets = set(re.findall(r"secrets\.([A-Z0-9_]+)", workflow))
        self.assertTrue({"SEMPER_MAC_CERT_P12_BASE64", "SEMPER_MAC_CERT_PASSWORD", "SEMPER_NOTARY_KEY_P8_BASE64",
                         "SEMPER_NOTARY_KEY_ID", "SEMPER_NOTARY_ISSUER"} <= secrets, secrets)
        for s in secrets:
            self.assertIn(f"`{s}`", releasing, f"RELEASING does not list the secret {s}")

    def test_the_mac_job_is_skipped_without_its_secrets(self):
        workflow = (ROOT / ".github" / "workflows" / "release.yml").read_text()
        mac = workflow[workflow.index("\n  mac:"):workflow.index("\n  draft:")]
        self.assertIn("if: needs.mac-secrets.outputs.present == 'true'", mac)
        self.assertIn("make desktop-app", mac)


if __name__ == "__main__":
    unittest.main()
