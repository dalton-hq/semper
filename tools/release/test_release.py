"""Tests for release.py. Standard library only: make check runs them."""

import base64
import gzip
import hashlib
import io
import os
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import notices  # noqa: E402
import release  # noqa: E402


def fake_git(describe=None, count="412", short="62e436d", dirty=False, epoch="1763200000"):
    """A git that answers like a repo with the given state."""

    def git(*args):
        if args[0] == "describe":
            if describe is None:
                raise subprocess.CalledProcessError(128, ["git", *args])
            return describe
        if args[0] == "rev-list":
            return count
        if args[0] == "rev-parse":
            return short
        if args[0] == "status":
            return " M Makefile" if dirty else ""
        if args[0] == "log":
            return epoch
        raise AssertionError(f"unexpected git {args}")

    return git


class VersionTest(unittest.TestCase):
    def test_a_clean_tag_is_a_release(self):
        v = release.version_from_git(fake_git(describe="v0.1.0-0-g62e436d"))
        self.assertEqual(v.text, "0.1.0")
        self.assertEqual(v.commit, "62e436d")
        self.assertTrue(v.tagged)

    def test_a_prerelease_tag_keeps_its_suffix(self):
        v = release.version_from_git(fake_git(describe="v0.1.0-rc.1-0-g62e436d"))
        self.assertEqual(v.text, "0.1.0-rc.1")
        self.assertTrue(v.tagged)

    def test_commits_after_a_tag_read_like_git_describe(self):
        v = release.version_from_git(fake_git(describe="v0.1.0-3-g62e436d"))
        self.assertEqual(v.text, "0.1.0-3-g62e436d")
        self.assertFalse(v.tagged)

    def test_no_tag_yet_counts_from_zero(self):
        v = release.version_from_git(fake_git(describe=None))
        self.assertEqual(v.text, "0.0.0-412-g62e436d")
        self.assertFalse(v.tagged)

    def test_uncommitted_changes_are_dirty_even_on_a_tag(self):
        v = release.version_from_git(fake_git(describe="v0.1.0-0-g62e436d", dirty=True))
        self.assertEqual(v.text, "0.1.0-0-g62e436d-dirty")
        self.assertEqual(v.commit, "62e436d-dirty")
        self.assertFalse(v.tagged)

    def test_require_tag_refuses_anything_but_a_clean_tag(self):
        for git in (fake_git(describe=None), fake_git(describe="v0.1.0-3-g62e436d"),
                    fake_git(describe="v0.1.0-0-g62e436d", dirty=True)):
            with self.assertRaises(release.ReleaseError) as e:
                release.require_tag(release.version_from_git(git))
            self.assertIn("Tag the commit", str(e.exception))
        release.require_tag(release.version_from_git(fake_git(describe="v0.1.0-0-g62e436d")))


class NamesTest(unittest.TestCase):
    def test_archive_names(self):
        self.assertEqual(release.archive_name("0.1.0", "darwin", "arm64"), "semper_0.1.0_darwin_arm64.tar.gz")
        self.assertEqual(release.archive_name("0.1.0", "linux", "amd64"), "semper_0.1.0_linux_amd64.tar.gz")
        self.assertEqual(release.archive_name("0.1.0", "windows", "amd64"), "semper_0.1.0_windows_amd64.zip")
        self.assertEqual(release.checksums_name("0.1.0"), "semper_0.1.0_checksums.txt")

    def test_every_target_the_release_promises(self):
        self.assertEqual(release.TARGETS, [
            ("darwin", "arm64"), ("darwin", "amd64"),
            ("linux", "amd64"), ("linux", "arm64"),
            ("windows", "amd64"),
        ])

    def test_ldflags_make_a_release_build(self):
        flags = release.ldflags(release.Version("0.1.0", "62e436d", True))
        self.assertIn("-X github.com/dalton-hq/semper/internal/cli.version=0.1.0", flags)
        self.assertIn("-X github.com/dalton-hq/semper/internal/cli.commit=62e436d", flags)
        # A release build has no dev guardrail (DECISIONS 054).
        self.assertIn("-X github.com/dalton-hq/semper/internal/cli.channel=release", flags)
        self.assertTrue(flags.startswith("-s -w "))

    def test_expected_version_line(self):
        v = release.Version("0.1.0", "62e436d", True)
        self.assertEqual(release.version_line(v), "semper 0.1.0 (62e436d, release build)")


class ArchiveTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(self.tmp))
        self.files = {
            "semper": (b"\x7fELF fake binary", 0o755),
            "LICENSE": (b"Apache License\n", 0o644),
        }

    def write_files(self):
        out = {}
        for name, (data, mode) in self.files.items():
            p = self.tmp / ("src-" + name)
            p.write_bytes(data)
            os.chmod(p, 0o600)  # the archive sets the mode, not the disk
            out[name] = (p, mode)
        return out

    def test_tar_gz_is_reproducible_with_one_folder_and_an_executable(self):
        files = self.write_files()
        a = release.write_archive(self.tmp / "a.tar.gz", "semper_0.1.0_linux_amd64", files, 1763200000)
        b = release.write_archive(self.tmp / "b.tar.gz", "semper_0.1.0_linux_amd64", files, 1763200000)
        self.assertEqual(a.read_bytes(), b.read_bytes())
        with tarfile.open(a) as t:
            members = {m.name: m for m in t.getmembers()}
        self.assertEqual(sorted(members), ["semper_0.1.0_linux_amd64/LICENSE", "semper_0.1.0_linux_amd64/semper"])
        exe = members["semper_0.1.0_linux_amd64/semper"]
        self.assertEqual(exe.mode, 0o755)
        self.assertEqual((exe.uid, exe.gid, exe.uname, exe.gname), (0, 0, "", ""))
        self.assertEqual(exe.mtime, 1763200000)
        # gzip's own header carries no time or name either.
        with gzip.open(a) as g:
            g.read()
        self.assertEqual(struct.unpack("<I", a.read_bytes()[4:8])[0], 0)

    def test_zip_is_reproducible_and_keeps_the_mode(self):
        files = self.write_files()
        files["semper.exe"] = files.pop("semper")
        a = release.write_archive(self.tmp / "a.zip", "semper_0.1.0_windows_amd64", files, 1763200000)
        b = release.write_archive(self.tmp / "b.zip", "semper_0.1.0_windows_amd64", files, 1763200000)
        self.assertEqual(a.read_bytes(), b.read_bytes())
        with zipfile.ZipFile(a) as z:
            names = z.namelist()
            info = z.getinfo("semper_0.1.0_windows_amd64/semper.exe")
        self.assertEqual(names, ["semper_0.1.0_windows_amd64/LICENSE", "semper_0.1.0_windows_amd64/semper.exe"])
        self.assertEqual(stat.S_IMODE(info.external_attr >> 16), 0o755)

    def test_checksums_read_like_sha256sum(self):
        one = self.tmp / "semper_0.1.0_linux_amd64.tar.gz"
        two = self.tmp / "semper_0.1.0_darwin_arm64.tar.gz"
        one.write_bytes(b"one")
        two.write_bytes(b"two")
        path = release.write_checksums(self.tmp / "sums.txt", [one, two])
        lines = path.read_text().splitlines()
        self.assertEqual(lines, [
            f"{hashlib.sha256(b'two').hexdigest()}  semper_0.1.0_darwin_arm64.tar.gz",
            f"{hashlib.sha256(b'one').hexdigest()}  semper_0.1.0_linux_amd64.tar.gz",
        ])


def macho(cpu):
    return struct.pack("<II", 0xFEEDFACF, cpu) + b"\0" * 24


def elf(machine):
    return b"\x7fELF\x02\x01\x01" + b"\0" * 9 + struct.pack("<HH", 2, machine) + b"\0" * 40


def pe(machine):
    head = bytearray(b"MZ" + b"\0" * 0x3E)
    struct.pack_into("<I", head, 0x3C, 0x40)
    return bytes(head) + b"PE\0\0" + struct.pack("<H", machine) + b"\0" * 18


class BinaryKindTest(unittest.TestCase):
    def test_reads_the_os_and_arch_from_the_header(self):
        cases = [
            (macho(0x0100000C), ("darwin", "arm64")),
            (macho(0x01000007), ("darwin", "amd64")),
            (elf(62), ("linux", "amd64")),
            (elf(183), ("linux", "arm64")),
            (pe(0x8664), ("windows", "amd64")),
            (b"#!/bin/sh\necho hi\n", None),
        ]
        for data, want in cases:
            with self.subTest(want=want):
                self.assertEqual(release.binary_kind(io.BytesIO(data)), want)


class SmokeTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(self.tmp))
        self.v = release.Version("0.1.0", "62e436d", True)

    def test_a_binary_that_prints_its_version_passes(self):
        seen = {}

        def run(args, env):
            seen["env"] = env
            return "semper 0.1.0 (62e436d, release build)\n"

        self.assertEqual(release.smoke(self.tmp / "semper", self.v, self.tmp, run), "ran: semper 0.1.0 (62e436d, release build)")
        # Never the real home: version moves a home from before the rename.
        self.assertEqual(seen["env"]["HOME"], str(self.tmp))
        self.assertEqual(seen["env"]["SEMPER_HOME"], str(self.tmp / ".semper"))
        self.assertNotIn("ORUS_HOME", seen["env"])  # rename:keep

    def test_a_wrong_version_fails(self):
        with self.assertRaises(release.ReleaseError):
            release.smoke(self.tmp / "semper", self.v, self.tmp, lambda a, env: "semper dev\n")

    def test_a_binary_this_machine_cannot_run_is_skipped(self):
        def run(args, env):
            raise OSError(86, "Bad CPU type in executable")

        self.assertEqual(release.smoke(self.tmp / "semper", self.v, self.tmp, run), "not run on this machine")

    def test_a_crash_fails(self):
        def run(args, env):
            raise subprocess.CalledProcessError(-6, args, output="dyld: missing LC_UUID load command")

        with self.assertRaises(release.ReleaseError) as e:
            release.smoke(self.tmp / "semper", self.v, self.tmp, run)
        self.assertIn("LC_UUID", str(e.exception))


class DesktopTest(unittest.TestCase):
    def test_targets_use_electron_builders_names(self):
        self.assertEqual(release.desktop_target("win-x64"), ("windows", "amd64"))
        self.assertEqual(release.desktop_target("linux-x64"), ("linux", "amd64"))
        self.assertEqual(release.desktop_target("linux-arm64"), ("linux", "arm64"))

    def test_the_mac_app_is_not_built_here(self):
        # make desktop-app builds it with scripts/package-mac.sh (DECISIONS 053).
        for t in ("mac-arm64", "win-arm64", "linux"):
            with self.subTest(t=t), self.assertRaises(release.ReleaseError) as e:
                release.desktop_target(t)
            self.assertIn("win-x64, linux-x64 or linux-arm64", str(e.exception))

    def test_one_electron_builder_run_per_system(self):
        self.assertEqual(release.desktop_runs(["linux-arm64", "win-x64", "linux-x64"]), [
            ["--win", "--x64"],
            ["--linux", "--x64", "--arm64"],
        ])
        self.assertEqual(release.desktop_runs(["linux-x64"]), [["--linux", "--x64"]])

    def test_each_daemon_goes_where_the_config_looks(self):
        # electron-builder.yml copies bin/desktop/${os}-${arch} into the app's resources/bin.
        self.assertEqual(release.desktop_daemon_dir(Path("/r"), "win-x64"), Path("/r/bin/desktop/win-x64"))


class StableTest(unittest.TestCase):
    """Copies of the apps without the version, for releases/latest/download links (DECISIONS 130)."""

    def test_the_version_leaves_the_name(self):
        for versioned, stable in [
            ("Semper-0.1.0-mac-arm64.dmg", "Semper-mac-arm64.dmg"),
            ("Semper-0.1.0-win-x64.exe", "Semper-win-x64.exe"),
            ("Semper-0.1.0-linux-x86_64.AppImage", "Semper-linux-x86_64.AppImage"),
            ("Semper-0.1.0-linux-arm64.AppImage", "Semper-linux-arm64.AppImage"),
            ("Semper-0.1.0-linux-amd64.deb", "Semper-linux-amd64.deb"),
            ("Semper-0.1.0-linux-arm64.deb", "Semper-linux-arm64.deb"),
            ("Semper-0.2.0-rc.1-mac-arm64.dmg", "Semper-mac-arm64.dmg"),
        ]:
            version = versioned.split("-", 1)[1].rsplit("-", 2)[0]
            self.assertEqual(release.stable_name(versioned, version), stable, versioned)

    def test_only_apps_of_this_version_get_a_copy(self):
        for name in [
            "semper_0.1.0_linux_amd64.tar.gz",  # the command keeps its versioned folder inside
            "semper_0.1.0_checksums.txt",
            "Semper_0.1.0_desktop_checksums.txt",
            "Semper-0.1.0-win-x64.exe.blockmap",
            "Semper-0.0.9-mac-arm64.dmg",  # another version
            "Semper-mac-arm64.dmg",  # already stable
        ]:
            self.assertIsNone(release.stable_name(name, "0.1.0"), name)

    def test_copies_sit_next_to_the_versioned_files(self):
        tmp = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(tmp))
        (tmp / "Semper-0.1.0-mac-arm64.dmg").write_bytes(b"dmg")
        (tmp / "Semper-0.1.0-linux-amd64.deb").write_bytes(b"deb")
        (tmp / "semper_0.1.0_checksums.txt").write_text("sums")
        made = release.stable_copies(tmp, "0.1.0")
        self.assertEqual([p.name for p in made], ["Semper-linux-amd64.deb", "Semper-mac-arm64.dmg"])
        self.assertEqual((tmp / "Semper-mac-arm64.dmg").read_bytes(), b"dmg")
        self.assertTrue((tmp / "Semper-0.1.0-mac-arm64.dmg").is_file(), "the versioned file stays")
        self.assertEqual(release.stable_copies(tmp, "0.1.0"), made, "running it again changes nothing")

    def test_no_app_is_an_error(self):
        tmp = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(tmp))
        with self.assertRaises(release.ReleaseError) as e:
            release.stable_copies(tmp, "0.1.0")
        self.assertIn("0.1.0", str(e.exception))


def lines_of(path):
    """{name: sha256} from a checksums file."""
    return {name: digest for digest, name in (line.split("  ", 1) for line in path.read_text().splitlines())}


class ListsTest(unittest.TestCase):
    """The checksum lists install.sh and the Homebrew files read (DECISIONS 375)."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(self.dir))

    def put(self, *names):
        for name in names:
            (self.dir / name).write_bytes(name.encode())

    def test_the_draft_gets_every_list(self):
        self.put("Semper-0.1.0-mac-arm64.dmg", "Semper-0.1.0-win-x64.exe", "Semper-0.1.0-linux-amd64.deb", "semper_0.1.0_linux_amd64.tar.gz")
        release.write_checksums(self.dir / "semper_0.1.0_checksums.txt", [self.dir / "semper_0.1.0_linux_amd64.tar.gz"])
        made = {p.name for p in release.stable(self.dir, "0.1.0")}
        self.assertEqual(made, {
            "Semper-mac-arm64.dmg", "Semper-win-x64.exe", "Semper-linux-amd64.deb",
            "Semper_0.1.0_mac_checksums.txt", "Semper_0.1.0_desktop_checksums.txt", "semper_checksums.txt",
        })
        # The Mac app has a list of its own whoever built it: CI, or a Mac by hand.
        mac = lines_of(self.dir / "Semper_0.1.0_mac_checksums.txt")
        self.assertEqual(set(mac), {"Semper-0.1.0-mac-arm64.dmg", "Semper-mac-arm64.dmg"})
        self.assertEqual(mac["Semper-mac-arm64.dmg"], hashlib.sha256(b"Semper-0.1.0-mac-arm64.dmg").hexdigest())
        self.assertEqual(set(lines_of(self.dir / "Semper_0.1.0_desktop_checksums.txt")),
                         {"Semper-0.1.0-win-x64.exe", "Semper-win-x64.exe", "Semper-0.1.0-linux-amd64.deb", "Semper-linux-amd64.deb"})
        # The command's list without the version, so one address always names the newest.
        self.assertEqual((self.dir / "semper_checksums.txt").read_bytes(), (self.dir / "semper_0.1.0_checksums.txt").read_bytes())

    def test_the_mac_app_by_hand(self):
        self.put("Semper-0.1.0-mac-arm64.dmg")
        self.assertEqual({p.name for p in release.stable(self.dir, "0.1.0")}, {"Semper-mac-arm64.dmg", "Semper_0.1.0_mac_checksums.txt"})

    def test_the_command_alone(self):
        self.put("semper_0.1.0_checksums.txt")
        self.assertEqual([p.name for p in release.stable(self.dir, "0.1.0")], ["semper_checksums.txt"])

    def test_nothing_of_this_version(self):
        self.put("Semper-0.0.9-win-x64.exe", "semper_0.0.9_checksums.txt")
        with self.assertRaises(release.ReleaseError):
            release.stable(self.dir, "0.1.0")


class UpdateListsTest(unittest.TestCase):
    """What an installed app updates from (DECISIONS 406): a wrong list would break the click for everyone on the old version."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(self.dir))

    def put(self, *names):
        for name in names:
            (self.dir / name).write_bytes(name.encode())

    def feed(self, list_name, *names, version="0.1.1", **wrong):
        text = f"version: {version}\nfiles:\n"
        for name in names:
            data = name.encode()
            sha = wrong.get("sha512") or base64.b64encode(hashlib.sha512(data).digest()).decode()
            text += f"  - url: {name}\n    sha512: {sha}\n    size: {wrong.get('size') or len(data)}\n"
        (self.dir / list_name).write_text(text + f"path: {names[0]}\nsha512: x\nreleaseDate: '2026-12-29T00:00:00.000Z'\n")

    def whole(self):
        self.put("Semper-0.1.1-mac-arm64.dmg", "Semper-0.1.1-mac-arm64.zip", "Semper-0.1.1-mac-arm64.zip.blockmap",
                 "Semper-0.1.1-win-x64.exe", "Semper-0.1.1-win-x64.exe.blockmap",
                 "Semper-0.1.1-linux-x86_64.AppImage", "Semper-0.1.1-linux-amd64.deb",
                 "Semper-0.1.1-linux-arm64.AppImage", "Semper-0.1.1-linux-arm64.deb")
        self.feed("latest-mac.yml", "Semper-0.1.1-mac-arm64.zip")
        self.feed("latest.yml", "Semper-0.1.1-win-x64.exe")
        self.feed("latest-linux.yml", "Semper-0.1.1-linux-x86_64.AppImage", "Semper-0.1.1-linux-amd64.deb")
        self.feed("latest-linux-arm64.yml", "Semper-0.1.1-linux-arm64.AppImage", "Semper-0.1.1-linux-arm64.deb")

    def refused(self, *words):
        with self.assertRaises(release.ReleaseError) as e:
            release.check_updates(self.dir, "0.1.1")
        for w in words:
            self.assertIn(w, str(e.exception))

    def test_a_whole_release(self):
        self.whole()
        self.assertEqual(release.check_updates(self.dir, "0.1.1"), ["latest-linux-arm64.yml", "latest-linux.yml", "latest-mac.yml", "latest.yml"])

    def test_a_folder_with_no_apps_and_a_version_that_is_not_announced(self):
        self.assertEqual(release.check_updates(self.dir, "0.1.1"), [])
        self.put("Semper-0.2.0-rc.1-win-x64.exe")
        self.assertEqual(release.check_updates(self.dir, "0.2.0-rc.1"), [])

    def test_an_app_without_its_list(self):
        self.whole()
        (self.dir / "latest-mac.yml").unlink()
        self.refused("Semper-0.1.1-mac-arm64.dmg", "latest-mac.yml")

    def test_a_list_that_leaves_out_what_is_downloaded(self):
        self.whole()
        self.feed("latest-linux.yml", "Semper-0.1.1-linux-x86_64.AppImage")
        self.refused("latest-linux.yml", "Semper-0.1.1-linux-amd64.deb")

    def test_a_list_of_another_version(self):
        self.whole()
        self.feed("latest.yml", "Semper-0.1.1-win-x64.exe", version="0.1.0")
        self.refused("latest.yml", "0.1.0")

    def test_a_file_the_list_names_is_not_here_or_not_that_file(self):
        self.whole()
        (self.dir / "Semper-0.1.1-mac-arm64.zip").unlink()
        self.refused("Semper-0.1.1-mac-arm64.zip", "not here")
        self.put("Semper-0.1.1-mac-arm64.zip")
        self.feed("latest-mac.yml", "Semper-0.1.1-mac-arm64.zip", sha512="AAAA")
        self.refused("Semper-0.1.1-mac-arm64.zip", "checksum")
        self.feed("latest-mac.yml", "Semper-0.1.1-mac-arm64.zip", size=5)
        self.refused("Semper-0.1.1-mac-arm64.zip", "size")

    def test_without_the_parts_every_update_is_a_whole_download(self):
        self.whole()
        (self.dir / "Semper-0.1.1-win-x64.exe.blockmap").unlink()
        self.refused("Semper-0.1.1-win-x64.exe.blockmap")

    def test_the_command_stops_on_a_bad_list(self):
        self.whole()
        self.assertEqual(release.main(["stable", str(self.dir), "--version", "0.1.1"]), 0)
        (self.dir / "latest.yml").unlink()
        self.assertEqual(release.main(["stable", str(self.dir), "--version", "0.1.1"]), 1)


class MacFilesTest(unittest.TestCase):
    """The Mac app's files of a release, from make desktop-app's folder (DECISIONS 406)."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(self.dir))
        self.out, self.to = self.dir / "out", self.dir / "dist" / "mac"
        self.out.mkdir()
        zipped = "Semper-0.1.1-mac-arm64.zip"
        for name in ["Semper.dmg", zipped, zipped + ".blockmap"]:
            (self.out / name).write_bytes(name.encode())
        sha = base64.b64encode(hashlib.sha512(zipped.encode()).digest()).decode()
        (self.out / "latest-mac.yml").write_text(f"version: 0.1.1\nfiles:\n  - url: {zipped}\n    sha512: {sha}\n    size: {len(zipped)}\n")
        self.release = release.Version("0.1.1", "62e436d", True)

    def test_every_file_with_its_release_name(self):
        made = release.mac_files(self.out, self.to, self.release, stapled=lambda _: True)
        self.assertEqual([p.name for p in made],
                         ["Semper-0.1.1-mac-arm64.dmg", "Semper-0.1.1-mac-arm64.zip", "Semper-0.1.1-mac-arm64.zip.blockmap", "latest-mac.yml"])
        self.assertEqual((self.to / "Semper-0.1.1-mac-arm64.dmg").read_bytes(), b"Semper.dmg")

    def test_not_a_release_or_not_notarized(self):
        for v, stapled, word in [(release.Version("0.1.1-3-g62e436d", "62e436d", False), True, "not a release"), (self.release, False, "notarized")]:
            with self.assertRaises(release.ReleaseError) as e:
                release.mac_files(self.out, self.to, v, stapled=lambda _, ok=stapled: ok)
            self.assertIn(word, str(e.exception))
            self.assertFalse(self.to.exists())

    def test_a_file_the_build_did_not_make(self):
        (self.out / "latest-mac.yml").unlink()
        with self.assertRaises(release.ReleaseError) as e:
            release.mac_files(self.out, self.to, self.release, stapled=lambda _: True)
        self.assertIn("latest-mac.yml", str(e.exception))


class HomebrewTest(unittest.TestCase):
    """The formula and the cask, from the release's checksum lists (DECISIONS 376)."""

    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(self.dir))
        self.assets, self.tap = self.dir / "assets", self.dir / "tap"
        self.assets.mkdir()
        archives = []
        for goos, goarch in release.TARGETS:
            a = self.assets / release.archive_name("0.1.0", goos, goarch)
            a.write_bytes(a.name.encode())
            archives.append(a)
        release.write_checksums(self.assets / "semper_0.1.0_checksums.txt", archives)
        (self.assets / "Semper-0.1.0-mac-arm64.dmg").write_bytes(b"dmg")
        release.stable(self.assets, "0.1.0")

    def test_the_formula_has_each_archive_with_its_checksum(self):
        release.homebrew(self.assets, "0.1.0", self.tap)
        text = (self.tap / "Formula" / "semper.rb").read_text()
        for goos, goarch in release.TARGETS:
            name = release.archive_name("0.1.0", goos, goarch)
            pair = f'url "https://github.com/dalton-hq/semper/releases/download/v0.1.0/{name}"\n      sha256 "{hashlib.sha256(name.encode()).hexdigest()}"'
            (self.assertNotIn if goos == "windows" else self.assertIn)(pair, text)
        self.assertIn('license "Apache-2.0"', text)
        self.assertIn('bin.install "semper"', text)
        self.assertNotIn("\u2014", text)

    def test_the_cask_has_the_dmg_with_its_checksum(self):
        release.homebrew(self.assets, "0.1.0", self.tap)
        text = (self.tap / "Casks" / "semper-app.rb").read_text()
        self.assertIn('version "0.1.0"', text)
        self.assertIn(f'sha256 "{hashlib.sha256(b"dmg").hexdigest()}"', text)
        self.assertIn('url "https://github.com/dalton-hq/semper/releases/download/v#{version}/Semper-#{version}-mac-arm64.dmg"', text)
        self.assertIn('app "Semper.app"', text)
        # Only `brew uninstall --zap` touches the person's data, and to the Trash.
        self.assertRegex(text, r"zap trash: \[")
        self.assertNotIn("delete:", text)

    def test_without_a_mac_app_there_is_only_the_formula(self):
        (self.assets / "Semper_0.1.0_mac_checksums.txt").unlink()
        self.assertEqual([p.name for p in release.homebrew(self.assets, "0.1.0", self.tap)], ["semper.rb"])

    def test_a_release_with_an_archive_missing(self):
        sums = self.assets / "semper_0.1.0_checksums.txt"
        sums.write_text("".join(line for line in sums.read_text().splitlines(keepends=True) if "linux_arm64" not in line))
        with self.assertRaises(release.ReleaseError) as e:
            release.homebrew(self.assets, "0.1.0", self.tap)
        self.assertIn("semper_0.1.0_linux_arm64.tar.gz", str(e.exception))
        sums.unlink()
        with self.assertRaises(release.ReleaseError):
            release.homebrew(self.assets, "0.1.0", self.tap)

    def test_ruby_can_read_both(self):
        ruby = shutil.which("ruby")
        if not ruby:
            self.skipTest("no ruby here")
        for path in release.homebrew(self.assets, "0.1.0", self.tap):
            r = subprocess.run([ruby, "-c", str(path)], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)


class CommandTest(unittest.TestCase):
    def test_commands_are_found_on_the_path(self):
        # On Windows, pnpm is pnpm.cmd: only a lookup with PATHEXT finds it.
        self.assertEqual(release.command("no-such-command-semper"), "no-such-command-semper")
        found = release.command("git")
        self.assertTrue(os.path.isabs(found), found)
        self.assertTrue(Path(found).stem.lower() == "git", found)


class LicensesTest(unittest.TestCase):
    """Every release carries the third-party licenses (DECISIONS 161)."""

    def test_every_archive_carries_them_next_to_the_program(self):
        binary = Path("/tmp/semper")
        files = release.archive_files(binary)
        self.assertEqual(files["semper"], (binary, 0o755))
        self.assertEqual(sorted(files), ["LICENSE", "NOTICE", "README.md", "THIRD_PARTY_LICENSES.txt", "semper"])
        self.assertEqual(files["THIRD_PARTY_LICENSES.txt"], (release.ROOT / "internal" / "licenses" / "THIRD_PARTY_LICENSES.txt", 0o644))
        for name, (src, mode) in files.items():
            if name != "semper":
                self.assertTrue(src.is_file(), src)
                self.assertEqual(mode, 0o644)

    def test_a_stale_file_stops_the_release(self):
        def stale(*_):
            raise notices.NoticesError("internal/licenses/THIRD_PARTY_LICENSES.txt is out of date. Run make notices, then commit it.")

        with self.assertRaises(release.ReleaseError) as e:
            release.check_notices("go", check=stale)
        self.assertIn("make notices", str(e.exception))
        self.assertEqual(release.check_notices("go", check=lambda *_: "21 modules"), "21 modules")

    def test_the_desktop_apps_carry_them_with_electron_s_own(self):
        desktop = release.ROOT / "apps" / "desktop"
        # Windows and Linux: next to the executable, where electron-builder keeps
        # LICENSE.electron.txt and LICENSES.chromium.html.
        builder = (desktop / "electron-builder.yml").read_text()
        extra_files = builder.split("\nextraFiles:\n", 1)[1].split("\n\n", 1)[0]
        for src in ["../../internal/licenses/THIRD_PARTY_LICENSES.txt", "../../LICENSE", "../../NOTICE"]:
            self.assertIn(f"from: {src}", extra_files)
        # The Mac app: Contents/Resources, Electron's two copied from its runtime, which package-mac.sh
        # takes Electron.app from (they sit beside it, outside the bundle).
        mac = (desktop / "scripts" / "package-mac.sh").read_text()
        for line in ['"$ROOT/internal/licenses/THIRD_PARTY_LICENSES.txt"', 'node_modules/electron/dist/LICENSE "$RES/LICENSE.electron.txt"',
                     'node_modules/electron/dist/LICENSES.chromium.html "$RES/LICENSES.chromium.html"']:
            self.assertIn(line, mac)


class WebBuildTest(unittest.TestCase):
    def test_refuses_a_release_without_the_web_app(self):
        tmp = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: shutil.rmtree(tmp))
        with self.assertRaises(release.ReleaseError) as e:
            release.check_web_app(tmp)
        self.assertIn("make web-build", str(e.exception))
        app = tmp / "internal" / "web" / "dist" / "app"
        app.mkdir(parents=True)
        (app / "index.html").write_text("<!doctype html>")
        release.check_web_app(tmp)


if __name__ == "__main__":
    unittest.main()
