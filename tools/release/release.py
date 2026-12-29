#!/usr/bin/env python3
"""Semper's release build (DECISIONS 073). Python 3 standard library only.

Run from the repository root, through make:

    make release                                # build, archive and check, into dist/
    python3 tools/release/release.py version    # the version git gives this commit
    python3 tools/release/release.py build --require-tag   # what CI runs on a tag
    python3 tools/release/release.py daemon darwin/arm64 bin/release   # make desktop-app
    python3 tools/release/release.py desktop win-x64 linux-x64         # make desktop-dist
    python3 tools/release/release.py mac dist/mac                      # the Mac app's files, after make desktop-app
    python3 tools/release/release.py stable assets --version 0.1.0     # the draft job, and the Mac app by hand
    python3 tools/release/release.py homebrew assets --version 0.1.0 --out tap   # the formula and the cask

`build` cross-compiles `semper` for every target in TARGETS with the web app
embedded (make release runs the web build first), as a release build: no dev
guardrail (DECISIONS 054). Each binary goes into an archive named
semper_<version>_<os>_<arch> (.tar.gz, or .zip for Windows) with LICENSE,
NOTICE, README.md and THIRD_PARTY_LICENSES.txt, and every archive into semper_<version>_checksums.txt
(SHA-256, the format of `sha256sum`). Archives are reproducible: entries are
sorted, owned by root, and dated with the commit's time.

Then each binary is checked: its header must name the right OS and CPU, and a
binary this machine can run must print its version. It runs with a throwaway
home, because every semper command first moves a home from before the rename.

The version comes from git: v0.1.0 on a clean tagged commit is 0.1.0. Anything
else reads like `git describe`: 0.1.0-3-g62e436d after a tag, 0.0.0-412-g62e436d
before the first one, and -dirty with uncommitted changes. --require-tag
refuses anything but a clean tag.

`build` and `daemon` first check that internal/licenses/THIRD_PARTY_LICENSES.txt
is what tools/release/notices.py makes from this tree, and stop when it is
stale (DECISIONS 161).

`daemon` builds one release daemon for the Mac app. `desktop` builds the
Windows and Linux desktop packages with electron-builder (DECISIONS 075): each
target's daemon into bin/desktop/<target>, where apps/desktop/electron-builder.yml
looks, then one electron-builder run per system, with the same version.

`stable` copies each app in a folder (Semper-0.1.0-mac-arm64.dmg) to a name
without the version (Semper-mac-arm64.dmg), next to it, so the website's
releases/latest/download links always get the newest release (DECISIONS 130).
It also writes the lists of checksums install.sh reads (DECISIONS 375):
Semper_<version>_mac_checksums.txt for the DMG, Semper_<version>_desktop_checksums.txt
for the other apps, and semper_checksums.txt, the command's list without the
version in its name, from which install.sh learns the newest version.
First it checks what installed apps update from (DECISIONS 406): each list
(latest*.yml) names this version and files that are there, the same bytes.

`mac` gathers what make desktop-app built from a tag, under its names in a
release: the DMG, and the zip, its parts and the list an installed app updates
from. It refuses an app that Apple did not notarize.

`homebrew` writes a formula (Formula/semper.rb, the command) and a cask
(Casks/semper-app.rb, the Mac app) from those lists, for a tap (DECISIONS 376).
It publishes nothing.
"""

from __future__ import annotations

import argparse
import base64
import gzip
import hashlib
import io
import os
import re
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from dataclasses import dataclass
from pathlib import Path
from typing import BinaryIO, Callable

MODULE = "github.com/dalton-hq/semper"
RELEASES = f"https://{MODULE}/releases"
TARGETS = [
    ("darwin", "arm64"),
    ("darwin", "amd64"),
    ("linux", "amd64"),
    ("linux", "arm64"),
    ("windows", "amd64"),
]
# Shipped next to the binary in every archive: name in the archive, path in the repository.
EXTRAS = {
    "LICENSE": "LICENSE",
    "NOTICE": "NOTICE",
    "README.md": "README.md",
    # The licenses of the code from others inside it (tools/release/notices.py, DECISIONS 161).
    "THIRD_PARTY_LICENSES.txt": "internal/licenses/THIRD_PARTY_LICENSES.txt",
}

ROOT = Path(__file__).resolve().parents[2]


class ReleaseError(Exception):
    """A release step failed. The message says what to do."""


@dataclass(frozen=True)
class Version:
    text: str  # 0.1.0, or 0.1.0-3-g62e436d
    commit: str  # 62e436d, or 62e436d-dirty
    tagged: bool  # a clean commit with a v* tag on it


Git = Callable[..., str]


def command(name: str) -> str:
    """name's full path when it is on the PATH. On Windows pnpm is pnpm.cmd,
    which only a lookup with PATHEXT finds; subprocess alone would not."""
    return shutil.which(name) or name


def run_git(*args: str) -> str:
    return subprocess.run(["git", *args], cwd=ROOT, check=True, capture_output=True, text=True).stdout.strip()


_DESCRIBE = re.compile(r"^v(?P<base>\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)-(?P<n>\d+)-g(?P<hash>[0-9a-f]+)$")


def version_from_git(git: Git = run_git) -> Version:
    """The version of HEAD, from its newest v* tag."""
    dirty = git("status", "--porcelain", "--untracked-files=no") != ""
    try:
        described = git("describe", "--tags", "--match", "v[0-9]*", "--long", "--abbrev=7")
    except subprocess.CalledProcessError:
        described = ""
    m = _DESCRIBE.match(described)
    if m:
        base, n, short = m["base"], int(m["n"]), m["hash"]
    else:  # no tag yet
        base, n, short = "0.0.0", int(git("rev-list", "--count", "HEAD")), git("rev-parse", "--short=7", "HEAD")
    commit = short + ("-dirty" if dirty else "")
    if n == 0 and m and not dirty:
        return Version(base, commit, True)
    return Version(f"{base}-{n}-g{commit}", commit, False)


def require_tag(v: Version) -> None:
    if not v.tagged:
        raise ReleaseError(
            f"This commit is not a release ({v.text}). Tag the commit (git tag v0.1.0), "
            "commit or drop every change, then run make release again."
        )


def archive_name(version: str, goos: str, goarch: str) -> str:
    ext = ".zip" if goos == "windows" else ".tar.gz"
    return f"semper_{version}_{goos}_{goarch}{ext}"


def checksums_name(version: str) -> str:
    return f"semper_{version}_checksums.txt"


def ldflags(v: Version) -> str:
    return " ".join([
        "-s -w",
        f"-X {MODULE}/internal/cli.version={v.text}",
        f"-X {MODULE}/internal/cli.commit={v.commit}",
        f"-X {MODULE}/internal/cli.channel=release",
    ])


def version_line(v: Version) -> str:
    """What `semper version` prints for this build (internal/cli/version.go)."""
    return f"semper {v.text} ({v.commit}, release build)"


def check_web_app(root: Path) -> None:
    if not (root / "internal" / "web" / "dist" / "app" / "index.html").is_file():
        raise ReleaseError("The web app is not built, so the release would show a placeholder. Run make web-build, or make release.")


# Files are (path on disk, mode in the archive), by name in the archive.
Files = dict[str, tuple[Path, int]]


def write_archive(path: Path, folder: str, files: Files, mtime: int) -> Path:
    """A .tar.gz or .zip with every file under folder/, the same bytes every time."""
    names = sorted(files)
    if path.name.endswith(".zip"):
        stamp = _zip_time(mtime)
        with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
            for name in names:
                src, mode = files[name]
                info = zipfile.ZipInfo(f"{folder}/{name}", date_time=stamp)
                info.create_system = 3  # Unix, so the mode below is read
                info.external_attr = (0o100000 | mode) << 16
                info.compress_type = zipfile.ZIP_DEFLATED
                z.writestr(info, src.read_bytes())
        return path
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w", format=tarfile.PAX_FORMAT) as t:
        for name in names:
            src, mode = files[name]
            data = src.read_bytes()
            info = tarfile.TarInfo(f"{folder}/{name}")
            info.size, info.mode, info.mtime = len(data), mode, mtime
            info.uid = info.gid = 0
            info.uname = info.gname = ""
            t.addfile(info, io.BytesIO(data))
    with open(path, "wb") as f, gzip.GzipFile(filename="", mode="wb", fileobj=f, mtime=0, compresslevel=9) as g:
        g.write(buf.getvalue())
    return path


def _zip_time(mtime: int) -> tuple[int, int, int, int, int, int]:
    import time

    t = time.gmtime(max(mtime, 315532800))  # zip has no dates before 1980
    return (t.tm_year, t.tm_mon, t.tm_mday, t.tm_hour, t.tm_min, t.tm_sec - t.tm_sec % 2)


def archive_files(binary: Path) -> Files:
    """What goes in each archive: the program, and EXTRAS beside it."""
    files: Files = {binary.name: (binary, 0o755)}
    files.update({name: (ROOT / src, 0o644) for name, src in EXTRAS.items()})
    return files


def check_notices(go: str, check: Callable[..., str] | None = None) -> str:
    """Stops a release whose third-party licenses file is stale (DECISIONS 161)."""
    import notices  # beside this file; imported here so its tests and ours stay apart

    try:
        return (check or notices.check)(ROOT, TARGETS, go)
    except notices.NoticesError as e:
        raise ReleaseError(str(e)) from e


def write_checksums(path: Path, archives: list[Path]) -> Path:
    lines = []
    for a in sorted(archives, key=lambda p: p.name):
        lines.append(f"{hashlib.sha256(a.read_bytes()).hexdigest()}  {a.name}\n")
    path.write_text("".join(lines))
    return path


_MACHO_CPU = {0x0100000C: "arm64", 0x01000007: "amd64"}
_ELF_MACHINE = {62: "amd64", 183: "arm64"}
_PE_MACHINE = {0x8664: "amd64", 0xAA64: "arm64"}


def binary_kind(f: BinaryIO) -> tuple[str, str] | None:
    """The (GOOS, GOARCH) an executable's header names, or None."""
    head = f.read(512)
    if len(head) >= 8 and struct.unpack("<I", head[:4])[0] == 0xFEEDFACF:
        arch = _MACHO_CPU.get(struct.unpack("<I", head[4:8])[0])
        return ("darwin", arch) if arch else None
    if head[:4] == b"\x7fELF" and len(head) >= 20:
        arch = _ELF_MACHINE.get(struct.unpack("<H", head[18:20])[0])
        return ("linux", arch) if arch else None
    if head[:2] == b"MZ" and len(head) >= 0x40:
        off = struct.unpack("<I", head[0x3C:0x40])[0]
        if head[off : off + 4] == b"PE\0\0":
            arch = _PE_MACHINE.get(struct.unpack("<H", head[off + 4 : off + 6])[0])
            return ("windows", arch) if arch else None
    return None


Runner = Callable[[list[str], dict[str, str]], str]


def run_binary(args: list[str], env: dict[str, str]) -> str:
    return subprocess.run(args, env=env, check=True, capture_output=True, text=True, timeout=60).stdout


def smoke(binary: Path, v: Version, scratch: Path, run: Runner = run_binary) -> str:
    """Runs `semper version` when this machine can, with a throwaway home."""
    env = {
        "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
        "HOME": str(scratch),
        "USERPROFILE": str(scratch),
        "SEMPER_HOME": str(scratch / ".semper"),
    }
    try:
        out = run([str(binary), "version"], env)
    except OSError:
        return "not run on this machine"
    except subprocess.CalledProcessError as e:
        raise ReleaseError(f"{binary} version failed ({e.returncode}): {(e.output or '') + (e.stderr or '')}".strip()) from e
    want = version_line(v)
    if out.strip() != want:
        raise ReleaseError(f"{binary} version printed {out.strip()!r}, want {want!r}")
    return "ran: " + want


# electron-builder's ${os}-${arch} names, for the systems it packages here.
DESKTOP_TARGETS = {
    "win-x64": ("windows", "amd64"),
    "linux-x64": ("linux", "amd64"),
    "linux-arm64": ("linux", "arm64"),
}


def desktop_target(name: str) -> tuple[str, str]:
    if name not in DESKTOP_TARGETS:
        raise ReleaseError(f"Unknown desktop target {name!r}: use win-x64, linux-x64 or linux-arm64. The Mac app is make desktop-app.")
    return DESKTOP_TARGETS[name]


def desktop_runs(targets: list[str]) -> list[list[str]]:
    """electron-builder's flags, one run per system, so no other CPU sneaks in."""
    runs = []
    for flag, prefix in (("--win", "win-"), ("--linux", "linux-")):
        archs = sorted({t.removeprefix(prefix) for t in targets if t.startswith(prefix)}, key=["x64", "arm64"].index)
        if archs:
            runs.append([flag, *(f"--{a}" for a in archs)])
    return runs


def desktop_daemon_dir(root: Path, target: str) -> Path:
    return root / "bin" / "desktop" / target


def build_daemon(v: Version, goos: str, goarch: str, out_dir: Path, go: str = "go") -> Path:
    """One release daemon in out_dir, its header checked."""
    binary = out_dir / ("semper.exe" if goos == "windows" else "semper")
    env = {**os.environ, "GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"}
    cmd = [command(go), "build", "-trimpath", "-ldflags", ldflags(v), "-o", str(binary), "./cmd/semper"]
    done = subprocess.run(cmd, cwd=ROOT, env=env, capture_output=True, text=True)
    if done.returncode != 0:
        raise ReleaseError(f"go build for {goos}/{goarch} failed:\n{done.stderr}")
    with open(binary, "rb") as f:
        kind = binary_kind(f)
    if kind != (goos, goarch):
        raise ReleaseError(f"{binary} is {kind}, want {(goos, goarch)}")
    return binary


def desktop(targets: list[str], v: Version, go: str, pnpm: str) -> list[str]:
    """Windows and Linux desktop packages in apps/desktop/out."""
    check_web_app(ROOT)
    for t in targets:
        desktop_target(t)
    report = []
    for t in targets:
        out = desktop_daemon_dir(ROOT, t)
        if out.exists():
            shutil.rmtree(out)
        build_daemon(v, *desktop_target(t), out, go)
        report.append(f"daemon for {t}: {out}")
    app = ROOT / "apps" / "desktop"
    for flags in desktop_runs(targets):
        cmd = [command(pnpm), "exec", "electron-builder", "--config", "electron-builder.yml", "--publish", "never",
               f"-c.extraMetadata.version={v.text}", *flags]
        if subprocess.run(cmd, cwd=app).returncode != 0:
            raise ReleaseError(f"electron-builder {' '.join(flags)} failed (see above)")
        report.append(f"electron-builder {' '.join(flags)}: apps/desktop/out")
    return report


# The apps people download from the website (DECISIONS 130).
APP_EXTENSIONS = (".dmg", ".exe", ".AppImage", ".deb")


def stable_name(name: str, version: str) -> str | None:
    """Semper-0.1.0-mac-arm64.dmg is Semper-mac-arm64.dmg; None for anything but an app of this version."""
    prefix = f"Semper-{version}-"
    if not name.startswith(prefix) or not name.endswith(APP_EXTENSIONS):
        return None
    return "Semper-" + name.removeprefix(prefix)


def stable_copies(folder: Path, version: str) -> list[Path]:
    """A copy of each app in folder without the version in its name, next to the versioned one.

    The website links https://github.com/dalton-hq/semper/releases/latest/download/<stable name>,
    which always gets the newest release's file.
    """
    made = []
    for path in sorted(folder.iterdir()):
        stable = stable_name(path.name, version)
        if stable:
            shutil.copyfile(path, folder / stable)
            made.append(folder / stable)
    if not made:
        raise ReleaseError(f"No Semper-{version}-* app in {folder}: build the apps first (docs/RELEASING.md).")
    return sorted(made)


def mac_checksums_name(version: str) -> str:
    return f"Semper_{version}_mac_checksums.txt"


def app_checksums(folder: Path, version: str) -> list[Path]:
    """The apps' checksums: the Mac app's in a list of its own, whoever built it, and the others'."""
    apps = [p for p in folder.iterdir() if p.name.startswith("Semper-") and p.name.endswith(APP_EXTENSIONS)]
    lists = {
        mac_checksums_name(version): [p for p in apps if p.name.endswith(".dmg")],
        f"Semper_{version}_desktop_checksums.txt": [p for p in apps if not p.name.endswith(".dmg")],
    }
    return [write_checksums(folder / name, files) for name, files in lists.items() if files]


# What an installed app updates from (DECISIONS 406): its list of files, by the
# end of the name of the app people download. electron-updater reads these
# lists from the newest release; electron-builder and mac-feed.mjs write them.
UPDATE_LISTS = {
    "mac-arm64.dmg": "latest-mac.yml",
    "win-x64.exe": "latest.yml",
    "linux-x86_64.AppImage": "latest-linux.yml",
    "linux-amd64.deb": "latest-linux.yml",
    "linux-arm64.AppImage": "latest-linux-arm64.yml",
    "linux-arm64.deb": "latest-linux-arm64.yml",
}
_PLAIN = re.compile(r"\d+\.\d+\.\d+")
_LISTED = re.compile(r"^ +- url: (?P<name>\S+)\n +sha512: (?P<sha512>\S+)\n +size: (?P<size>\d+)$", re.M)


def check_updates(folder: Path, version: str) -> list[str]:
    """The update lists in folder, each checked against the files next to it.

    A list that is wrong or missing breaks Restart to update for everyone on an
    older Semper, and only a new download by hand gets them out of it.
    """
    if not _PLAIN.fullmatch(version):  # a pre-release is never announced
        return []
    needed: dict[str, set[str]] = {}
    for end, name in UPDATE_LISTS.items():
        app = f"Semper-{version}-{end}"
        if (folder / app).is_file():
            # A Mac app updates from a zip: the DMG is for a person.
            needed.setdefault(name, set()).add(app.removesuffix(".dmg") + ".zip" if end.endswith(".dmg") else app)
            if not (folder / name).is_file():
                raise ReleaseError(f"{app} has no {name} next to it, so an installed Semper could not update itself. Build the app again and copy both.")
    for name, apps in needed.items():
        text = (folder / name).read_text()
        says = re.match(r"version: (\S+)\n", text)
        if not says or says[1] != version:
            raise ReleaseError(f"{name} is for {says[1] if says else 'no version'}, not {version}. Build the app again.")
        listed = {m["name"]: m for m in _LISTED.finditer(text)}
        if missing := sorted(apps - set(listed)):
            raise ReleaseError(f"{name} does not list {', '.join(missing)}. Build the app again.")
        for file, m in listed.items():
            path = folder / file
            if not path.is_file():
                raise ReleaseError(f"{name} lists {file}, which is not here.")
            if path.stat().st_size != int(m["size"]):
                raise ReleaseError(f"{file} has not the size that {name} says. Build the app again.")
            digest = base64.b64encode(hashlib.sha512(path.read_bytes()).digest()).decode()
            if digest != m["sha512"]:
                raise ReleaseError(f"{file} has not the checksum that {name} says. Build the app again.")
            # An AppImage carries its parts inside, and a .deb is always whole.
            if file.endswith((".zip", ".exe")) and not (folder / f"{file}.blockmap").is_file():
                raise ReleaseError(f"{file}.blockmap is not here, so every update would download the whole app.")
    return sorted(needed)


def app_stapled(app: Path) -> bool:
    """Whether Apple's notarization is attached to the app."""
    return subprocess.run(["xcrun", "stapler", "validate", str(app)], capture_output=True).returncode == 0


def mac_files(out: Path, to: Path, v: Version, stapled: Callable[[Path], bool] = app_stapled) -> list[Path]:
    """The Mac app's files of a release, from make desktop-app's folder into to (emptied first)."""
    if not v.tagged:
        raise ReleaseError(f"This commit is not a release ({v.text}), and only a release has files to update from. Check out its tag first.")
    if not stapled(out / "Semper.app"):
        raise ReleaseError("Semper.app is not notarized. Set SEMPER_NOTARY_PROFILE, then build it again (docs/RELEASING.md, section C).")
    zipped = f"Semper-{v.text}-mac-arm64.zip"
    files = {f"Semper-{v.text}-mac-arm64.dmg": "Semper.dmg", zipped: zipped, f"{zipped}.blockmap": f"{zipped}.blockmap", "latest-mac.yml": "latest-mac.yml"}
    for built in files.values():
        if not (out / built).is_file():
            raise ReleaseError(f"No {built} in {out}. Run make desktop-app on the tag first.")
    if to.exists():
        shutil.rmtree(to)
    to.mkdir(parents=True)
    for name, built in files.items():
        shutil.copyfile(out / built, to / name)
    check_updates(to, v.text)
    return sorted(to.iterdir())


# The command's list of checksums under a name without the version: install.sh
# reads the newest version from it (internal/install/install.sh, DECISIONS 375).
LATEST_CHECKSUMS = "semper_checksums.txt"


def stable(folder: Path, version: str) -> list[Path]:
    """Everything in a release that has no version in its name, and the apps' checksums."""
    made = []
    sums = folder / checksums_name(version)
    if sums.is_file():
        shutil.copyfile(sums, folder / LATEST_CHECKSUMS)
        made.append(folder / LATEST_CHECKSUMS)
    if not made or any(stable_name(p.name, version) for p in folder.iterdir()):
        made += stable_copies(folder, version)
        made += app_checksums(folder, version)
    return sorted(made)


FORMULA = """\
# Made by tools/release/release.py homebrew. Do not edit: the next release writes it again.
class Semper < Formula
  desc "One place for all your bots"
  homepage "https://github.com/dalton-hq/semper"
  version "{version}"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "{darwin_arm64_url}"
      sha256 "{darwin_arm64_sha}"
    end
    on_intel do
      url "{darwin_amd64_url}"
      sha256 "{darwin_amd64_sha}"
    end
  end

  on_linux do
    on_arm do
      url "{linux_arm64_url}"
      sha256 "{linux_arm64_sha}"
    end
    on_intel do
      url "{linux_amd64_url}"
      sha256 "{linux_amd64_sha}"
    end
  end

  def install
    bin.install "semper"
    prefix.install "THIRD_PARTY_LICENSES.txt"
  end

  def caveats
    <<~EOS
      Start it with `semper serve`, then run `semper open` in another terminal.
      Your data is in ~/.semper. Uninstalling leaves it there.
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{{bin}}/semper version")
  end
end
"""

# `zap` runs only for `brew uninstall --zap`, which says what it takes, and
# trash: puts it in the Trash.
CASK = """\
# Made by tools/release/release.py homebrew. Do not edit: the next release writes it again.
cask "semper-app" do
  version "{version}"
  sha256 "{sha}"

  url "{releases}/download/v#{{version}}/Semper-#{{version}}-mac-arm64.dmg"
  name "Semper"
  desc "One place for all your bots"
  homepage "https://github.com/dalton-hq/semper"

  livecheck do
    url :url
    strategy :github_latest
  end

  depends_on arch: :arm64
  depends_on macos: :ventura

  app "Semper.app"
  binary "#{{appdir}}/Semper.app/Contents/Resources/bin/semper"

  uninstall quit: "ai.daltonhq.semper"

  zap trash: [
    "~/.semper",
    "~/Library/Application Support/Semper",
    "~/Library/Preferences/ai.daltonhq.semper.plist",
  ]
end
"""


def read_checksums(path: Path) -> dict[str, str]:
    """{file name: SHA-256} from a list in the format of `sha256sum`."""
    try:
        text = path.read_text()
    except OSError as e:
        raise ReleaseError(f"No {path.name} in {path.parent}: download the release's checksums there first (docs/RELEASING.md).") from e
    sums = {}
    for line in text.splitlines():
        digest, _, name = line.partition("  ")
        if not re.fullmatch(r"[0-9a-f]{64}", digest) or not name:
            raise ReleaseError(f"{path.name} has a line that is not a checksum: {line!r}")
        sums[name] = digest
    return sums


def homebrew(folder: Path, version: str, out: Path) -> list[Path]:
    """Formula/semper.rb and, when the release has a Mac app, Casks/semper-app.rb, in out."""
    sums = read_checksums(folder / checksums_name(version))
    fields = {"version": version}
    for goos, goarch in TARGETS:
        if goos == "windows":  # Homebrew has no Windows
            continue
        name = archive_name(version, goos, goarch)
        if name not in sums:
            raise ReleaseError(f"{checksums_name(version)} does not name {name}, so the formula would miss a system.")
        fields[f"{goos}_{goarch}_url"] = f"{RELEASES}/download/v{version}/{name}"
        fields[f"{goos}_{goarch}_sha"] = sums[name]
    made = [(out / "Formula" / "semper.rb", FORMULA.format(**fields))]
    mac = folder / mac_checksums_name(version)
    if mac.is_file():
        dmg = f"Semper-{version}-mac-arm64.dmg"
        digest = read_checksums(mac).get(dmg)
        if not digest:
            raise ReleaseError(f"{mac.name} does not name {dmg}.")
        made.append((out / "Casks" / "semper-app.rb", CASK.format(version=version, sha=digest, releases=RELEASES)))
    for path, text in made:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
    return [path for path, _ in made]


def build(dist: Path, v: Version, go: str = "go") -> list[str]:
    """Builds, archives and checks every target. Returns a report, one line each."""
    check_web_app(ROOT)
    check_notices(go)
    if dist.exists():
        shutil.rmtree(dist)
    dist.mkdir(parents=True)
    mtime = int(run_git("log", "-1", "--format=%ct"))
    archives, report = [], []
    with tempfile.TemporaryDirectory() as scratch:
        for goos, goarch in TARGETS:
            folder = f"semper_{v.text}_{goos}_{goarch}"
            binary = build_daemon(v, goos, goarch, dist / folder, go)
            result = smoke(binary, v, Path(scratch), run_binary)
            archives.append(write_archive(dist / archive_name(v.text, goos, goarch), folder, archive_files(binary), mtime))
            report.append(f"{archives[-1].name}: {goos}/{goarch}, {result}")
    sums = write_checksums(dist / checksums_name(v.text), archives)
    report.append(f"{sums.name}: {len(archives)} archives")
    return report


def main(argv: list[str]) -> int:
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    sub = p.add_subparsers(dest="cmd", required=True)
    sub.add_parser("version", help="print the version git gives this commit")
    b = sub.add_parser("build", help="build, archive and check every target into dist/")
    b.add_argument("--require-tag", action="store_true", help="refuse anything but a clean tagged commit")
    b.add_argument("--dist", default=str(ROOT / "dist"), help="the output folder (emptied first)")
    b.add_argument("--go", default=os.environ.get("GO", "go"), help="the go command")
    d = sub.add_parser("daemon", help="build one release daemon")
    d.add_argument("target", help="GOOS/GOARCH, such as darwin/arm64")
    d.add_argument("out", help="the folder for the binary")
    d.add_argument("--go", default=os.environ.get("GO", "go"), help="the go command")
    w = sub.add_parser("desktop", help="build the Windows and Linux desktop packages")
    w.add_argument("targets", nargs="+", help="win-x64, linux-x64, linux-arm64")
    w.add_argument("--go", default=os.environ.get("GO", "go"), help="the go command")
    w.add_argument("--pnpm", default=os.environ.get("PNPM", "pnpm"), help="the pnpm command")
    m = sub.add_parser("mac", help="gather the Mac app's files of a release, after make desktop-app on its tag")
    m.add_argument("folder", help="the folder for them (emptied first)")
    s = sub.add_parser("stable", help="copy each app in a folder to a name without the version, and write the lists of checksums")
    s.add_argument("folder", help="the folder with Semper-<version>-* apps")
    s.add_argument("--version", help="the version in their names (default: from git)")
    h = sub.add_parser("homebrew", help="write the Homebrew formula and cask from a release's checksums")
    h.add_argument("folder", help="the folder with the release's *_checksums.txt files")
    h.add_argument("--version", help="the release (default: from git)")
    h.add_argument("--out", required=True, help="the tap: Formula/ and Casks/ are written there")
    args = p.parse_args(argv)
    try:
        if args.cmd == "stable":
            version = args.version or version_from_git().text
            for name in check_updates(Path(args.folder), version):
                print(f"{name}: right")
            for path in stable(Path(args.folder), version):
                print(path)
            return 0
        if args.cmd == "homebrew":
            made = homebrew(Path(args.folder), args.version or version_from_git().text, Path(args.out))
            for path in made:
                print(path)
            if len(made) == 1:
                print("No Mac app in this release, so no cask.")
            return 0
        v = version_from_git()
        if args.cmd == "version":
            print(v.text)
            return 0
        if args.cmd == "mac":
            for path in mac_files(ROOT / "apps" / "desktop" / "out", Path(args.folder), v):
                print(path)
            return 0
        if args.cmd == "daemon":
            goos, _, goarch = args.target.partition("/")
            if (goos, goarch) not in TARGETS:
                raise ReleaseError(f"Unknown target {args.target!r}: use one of {', '.join(o + '/' + a for o, a in TARGETS)}.")
            check_notices(args.go)
            print(build_daemon(v, goos, goarch, Path(args.out), args.go))
            return 0
        if args.cmd == "desktop":
            for line in desktop(args.targets, v, args.go, args.pnpm):
                print(line)
            return 0
        if args.require_tag:
            require_tag(v)
        for line in build(Path(args.dist), v, args.go):
            print(line)
        if not v.tagged:
            print(f"Not a release: {v.text} is not a clean tagged commit. Fine for a trial; tag it to publish.")
        return 0
    except ReleaseError as e:
        print(e, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
