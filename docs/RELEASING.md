# Releasing Semper

For maintainers: how to cut a release, step by step. To build Semper for yourself, see [CONTRIBUTING.md](../CONTRIBUTING.md): none of this is needed. CI builds most of it from a tag and makes a **draft** release. Nothing is public until you publish the draft (step 10).

What a release holds:

| Files | Built by | Where |
| --- | --- | --- |
| `semper_<version>_<os>_<arch>.tar.gz` (`.zip` for Windows), `semper_<version>_checksums.txt` | `make release` (DECISIONS 073) | CI, Ubuntu |
| `Semper-<version>-win-x64.exe` | `make desktop-dist` (DECISIONS 075) | CI, Windows |
| `Semper-<version>-linux-<arch>.AppImage` and `.deb`, x64 and arm64 | `make desktop-dist` | CI, Ubuntu |
| `Semper-win-x64.exe`, `Semper-linux-x86_64.AppImage`, `Semper-linux-arm64.AppImage`, `Semper-linux-amd64.deb`, `Semper-linux-arm64.deb` | the draft job: `release.py stable` | CI |
| `Semper_<version>_desktop_checksums.txt`, for the Windows and Linux apps | the draft job: `release.py stable` | CI |
| `semper_checksums.txt`, a copy of `semper_<version>_checksums.txt` under a name that never changes: the install command reads the newest version from it | the draft job: `release.py stable` | CI |
| `install.sh`, a copy of `internal/install/install.sh`: the install command runs it from the newest release | the draft job | CI |
| `Semper-<version>-mac-arm64.dmg`, `Semper-mac-arm64.dmg`, `Semper_<version>_mac_checksums.txt` | `make desktop-app` (DECISIONS 053, 143), signed with the maintainers' Developer ID and notarized, then `release.py stable` | CI, macOS, when the five Mac secrets are set (section C). Else a maintainer's Mac, by hand (step 8) |
| What an installed app updates from: `latest.yml` and `Semper-<version>-win-x64.exe.blockmap`, `latest-linux.yml`, `latest-linux-arm64.yml`, `latest-mac.yml`, `Semper-<version>-mac-arm64.zip` and its `.blockmap` | the same builds (DECISIONS 406) | with the apps above |

The version comes from the tag: `v0.1.0` is `0.1.0`. CI runs `tools/release/release.py build --require-tag`, which refuses anything but a clean tagged commit.

**Names without the version.** Each app is in the release twice: `Semper-0.1.0-mac-arm64.dmg` and the same file as `Semper-mac-arm64.dmg`. The website's download buttons link `https://github.com/dalton-hq/semper/releases/latest/download/<name without the version>`, which always gets the newest published release, so they need no change from one release to the next (DECISIONS 130). Electron-builder names the Linux CPUs its own way: `x86_64` for the AppImage, `amd64` for the `.deb`. `site/check.py` fails if the site links a name this table does not list.

**The install command.** `curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh` installs and updates Semper on a Mac and on Linux (DECISIONS 375). The script is `internal/install/install.sh`. It takes these files and no others: `semper_checksums.txt`, `semper_<version>_checksums.txt`, the archives, and for the Mac app `Semper_<version>_mac_checksums.txt` and the DMG.

- **It goes out with each release,** and people always run the newest release's copy. A person can ask it for an older one (`--version`), so when a release changes a file's name or place, teach the script both.
- **It is in every `semper` too:** `semper update` runs the copy inside the program (DECISIONS 377). So an old Semper updates with its old script: keep the names above for good.
- **It takes only a Mac app signed by Dalton's Apple team and accepted by macOS.** An ad hoc DMG is refused with one sentence. The team is written in `signed()` in the script: change it there if the maintainers' Apple team ever changes, one release before the new team signs.
- **To try it on files that are not published,** serve them the way GitHub does and name that place in `SEMPER_RELEASES`. Only the tests, CI and this guide use it (step 9 has the commands). It needs `--app-dir` or `--bin-dir`: then the script cannot reach the Semper you use.

**Restart to update.** From the release after the first one that has it, an installed app gets the newest release by itself and installs it on a click (DECISIONS 406). It takes `latest*.yml` from the release marked latest, and the files that list names.

- **A release without them, or with a wrong one, breaks the click for everyone on an older Semper.** `release.py stable` checks each list against the files next to it and stops, so run it, and upload what it checked.
- **A Semper whose updater is broken cannot be fixed by an update.** People then have to download by hand. So run `make desktop-update-check` before each release: on a Mac with the Developer ID it updates a trial app for real, twice, from a stand-in for GitHub on this computer, and never touches the Semper you use.
- **Never take a published release's files away or replace them.** Someone may be downloading them. Publish the next one.
- **Keep the signer.** macOS updates an app only to one with the same signer: an app signed by another Apple team is refused.

**Third-party licenses.** Every build carries `THIRD_PARTY_LICENSES.txt`, the licenses of the code from others inside it (DECISIONS 161): each `semper` archive next to the program, the Windows and Linux apps next to the executable, the Mac app in `Contents/Resources`, with Electron's `LICENSE.electron.txt` and Chromium's `LICENSES.chromium.html` beside it in the apps. The program serves it too, at `/licenses.txt` (Settings, Version, Open-source licenses). The file is committed at `internal/licenses/THIRD_PARTY_LICENSES.txt`; `make notices` writes it, and `make check`, `make release` and `make desktop-app` stop when it is stale or when a dependency has no license text, an unknown license or a copyleft one. The message names each package. See `THIRD_PARTY_NOTICES.md` for where it ships.

## Sign and notarize the Mac app (section C)

Without a certificate the Mac app is ad hoc signed: macOS refuses it until the person clicks Open Anyway. Signed with a Developer ID and notarized by Apple, it opens with no warning. The build already does it all (`tools/release/macsign.py`, DECISIONS 143); it needs a certificate and a key. Each value goes in the keychain, an environment variable or a GitHub secret, never in a file in the repository.

**The first release waits for this.** The install command refuses a Mac app that is not notarized, and from that day the README and the website say that the app opens with no warning.

On a Mac that has the maintainers' Developer ID Application certificate, steps 1 to 3 are done: `make desktop-app` finds it by itself. Any notarytool profile already saved there for the same Apple team will do: put its name in `SEMPER_NOTARY_PROFILE` and go to step 6. CI needs the key from step 4.
1. **Make a certificate request on this Mac.** Keychain Access, the Keychain Access menu, Certificate Assistant, Request a Certificate From a Certificate Authority. Use the organization's email and name. Request: Saved to disk. The private key stays in the login keychain; the request file goes to Apple.
2. **Make the Developer ID Application certificate.** Only the Account Holder can. On [developer.apple.com/account](https://developer.apple.com/account): Certificates, Identifiers & Profiles, Certificates, **+**, Developer ID, **Developer ID Application**, profile type G2 Sub-CA. Upload the request, download `developerID_application.cer`, and double-click it on this Mac: it joins its private key in the login keychain.
3. **Check it.** `security find-identity -v -p codesigning` lists exactly one `"Developer ID Application: <legal name> (<TEAM ID>)"`. If it says `CSSMERR_TP_NOT_TRUSTED`, or the line is missing, install Apple's intermediate: download [DeveloperIDG2CA.cer](https://www.apple.com/certificateauthority/DeveloperIDG2CA.cer) and double-click it.
4. **Make the App Store Connect API key, for notarizing.** On [appstoreconnect.apple.com](https://appstoreconnect.apple.com): Users and Access, Integrations, App Store Connect API, Team Keys, **+** (the Account Holder may have to request API access first). Name: `Semper notarization`. Access: **Developer**. Download `AuthKey_<KEY ID>.p8`: Apple lets you download it once. Note the Key ID (on its row) and the Issuer ID (above the list).

   ```sh
   mkdir -p ~/.appstoreconnect/private_keys && chmod 700 ~/.appstoreconnect/private_keys
   mv ~/Downloads/AuthKey_*.p8 ~/.appstoreconnect/private_keys/ && chmod 600 ~/.appstoreconnect/private_keys/*.p8
   ```

5. **Save it for this Mac**, in the login keychain, under one name:

   ```sh
   xcrun notarytool store-credentials semper-notary \
     --key ~/.appstoreconnect/private_keys/AuthKey_<KEY ID>.p8 --key-id <KEY ID> --issuer <ISSUER ID>
   ```

6. **Build here.**

   ```sh
   SEMPER_NOTARY_PROFILE=semper-notary make desktop-app
   ```

   `semper-notary` is the profile from step 5, or the name of the one you already have for the same team.

   It finds the Developer ID by itself, signs every piece with the hardened runtime, sends the app and then the DMG to Apple (a few minutes each), staples both, and ends with `Gatekeeper accepts Semper.dmg: Notarized Developer ID.` The first time, macOS asks whether codesign may use the key: Always Allow. Any failed step stops the build with one sentence, and it never falls back to ad hoc once a Developer ID is in the keychain.
7. **Give CI the same.** In Keychain Access, login, My Certificates: right-click the Developer ID Application certificate (its private key under it), Export, `.p12`, with a new strong password. Then, from the folder you exported to:

   ```sh
   base64 -i Certificates.p12 | gh secret set SEMPER_MAC_CERT_P12_BASE64 --repo dalton-hq/semper
   gh secret set SEMPER_MAC_CERT_PASSWORD --repo dalton-hq/semper        # type the .p12 password when asked
   base64 -i ~/.appstoreconnect/private_keys/AuthKey_<KEY ID>.p8 | gh secret set SEMPER_NOTARY_KEY_P8_BASE64 --repo dalton-hq/semper
   gh secret set SEMPER_NOTARY_KEY_ID --repo dalton-hq/semper --body '<KEY ID>'
   gh secret set SEMPER_NOTARY_ISSUER --repo dalton-hq/semper --body '<ISSUER ID>'
   rm Certificates.p12
   gh secret list --repo dalton-hq/semper                              # the five names, no values
   ```

   With all five set, the release workflow's `Desktop Mac` job builds, signs and notarizes the DMG on each tag, and the draft has it. With none, the job is skipped. With some, `Mac signing secrets` fails and names the missing ones.
What each setting is:

| Where | Name | What |
| --- | --- | --- |
| This Mac, environment | `SEMPER_MAC_SIGN_IDENTITY` | The identity's name or SHA-1 hash. Unset: the one Developer ID Application identity in the keychain, else ad hoc. `-`: ad hoc |
| This Mac, environment | `SEMPER_MAC_KEYCHAIN` | A keychain file to look in. CI sets it to its own |
| This Mac, environment | `SEMPER_NOTARY_PROFILE` | A notarytool profile in the login keychain, by name: the one from step 5, or any other saved for the same Apple team |
| This Mac, environment | `SEMPER_NOTARY_KEY_PATH`, `SEMPER_NOTARY_KEY_ID`, `SEMPER_NOTARY_ISSUER` | Instead of the profile: the `.p8` file, its Key ID and the Issuer ID |
| GitHub secret | `SEMPER_MAC_CERT_P12_BASE64` | The Developer ID Application certificate and its private key, the `.p12` in base64 |
| GitHub secret | `SEMPER_MAC_CERT_PASSWORD` | The `.p12`'s password |
| GitHub secret | `SEMPER_NOTARY_KEY_P8_BASE64` | The API key's `.p8` in base64 |
| GitHub secret | `SEMPER_NOTARY_KEY_ID` | The API key's Key ID |
| GitHub secret | `SEMPER_NOTARY_ISSUER` | The Issuer ID |

**Check the signing without Apple:** `make desktop-sign-check` signs Semper.app the way a release is, with an ad hoc identity, then opens it on its own (its own home, port and browser data, never the Semper you use) and checks that it shows its page and starts its daemon. Run it after an Electron upgrade or a change to `apps/desktop/build/entitlements.mac.plist` (DECISIONS 144).

## Each release

1. **Pick the version.** `vMAJOR.MINOR.PATCH`. Stay on `v0.x` while things change.
2. **Check the toolchains.**
   - Go: the newest patch at least two weeks old (DECISIONS 072), from [go.dev/doc/devel/release](https://go.dev/doc/devel/release). Semper is on Go 1.27.4 (DECISIONS 128). To move to a newer one: `go get go@<version>`, the same in `tools/`, then `make check`.
   - Electron: still a supported major, one of the newest three ([releases](https://releases.electronjs.org)), at least two weeks old (DECISIONS 022, 074).
3. **Write the notes.** `docs/RELEASE_NOTES_v<version>.md`, from the last one. Say what works, what is tested against mocks only, and the known limits. The draft job stops without this file.
4. **Check the tree.** On `main` of the public repository, up to date, `make check` green, nothing uncommitted. After any change to a Go module, an npm package or Electron, run `make notices` and commit the file: `make check` and the release build stop on a stale one.
5. **Try it here.**

   ```sh
   make release        # dist/: the archives and checksums; the darwin binaries print their version
   make desktop-app    # apps/desktop/out/Semper.app: open it and look around
   ```

   With the Developer ID in the keychain, the trial is signed too, and notarized when `SEMPER_NOTARY_PROFILE` is set (section C).

   `make release` names a trial like `0.1.0-3-gabc1234` until the tag exists. That is expected.

   Each archive has `THIRD_PARTY_LICENSES.txt` next to `semper` (`tar -tzf dist/semper_*_darwin_arm64.tar.gz`), and `Semper.app/Contents/Resources` has it with `LICENSE.electron.txt` and `LICENSES.chromium.html`.
6. **Tag and push the tag.**

   ```sh
   git tag -a v0.1.0 -m "Semper v0.1.0"
   git push origin v0.1.0
   ```

7. **Wait for CI.** The `release` workflow runs on the tag:
   - `CLI archives` (Ubuntu): `release.py build --require-tag`; the linux/amd64 binary prints its version.
   - `Windows check`: the home is `%USERPROFILE%\.semper`; `semper serve` starts and `semper open --print` signs in.
   - `Desktop Windows` and `Desktop Linux`: the installers and packages.
   - `Mac signing secrets`, then `Desktop Mac`: the DMG, signed with the Developer ID, notarized and stapled. Skipped when the secrets are not set (section C).
   - `Draft release`: a draft with the notes and every file.

   If a job fails, fix it on `main`, then delete the tag and tag again: `git push --delete origin v0.1.0 && git tag -d v0.1.0`. Never move a tag after the release is published.
8. **Add the Mac app.** If `Desktop Mac` ran (the five secrets are set, section C), the signed and notarized DMG is already in the draft: go to step 9, and open it once from the draft as below. Otherwise build it from the tag on this Mac:

   ```sh
   git checkout v0.1.0
   make release-mac    # signs, notarizes, and fills dist/mac: the DMG twice, its checksums, and what installed apps update from
   gh release upload v0.1.0 dist/mac/*
   git checkout main
   ```

   With the Developer ID and `SEMPER_NOTARY_PROFILE` set (section C), `make release-mac` signs and notarizes it here, and stops when the app is not notarized. Its build ends with `Gatekeeper accepts Semper.dmg`. Do not upload one that did not end that way: macOS stops it on every other Mac, and the install command refuses it.

   Before you publish, download `Semper-mac-arm64.dmg` from the draft with a browser, so it carries the quarantine flag, and open it. It opens with no warning. If macOS stops it or calls it "damaged", the signature broke on the way: do not publish, and build it again.

9. **Read the draft** on GitHub. Every file from the table above is there. Download two or three and check them with the checksums files, and see `THIRD_PARTY_LICENSES.txt` in one archive. Open the Windows or Linux app on a real machine if you have one.

    Then run the install command on the draft's own files, with a folder of your own for everything it writes. CI did this for the command on Linux; this does it for the Mac app:

    ```sh
    mkdir -p /tmp/draft/releases/download/v0.1.0 /tmp/draft/apps /tmp/draft/bin
    gh release download v0.1.0 --dir /tmp/draft/releases/download/v0.1.0
    python3 -m http.server 7749 --bind 127.0.0.1 --directory /tmp/draft &
    SEMPER_RELEASES=http://127.0.0.1:7749/releases sh internal/install/install.sh \
      --version 0.1.0 --app-dir /tmp/draft/apps --bin-dir /tmp/draft/bin
    kill %1
    ```

    It ends with `Semper 0.1.0 is in /private/tmp/draft/apps`. Always name both folders: they are what keeps a trial away from the Semper in your Applications.
10. **Publish.** The Publish button on the draft, or `gh release edit v0.1.0 --draft=false`. This is the step that makes it public. Leave "Set as a pre-release" off and "Set as the latest release" on: the website's buttons use `releases/latest`, which skips drafts and pre-releases.

    Publishing is also what tells people. Each Semper asks GitHub's `releases/latest` about once a day (DECISIONS 157) and compares its tag with its own version, so within a day of publishing, every Semper on an older version says "Semper 0.1.1 is out" in Settings, at the foot of its sidebar and in `semper doctor`. A draft or a pre-release is never announced: `releases/latest` leaves them out, and Semper refuses one if it ever comes back. So the tag must be `vMAJOR.MINOR.PATCH`, and the release's title is shown as written (keep it one short line, such as "Semper 0.1.1: a calmer Inbox").
11. **After.** Click the website's three download buttons: each gets its file. Run the install command once on a Mac and once on Linux. Neither needs a change from one release to the next.
12. **Homebrew,** once there is a tap (a repository `dalton-hq/homebrew-tap`). The release makes the two files from its own checksums (DECISIONS 376); they are in the workflow run's `homebrew` artifact. When the DMG was built by hand, make them here, so the cask is there too:

    ```sh
    gh release download v0.1.0 --dir /tmp/v0.1.0 --pattern '*checksums.txt'
    python3 tools/release/release.py homebrew /tmp/v0.1.0 --version 0.1.0 --out ../homebrew-tap
    ```

    It writes `Formula/semper.rb` (the command) and `Casks/semper-app.rb` (the Mac app). In the tap: `brew style`, `brew audit --new` and `brew install` each once, then commit and push. People then run `brew install dalton-hq/tap/semper`, or `brew install --cask dalton-hq/tap/semper-app`. Say so in the README the same day, not before.

## Not automated yet

- **Signing.** The Mac app is signed and notarized (section C). The Windows installer is not signed: it needs Azure Artifact Signing or a certificate. The `semper` command in the archives is not signed or notarized either: the install command checks its SHA-256, and macOS does not stop what `curl` downloads.
- **Trying the update on Windows and Linux.** `make desktop-update-check` is for a Mac. An AppImage was tried by hand in a container, Windows and the `.deb` never. After publishing, click Restart to update once on each.
- **An app for Intel Macs.** Intel Macs use the `darwin_amd64` command for now.
- **The Homebrew tap, Scoop and winget**.
