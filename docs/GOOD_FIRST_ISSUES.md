# Good first issues

Seven places to start. Each is real, and none needs an account on any platform: the demo (`semper serve --provider mock --scenario demo`) and the mocks cover it. Two ask for a real PC. Before you start one, look for its [issue](https://github.com/dalton-hq/semper/issues) or open it, so two people do not do the same work.

Every one follows `CONTRIBUTING.md`: the test first, code, tests and docs in one change, `make check` green, commits signed off. Nothing may send or approve without the person's click, and no test may call a real provider.

---

## 1. Menu bar: "Pause notifications for 1 hour"

**Why.** Someone in a meeting wants the Dock count to keep counting but no banners for a while. The menu bar menu has only Open, the count and Quit.

**Where.** `apps/desktop/src/main.ts`: `updateTrayMenu` builds the menu; the `semper:notify` handler shows each notification. Keep the rule in a small pure module beside `apps/desktop/src/notes.ts`, so it can be tested without Electron, with its test in `apps/desktop/test/` (Node's test runner, `make desktop-test`).

**Done when.**
- The menu has "Pause notifications for 1 hour". While paused it reads "Notifications paused until 14:05" with "Resume notifications" under it.
- While paused no notification is shown; the Dock and menu bar counts still change. Settings' test notification says it is paused instead of showing nothing.
- The pause ends by itself after an hour, and on Resume. It is not kept across a restart.
- Tests: pausing, the end time, resuming, and a note that arrives while paused.

## 2. Menu bar: list up to 3 things that need you

**Why.** The menu says "2 need you" but not what, so it always takes a trip to the window. It should show up to 3 asks: the agent and what it needs. A click opens the thread.

**Where.** Today the main process learns the count from the page title, "(N) Semper" (`page-title-updated` in `apps/desktop/src/main.ts`). The page knows the asks (`web/src/lib/sidebar.ts`, `askPreview`). Send up to 3 items over the preload bridge (`apps/desktop/src/preload.ts`, as `semper:notify` does), checked in the main process the way `apps/desktop/src/notes.ts` checks a notification: plain text, length limits, and a path that is only `/agent/<key>` or `/run/<id>`.

**Done when.**
- Up to 3 rows under the count, newest ask first: "social: Publish the weekly changelog post?". A click opens that thread, as a notification click does (`semper:open`).
- Nothing in the menu that the Inbox does not show; long text is cut with an ellipsis.
- A bad item from the page is dropped, never shown. Tests for the checks in `apps/desktop/test/`, and for what the page sends in `web/`.

## 3. Settings: Hermes's approval timeout in the connect form

**Why.** Hermes does not tell Semper how long it waits for an approval, so `semper hermes connect --approval-timeout 60s` exists. The Settings form has no such field, so someone who connects from the app gets the 300 s default even when their Hermes waits 60 s.

**Where.** The contract first: an optional field on `ConnectProviderRequest` in `proto/semper/v1/semper.proto`, then `make proto`. The handler in `internal/api` passes it to the Hermes connector; the CLI's rules are in `internal/cli/hermes.go` (`maxApprovalTimeout`, at least 1 s, at most 24 h): use the same check in both places. The form is in `web/src/components/SettingsDialog.tsx`.

**Done when.**
- An optional "Approval timeout" field in Hermes's connect form, empty by default, which means "Hermes's default, 5 minutes".
- The same values are accepted and refused as on the command line, with the same words.
- Tests: the API handler (accepted, refused, empty) and the form.

## 4. `semper doctor`: check the Claude connections

**Why.** `semper doctor` checks the home folder, the database, the keychain and each Hermes profile, then says what to fix. It says nothing about Claude Managed Agents or Claude Code routines, so a revoked key only shows up as a red light later.

**Where.** `internal/cli/doctor.go`: `checkHermes` is the model. `semper claude status` (`internal/cli/claude.go`) already knows how to read the connection; reuse it. Test against `internal/provider/claude/claudemock`, never the real API.

**Done when.**
- With Claude connected, one line per connection: connected and answering, or what is wrong and the command that fixes it. Not connected: one quiet line, not a failure.
- One read per connection, nothing written or sent, the key never printed (it is registered for redaction already: keep it so).
- Table tests for connected, refused key, no network and not connected.

## 5. Drop the deprecated `ApprovalCard` from the API

**Why.** Every ask now comes as an `Ask`. The older `ApprovalCard` on a message (`approval = 7` in `Message`) is still filled and still read in one place, so there are two ways to say the same thing.

**Where.** `proto/semper/v1/semper.proto` (`message ApprovalCard`, `Message.approval`), filled in `internal/api/convert.go`, read in `web/src/components/Thread.tsx` (the ask made "from an older approval card"), and the demo in `web/src/demo/snapshot.ts`.

**Done when.**
- The web reads only `Ask`. A message that has no ask shows as it does today.
- `ApprovalCard` and the field are removed, with `reserved` for the field number and name, so old clients fail loudly rather than misread.
- `make proto` is clean, tests are updated, and an old stored approval still shows its words (`internal/engine` keeps its own `Resolvable`: leave the database alone in this change).

## 6. Try the Linux app on a real PC

**Why.** The Linux AppImage and `.deb` build in CI, but nobody has opened them on a real Linux PC, so the README can only say "built, not opened on a real PC yet".

**Where.** `make desktop-dist` (or the files from the first release), then the demo: `semper serve --provider mock --scenario demo`. Nothing here needs an account.

**Done when.** A comment on the issue says, for one distribution and architecture: whether the AppImage and the `.deb` install and open, whether the demo Inbox shows, whether the tray icon and its count appear, whether a test notification shows (Settings), and whether closing the window keeps Semper in the tray. Problems become their own issues. When it all works, a pull request changes the Linux part of the README's Status row and `STATUS` in `site/check.py` together.

## 7. Try the Windows app on a real PC

**Why.** Same as the Linux app: the Windows installer builds, but nobody has run it.

**Where.** `Semper-<version>-win-x64.exe` from a release or `make desktop-dist`. Then the demo, as above, and `semper doctor`. Nothing here needs an account.

**Done when.** A comment says whether the installer runs with no administrator prompt, the app opens, the demo shows, the tray works and a test notification shows, and what `semper doctor` says. When it all works, a pull request changes the Windows part of the README's Status row and `STATUS` in `site/check.py` together. Never paste a token or a key.
