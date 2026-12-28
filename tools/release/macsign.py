#!/usr/bin/env python3
"""Signs, notarizes and checks the Mac app (DECISIONS 143, 144). Python 3 standard library only.

    python3 tools/release/macsign.py apps/desktop/out/Semper.app apps/desktop/out/Semper.dmg \\
        --entitlements apps/desktop/build/entitlements.mac.plist

apps/desktop/scripts/package-mac.sh (make desktop-app) runs it once Semper.app is
assembled. It signs the app, makes Semper.dmg, and, when Apple can be asked,
notarizes and staples both. Settings come from the environment only, never a
file in the repository:

    SEMPER_MAC_SIGN_IDENTITY   The identity to sign with: its name, such as
                               "Developer ID Application: <name> (<team id>)",
                               or its SHA-1 hash. "-" signs ad hoc. Unset: the one
                               Developer ID Application identity in the keychain,
                               else ad hoc, as before.
    SEMPER_MAC_KEYCHAIN        A keychain file to find it in (CI's temporary one).
                               Unset: the keychains macOS searches.
    SEMPER_NOTARY_KEY_PATH     An App Store Connect API key (the .p8 file),
    SEMPER_NOTARY_KEY_ID       its key id
    SEMPER_NOTARY_ISSUER       and its issuer id, or instead
    SEMPER_NOTARY_PROFILE      a notarytool keychain profile
                               (xcrun notarytool store-credentials).

Ad hoc (no Developer ID): the daemon, then the app with --deep, then the DMG.
It runs on the Mac that built it; other Macs refuse it until Open Anyway.

Developer ID: every piece of code, inside out (each dylib and helper program,
then each framework and helper app, then the app), with the hardened runtime
and a secure timestamp, and the entitlements file for the app and its helper
apps. Then codesign --verify --deep --strict, a check that every piece has the
hardened runtime, and that the app carries exactly the entitlements file.

Notarized (also an API key or a profile): the app goes to Apple as a zip and is
stapled, then the DMG is made from the stapled app, signed, sent and stapled.
Two rounds, so the app inside the DMG carries its own ticket and opens with no
network. Then stapler validate and Gatekeeper (spctl) on both.

A failed step stops with one sentence. A Developer ID that was asked for is
never swapped for ad hoc. The API key's id and issuer never appear in what it prints.
"""

from __future__ import annotations

import argparse
import json
import os
import plistlib
import re
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Callable, Mapping

DEVELOPER_ID = "Developer ID Application: "

# Every entitlement in apps/desktop/build/entitlements.mac.plist, and why it is
# there (DECISIONS 144). The tests hold the file and this list together.
ENTITLEMENT_REASONS = {
    "com.apple.security.cs.allow-jit": (
        "V8 compiles JavaScript to machine code as it runs, in memory mapped with MAP_JIT. "
        "The hardened runtime refuses that memory without this entitlement, so the main "
        "process (Node) and the renderer (the page) would crash. Electron's own signing "
        "tool gives it to the app and every helper."
    ),
}

KEY_VARS = ("SEMPER_NOTARY_KEY_PATH", "SEMPER_NOTARY_KEY_ID", "SEMPER_NOTARY_ISSUER")


class SignError(Exception):
    """A signing step failed. The message is one sentence saying what to do."""


@dataclass(frozen=True)
class Result:
    returncode: int
    stdout: str
    stderr: str


Run = Callable[[list[str]], Result]
Say = Callable[[str], None]


def run_command(argv: list[str]) -> Result:
    done = subprocess.run(argv, capture_output=True, text=True)
    return Result(done.returncode, done.stdout, done.stderr)


@dataclass(frozen=True)
class Identity:
    sha1: str
    name: str
    problem: str | None  # why macOS does not trust it, such as CSSMERR_TP_NOT_TRUSTED


@dataclass(frozen=True)
class Notary:
    auth: tuple[str, ...]  # notarytool's flags for the key or the profile
    label: str  # how to name it in what is printed: never the key id or issuer


@dataclass(frozen=True)
class Plan:
    identity: str | None  # what codesign --sign gets (a SHA-1 hash, or "-" for the check); None is ad hoc
    label: str  # the identity's name, or "ad hoc"
    keychain: str | None
    notary: Notary | None
    problem: str | None = None
    check: bool = False  # the release's hardened signing, ad hoc: scripts/check-signing.sh


# Only in the signing check. An ad hoc or self-signed signature has no Team ID,
# so under the hardened runtime library validation refuses Electron's own
# framework ("different Team IDs"). A Developer ID gives every piece of the app
# one Team ID, which library validation accepts: releases keep it on.
CHECK_ONLY = {"com.apple.security.cs.disable-library-validation": True}


def check_plan() -> Plan:
    """The check signs as a release does, with an ad hoc identity, which needs no certificate."""
    return Plan("-", "an ad hoc identity (signing check)", None, None, check=True)


def check_entitlements(entitlements: Path, scratch: Path) -> Path:
    """The release's entitlements plus CHECK_ONLY, in a file of the check's own."""
    with open(entitlements, "rb") as f:
        ents = plistlib.load(f)
    path = scratch / "entitlements.check.plist"
    with open(path, "wb") as f:
        plistlib.dump({**ents, **CHECK_ONLY}, f)
    return path


_IDENTITY = re.compile(r'^\s*\d+\)\s+([0-9A-Fa-f]{40})\s+"(.*)"(?:\s+\(([^)]*)\))?\s*$')


def parse_identities(text: str) -> list[Identity]:
    """The identities `security find-identity -p codesigning` lists, each once."""
    seen: dict[str, Identity] = {}
    for line in text.splitlines():
        m = _IDENTITY.match(line)
        if m and m[1].upper() not in seen:
            seen[m[1].upper()] = Identity(m[1].upper(), m[2], m[3])
    return list(seen.values())


def list_identities(run: Run, keychain: str | None) -> list[Identity]:
    argv = ["security", "find-identity", "-p", "codesigning"] + ([keychain] if keychain else [])
    r = run(argv)
    if r.returncode != 0:
        raise SignError(f"security could not list the signing identities: {last_line(r.stderr)}.")
    return parse_identities(r.stdout)


def notary_from_env(env: Mapping[str, str]) -> Notary | None:
    key = {k: env.get(k, "") for k in KEY_VARS}
    profile = env.get("SEMPER_NOTARY_PROFILE", "")
    given = [k for k, v in key.items() if v]
    if given and len(given) < len(KEY_VARS):
        missing = ", ".join(k for k in KEY_VARS if not key[k])
        raise SignError(f"Notarizing with an API key needs all three SEMPER_NOTARY_KEY_* variables: set {missing}, or unset the others.")
    if given and profile:
        raise SignError("Set either the API key (SEMPER_NOTARY_KEY_*) or SEMPER_NOTARY_PROFILE, not both.")
    if given:
        if not Path(key["SEMPER_NOTARY_KEY_PATH"]).is_file():
            raise SignError("SEMPER_NOTARY_KEY_PATH names no file: point it at the .p8 key from App Store Connect.")
        return Notary(
            ("--key", key["SEMPER_NOTARY_KEY_PATH"], "--key-id", key["SEMPER_NOTARY_KEY_ID"], "--issuer", key["SEMPER_NOTARY_ISSUER"]),
            "an App Store Connect API key",
        )
    if profile:
        return Notary(("--keychain-profile", profile), f"the notarytool profile {profile!r}")
    return None


def plan_from_env(env: Mapping[str, str], run: Run) -> Plan:
    """What to sign with, from the environment and the keychain."""
    notary = notary_from_env(env)
    keychain = env.get("SEMPER_MAC_KEYCHAIN") or None
    if keychain and not Path(keychain).is_file():
        raise SignError(f"SEMPER_MAC_KEYCHAIN names no keychain file ({keychain}).")
    asked = env.get("SEMPER_MAC_SIGN_IDENTITY", "")
    if asked == "-":
        chosen = None
    elif asked:
        chosen = _named(asked, list_identities(run, keychain))
    else:
        chosen = _the_developer_id(list_identities(run, keychain))
    if notary and (chosen is None or not chosen.name.startswith(DEVELOPER_ID)):
        what = "an ad hoc build" if chosen is None else repr(chosen.name)
        raise SignError(
            f"Apple notarizes only apps signed with a Developer ID Application identity, and this is {what}: "
            "add the certificate to the keychain (docs/RELEASING.md), or unset the SEMPER_NOTARY_* variables."
        )
    if chosen is None:
        return Plan(None, "ad hoc", keychain, None)
    return Plan(chosen.sha1, chosen.name, keychain, notary, chosen.problem)


def _named(asked: str, identities: list[Identity]) -> Identity:
    for i in identities:
        if asked.upper() == i.sha1 or asked == i.name:
            return i
    there = "; ".join(i.name for i in identities) or "no signing identities"
    raise SignError(f"SEMPER_MAC_SIGN_IDENTITY is {asked!r}, which is not in the keychain (it has {there}).")


def _the_developer_id(identities: list[Identity]) -> Identity | None:
    ids = [i for i in identities if i.name.startswith(DEVELOPER_ID)]
    valid = [i for i in ids if not i.problem]
    if len(valid) > 1:
        names = "; ".join(i.name for i in valid)
        raise SignError(f"The keychain has several Developer ID Application identities ({names}): set SEMPER_MAC_SIGN_IDENTITY to the one to use.")
    if valid:
        return valid[0]
    if ids:
        i = ids[0]
        raise SignError(
            f"macOS does not trust {i.name!r} ({i.problem}), most often because Apple's Developer ID G2 intermediate "
            "is missing (docs/RELEASING.md): fix it, or set SEMPER_MAC_SIGN_IDENTITY=- to build ad hoc."
        )
    return None


_MACHO = {bytes.fromhex(m) for m in ("cffaedfe", "cefaedfe", "cafebabe", "cafebabf")}


def is_macho(path: Path) -> bool:
    """A Mach-O file, thin (32 or 64 bit) or fat."""
    try:
        with open(path, "rb") as f:
            return f.read(4) in _MACHO
    except OSError:
        return False


def _bundle_main(path: Path) -> bool:
    """The executable a bundle names: signed with its bundle, not on its own."""
    contents = path.parent.parent
    if path.parent.name == "MacOS" and contents.name == "Contents" and contents.parent.suffix == ".app":
        try:
            with open(contents / "Info.plist", "rb") as f:
                return plistlib.load(f).get("CFBundleExecutable") == path.name
        except (OSError, plistlib.InvalidFileException):
            return True
    versions = path.parent.parent
    return versions.name == "Versions" and versions.parent.suffix == ".framework" and path.name == versions.parent.stem


def code_in(app: Path) -> list[Path]:
    """Every piece of code in the app, inside out: each before the bundle that holds it, the app last."""
    found = []
    for dirpath, dirnames, filenames in os.walk(app):
        here = Path(dirpath)
        for name in dirnames:
            p = here / name
            if not p.is_symlink() and p.suffix in (".app", ".framework"):
                found.append(p)
        for name in filenames:
            p = here / name
            if not p.is_symlink() and is_macho(p) and not _bundle_main(p):
                found.append(p)
    found.sort(key=lambda p: (-len(p.relative_to(app).parts), str(p)))
    return found + [app]


def sign_command(plan: Plan, path: Path, entitlements: Path | None) -> list[str]:
    cmd = ["codesign", "--force", "--sign", str(plan.identity)]
    if plan.keychain:
        cmd += ["--keychain", plan.keychain]
    if path.suffix != ".dmg":
        cmd += ["--options", "runtime"]
    # Apple's timestamp server signs only for its own certificates' signatures.
    cmd += ["--timestamp=none" if plan.check else "--timestamp"]
    if entitlements:
        cmd += ["--entitlements", str(entitlements)]
    return cmd + [str(path)]


def last_line(text: str) -> str:
    lines = [line.strip() for line in text.strip().splitlines() if line.strip()]
    return lines[-1].rstrip(".") if lines else "no message"


class Steps:
    """Runs commands, stops on the first failure, and keeps the API key out of what it says."""

    def __init__(self, run: Run, say: Say, notary: Notary | None, root: Path):
        self.run, self._say, self.root = run, say, root
        self.hidden = [v for flag, v in _pairs(notary.auth) if flag in ("--key-id", "--issuer")] if notary else []

    def hide(self, text: str) -> str:
        for v in self.hidden:
            text = text.replace(v, "<hidden>")
        return text

    def say(self, line: str) -> None:
        self._say(self.hide(line))

    def name(self, path: Path) -> str:
        try:
            return str(path.relative_to(self.root))
        except ValueError:
            return path.name

    def must(self, argv: list[str], failed: str) -> Result:
        r = self.run(argv)
        if r.returncode != 0:
            raise SignError(self.hide(f"{failed}: {last_line(r.stderr or r.stdout)}."))
        return r


def _pairs(args: tuple[str, ...]) -> list[tuple[str, str]]:
    return list(zip(args[::2], args[1::2]))


def sign_app(plan: Plan, app: Path, entitlements: Path, run: Run, say: Say = lambda _: None) -> None:
    """Signs every piece inside out with the hardened runtime; apps get the entitlements."""
    s = Steps(run, say, plan.notary, app.parent)
    pieces = code_in(app)
    stamp = "" if plan.check else ", secure timestamp"
    s.say(f"Signing {len(pieces)} pieces of code with {plan.label} (hardened runtime{stamp}).")
    for p in pieces:
        s.must(sign_command(plan, p, entitlements if p.suffix == ".app" else None), f"codesign could not sign {s.name(p)} with {plan.label}")


def check_signature(plan: Plan, app: Path, entitlements: Path, s: Steps) -> None:
    s.must(["codesign", "--verify", "--deep", "--strict", "--verbose=2", str(app)], f"codesign --verify rejects {app.name}")
    for p in code_in(app):
        r = s.must(["codesign", "-d", "--verbose=2", str(p)], f"codesign cannot read the signature of {s.name(p)}")
        if not re.search(r"flags=0x[0-9a-f]+\([^)]*\bruntime\b", r.stderr + r.stdout):
            raise SignError(f"{s.name(p)} is signed without the hardened runtime, which notarization requires: sign it with --options runtime.")
    r = s.must(["codesign", "-d", "--entitlements", "-", "--xml", str(app)], f"codesign cannot read the entitlements of {app.name}")
    try:
        got = plistlib.loads(r.stdout.encode()) if r.stdout.strip() else {}
    except plistlib.InvalidFileException as e:
        raise SignError(f"codesign printed entitlements for {app.name} that are not a plist: {e}.") from e
    with open(entitlements, "rb") as f:
        want = plistlib.load(f)
    if got != want:
        raise SignError(f"{app.name} carries the entitlements {sorted(got)}, not those in {entitlements.name} ({sorted(want)}).")


def notarize(path: Path, notary: Notary, s: Steps) -> None:
    """Sends a zip or a DMG to Apple and waits. Stops unless Apple accepts it."""
    s.say(f"Notarizing {path.name} with {notary.label}: Apple usually answers in a few minutes.")
    r = s.run(["xcrun", "notarytool", "submit", str(path), "--wait", "--timeout", "2h", "--output-format", "json", *notary.auth])
    try:
        answer = json.loads(r.stdout)
    except json.JSONDecodeError:
        answer = {}
    status = answer.get("status")
    if status == "Accepted":
        s.say(f"Apple notarized {path.name}.")
        return
    if not status:
        raise SignError(s.hide(f"notarytool could not send {path.name} to Apple: {last_line(r.stderr or r.stdout)}."))
    if answer.get("id"):
        log = s.run(["xcrun", "notarytool", "log", answer["id"], *notary.auth])
        s.say("Apple's log:")
        try:
            for issue in json.loads(log.stdout).get("issues") or []:
                s.say(f"  {issue.get('path', '')}: {issue.get('message', '')}")
        except json.JSONDecodeError:
            s.say(log.stdout.strip() or log.stderr.strip())
    raise SignError(f"Apple did not notarize {path.name} (status {status}): fix what its log above says, then build again.")


def gatekeeper(argv: list[str], what: str, s: Steps) -> None:
    r = s.run(argv)
    out = r.stderr + r.stdout
    if r.returncode != 0 or "source=Notarized Developer ID" not in out:
        raise SignError(f"Gatekeeper refuses {what}: {' '.join(out.split())}.")
    s.say(f"Gatekeeper accepts {what}: Notarized Developer ID.")


def package(plan: Plan, app: Path, dmg: Path, entitlements: Path, run: Run, say: Say, scratch: Path) -> None:
    """Signs the app, makes the DMG, and notarizes and checks both when the plan says so."""
    s = Steps(run, say, plan.notary, app.parent)
    # Electron's own folder is from 1980. With one date on every build, macOS keeps the icon of the version before.
    os.utime(app)
    make_dmg = ["hdiutil", "create", "-quiet", "-volname", "Semper", "-srcfolder", str(app), "-ov", "-format", "UDZO", str(dmg)]
    if plan.identity is None:
        # As before (DECISIONS 053): runs on this Mac only.
        s.must(["codesign", "--force", "--sign", "-", str(app / "Contents" / "Resources" / "bin" / "semper")], "codesign could not sign the daemon ad hoc")
        s.must(["codesign", "--force", "--deep", "--sign", "-", str(app)], f"codesign could not sign {app.name} ad hoc")
        s.must(make_dmg, f"hdiutil could not make {dmg.name}")
        s.say("Signed ad hoc: it runs on this Mac. Other Macs need it signed with a Developer ID and notarized (docs/RELEASING.md).")
        return
    if plan.problem:
        s.say(f"Note: macOS does not trust {plan.label} ({plan.problem}). Fine for a check; a release needs a Developer ID.")
    if plan.check:
        entitlements = check_entitlements(entitlements, scratch)
        s.say(f"Signing check: the release's entitlements plus {', '.join(CHECK_ONLY)}, which only a signature without a Team ID needs.")
    sign_app(plan, app, entitlements, run, say)
    check_signature(plan, app, entitlements, s)
    if plan.notary:
        archive = scratch / f"{app.stem}.zip"
        s.must(["ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", str(app), str(archive)], f"ditto could not zip {app.name}")
        notarize(archive, plan.notary, s)
        s.must(["xcrun", "stapler", "staple", str(app)], f"stapler could not staple Apple's ticket to {app.name}")
    s.must(make_dmg, f"hdiutil could not make {dmg.name}")
    s.must(sign_command(plan, dmg, None), f"codesign could not sign {dmg.name} with {plan.label}")
    if plan.notary:
        notarize(dmg, plan.notary, s)
        s.must(["xcrun", "stapler", "staple", str(dmg)], f"stapler could not staple Apple's ticket to {dmg.name}")
    s.must(["codesign", "--verify", "--deep", "--strict", "--verbose=2", str(app)], f"codesign --verify rejects {app.name}")
    s.must(["codesign", "--verify", "--strict", "--verbose=2", str(dmg)], f"codesign --verify rejects {dmg.name}")
    if plan.check:
        s.say("Signed for the signing check: hardened runtime, ad hoc. For this Mac only, never for a release.")
        return
    if not plan.notary:
        s.say(f"Signed with {plan.label}, hardened runtime. Not notarized: other Macs refuse it until it is. "
              "Set the SEMPER_NOTARY_* variables to notarize (docs/RELEASING.md).")
        return
    s.must(["xcrun", "stapler", "validate", str(app)], f"stapler finds no valid ticket on {app.name}")
    s.must(["xcrun", "stapler", "validate", str(dmg)], f"stapler finds no valid ticket on {dmg.name}")
    gatekeeper(["spctl", "-a", "-vv", "-t", "exec", str(app)], app.name, s)
    gatekeeper(["spctl", "-a", "-vv", "-t", "open", "--context", "context:primary-signature", str(dmg)], dmg.name, s)
    s.say(f"Signed with {plan.label}, notarized and stapled: macOS opens {dmg.name} with no warning.")


def main(argv: list[str], env: Mapping[str, str] = os.environ, run: Run = run_command,
         out: Say = print, err: Say = lambda line: print(line, file=sys.stderr)) -> int:
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("app", help="the assembled Semper.app")
    p.add_argument("dmg", help="the DMG to make")
    p.add_argument("--entitlements", required=True, help="apps/desktop/build/entitlements.mac.plist")
    p.add_argument("--check", action="store_true",
                   help="sign as a release does, but ad hoc and without notarizing, ignoring the environment (scripts/check-signing.sh)")
    args = p.parse_args(argv)
    try:
        plan = check_plan() if args.check else plan_from_env(env, run)
        with tempfile.TemporaryDirectory(prefix="semper-sign-") as scratch:
            package(plan, Path(args.app).resolve(), Path(args.dmg).resolve(), Path(args.entitlements).resolve(), run, out, Path(scratch))
        return 0
    except SignError as e:
        err(str(e))
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
