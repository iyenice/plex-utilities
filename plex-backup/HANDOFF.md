# Plex Backup: handoff pack

Last updated 15 Dec 2026. Current release: **v1.0.0** (15 Dec 2026). At Ilker's request all earlier numbers (1.0.0 of 12 Dec, 1.0.1, and the 1.0.2-rc1 audit candidate) were folded into this single first release; the audit fixes in section 9 are part of it. It was released before any Windows qualification, at his call. 1.0.0 was released 12 Dec 2026; earlier version history was dropped at Ilker's request. 1.0.1 applies the fixes from a Ponytail audit (see section 8). This note has what is needed to pick the project up in a new chat.

---

**22 Dec 2026:** audit and four follow-up fixes are in the code, still numbered 1.0.0 (see `../AUDIT.md`). New since then: `undo-restore` with the journal `RESTORE-UNFINISHED.json` in the backup folder, `recovery_test.go`, normal-rights start of Plex (`startAsUser`), warnings for old backups and a missing drive. Releases cannot be changed from the cloud session (GitHub answers 403).

## 1. What the app is

**Plex Backup** is Ilker's own portable Windows tool (one exe, no install) for backing up and migrating a Plex Media Server that runs on Windows. Main motivation: regular backups first, migration to a new PC second.

It backs up:
- registry settings (`HKCU\Software\Plex, Inc.\Plex Media Server`): server settings, server identity, account token;
- the library database, as dated zip versions (last 8);
- the whole Plex data folder (`%LOCALAPPDATA%\Plex Media Server`: posters, metadata, plug-ins, codecs) as an incremental mirror;
- a drive map (`DriveMap.json`): library paths, drive letter/serial/label, Plex version.

For migration it checks that each media drive (found by serial number) has the same letter on the new PC, can move a drive back to its old letter, and restores.

---

## 2. Current state

| Area | Status |
|---|---|
| Backup engine | Done. Covered by end-to-end tests with simulated Windows tools. |
| Window (design A, black and orange) | Done. Clicked through in a headless browser on Linux. |
| Folder picker, settings, weekly schedule | Done. |
| Self-test | Done. Runs on Windows Server in GitHub Actions. |
| **Real Windows run** | Windows Server with a small real Plex, on every push (`test/windows.ps1`). Not yet on a Windows 10/11 PC with a large library. Audit fixes of 22 Dec 2026: see `../AUDIT.md`. |

**Open issue (unconfirmed):** when Ilker started an early build on ilker-p15, something asked for a "Claude sign-in". He did not send a screenshot. Likely cause: the window starts Edge with a fresh profile, and a browser extension opened its own welcome/sign-in tab. 1.0.0 starts Edge with `--disable-extensions --disable-sync --disable-default-apps`. **Confirm on the PC before calling it fixed.**

The app also blocks direct `.exe` downloads in chat, so builds are sent as a zip.

---

## 3. Decisions Ilker made

- Name: **Plex Backup**. Exe file name `PlexBackup.exe` (no space, safer for the scheduled task).
- Everything in **English**: UI, logs, docs, source.
- UI: **alternative A (dashboard)** from the design canvas "Plex Backup - UI alternatives"; theme **black and orange**.
- Weekly automatic backup; failure notice is a **desktop alert only** (no email or Telegram).
- Wanted: release number, release notes, full feature list (all in README).
- The backup folder must be easy to change (folder picker).

---

## 4. How it is built

Go 1.24, standard library only (no modules to download), cross-compiled from Linux:

```
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o PlexBackup.exe .
go test ./...                 # 54 tests; the end-to-end ones need python3, iconv and sh
go test -race -count=3 ./...
go test -run '^$' -fuzz '^FuzzParseHistory$' -fuzztime 25s .   # six fuzz targets in fuzz_test.go
PLEXBACKUP_NO_WINDOW=1 ./pb   # Linux build: prints the window address instead of opening Edge
```

Files:
- `main.go`: CLI, Plex processes and helpers. `backup.go`, `versions.go` (database zips), `restore.go` (with undo), `drives.go`, `schedule.go`, `safety.go` (lock, folder guards, .reg checks), `selftest.go`.
- `gui.go` + `ui.html`: the window. The exe serves the page on 127.0.0.1 (random port, random token on every request) and opens it with `msedge --app=...`; falls back to the default browser.
- `sys_windows.go`: all Windows API calls (registry, drives, volume letters, file version, message box). `sys_other.go`: stubs so tests run on Linux.
- `main_test.go`, `gui_test.go`, `integration_test.go` (fake `reg`, `robocopy`, `taskkill`, `schtasks`, Plex SQLite), `fuzz_test.go`.

Design points worth knowing:
- Windows-specific calls go through hook variables (`listDrivesFn`, `regKeyExistsFn`, `runningPlexFn`, ...) so tests can replace them.
- Console subsystem exe. With no arguments it detaches the console and opens the window; helper programs then run with `CREATE_NO_WINDOW`. The text menu was removed in 1.0.1.
- The mirror uses `robocopy /MIR` with excluded folders given as full source and destination paths (only top-level `Cache`, `Logs`, `Crash Reports`, `Diagnostics`, `Updates`).
- Database versions include the `-wal`/`-shm` files, because Plex may have to be force-stopped. `stopPlex` asks politely (taskkill without /F), forces after 10 s, and returns an error if Plex is still running after 15 s more; backup and restore then stop before copying.
- Integrity check uses Plex's own `Plex SQLite.exe`; only a definite corruption message blocks a backup.
- Safety: `backup.lock`, `BACKUP-INCOMPLETE.txt`, restore refuses a folder without the library database, backup folder may not be inside the Plex data folder, scheduled start time is never in the past.

---

## 5. Testing done for 1.0.0

- 56 automated Go tests, all passing (adds a Plex-won't-stop test, a polite-then-forced close test, and before-restore copy checks).
- End-to-end cycles with simulated tools: backup, change, backup, wipe, restore, database rollback, corrupt database, interrupted copy, moved drive letters, schedule with fallback, self-test, backup driven through the window's API.
- Fuzzing: six targets, about 1.4 million inputs, no failures.
- Race detector x3 and 15 shuffled repeats: clean.
- 600 MB database version round trip.
- Browser click-through of the window: dashboard, backup, restore dialog, settings, folder picker; no console errors.

Not possible in the cloud sandbox: running the exe. Wine crashes on start there, and GitHub downloads of other Wine builds are blocked.

---

## 6. Next steps (in order)

1. Get approval for Windows qualification. Nothing of Plex Backup has run on Windows yet. Non-destructive first: `PlexBackup.exe selftest` on ilker-p15 (reads the real Plex, changes nothing). Destructive steps (restore, drive-letter change, real backup+restore cycle) only on a disposable Windows VM or spare PC with a test Plex, never on his production Plex.
2. Work through the README "First-run checklist" and "Qualification status" table; fix what fails.
3. Fix what Windows qualification finds and ship it as 1.0.1.

Ideas not started: cancel button for a running task, native Windows folder dialog, swapping two drive letters automatically.

---

## 7. Where things are

- **GitHub:** public repo https://github.com/iyenice/plex-utilities, branch `plex-utilities` (default), folder `plex-backup/`. Releases (15 Dec 2026): `plex-backup-v1.0.0` with `PlexBackup-1.0.0.zip` (exe SHA-256 `2758da9e…a4c767`) and `missing-seasons-v1.0.0` with `Missing.Seasons.html`, both on commit `4f3c403`. Older releases `plex-backup-v1.0.1` and `missing-seasons-v1.2.1` (commit `053340d`) still exist unless Ilker asked to remove them. The cloud session cannot create releases or push tags through the API, so releases are made in the github.com release form in the built-in browser on ilker-p15: files are pushed to a temporary `release-assets` branch, attached from there, and the branch is deleted afterwards.
- Build the exe from source (section 4); built exes are not committed to the branch, only attached to releases.
- Full feature list, backup layout, known limits and release notes: `plex-backup/README.md`.

---

## 8. Ponytail audit (14 Dec 2026)

Ilker asked for the Ponytail ruleset ("lazy senior dev", github.com/DietrichGebert/ponytail) to be used; it is not installed in the cloud session, so its audit was followed by hand over the whole repo. Findings and status, all fixed in Plex Backup 1.0.1 / Missing Seasons 1.2.1:

1. Backup/restore continued when Plex did not stop (e.g. Plex as a Windows service). Fixed: they stop with an error and copy nothing.
2. Restore discarded the current library irreversibly. Fixed: a `PlexDB_<date>_before-restore.zip` version is saved first (counts toward the 8 kept versions).
3. Edge window profile lived in `%TEMP%`, against the portable rule. Fixed: `PlexBackupUI` next to the exe.
4. Missing Seasons kept the Plex token in localStorage, which all `file://` pages share in Chrome/Edge. Fixed: token in sessionStorage (one sign-in per tab session); old shared token deleted on load.
5. Missing Seasons had no tests in the repo. Fixed: `missing-seasons/test/compare.test.mjs` (node --test, no packages).
6. Plex was always force-killed. Fixed: polite close first.
7. Text menu duplicated the window. Removed.

---

## 9. Engineering audit (15 Dec 2026, released as 1.0.0)

Ilker asked for a full audit (backup integrity, restore safety, SQLite, robocopy, registry, drive letters, scheduling, security, portability, performance), Ponytail style, no history rewrite, no publishing. Developed on top of `656c947`, then released as 1.0.0 on the `plex-utilities` branch.

Confirmed defects fixed (severity, root cause):
- P0 Wrong backup folder could delete files: `/MIR` into `<dest>\Data` even if that folder was the user's own. Now refused unless the folder is a Plex Backup (or `Data` is empty); overlap with the Plex folder is checked both ways with links resolved.
- P0 Restore had no real rollback: it imported the registry (merge) and `/MIR`ed into the live Plex folder; on failure Plex was left half-restored. Now: export current key to `Registry\BeforeRestore_<stamp>.reg`, rename current folder to `<dir>.before-restore-<stamp>`, `reg delete` + `reg import` (exact key), copy into a fresh folder, database from the newest verified zip, integrity check; any failure renames back and re-imports automatically.
- P0 `.reg` from a backup was imported unchecked. `validateReg` now accepts only sections under `HKEY_CURRENT_USER\Software\Plex, Inc.\Plex Media Server`, no deletions (fuzzed).
- P0 Rotation could remove a good version right after writing an unverified one. Zip is now read back (CRCs + SHA-256) and pruning happens only after the whole backup succeeds.
- P1 Restore used the mirror's database, which an interrupted backup can leave half-copied. Now uses the newest verified zip.
- P1 Integrity "unknown" was reported as plain success, and only the main DB was checked. Both DBs checked; history `OK verified` / `OK not verified (...)`; `backup-manifest.json` written last.
- P1 Plex under another account/service/elevated was not detected (wrong or missing data could be backed up). `plexForeign()` compares process token SIDs; backup also requires the Plex registry key.
- P1 Plex restarting during the copy went unnoticed. Checked after the mirror.
- P1 Restore always started Plex, and left it stopped on early failures. Now restarts only if it was running, also after rollback.
- P1 Drive fix ran from the window without confirmation, could pick one of two cloned drives, could touch the system drive, and trusted the API's success. All fixed.
- P1 Stale `backup.lock` blocked runs for 12 h after a crash. Now cleared when the recorded PID is gone.
- P2 Plex downtime included zipping and verifying the DB (about 18 s per 600 MB). The zip is now built from the finished mirror after Plex restarts.
- P2 Scheduled run showed a console window; window did not warn when the task runs another exe copy; GUI log pipe could block on a very long line; no Host/CSP checks; unwritable exe folder not reported. All fixed.

Not changed on purpose: robocopy flags (`/MIR /XJ /R:1 /W:1 /MT:16`); no encryption of backups (documented that the `.reg` holds the Plex token; ACL changes would break restore on a new PC with a different SID); no cancel button.

Testing: 76 Go tests (18 new safety regressions: foreign Data folder, overlap incl. symlink, registry/account refusal, manifest + verified history, Plex restart during copy, no rotation on failure, zip damage, tampered `.reg`, restore rollback on copy and import failure, verified-zip DB on restore, running-state preservation, stale lock, drive-fix guards, window Host/CSP/confirm, schedule exe check, restart-before-zip), 7 fuzz targets, race x2, 10 shuffled rounds, 600 MB round trip, browser click-through. Fake `reg` now writes UTF-16 with BOM and models delete/import like reg.exe.

Since 2026-12-22 `test/windows.ps1` tests most of this on real Windows with a real Plex (GitHub Actions). The rest of this line is the older list. UNVERIFIED (needs Windows): every Windows API call incl. the new token/SID check and `processAlive`, Task Scheduler, alerts, Edge window, the Claude sign-in report, real Plex backup/restore, timings.

