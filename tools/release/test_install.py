"""Tests for internal/install/install.sh, the one-command install (DECISIONS 375).

The script runs for real, in every shell this computer has, against a stand-in
for GitHub's releases on 127.0.0.1: a folder made with release.py's own archive
and checksum code, with GitHub's redirects. HOME is a temporary folder. What runs is
a copy of the script (swapped, below) with /Applications, /usr/local and
Homebrew's folders swapped for temporary ones, so no test can reach the real
ones: run nothing else by hand on a computer with a Semper on it. When the tests
end, they fail if this computer's own Semper changed meanwhile. `uname` is a
stand-in, so the Mac and the Linux half run on both systems. The Mac's own tools
are stand-ins too, but for one test that asks the real ones.

Standard library only: make check runs them.
"""

import atexit
import functools
import http.server
import os
import plistlib
import re
import select
import shutil
import signal
import stat
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import release  # noqa: E402

SCRIPT = HERE.parents[1] / "internal" / "install" / "install.sh"
ADDRESS = "https://github.com/dalton-hq/semper/releases"
TEAM = "V3S45TDLAN"
SHELLS = [s for s in ("sh", "dash", "bash", "zsh") if shutil.which(s)]
FEW = [s for s in SHELLS if s in ("dash", "zsh")] or ["sh"]  # the two that differ most
# What the script may use besides a downloader. Anything else is a new need.
TOOLS = ["awk", "cat", "chmod", "cp", "cut", "dirname", "grep", "head", "id", "ln", "ls", "mkdir", "mktemp", "mv", "readlink",
         "rm", "sed", "sleep", "tail", "tar", "gzip"]


# The computer's own folders the script knows. $HOME/Applications is not one: HOME is swapped.
OWN_FOLDERS = ("/Applications", "/usr/local", "/opt/homebrew", "/home/linuxbrew")


def own_paths(text: str) -> list[str]:
    """The computer's own folders that text still names outside its comments."""
    code = "\n".join(line for line in text.splitlines() if not line.lstrip().startswith("#"))
    return [f for f in OWN_FOLDERS if re.search(rf"(?<![\w$}}/~.-]){re.escape(f)}(?!\w)", code)]


def swapped(text: str, system: Path, releases: str) -> str:
    """The script with the computer's own folders swapped for ones in system, and GitHub for releases.

    The only form in which the script may run on a computer with a Semper on it.
    """
    for real in OWN_FOLDERS:
        if real not in own_paths(text):
            raise ValueError(f"the script no longer names {real}: update OWN_FOLDERS")
        text = re.sub(rf"(?<![\w$}}/~.-]){re.escape(real)}(?!\w)", lambda _, to=f"{system}{real}": to, text)
    text = text.replace(f"${{SEMPER_RELEASES:-{ADDRESS}}}", f"${{SEMPER_RELEASES:-{releases}}}")
    if own_paths(text) or releases not in text:
        raise ValueError("the script still names a folder of this computer")
    return text


def own_semper() -> dict:
    """This computer's own Semper, by its times and version. Looks, and runs nothing."""
    found = {}
    for apps in (Path("/Applications"), Path.home() / "Applications"):
        plist = apps / "Semper.app/Contents/Info.plist"
        if plist.exists():
            times = [p.stat().st_mtime_ns for p in (plist.parents[1], plist.parent, plist)]
            found[str(apps)] = (times, plistlib.loads(plist.read_bytes()).get("CFBundleShortVersionString"))
    for folder in (Path("/usr/local/bin"), Path.home() / ".local/bin", Path.home() / "bin"):
        if (folder / "semper").is_symlink() or (folder / "semper").exists():
            found[str(folder)] = (folder / "semper").lstat().st_mtime_ns
    return found


def fake_semper(version: str) -> str:
    """A `semper` that says its version, as internal/cli/version.go does, and where it was asked from."""
    return f"""#!/bin/sh
[ "$1" = version ] || exit 2
[ "$HOME" != "$REAL_HOME" ] || echo "asked in the person's home" >> "$REAL_HOME/asked-at-home"
echo "semper {version} (abc1234, release build)"
"""


class Releases:
    """A folder that reads like github.com/dalton-hq/semper/releases, served on 127.0.0.1."""

    def __init__(self, root: Path):
        self.root = root
        self.latest = None
        self.asked: list[str] = []
        self.cut: set[str] = set()  # files sent only half
        outer = self

        class Handler(http.server.SimpleHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                outer.asked.append(self.path)
                m = re.fullmatch(r"/releases/latest/download/(.+)", self.path)
                if m and outer.latest:  # GitHub answers with a redirect to the newest release's file
                    self.send_response(302)
                    self.send_header("Location", f"/releases/download/v{outer.latest}/{m[1]}")
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                name = self.path.rsplit("/", 1)[-1]
                if name in outer.cut:
                    data = (outer.root / self.path.lstrip("/")).read_bytes()
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    self.wfile.write(data[: len(data) // 2])
                    self.close_connection = True
                    return
                super().do_GET()

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(Handler, directory=str(root)))
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}/releases"
        threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def folder(self, version: str) -> Path:
        return self.root / "releases" / "download" / f"v{version}"

    def add(self, version: str, mac: bool = True, team: str = TEAM, gatekeeper: str = "accepted", says: str | None = None) -> Path:
        """A release with every CLI archive, and a Mac app, as the release workflow makes one."""
        out = self.folder(version)
        out.mkdir(parents=True)
        work = self.root / "work" / version
        work.mkdir(parents=True)
        binary = work / "semper"
        binary.write_text(fake_semper(says or version))
        archives = []
        for goos, goarch in release.TARGETS:
            name = f"semper_{version}_{goos}_{goarch}"
            files = release.archive_files(binary)
            archives.append(release.write_archive(out / release.archive_name(version, goos, goarch), name, files, 1763200000))
        release.write_checksums(out / release.checksums_name(version), archives)
        if mac:
            # The stand-in hdiutil unpacks this: a tar, not a real disk image.
            app = work / "Semper.app" / "Contents"
            (app / "MacOS").mkdir(parents=True)
            (app / "Resources" / "bin").mkdir(parents=True)
            (app / "MacOS" / "Semper").write_text("#!/bin/sh\n")
            (app / "Resources" / "bin" / "semper").write_text(fake_semper(says or version))
            for f in (app / "MacOS" / "Semper", app / "Resources" / "bin" / "semper"):
                f.chmod(0o755)
            (app / "team").write_text(team)
            (app / "gatekeeper").write_text(gatekeeper)
            with tarfile.open(out / f"Semper-{version}-mac-arm64.dmg", "w") as t:
                t.add(work / "Semper.app", "Semper.app")
        release.stable(out, version)
        self.latest = version
        return out


# Stand-ins for the system's tools. $STATE is a folder the test reads and writes.
STANDINS = {
    "uname": 'case "$1" in -m) echo "$FAKE_ARCH" ;; *) echo "$FAKE_OS" ;; esac\n',
    "sudo": 'echo "$*" >> "$STATE/sudo"\nexit 1\n',
    # The processes the test wants there, "<pid> <program>" a line, while they run.
    "ps": """case "$*" in
  *pid=*) [ -f "$STATE/apps" ] || exit 0
    while read -r pid path; do if kill -0 "$pid" 2> /dev/null; then echo "$pid $path"; fi; done < "$STATE/apps" ;;
  *) [ ! -f "$STATE/serving" ] || cat "$STATE/serving" ;;
esac
""",
    # Real time passes only where a test waits for a process to end.
    "sleep": 'exec "$REAL_SLEEP" 0.02\n',
    # Whose home this is: the test's, unless it says otherwise.
    "dscl": 'echo "NFSHomeDirectory: ${ACCOUNT_HOME:-$HOME}"\n',
    "id": 'case "$1" in -u) echo "${FAKE_UID:-$(/usr/bin/id -u)}" ;; *) exec /usr/bin/id "$@" ;; esac\n',
    "sw_vers": 'echo "${FAKE_MACOS:-15.2}"\n',
    "sysctl": 'echo "${FAKE_ARM64:-0}"\n',
    # Its disk is /dev/disk99. With $STATE/busy, the first detach takes the volume away and keeps the disk, as macOS does when something reads it.
    "hdiutil": """echo "$*" >> "$STATE/hdiutil"
verb=$1; shift
case $verb in
  attach) while [ $# -gt 0 ]; do case $1 in -mountpoint) at=$2; shift ;; -*) ;; *) dmg=$1 ;; esac; shift; done
    mkdir -p "$at" && tar -xf "$dmg" -C "$at" || exit 1
    echo "$dmg" > "$STATE/attached"; echo "$at" > "$STATE/volume"
    printf '/dev/disk99          \\tGUID_partition_scheme          \\t\\n/dev/disk99s1        \\tApple_HFS                      \\t%s\\n' "$at" ;;
  detach) at=$(cat "$STATE/volume")
    case $1 in /dev/disk99) ;; *) [ "$1" = "$at" ] && [ -d "$at" ] || exit 1 ;; esac
    rm -rf "$at"
    if [ -e "$STATE/busy" ]; then rm "$STATE/busy"; exit 16; fi
    rm "$STATE/attached" ;;
  info) if [ -e "$STATE/attached" ]; then echo "image-path      : $(cat "$STATE/attached")"; fi ;;
esac
""",
    # The rule names the team, and the app says who signed it.
    "codesign": """echo "$*" >> "$STATE/codesign"
for a; do case $a in -R==*) echo "error: invalid or corrupted code requirement(s)" >&2; exit 1 ;; esac; app=$a; done
team=$(cat "$app/Contents/team") || exit 1
case "$*" in *"subject.OU] = \\"$team\\""*) exit 0 ;; esac
echo "$app: failed to satisfy specified code requirement(s)" >&2
exit 3
""",
    "spctl": """echo "$*" >> "$STATE/spctl"
for a; do app=$a; done
[ "$(cat "$app/Contents/gatekeeper")" = accepted ] || { echo "$app: rejected" >&2; exit 3; }
""",
    "ditto": 'cp -R "$1" "$2"\n',
    "open": 'echo "$*" >> "$STATE/open"\n',
}


def write_program(path: Path, body: str) -> None:
    path.write_text("#!/bin/sh\n" + body)
    path.chmod(0o755)


@functools.cache
def shared_standins() -> Path:
    """One set for every test: macOS looks at each new program once, which takes a while."""
    folder = Path(tempfile.mkdtemp(prefix="smp-standins-")).resolve()
    atexit.register(shutil.rmtree, folder, ignore_errors=True)
    for name, body in STANDINS.items():
        write_program(folder / name, body)
    return folder


class OwnSemperTest(unittest.TestCase):
    """Runs after all the others: this computer's own Semper is as it was."""

    before: dict = {}

    def runTest(self):
        self.assertEqual(own_semper(), self.before, "This computer's own Semper changed while these tests ran. "
                         "If nobody installed one just now, a test reached it: stop, and find out which.")


class SideBySide(unittest.TestSuite):
    """Runs its tests at the same time. Each has its own folders and server, and mostly waits for a shell."""

    def run(self, result, debug=False):
        shared_standins()
        OwnSemperTest.before = own_semper()
        with ThreadPoolExecutor(max_workers=8) as pool:
            done = list(pool.map(lambda test: test(unittest.TestResult()), self))
        for own in [*done, OwnSemperTest()(unittest.TestResult())]:
            result.testsRun += 1
            result.failures += own.failures
            result.errors += own.errors
            result.skipped += own.skipped
        return result


def load_tests(loader, tests, pattern):
    def each(suite):
        for t in suite:
            yield from each(t) if isinstance(t, unittest.TestSuite) else [t]

    return SideBySide(each(tests))


class InstallTest(unittest.TestCase):
    os_name, arch = "Linux", "x86_64"

    def setUp(self):
        self.text = SCRIPT.read_text(encoding="utf-8")
        self.tmp = Path(tempfile.mkdtemp(prefix="smp-install-")).resolve()
        self.addCleanup(self.clean)
        self.home = self.tmp / "home"
        self.home.mkdir()
        self.state = self.tmp / "state"
        self.state.mkdir()
        self.scratch = self.tmp / "tmp"
        self.scratch.mkdir()
        self.system = self.tmp / "system"  # stands in for the computer's own folders
        self.shared = shared_standins()
        self.standins = self.tmp / "standins"  # this test's own, before the shared ones
        self.standins.mkdir()
        self.releases = Releases(self.tmp / "served")
        self.addCleanup(self.releases.close)
        self.path = [str(self.standins), str(self.shared), "/usr/bin", "/bin"]
        if shutil.which("curl") and not Path("/usr/bin/curl").exists():
            self.path.append(str(Path(shutil.which("curl")).parent))

    def clean(self):
        for f in self.tmp.rglob("*"):
            if f.is_dir() and not f.is_symlink():
                f.chmod(0o755)
        shutil.rmtree(self.tmp, ignore_errors=True)

    def standin(self, name: str, body: str):
        write_program(self.standins / name, body)

    def script(self) -> str:
        """The script as the tests run it."""
        return swapped(self.text, self.system, self.releases.url)

    def run_script(self, *args, shell="sh", script=None, env=None, path=None) -> subprocess.CompletedProcess:
        """As `curl ... | sh -s -- args` runs it: the script on standard input."""
        text = script or self.script()
        self.assertEqual(own_paths(text) + own_paths("\n".join(args)), [], "this would reach the computer's own folders")
        e = {
            "HOME": str(self.home), "REAL_HOME": str(self.home), "TMPDIR": str(self.scratch), "STATE": str(self.state),
            "PATH": os.pathsep.join(path or self.path), "SHELL": "/bin/zsh",
            "FAKE_OS": self.os_name, "FAKE_ARCH": self.arch, "REAL_SLEEP": shutil.which("sleep"), "LC_ALL": "C",
        }
        e.update(env or {})
        # A session of its own: no terminal, so the script cannot ask whoever runs the tests.
        done = subprocess.run([shutil.which(shell) or shell, "-s", "--", *args], input=text,
                              env=e, cwd=self.tmp, capture_output=True, text=True, timeout=60, start_new_session=True)
        self.assertFalse((self.state / "sudo").exists(), "it asked for sudo")
        self.assertFalse((self.home / "asked-at-home").exists(), "it ran semper with the person's home")
        self.assertEqual(list(self.scratch.iterdir()), [], "it left something in the temporary folder")
        return done

    def ok(self, *args, **kw) -> str:
        r = self.run_script(*args, **kw)
        self.assertEqual((r.returncode, r.stderr), (0, ""), r.stdout)
        return r.stdout

    def refused(self, *args, says: str, **kw) -> str:
        r = self.run_script(*args, **kw)
        self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
        self.assertIn(says, r.stderr)
        self.assertEqual(len(r.stderr.strip().splitlines()), 1, f"one line, not {r.stderr!r}")
        return r.stderr

    def removed(self, *args, **kw) -> str:
        return self.ok("--uninstall", "--yes", *args, **kw)

    def version_at(self, path: Path) -> str:
        out = subprocess.run([str(path), "version"], capture_output=True, text=True, env={"HOME": "/x", "REAL_HOME": str(self.tmp)})
        return out.stdout.split()[1]

    def tree(self, folder: Path) -> list[str]:
        return sorted(str(p.relative_to(folder)) for p in folder.rglob("*"))

    @property
    def command(self) -> Path:
        return self.home / ".local" / "bin" / "semper"

    @property
    def runs(self) -> Path:
        """The program that runs: what ~/.semper/bin/semper leads to."""
        return self.command


class CommandTest(InstallTest):
    """The semper command, on Linux."""

    def test_a_fresh_install_in_every_shell(self):
        self.releases.add("0.1.0")
        for shell in SHELLS:
            with self.subTest(shell=shell):
                out = self.ok(shell=shell)
                self.assertEqual(self.version_at(self.command), "0.1.0")
                self.assertEqual(stat.S_IMODE(self.command.stat().st_mode), 0o755)
                # Only the program: no ~/.semper, which Semper itself makes, and no shell profile.
                self.assertEqual(self.tree(self.home), [".local", ".local/bin", ".local/bin/semper"])
                self.assertIn("Semper 0.1.0", out)
                shutil.rmtree(self.home / ".local")

    def test_it_ends_with_two_lines_that_work_as_they_are(self):
        self.releases.add("0.1.0")
        lines = self.ok().rstrip().splitlines()
        self.assertEqual(lines[-2], "Next, start Semper:         ~/.local/bin/semper serve")
        self.assertEqual(lines[-1], "Then, in another terminal:  ~/.local/bin/semper open")

    def test_it_prints_the_path_line_and_edits_nothing(self):
        self.releases.add("0.1.0")
        for shell, line in (("/bin/zsh", "~/.zshrc"), ("/bin/bash", "~/.bashrc"), ("/usr/bin/fish", "fish_add_path"), ("/bin/other", "~/.profile")):
            with self.subTest(shell=shell):
                out = self.ok(env={"SHELL": shell})
                self.assertIn(line, out)
                self.assertIn(".local/bin", out)
                self.assertEqual([p.name for p in self.home.iterdir()], [".local"])
                shutil.rmtree(self.home / ".local")

    def test_on_the_path_the_command_is_just_semper(self):
        self.releases.add("0.1.0")
        out = self.ok(path=[*self.path, str(self.home / ".local/bin")])
        self.assertNotIn("PATH", out)
        self.assertTrue(out.rstrip().endswith("semper open"))
        self.assertIn("Next, start Semper:         semper serve", out)

    def test_it_uses_a_folder_already_on_the_path(self):
        self.releases.add("0.1.0")
        self.ok(path=[*self.path, str(self.home / "bin")])
        self.assertEqual(self.version_at(self.home / "bin/semper"), "0.1.0")
        shutil.rmtree(self.home / "bin")
        usr_local = self.system / "usr/local/bin"
        usr_local.mkdir(parents=True)
        self.ok(path=[*self.path, str(usr_local)])
        self.assertEqual(self.version_at(usr_local / "semper"), "0.1.0")

    def test_homebrews_own_bin_is_not_ours_to_use(self):
        self.releases.add("0.1.0")
        usr_local = self.system / "usr/local/bin"
        usr_local.mkdir(parents=True)
        (usr_local / "brew").write_text("")
        self.ok(path=[*self.path, str(usr_local)])
        self.assertEqual(self.tree(usr_local), ["brew"])
        self.assertTrue(self.command.exists())

    def test_again_downloads_nothing_more(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.asked.clear()
        out = self.ok()
        self.assertIn("already", out)
        self.assertEqual([p for p in self.releases.asked if p.endswith(".tar.gz")], [])

    def test_an_older_one_then_the_newest(self):
        self.releases.add("0.1.0")
        self.releases.add("0.1.1")
        self.ok("--version", "0.1.0")
        self.assertEqual(self.version_at(self.command), "0.1.0")
        out = self.ok()
        self.assertEqual(self.version_at(self.command), "0.1.1")
        self.assertIn("It was 0.1.0", out)
        self.assertEqual(self.tree(self.home / ".local/bin"), ["semper"])

    def test_it_goes_back_only_when_asked(self):
        self.releases.add("0.1.0")
        self.releases.add("0.10.0")
        self.ok()
        self.releases.latest = "0.1.0"
        self.assertIn("newer", self.ok())
        self.assertEqual(self.version_at(self.command), "0.10.0")
        out = self.ok("--version=v0.1.0")
        self.assertEqual(self.version_at(self.command), "0.1.0")
        self.assertIn("may not open", out)

    def test_a_release_is_newer_than_its_release_candidate(self):
        self.releases.add("0.2.0-rc.1")
        self.ok()
        self.releases.add("0.2.0")
        self.ok()
        self.assertEqual(self.version_at(self.command), "0.2.0")

    def test_a_running_semper_serve_is_told_to_start_again(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        (self.state / "serving").write_text(f"/bin/zsh\n{self.command} serve --port 7741\n")
        out = self.ok()
        self.assertIn("still runs 0.1.0", out)
        self.assertTrue(out.rstrip().splitlines()[-1].endswith("semper serve"))

    def test_another_semper_that_runs_is_not_this_one(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        other = self.tmp / "other"
        other.mkdir()
        (self.state / "serving").write_text(
            f"{self.system}/Applications/Semper.app/Contents/Resources/bin/semper serve\n{other}/semper serve --port 7741\n/gone/semper serve\ngrep semper serve\n")
        out = self.ok(shell=FEW[-1])
        self.assertNotIn("still runs", out)
        self.assertIn("Next, start Semper:", out)

    def test_a_semper_that_runs_is_known_by_name_and_through_a_link(self):
        (self.tmp / "linked").symlink_to(self.home)
        for n, line in enumerate(("semper serve", "semper serve --port 7741", f"{self.tmp}/linked/.local/bin/semper serve --port 7741",
                                  f"{{semper}} {self.command} serve")):
            with self.subTest(line=line):
                self.releases.add(f"0.{n + 1}.0")
                self.ok()
                self.releases.add(f"0.{n + 1}.1")
                (self.state / "serving").write_text(line + "\n")
                self.assertIn(f"A semper serve still runs 0.{n + 1}.0.", self.ok(shell=FEW[n % len(FEW)]))

    def test_a_wrong_checksum_is_never_unpacked(self):
        self.releases.add("0.1.0")
        self.ok()
        out = self.releases.add("0.1.1")
        with open(out / "semper_0.1.1_linux_amd64.tar.gz", "ab") as f:
            f.write(b"x")
        self.standin("tar", 'echo "$*" >> "$STATE/tar"\nexec /usr/bin/tar "$@"\n')
        for shell in FEW:
            with self.subTest(shell=shell):
                self.refused(shell=shell, says="SHA-256")
                self.assertFalse((self.state / "tar").exists(), "it unpacked a file it had refused")
                self.assertEqual(self.version_at(self.command), "0.1.0")

    def test_a_list_that_does_not_name_the_file(self):
        sums = self.releases.add("0.1.0") / "semper_0.1.0_checksums.txt"
        sums.write_text("".join(line for line in sums.read_text().splitlines(keepends=True) if "linux_amd64" not in line))
        self.refused("--version", "0.1.0", says="do not name semper_0.1.0_linux_amd64.tar.gz")
        self.assertEqual(self.tree(self.home), [])

    def test_a_file_missing_from_the_release(self):
        out = self.releases.add("0.1.0")
        (out / "semper_0.1.0_linux_amd64.tar.gz").unlink()
        self.refused(says="has no semper_0.1.0_linux_amd64.tar.gz")
        self.assertEqual(self.tree(self.home), [])

    def test_before_the_first_release(self):
        self.refused(says="no release")
        self.assertEqual(self.tree(self.home), [])

    def test_a_version_that_is_not_there(self):
        self.releases.add("0.1.0")
        self.refused("--version", "0.9.9", says="no Semper 0.9.9")
        for bad in ("latest", "../../evil", "0.1", "0.1.0;id", "0.1.0/x"):
            self.refused("--version", bad, says="is not a version")
        self.assertEqual(self.tree(self.home), [])

    def test_no_network(self):
        self.refused(says="Could not get", script=swapped(self.text, self.system, "http://127.0.0.1:1/releases"))
        self.assertEqual(self.tree(self.home), [])

    def test_a_download_that_was_cut_off(self):
        self.releases.add("0.1.0")
        self.releases.cut.add("semper_0.1.0_linux_amd64.tar.gz")
        r = self.run_script()
        self.assertEqual(r.returncode, 1)
        self.assertEqual(self.tree(self.home), [])

    def test_a_folder_it_cannot_write_to(self):
        if os.geteuid() == 0:
            self.skipTest("root writes everywhere")
        self.releases.add("0.1.0")
        shut = self.tmp / "shut"
        shut.mkdir()
        shut.chmod(0o555)
        for where in (shut, shut / "deeper" / "bin"):
            self.refused("--bin-dir", str(where), says="--bin-dir")
        # It looks before it downloads.
        self.assertEqual([p for p in self.releases.asked if p.endswith(".tar.gz")], [])

    def test_folders_with_a_space(self):
        self.releases.add("0.1.0")
        self.releases.add("0.1.1")
        spaced = self.tmp / "my home"
        spaced.mkdir()
        for shell in FEW:
            with self.subTest(shell=shell):
                where = {"HOME": str(spaced), "REAL_HOME": str(spaced), "TMPDIR": str(self.scratch)}
                out = self.ok("--version", "0.1.0", shell=shell, env=where)
                self.assertIn(f'"{spaced}/.local/bin/semper" serve', out)
                self.ok(shell=shell, env=where)
                self.assertEqual(self.version_at(spaced / ".local/bin/semper"), "0.1.1")
                self.ok("--bin-dir", "a b/c  d", shell=shell, env=where)
                self.assertEqual(self.version_at(self.tmp / "a b" / "c  d" / "semper"), "0.1.1")
                self.assertIn("removed", self.removed("--bin-dir", "a b/c  d", shell=shell, env=where).lower())
                self.removed(shell=shell, env=where)
                self.assertFalse((spaced / ".local/bin/semper").exists())

    def test_another_program_called_semper_is_left_alone(self):
        self.releases.add("0.1.0")
        self.command.parent.mkdir(parents=True)
        self.command.write_text("#!/bin/sh\necho hello\n")
        self.command.chmod(0o755)
        self.refused(says="is not Semper")
        self.assertIn("hello", self.command.read_text())
        self.assertIn("no Semper here", self.removed())
        self.assertIn("hello", self.command.read_text())

    def test_another_semper_first_on_the_path(self):
        self.releases.add("0.1.0")
        other = self.tmp / "other"
        other.mkdir()
        (other / "semper").write_text(fake_semper("0.0.1"))
        (other / "semper").chmod(0o755)
        out = self.ok(path=[*self.path, str(other), str(self.home / ".local/bin")])
        self.assertIn(f"{other}/semper", out)
        self.assertIn("comes first", out)

    def test_a_program_this_computer_cannot_run(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1", says="nonsense")
        self.refused(says="does not run on this computer")
        self.assertEqual(self.version_at(self.command), "0.1.0")
        self.assertEqual(self.tree(self.home / ".local/bin"), ["semper"])

    def test_computers_without_a_build(self):
        self.refused(says="no build for armv7l", env={"FAKE_ARCH": "armv7l"})
        self.refused(says="not on FreeBSD", env={"FAKE_OS": "FreeBSD"})
        self.refused(says="https://github.com/dalton-hq/semper/releases/latest", env={"FAKE_OS": "MINGW64_NT-10.0"})
        self.assertEqual(self.releases.asked, [])

    def test_the_right_archive_for_each_cpu(self):
        self.releases.add("0.1.0")
        for machine, arch in (("x86_64", "amd64"), ("amd64", "amd64"), ("aarch64", "arm64"), ("arm64", "arm64")):
            self.releases.asked.clear()
            self.ok(env={"FAKE_ARCH": machine})
            self.assertIn(f"/releases/download/v0.1.0/semper_0.1.0_linux_{arch}.tar.gz", self.releases.asked)
            shutil.rmtree(self.home / ".local")

    def test_homebrews_semper_is_homebrews_to_update(self):
        self.releases.add("0.1.0")
        (self.system / "home/linuxbrew/.linuxbrew/Cellar/semper").mkdir(parents=True)
        self.refused(says="brew upgrade semper")
        self.refused("--uninstall", says="brew uninstall semper")

    def test_options(self):
        self.refused("--fast", says="--fast")
        self.refused("--version", says="--version needs")
        out = self.ok("--help")
        for option in ("--cli", "--version", "--bin-dir", "--app-dir", "--uninstall", "--yes"):
            self.assertIn(option, out)
        self.assertEqual(self.releases.asked, [])

    def test_uninstall_leaves_the_data_and_says_where_it_is(self):
        self.releases.add("0.1.0")
        for shell in FEW:
            with self.subTest(shell=shell):
                self.ok(shell=shell)
                data = self.home / ".semper"
                data.mkdir(exist_ok=True)
                (data / "semper.db").write_text("history")
                out = self.removed(shell=shell)
                self.assertFalse(self.command.exists())
                self.assertEqual((data / "semper.db").read_text(), "history")
                self.assertIn("rm -rf ~/.semper", out)
                self.assertIn("still", out)
        self.assertIn("no Semper here", self.ok("--uninstall"))  # with nothing to ask about

    def at_a_terminal(self, answer: str, *args, shell="sh", env=None) -> tuple[int, str]:
        """Runs the script with a terminal of its own, types answer, and returns what is on it."""
        ours, theirs = os.openpty()
        self.addCleanup(os.close, ours)
        text = self.tmp / "script"
        text.write_text(self.script())
        # sh -s reads the script from standard input, so the question can only go to the terminal.
        begin = ("import fcntl, os, sys, termios; fcntl.ioctl(int(sys.argv[1]), termios.TIOCSCTTY, 0); "
                 "os.execvp(sys.argv[2], sys.argv[2:])")
        e = {"HOME": str(self.home), "REAL_HOME": str(self.home), "TMPDIR": str(self.scratch), "STATE": str(self.state),
             "PATH": os.pathsep.join(self.path), "FAKE_OS": self.os_name, "FAKE_ARCH": self.arch,
             "REAL_SLEEP": shutil.which("sleep"), **(env or {})}
        os.write(ours, answer.encode())
        with open(text) as script:
            p = subprocess.Popen([sys.executable, "-c", begin, str(theirs), shutil.which(shell), "-s", "--", *args], stdin=script,
                                 stdout=theirs, stderr=theirs, env=e, cwd=self.tmp, pass_fds=[theirs], start_new_session=True)
        os.close(theirs)
        # macOS lets a program end only once its terminal's text was read.
        shown, end = b"", time.monotonic() + 60
        while time.monotonic() < end:
            ready, _, _ = select.select([ours], [], [], 0.05)
            try:
                chunk = os.read(ours, 65536) if ready else b""
            except OSError:  # Linux, once nobody has the terminal any more
                chunk = b""
            shown += chunk
            if not chunk and p.poll() is not None:
                break
        else:
            p.kill()
        code = p.wait()
        return code, shown.decode()

    def test_uninstall_says_what_goes_and_asks(self):
        self.releases.add("0.1.0")
        for shell in FEW:
            with self.subTest(shell=shell):
                self.ok(shell=shell)
                for answer in ("n\n", "\n", "maybe\n"):
                    code, shown = self.at_a_terminal(answer, "--uninstall", shell=shell)
                    self.assertEqual(code, 1, shown)
                    self.assertIn(str(self.command), shown)
                    self.assertIn("Remove it? [y/N]", shown)
                    self.assertIn("Nothing was removed.", shown)
                    self.assertEqual(self.version_at(self.command), "0.1.0")
                code, shown = self.at_a_terminal("y\n", "--uninstall", shell=shell)
                self.assertEqual(code, 0, shown)
                self.assertFalse(self.command.exists())

    def test_uninstall_says_before_it_asks_what_stops_working(self):
        # A cron job with `semper bot run` starts the person's own script: with
        # the command gone, the script does not run any more.
        self.releases.add("0.1.0")
        link = self.home / ".semper" / "bin" / "semper"
        link.parent.mkdir(parents=True)
        for shell in FEW:
            with self.subTest(shell=shell):
                self.ok(shell=shell)
                link.unlink(missing_ok=True)
                link.symlink_to(self.runs)
                _, shown = self.at_a_terminal("n\n", "--uninstall", shell=shell)
                before, _, _ = shown.partition("Remove it? [y/N]")
                self.assertIn("semper bot run", before)
                self.assertIn("~/.semper/bin/semper connect --remove", before)
                # Another Semper that stays: nothing stops.
                link.unlink()
                link.symlink_to("/opt/other/bin/semper")
                _, shown = self.at_a_terminal("n\n", "--uninstall", shell=shell)
                self.assertNotIn("semper bot run", shown)
                self.assertIn("Your data stays.", shown)

    def test_uninstall_without_a_terminal_needs_a_yes(self):
        self.releases.add("0.1.0")
        self.ok()
        self.refused("--uninstall", says="Add --yes")
        self.assertEqual(self.version_at(self.command), "0.1.0")

    def test_a_semper_built_from_source_is_not_ours(self):
        self.releases.add("0.1.0")
        self.command.parent.mkdir(parents=True)
        for version in ("0.0.0-197-g74c92ce", "0.1.0-3-gabc1234-dirty", "dev"):
            with self.subTest(version=version):
                self.command.write_text(fake_semper(version))
                self.command.chmod(0o755)
                self.refused(says="built from source")
                self.refused("--uninstall", "--yes", says="built from source")
                self.assertEqual(self.version_at(self.command), version)

    def test_another_accounts_semper_is_not_ours(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        self.refused(says="belongs to another account", env={"FAKE_UID": "12345"})
        self.refused("--uninstall", "--yes", says="belongs to another account", env={"FAKE_UID": "12345"})
        self.assertEqual(self.version_at(self.command), "0.1.0")

    def test_a_link_out_of_a_named_folder_is_not_followed(self):
        self.releases.add("0.1.0")
        self.ok()
        (self.tmp / "named").mkdir()
        (self.tmp / "named/semper").symlink_to(self.command)
        self.refused("--bin-dir", "named", says="is not Semper")
        self.assertIn("no Semper here", self.removed("--bin-dir", "named"))
        self.assertEqual(self.version_at(self.command), "0.1.0")

    def test_the_test_address_needs_folders(self):
        """Trying a release out never reaches the Semper a person uses (docs/RELEASING.md, step 9)."""
        self.releases.add("0.1.0")
        self.ok()
        there = {"SEMPER_RELEASES": self.releases.url}
        for args in ([], ["--cli"], ["--uninstall", "--yes"]):
            self.refused(*args, says="name the folders", env=there)
        self.assertEqual(self.version_at(self.command), "0.1.0")
        self.ok("--bin-dir", "named", env=there)
        self.assertEqual(self.version_at(self.tmp / "named/semper"), "0.1.0")

    def test_a_script_that_was_cut_off_does_nothing(self):
        self.releases.add("0.1.0")
        text = self.script()
        end = len(text)
        # Without only its last newline (end - 1), it is whole and runs.
        cuts = sorted({*range(0, end - 1, max(1, end // 25)), *range(end - 24, end - 1)})
        for shell in FEW:
            for cut in cuts:
                r = self.run_script("--bin-dir", str(self.home), shell=shell, script=text[:cut] or "\n")
                self.assertEqual(self.tree(self.home), [], f"{shell} ran a script cut at {cut} of {end}: {r.stdout}")
        self.assertEqual(self.releases.asked, [])

    def test_wget_alone_is_enough(self):
        if not shutil.which("wget"):
            self.skipTest("no wget here")
        self.releases.add("0.1.0")
        path = self.only("wget", "sha256sum" if shutil.which("sha256sum") else "shasum", "perl")
        self.ok(path=path)
        self.assertEqual(self.version_at(self.command), "0.1.0")
        self.refused("--version", "0.9.9", says="no Semper 0.9.9", path=path)
        self.refused(says="Could not get", path=path, script=swapped(self.text, self.system, "http://127.0.0.1:1/releases"))

    def test_without_a_downloader_or_a_checksum_tool(self):
        self.releases.add("0.1.0")
        self.refused(says="needs curl or wget", path=self.only("shasum", "sha256sum"))
        self.refused(says="sha256sum", path=self.only("curl"))
        self.assertEqual(self.tree(self.home), [])

    def only(self, *names) -> list[str]:
        """A PATH with the stand-ins, the tools the script always needs, and names."""
        d = Path(tempfile.mkdtemp(dir=self.tmp))
        for name in [*TOOLS, *names]:
            if shutil.which(name):
                (d / name).symlink_to(shutil.which(name))
        # The script adds the system's folders to a short PATH: take that away here.
        self.text = self.text.replace(":/usr/bin:/bin:/usr/sbin:/sbin", "")
        return [str(self.standins), str(self.shared), str(d)]


class MacTest(InstallTest):
    """Semper.app and the command, on a Mac with Apple silicon."""

    os_name, arch = "Darwin", "arm64"

    def setUp(self):
        super().setUp()
        self.apps = self.system / "Applications"
        self.apps.mkdir(parents=True)
        self.app = self.apps / "Semper.app"

    @property
    def runs(self) -> Path:
        return self.app / "Contents/Resources/bin/semper"

    def app_version(self, app=None) -> str:
        return self.version_at((app or self.app) / "Contents/Resources/bin/semper")

    def calls(self, tool: str) -> list[str]:
        f = self.state / tool
        return f.read_text().splitlines() if f.exists() else []

    def running(self, stubborn=False, slow=False) -> subprocess.Popen:
        """A process that stands for the open app. A slow one saves for a moment before it ends."""
        ignore = "import signal; signal.signal(signal.SIGTERM, signal.SIG_IGN); " if stubborn else ""
        if slow:
            ignore = "import os, signal; signal.signal(signal.SIGTERM, lambda *_: (time.sleep(0.6), os._exit(0))); "
        p = subprocess.Popen([sys.executable, "-c", ignore + "import time; print('up', flush=True); time.sleep(60)"], stdout=subprocess.PIPE)
        p.stdout.readline()

        def reap():
            p.kill()
            p.wait()
            p.stdout.close()

        self.addCleanup(reap)
        threading.Thread(target=p.wait, daemon=True).start()  # so it is gone, not a zombie, once it ends
        (self.state / "apps").write_text(f"{p.pid} {self.app}/Contents/MacOS/Semper\n{os.getpid()} /usr/bin/other\n")
        return p

    def test_a_fresh_install_in_every_shell(self):
        self.releases.add("0.1.0")
        for shell in SHELLS:
            with self.subTest(shell=shell):
                out = self.ok(shell=shell)
                self.assertEqual(self.tree(self.apps)[0], "Semper.app")
                self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])
                self.assertEqual(self.app_version(), "0.1.0")
                self.assertEqual(os.readlink(self.command), f"{self.app}/Contents/Resources/bin/semper")
                self.assertEqual(self.version_at(self.command), "0.1.0")
                lines = out.rstrip().splitlines()
                self.assertTrue(lines[-2].startswith("Next, open Semper:"), lines)
                self.assertIn(f"open {self.app}", lines[-2])
                self.assertEqual(lines[-1], "Then, on its first page:    connect your agents")
                shutil.rmtree(self.app)
                self.command.unlink()
        self.assertEqual(self.calls("open"), [])

    def test_the_command_inside_the_app_is_enough(self):
        self.releases.add("0.1.0")
        self.ok()
        self.assertEqual([p for p in self.releases.asked if p.endswith(".tar.gz")], [])

    def test_the_persons_own_applications_folder(self):
        if os.geteuid() == 0:
            self.skipTest("root writes everywhere")
        self.releases.add("0.1.0")
        self.releases.add("0.1.1")
        self.apps.chmod(0o555)
        self.ok("--version", "0.1.0")
        own = self.home / "Applications/Semper.app"
        self.assertEqual(self.app_version(own), "0.1.0")
        # Once it is there it is updated there, even when /Applications opens up.
        self.apps.chmod(0o755)
        self.ok()
        self.assertEqual(self.app_version(own), "0.1.1")
        self.assertFalse(self.app.exists())

    def test_an_app_someone_else_put_there(self):
        if os.geteuid() == 0:
            self.skipTest("root writes everywhere")
        self.releases.add("0.1.0")
        self.app.mkdir()
        self.app.chmod(0o555)
        self.refused(says="--app-dir")
        self.apps.chmod(0o555)
        self.refused(says="--app-dir")
        self.apps.chmod(0o755)

    def test_an_update_replaces_the_app(self):
        self.releases.add("0.1.0")
        self.ok()
        (self.app / "Contents" / "old").write_text("old")
        self.releases.add("0.1.1")
        out = self.ok()
        self.assertEqual(self.app_version(), "0.1.1")
        self.assertFalse((self.app / "Contents" / "old").exists())
        self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])
        self.assertIn("0.1.1", out)

    @unittest.skipUnless(sys.platform == "darwin", "needs a Mac's access lists")
    def test_an_app_macos_guards_is_still_replaced(self):
        """macOS says no to a write inside a notarized app from another program, and still lets its owner move it."""
        self.releases.add("0.1.0")
        self.releases.add("0.1.1")
        for shell in SHELLS:
            with self.subTest(shell=shell):
                self.ok("--version", "0.1.0", shell=shell)
                subprocess.run(["chmod", "+a", "everyone deny add_file", str(self.app)], check=True)
                self.assertFalse(os.access(self.app, os.W_OK))
                self.ok(shell=shell)
                self.assertEqual(self.app_version(), "0.1.1")
                self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])
                shutil.rmtree(self.app)
                self.command.unlink()

    def test_again_downloads_no_app(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.asked.clear()
        self.assertIn("already", self.ok())
        self.assertEqual([p for p in self.releases.asked if p.endswith(".dmg")], [])
        # A broken one is put right.
        (self.app / "Contents" / "team").write_text("BROKEN")
        self.ok()
        self.assertEqual((self.app / "Contents" / "team").read_text(), TEAM)

    def test_a_wrong_checksum_is_never_opened(self):
        self.releases.add("0.1.0")
        self.ok()
        (self.state / "hdiutil").unlink()
        out = self.releases.add("0.1.1")
        with open(out / "Semper-0.1.1-mac-arm64.dmg", "ab") as f:
            f.write(b"x")
        self.refused(says="SHA-256")
        self.assertEqual(self.calls("hdiutil"), [])
        self.assertEqual(self.app_version(), "0.1.0")

    def test_an_app_signed_by_someone_else(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1", team="ABCDE12345")
        self.refused(says="not signed by Dalton AI")
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])

    def test_an_app_gatekeeper_refuses(self):
        self.releases.add("0.1.0", gatekeeper="rejected")
        self.refused(says="macOS does not accept")
        self.assertEqual(self.tree(self.apps), [])
        self.assertFalse(self.command.is_symlink())

    def test_the_checks_come_before_the_app_moves(self):
        self.releases.add("0.1.0")
        self.ok()
        self.assertIn("/.semper-install.", self.calls("codesign")[0])
        self.assertIn("/.semper-install.", self.calls("spctl")[0])
        # And once more in its place, while the old one is still there.
        self.assertTrue(self.calls("codesign")[1].endswith(f" {self.app}"))
        self.assertEqual(len(self.calls("spctl")), 1)
        rule = self.calls("codesign")[0]
        self.assertIn('identifier "ai.daltonhq.semper"', rule)
        self.assertIn("anchor apple generic", rule)
        self.assertIn("--strict", rule)

    def test_the_disk_image_is_let_go(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1", team="ABCDE12345")
        self.refused(says="not signed")
        verbs = [line.split()[0] for line in self.calls("hdiutil")]
        self.assertEqual(verbs, ["attach", "detach"] * 2)
        self.assertFalse((self.state / "attached").exists())

    def test_a_disk_image_macos_holds_on_to_is_let_go_too(self):
        """The volume went and the disk stayed: its folder is no name for it any more."""
        self.releases.add("0.1.0")
        (self.state / "busy").touch()
        self.ok()
        self.assertFalse((self.state / "busy").exists())
        self.assertFalse((self.state / "attached").exists())

    def test_an_open_app_closes_and_opens_again(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        p = self.running()
        out = self.ok()
        self.assertEqual(p.wait(5), -signal.SIGTERM)
        self.assertEqual(self.app_version(), "0.1.1")
        self.assertEqual(self.calls("open"), [str(self.app)])
        self.assertIn("open again", out)

    def test_stopped_while_the_app_closes_it_opens_again(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        p = self.running(slow=True)
        # Stopped at the first wait: the app was told to quit, and is still at it.
        self.standin("sleep", '[ -f "$STATE/waits" ] || kill -TERM $PPID\necho x >> "$STATE/waits"\nexec "$REAL_SLEEP" 0.05\n')
        self.standin("open", f'kill -0 {p.pid} 2> /dev/null && echo "still closing" >> "$STATE/open"\necho "$*" >> "$STATE/open"\n')
        r = self.run_script()
        self.assertEqual(r.returncode, 143, r.stdout + r.stderr)
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual(self.calls("open"), [str(self.app)])

    def test_an_app_that_does_not_close(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        self.running(stubborn=True)
        self.refused(says="did not close")
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual(self.calls("open"), [])  # it is still open
        self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])

    def test_the_old_app_comes_back_when_the_new_one_does_not_fit(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        self.running()
        self.standin("mv", 'case "$1" in */.semper-install.*/new/Semper.app) exit 1 ;; esac\nexec /bin/mv "$@"\n')
        self.refused(says="App Management")
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])
        # It was open, so it is again.
        self.assertEqual(self.calls("open"), [str(self.app)])

    def test_the_old_app_stays_until_the_new_one_is_whole_in_its_place(self):
        self.releases.add("0.1.0")
        self.ok()
        self.releases.add("0.1.1")
        self.running()
        # As if the copy broke on its way: signed in the staging folder, not in /Applications.
        self.standin("codesign", 'for a; do app=$a; done\ncase $app in */.semper-install.*) exit 0 ;; esac\n'
                     'ls -d "${app%/*}"/.semper-install.*/old/Semper.app >> "$STATE/kept"\nexit 3\n')
        self.refused(says="was not whole")
        self.assertEqual(len(self.calls("kept")), 1)
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual([p.name for p in self.apps.iterdir()], ["Semper.app"])
        self.assertEqual(self.calls("open"), [str(self.app)])
        # The same, with no old one: nothing is left.
        shutil.rmtree(self.app)
        self.refused(says="was not whole")
        self.assertEqual(self.tree(self.apps), [])

    def test_with_a_home_that_is_not_this_accounts_all_stays_in_it(self):
        """A test, a container or a script that sets HOME does not reach /Applications either."""
        self.releases.add("0.1.0")
        self.ok()
        p, tree = self.running(), self.tree(self.apps)
        mine = {"HOME": str(self.tmp / "other"), "ACCOUNT_HOME": str(self.home)}
        (self.tmp / "other").mkdir()
        self.releases.add("0.1.1")
        self.ok(env=mine)
        self.assertEqual(self.app_version(self.tmp / "other/Applications/Semper.app"), "0.1.1")
        self.removed(env=mine)
        self.assertFalse((self.tmp / "other/Applications/Semper.app").exists())
        self.assertIn("no Semper here", self.removed(env=mine))
        self.left_alone(p, tree)

    def test_an_app_built_from_source_is_not_ours(self):
        self.releases.add("0.1.0")
        self.ok()
        (self.app / "Contents/Resources/bin/semper").write_text(fake_semper("0.0.0-197-g74c92ce"))
        p = self.running()
        self.refused(says="built from source")
        self.refused("--uninstall", "--yes", says="built from source")
        self.assertIsNone(p.poll())
        self.assertEqual(self.app_version(), "0.0.0-197-g74c92ce")

    def test_an_app_that_does_not_say_what_it_is(self):
        self.releases.add("0.1.0")
        (self.app / "Contents").mkdir(parents=True)
        self.refused(says="does not say which version")
        self.refused("--uninstall", "--yes", says="does not say which version")
        self.assertEqual(self.tree(self.apps), ["Semper.app", "Semper.app/Contents"])

    def test_another_accounts_app_is_not_ours(self):
        self.releases.add("0.1.0")
        self.ok()
        self.command.unlink()
        self.releases.add("0.1.1")
        p = self.running()
        self.refused(says="belongs to another account", env={"FAKE_UID": "12345"})
        self.refused("--uninstall", "--yes", says="belongs to another account", env={"FAKE_UID": "12345"})
        self.assertIsNone(p.poll())
        self.assertEqual(self.app_version(), "0.1.0")

    def test_with_sudo_it_does_nothing(self):
        self.releases.add("0.1.0")
        self.refused(says="without sudo", env={"FAKE_UID": "0"})
        self.assertEqual(self.tree(self.apps), [])

    def test_only_the_command(self):
        self.releases.add("0.1.0")
        out = self.ok("--cli")
        self.assertEqual(self.tree(self.apps), [])
        self.assertFalse(self.command.is_symlink())
        self.assertEqual(self.version_at(self.command), "0.1.0")
        self.assertIn("/releases/download/v0.1.0/semper_0.1.0_darwin_arm64.tar.gz", self.releases.asked)
        self.assertTrue(out.rstrip().endswith("semper open"))
        # Then the app too: the command becomes the app's.
        self.ok()
        self.assertTrue(self.command.is_symlink())

    def test_an_intel_mac_gets_the_command(self):
        self.releases.add("0.1.0")
        out = self.ok(env={"FAKE_ARCH": "x86_64"})
        self.assertIn("Intel", out)
        self.assertEqual(self.tree(self.apps), [])
        self.assertIn("/releases/download/v0.1.0/semper_0.1.0_darwin_amd64.tar.gz", self.releases.asked)

    def test_a_terminal_under_rosetta_gets_the_app(self):
        self.releases.add("0.1.0")
        self.ok(env={"FAKE_ARCH": "x86_64", "FAKE_ARM64": "1"})
        self.assertEqual(self.app_version(), "0.1.0")

    def test_a_macos_too_old_for_semper(self):
        self.refused(says="macOS 13", env={"FAKE_MACOS": "12.7.1"})
        self.assertEqual(self.releases.asked, [])

    def test_a_release_without_a_mac_app(self):
        self.releases.add("0.1.0", mac=False)
        self.refused(says="--cli")
        self.assertEqual(self.tree(self.apps), [])

    def test_homebrews_app_is_homebrews_to_update(self):
        self.releases.add("0.1.0")
        (self.system / "opt/homebrew/Caskroom/semper-app").mkdir(parents=True)
        self.refused(says="brew upgrade --cask semper-app")
        self.refused("--uninstall", says="brew uninstall --cask semper-app")

    def test_a_folder_of_ones_own_with_a_space(self):
        self.releases.add("0.1.0")
        for shell in FEW:
            with self.subTest(shell=shell):
                out = self.ok("--app-dir", "My Apps", shell=shell)
                app = self.tmp / "My Apps" / "Semper.app"
                self.assertEqual(self.app_version(app), "0.1.0")
                self.assertIn(f'open "{app}"', out)
                self.removed("--app-dir", "My Apps", shell=shell)
                self.assertFalse(app.exists())
                self.assertFalse((self.home / ".local").exists())
        self.assertEqual(self.tree(self.apps), [])

    # 2026-12-28: `--uninstall --app-dir <a test folder>`, run by hand, quit the
    # Semper in /Applications and deleted it. A folder that was named is the
    # only one the script looks in.
    def another_semper(self):
        """The person's own app in /Applications, open, with its command, and a second one in a named folder."""
        self.releases.add("0.1.0")
        self.ok()
        p = self.running()
        self.ok("--app-dir", "named/apps", "--bin-dir", "named/bin")
        return p, self.tree(self.apps), self.tmp / "named"

    def left_alone(self, p, tree):
        self.assertIsNone(p.poll(), "it quit an app outside the folder it was given")
        self.assertEqual(self.tree(self.apps), tree)
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual(os.readlink(self.command), f"{self.app}/Contents/Resources/bin/semper")
        self.assertEqual(self.calls("open"), [])

    def test_uninstall_looks_only_in_the_folders_it_was_given(self):
        p, tree, named = self.another_semper()
        out = self.removed("--app-dir", "named/apps", "--bin-dir", "named/bin")
        self.left_alone(p, tree)
        self.assertNotIn(str(self.apps), out)
        self.assertEqual([f for f in self.tree(named) if "emper" in f], [])

    def test_uninstall_with_one_folder_leaves_the_other_kind_alone(self):
        p, tree, named = self.another_semper()
        self.removed("--app-dir", "named/apps")
        self.assertTrue((named / "bin/semper").is_symlink())
        self.left_alone(p, tree)
        self.assertIn("only the link: ", self.removed("--bin-dir", "named/bin"))
        self.assertFalse((named / "bin/semper").is_symlink())
        self.left_alone(p, tree)

    def test_an_update_looks_only_in_the_folders_it_was_given(self):
        p, tree, named = self.another_semper()
        self.releases.add("0.1.1")
        self.ok("--app-dir", "named/apps")
        self.assertEqual(self.app_version(named / "apps/Semper.app"), "0.1.1")
        self.left_alone(p, tree)
        self.ok("--bin-dir", "other/bin")
        self.assertEqual(self.version_at(self.tmp / "other/bin/semper"), "0.1.1")
        self.left_alone(p, tree)

    def test_uninstall_takes_the_app_and_its_command(self):
        self.releases.add("0.1.0")
        self.ok()
        (self.home / ".semper").mkdir()
        p = self.running()
        out = self.removed()
        self.assertIn(f"{self.app} (Semper 0.1.0), to the Trash. It is open, and closes first.", out)
        self.assertIn(f"  {self.command}\n", out)
        self.assertEqual(p.wait(5), -signal.SIGTERM)
        self.assertEqual(self.tree(self.apps), [])
        self.assertFalse(self.command.is_symlink())
        self.assertTrue((self.home / ".semper").is_dir())
        self.assertIn("keychain", out)
        self.assertEqual(self.calls("open"), [])

    def test_uninstall_puts_the_app_in_the_trash(self):
        self.releases.add("0.1.0")
        for n in (1, 2):
            self.ok()
            (self.app / "Contents" / "mine").write_text(f"{n}")
            self.standin("date", f'echo "2026-12-28 10.38.0{n}"\n')
            self.removed()
        trash = self.home / ".Trash"
        self.assertEqual(self.tree(self.apps), [])
        self.assertEqual({p.name: (p / "Contents/mine").read_text() for p in trash.iterdir()},
                         {"Semper 0.1.0 2026-12-28 10.38.01.app": "1", "Semper 0.1.0 2026-12-28 10.38.02.app": "2"})

    def test_an_app_that_cannot_go_to_the_trash_stays(self):
        self.releases.add("0.1.0")
        self.ok()
        self.running()
        self.standin("mv", 'case "$2" in */.Trash/*) exit 1 ;; esac\nexec /bin/mv "$@"\n')
        self.refused("--uninstall", "--yes", says="Drag it there in Finder")
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertTrue(self.command.is_symlink())
        self.assertEqual(self.calls("open"), [str(self.app)])  # it was open, so it is again

    def test_uninstall_with_two_apps_takes_neither(self):
        self.releases.add("0.1.0")
        self.ok()
        shutil.copytree(self.app, self.home / "Applications/Semper.app")
        self.refused("--uninstall", "--yes", says="Name the one you mean")
        self.assertEqual(self.app_version(), "0.1.0")
        self.assertEqual(self.app_version(self.home / "Applications/Semper.app"), "0.1.0")

    @unittest.skipUnless(sys.platform == "darwin" and os.uname().machine == "arm64", "asks macOS itself")
    def test_macos_itself_refuses_an_app_signed_on_this_mac(self):
        """The real hdiutil, codesign, spctl and ditto, on a real disk image with an ad hoc signature."""
        for name in ("hdiutil", "codesign", "spctl", "ditto", "sw_vers", "sysctl", "uname"):
            (self.standins / name).symlink_to(shutil.which(name, path="/usr/bin:/bin:/usr/sbin:/sbin"))
        out = self.releases.add("0.1.0")
        app = self.releases.root / "work/0.1.0/Semper.app"
        (app / "Contents/Info.plist").write_text(
            '<?xml version="1.0" encoding="UTF-8"?>\n<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>ai.daltonhq.semper</string>'
            "<key>CFBundleExecutable</key><string>Semper</string><key>CFBundlePackageType</key><string>APPL</string></dict></plist>\n")
        for extra in ("team", "gatekeeper"):
            (app / "Contents" / extra).unlink()
        subprocess.run(["codesign", "--force", "--deep", "--sign", "-", str(app)], check=True, capture_output=True)
        dmg = out / "Semper-0.1.0-mac-arm64.dmg"
        dmg.unlink()
        subprocess.run(["hdiutil", "create", "-quiet", "-volname", "Semper", "-srcfolder", str(app), "-format", "UDZO", str(dmg)], check=True)
        release.stable(out, "0.1.0")
        self.refused(says="not signed by Dalton AI")
        self.assertEqual(self.tree(self.apps), [])
        self.assertNotIn(str(self.tmp), subprocess.run(["hdiutil", "info"], capture_output=True, text=True).stdout)


class TextTest(unittest.TestCase):
    """What the script's text promises."""

    def setUp(self):
        self.text = SCRIPT.read_text(encoding="utf-8")

    def test_nothing_runs_before_the_last_line(self):
        self.assertTrue(self.text.startswith("#!/bin/sh\n"))
        self.assertTrue(self.text.endswith('\n{ main "$@"; }\n'))
        # Everything above it is a comment or a function.
        top = [line for line in self.text.splitlines()[:-1] if line and not line[0].isspace()]
        for line in top:
            self.assertRegex(line, r"^(#|[a-z_0-9]+\(\) \{|\}$)", "code outside a function")

    def test_the_words(self):
        self.assertNotIn("\u2014", self.text)
        self.assertNotRegex(self.text, r"(?m)^\s*sudo\b")
        self.assertNotIn(">> ", self.text)

    def test_the_copy_the_tests_run_cannot_reach_this_computers_folders(self):
        self.assertEqual(own_paths(self.text), list(OWN_FOLDERS))
        copy = swapped(self.text, Path("/somewhere/else"), "http://127.0.0.1:1/releases")
        self.assertEqual(own_paths(copy), [])
        code = "\n".join(line for line in copy.splitlines() if not line.lstrip().startswith("#"))
        rest = code.replace("/somewhere/else/Applications", "").replace("$HOME/Applications", "")
        self.assertNotIn("Applications", rest)
        self.assertNotIn(ADDRESS + "}", copy)
        with self.assertRaises(ValueError):
            swapped(self.text.replace("/Applications", "/Apps"), Path("/somewhere/else"), "http://127.0.0.1:1/releases")

    def test_the_guard_sees_a_change(self):
        guard = OwnSemperTest()
        guard.before = {"/Applications": "another one"}
        self.assertEqual(len(guard(unittest.TestResult()).failures), 1)

    def test_every_shell_can_read_it(self):
        for shell in SHELLS:
            r = subprocess.run([shell, "-n", str(SCRIPT)], capture_output=True, text=True)
            self.assertEqual((r.returncode, r.stderr), (0, ""), shell)

    def test_the_team_is_one_apple_could_have_given(self):
        self.assertEqual(re.findall(r'subject.OU\] = \\"([A-Z0-9]{10})\\"', self.text), [TEAM])

    @unittest.skipUnless(sys.platform == "darwin", "asks macOS itself")
    def test_macos_can_read_the_signing_rule(self):
        """A rule codesign cannot parse would refuse every app, and look like a refusal."""
        rule = re.search(r'-R="(.*)" "\$1"', self.text)[1].replace('\\"', '"')
        r = subprocess.run(["csreq", "-r", f"={rule}", "-t"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        for part in ('identifier "ai.daltonhq.semper"', "anchor apple generic", "1.2.840.113635.100.6.2.6", "1.2.840.113635.100.6.1.13", TEAM):
            self.assertIn(part, r.stdout)

    @unittest.skipUnless(sys.platform == "darwin", "asks macOS itself")
    def test_macos_weighs_the_signing_rule(self):
        """The script's own check, by the real codesign: 0 is a yes, 3 a no, and 1 a rule it could not read."""
        check = re.search(r"^signed\(\) \{\n.*?^\}\n", self.text, re.M | re.S)[0]
        apple = re.sub(r'-R=".*" "\$1"', '-R="anchor apple" "$1"', check)
        self.assertNotEqual(apple, check)
        for shell in SHELLS:
            for text, want in ((check, 3), (apple, 0)):
                r = subprocess.run([shell, "-c", text + 'signed "$1"', shell, "/bin/ls"])
                self.assertEqual(r.returncode, want, shell)

    def test_the_test_address_is_in_the_tests_and_the_release_only(self):
        """A stranger never needs SEMPER_RELEASES, so nothing they read names it."""
        root = HERE.parents[1]
        found = subprocess.run(["git", "grep", "-l", "--untracked", "SEMPER_RELEASES"], cwd=root, capture_output=True, text=True).stdout.split()
        self.assertLessEqual(set(found), {".github/workflows/release.yml", "docs/RELEASING.md", "internal/install/install.sh", "tools/release/test_install.py"})


if __name__ == "__main__":
    unittest.main()
