# Plex Backup: handoff pack

Last updated 10 Dec 2026. Current build: **v1.0.1** (14 Dec 2026). 1.0.0 was released 12 Dec 2026; earlier version history was dropped at Ilker's request. 1.0.1 applies the fixes from a Ponytail audit (see section 8). This note has what is needed to pick the project up in a new chat.

---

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
| Self-test | Done. Not yet run on Windows. |
| **Real Windows run** | **Not confirmed.** Released as 1.0.0 at Ilker's call before a confirmed run on Windows. First thing to check if anything misbehaves. |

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
- `main.go`: engine (backup, restore, drive check, schedule, self-test) and CLI.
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

1. **Run the self-test on Windows** (Settings > Run self-test, or `PlexBackup.exe selftest`) and read `PlexBackup-selftest.txt`. ilker-p15 has been linked to chats before; a sandbox folder plus screen control worked for SRT Cleaner QA.
2. Confirm the window opens cleanly (no sign-in prompt) with 1.0.0.
3. Work through the nine-step checklist "Before 1.0.0 final" in the README. Restore and the drive-letter fix only on a machine or drive where it does not matter.
4. Fix whatever fails, rebuild, re-run `go test ./...`.
5. Rename the build to 1.0.0 when the checklist passes.

Ideas not started: Browse via a native Windows folder dialog, a silent (no console) scheduled run, swapping two drive letters automatically, a backup of the current Plex data before a restore.

---

## 7. Where things are

- **GitHub:** public repo https://github.com/iyenice/plex-utilities, branch `plex-utilities` (default), folder `plex-backup/`. Releases (14 Dec 2026): `plex-backup-v1.0.1` with `PlexBackup-1.0.1.zip` (exe SHA-256 `bd00da09…64e7fe`) and `missing-seasons-v1.2.1` with `Missing.Seasons.html`, both on commit `053340d`. The cloud session cannot create releases or push tags through the API, so they were made in the github.com release form in the built-in browser on ilker-p15: files were pushed to a temporary `release-assets` branch, attached from there, and the branch was deleted afterwards. Missing Seasons is in `missing-seasons/`. New Plex tools go in the same repo, one folder each.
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

