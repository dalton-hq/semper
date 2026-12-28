# tools/rename

The sweep that renames the product from Orus to Semper (DECISIONS 070). It changes every tracked text file and path, then regenerates the API code. It runs again on a newer tree, and a second run finds nothing to do.

```
make rename           # the sweep: python3 tools/rename/rename.py
make rename-check     # what it would change, without writing; exits 1 if anything
make rename-test      # its tests (also in make check)
```

Python 3 standard library only. Run it on a clean tree, so the commit holds the sweep and nothing else.

## What it changes

- `Orus`, `orus` and `ORUS` as words or parts of identifiers: `OrusService`, `useOrus`, `orusv1`, `ORUS_HOME`, `RUN_TRIGGER_ORUS`, `orus-receipt`. Words that only contain the name, such as chorus, stay.
- "an Orus" becomes "a Semper".
- The sentence about what the old name meant (`PHRASES` in the script).
- Paths: `cmd/orus` to `cmd/semper`, `proto/orus/v1/orus.proto` to `proto/semper/v1/semper.proto`, `orus-*` assets to `semper-*`. When the new file already exists (art drawn by `tools/brand`), the old one is deleted. Art moved without a new drawing is listed at the end.
- The receipt skill's pinned hash in `internal/receipt/skill_test.go` is set to the swept skill's hash (`PINS`).
- Then `make proto` regenerates `gen/` and `web/src/gen/` (the old folders are deleted first), and `make fmt` realigns Go.

## What it keeps, and how it tells history from the present

- **DECISIONS rows and PROGRESS entries.** A table line in `docs/DECISIONS.md` that starts with `| <number> |`, and everything in `PROGRESS.md` under a `## <yyyy-mm-dd>` heading, record what was true on that date, in the name of the time: Perch, Oru, Orus. They are never rewritten. The title and introduction of both files are the present and are swept.
- **Lines marked `rename:keep`.** Compatibility code marks the former names it still reads: the old home and database, the old environment variables, the old receipt marker, the old keychain service, the old cookie and storage prefix, the old app names.
- **Lines that already name both** the old and the new name. They talk about the rename itself.
- **Files not edited by hand:** generated code (`gen/`, `web/src/gen/`), lockfiles and `go.sum`, shipped migrations (`internal/store/migrations`: databases on disk were made from them as they are), and this folder.

Every kept line that still names Orus is printed at the end, so a person can read them once.

## Running it on a newer m1

The rename is five commits on the trial branch: this tool, the compatibility code, the brand art, the sweep, then the screenshots and the PROGRESS entry. Pick the first three by their subjects; make the sweep again; then pick or redo the last.

```
git switch -c semper m1
git cherry-pick <"Add tools/rename..."> <"Keep reading what Orus left behind..."> <"Draw the Semper wordmark...">
make rename-check        # what it will do
make rename              # the sweep: moves, rewrites, make proto, make fmt
make check && make desktop-app
git add -A && git commit -m "Rename Orus to Semper everywhere (DECISIONS 070)"
git cherry-pick <"Finish the rename...">   # or retake docs/images/inbox.png and thread.png from the demo
```

`make rename-check` after the commit must say nothing would change.

If a cherry-pick conflicts, keep both sides: the compatibility code only adds. New code on m1 that reads a variable, a storage key, a keychain item or the home is covered by the compatibility code without changes, as long as it uses the current names. A new place that stores the name itself (a new marker, a new cookie, a new stored word) needs its own former name on a `rename:keep` line and a test.

If the sweep stops because an old and a new text file both exist, merge them by hand and run it again. To throw a sweep away and start again, use `git reset --hard && git clean -fd`: the sweep stages its moves, so `git checkout .` alone keeps them.
