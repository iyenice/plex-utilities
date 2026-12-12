# Plex Backup: handoff pack

Last updated 10 Dec 2026. Current build: **v1.0.0-rc1** (release candidate). This note has what is needed to pick the project up in a new chat.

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
| **Real Windows run** | **Not done.** No part of the exe has completed a run on Windows. This is the only gate between rc1 and 1.0.0. |

**Open issue (unconfirmed):** when Ilker started v0.11 on ilker-p15, something asked for a "Claude sign-in". He did not send a screenshot. Likely cause: the window starts Edge with a fresh profile, and a browser extension opened its own welcome/sign-in tab. rc1 starts Edge with `--disable-extensions --disable-sync --disable-default-apps`. **Confirm on the PC before calling it fixed.**

The app also blocks direct `.exe` downloads in chat, so builds are sent as a zip.

---

## 3. Decisions Ilker made

- Name: **Plex Backup**. Exe file name `PlexBackup.exe` (no space, safer for the scheduled task).
- Everything in **English**: UI, logs, docs, source.
- UI: **alternative A (dashboard)** from the design canvas "Plex Backup - UI alternatives"; theme **black and orange**.
- Weekly automatic backup; failure notice is a **desktop alert only** (no email or Telegram).
- Wanted: release number, release notes, full feature list (all in README).
- The backup folder must be easy to change (folder picker added in 0.12.0).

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
- `main.go`: engine (backup, restore, drive check, schedule, self-test), console menu, CLI.
- `gui.go` + `ui.html`: the window. The exe serves the page on 127.0.0.1 (random port, random token on every request) and opens it with `msedge --app=...`; falls back to the default browser.
- `sys_windows.go`: all Windows API calls (registry, drives, volume letters, file version, message box). `sys_other.go`: stubs so tests run on Linux.
- `main_test.go`, `gui_test.go`, `integration_test.go` (fake `reg`, `robocopy`, `taskkill`, `schtasks`, Plex SQLite), `fuzz_test.go`.

Design points worth knowing:
- Windows-specific calls go through hook variables (`listDrivesFn`, `regKeyExistsFn`, `runningPlexFn`, ...) so tests can replace them.
- Console subsystem exe. With no arguments it detaches the console and opens the window; helper programs then run with `CREATE_NO_WINDOW`. `PlexBackup.exe menu` gives the text menu.
- The mirror uses `robocopy /MIR` with excluded folders given as full source and destination paths (only top-level `Cache`, `Logs`, `Crash Reports`, `Diagnostics`, `Updates`).
- Database versions include the `-wal`/`-shm` files, because Plex is force-stopped.
- Integrity check uses Plex's own `Plex SQLite.exe`; only a definite corruption message blocks a backup.
- Safety: `backup.lock`, `BACKUP-INCOMPLETE.txt`, restore refuses a folder without the library database, backup folder may not be inside the Plex data folder, scheduled start time is never in the past.

---

## 5. Testing done for rc1

- 54 automated tests, all passing; 78% statement coverage (the rest is Windows API code, the console menu and `main`).
- End-to-end cycles with simulated tools: backup, change, backup, wipe, restore, database rollback, corrupt database, interrupted copy, moved drive letters, schedule with fallback, self-test, backup driven through the window's API.
- Fuzzing: six targets, about 1.4 million inputs, no failures.
- Race detector x3 and 15 shuffled repeats: clean.
- 600 MB database version round trip.
- Browser click-through of the window: dashboard, backup, restore dialog, settings, folder picker; no console errors.

Not possible in the cloud sandbox: running the exe. Wine crashes on start there, and GitHub downloads of other Wine builds are blocked.

---

## 6. Next steps (in order)

1. **Run the self-test on Windows** (Settings > Run self-test, or `PlexBackup.exe selftest`) and read `PlexBackup-selftest.txt`. ilker-p15 has been linked to chats before; a sandbox folder plus screen control worked for SRT Cleaner QA.
2. Confirm the window opens cleanly (no sign-in prompt) with rc1.
3. Work through the nine-step checklist "Before 1.0.0 final" in the README. Restore and the drive-letter fix only on a machine or drive where it does not matter.
4. Fix whatever fails, rebuild, re-run `go test ./...`.
5. Rename the build to 1.0.0 when the checklist passes.

Ideas not started: Browse via a native Windows folder dialog, a silent (no console) scheduled run, swapping two drive letters automatically, a backup of the current Plex data before a restore.

---

## 7. Where things are

- Latest build and source were delivered in chat as `PlexBackup-1.0.0-rc1.zip` (exe, README, SHA256) and `PlexBackup-source.zip`. **Keep the source zip**; the cloud workspace is temporary.
- SHA-256 of the rc1 exe: `9beaa1ded8199c22a03b5778a66426e8e6bd60a9d62140de83a6a63dc0c32f5d`
- Design canvas: "Plex Backup - UI alternatives" (three light mockups; the built window is A in black and orange).
- Full feature list, backup layout, known limits and release notes 0.1.0 to 1.0.0-rc1: `README.md` inside the zip.
