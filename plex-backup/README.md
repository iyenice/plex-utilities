# Plex Backup v1.0.0-rc1

Portable backup and migration tool for Plex Media Server on Windows.
One file (`PlexBackup.exe`), no installation, no dependencies.

> Status: release candidate. 54 of 54 automated tests pass, including full
> backup -> change -> backup -> disaster -> restore cycles compared file by file,
> 1.4 million fuzzed inputs, race-detector runs and browser click-throughs of the
> window. The Windows helper programs were simulated in those tests. The exe has
> NOT yet completed a run on a real Windows machine; see "Before 1.0.0 final".

## Features

### Backup
- Stops Plex, backs up, and starts Plex again.
- Exports the Plex registry settings to a dated `.reg` file (last 8 kept).
- Saves the database as a dated zip version (last 8 kept; change with `-keep`).
- Mirrors the data folder (posters, metadata, plug-ins, codecs) to the backup;
  later runs copy only files that changed.
- Checks database integrity before backing up. If the database is corrupt, good
  versions and the mirror are left untouched, the corrupt copy is saved with a
  `CORRUPT_` prefix, and the backup reports an error.
- Checks free space at the destination before starting.
- Refuses a backup folder inside the Plex data folder.
- Only one backup or restore can use a backup folder at a time (`backup.lock`).
- If the file copy is cut off, the backup folder is marked `BACKUP-INCOMPLETE.txt`
  until a later backup completes.
- Records library paths, drive serial numbers and the Plex version in `DriveMap.json`.
- Optional: logs and crash reports, the Cache folder.
- Writes the result of every run to `backup-history.log`.

### Automatic backup
- Creates and removes a weekly scheduled task (you choose day and time).
- If the computer is off at that time, the backup runs as soon as possible afterwards.
- If an automatic backup fails, an error window appears on the desktop and stays
  until dismissed.

### Migration
- Drive match check: finds each media drive by serial number, reports whether its
  letter changed and whether every library folder is reachable.
- Drive letter fix: moves a drive back to its old letter (needs administrator).
  Does nothing if the target letter is in use.
- Checks that network drives are mapped to the same share.

### Restore
- Restores the registry and the data folder, then starts Plex.
- Can roll the database back to any saved version.
- Runs the drive check first; if there are problems it asks before touching anything.
- Warns if the installed Plex is older than the version the backup came from.
- Refuses to restore from a folder that has no Plex library database, and asks first
  when the last backup did not finish. A refused restore changes nothing.

### Self-test
- Verifies the Windows-specific functions on your machine without changing
  anything: does not stop Plex, does not touch the real backup, cleans up after itself.
- Saves a report as `PlexBackup-selftest.txt` next to the exe.

## The window

Double-click `PlexBackup.exe`. A window opens with:

- three status cards: last backup, next backup, database versions;
- **Back up now**, **Restore** and **Move to a new PC**;
- a live output panel while a task runs;
- the backup history, with the reason for any failure;
- **Change** next to the backup folder: pick another folder or drive;
- **Settings**: backup folder, versions to keep, logs/Cache options, weekly
  schedule, and the self-test.

The window is served by the exe itself on this computer only (127.0.0.1, random
port, protected by a one-time key) and shown as an app window through Microsoft
Edge; if Edge is missing it opens in the default browser. Settings are saved as
`PlexBackup.json` next to the exe. The exe exits shortly after the window closes.

## Text menu

`PlexBackup.exe menu` opens the earlier console menu:

| Key | Action |
|-----|--------|
| 1 | Back up now |
| 2 | Schedule weekly backup |
| 3 | Remove weekly backup |
| 4 | Check drive match |
| 5 | Fix drive letters (run as administrator) |
| 6 | Restore |
| 7 | Change backup folder |
| 8 | Include logs and crash reports (toggle) |
| 9 | Include Cache folder (toggle) |
| T | Self-test (changes nothing) |
| 0 | Exit |

## Command line

```
PlexBackup.exe                                   (opens the window)
PlexBackup.exe menu
PlexBackup.exe backup     [-dest DIR] [-keep 8] [-logs] [-cache] [-norestart] [-notify]
PlexBackup.exe schedule   [-dest DIR] [-day 7] [-time 04:00] [-keep 8] [-logs] [-cache]
PlexBackup.exe unschedule
PlexBackup.exe check      [-dest DIR]
PlexBackup.exe fix        [-dest DIR]          (administrator)
PlexBackup.exe restore    [-dest DIR] [-version PlexDB_....zip] [-yes] [-norestart]
PlexBackup.exe selftest   [-notify]
PlexBackup.exe version
```

Without `-dest`, the `PlexBackup` folder next to the exe is used.

## What is backed up

| Data | Source | In the backup |
|------|--------|---------------|
| Server settings, server identity, account token | `HKCU\Software\Plex, Inc.\Plex Media Server` | `Registry\PlexMediaServer_<date>.reg` |
| Database (libraries, watch state, collections, playlists, manual edits) | `%LOCALAPPDATA%\Plex Media Server\Plug-in Support\Databases\com.plexapp.plugins.library.db`, `...library.blobs.db` and their `-wal`/`-shm` files | `Versions\PlexDB_<date>.zip` |
| Everything else in the data folder: `Metadata\` (posters, art), `Media\` (thumbnails, previews), `Plug-in Support\`, `Plug-ins\`, `Scanners\`, `Codecs\` | `%LOCALAPPDATA%\Plex Media Server\` | `Data\` (mirror) |
| Library names and paths, drive letter/serial/label/size, network share paths, Plex version | database and Windows | `DriveMap.json` |
| Copy logs | | `Logs\backup_<date>.log` (last 10) |
| Result of every run | | `backup-history.log` |

Not backed up: `Updates\` (never); `Cache\` (unless option 9); `Logs\`,
`Crash Reports\`, `Diagnostics\` (unless option 8); the media files themselves and
local posters/subtitles stored next to them.

If Plex's data folder was moved (registry value `LocalAppDataPath`), that location is used.

## Typical use

**Regular backup:** run the exe, open Settings and run the self-test once, then
press Back up now, and schedule the weekly backup in Settings. Put the backup folder on a different physical
drive than Plex.

**Moving to a new computer:** back up on the old machine (`1`). On the new machine
install Plex, attach the media drives, run the same exe next to the same `PlexBackup`
folder and press Move to a new PC: check the drives, fix letters if one changed (run the
exe as administrator for that), then restore.
Shut down Plex on the old machine afterwards: two servers with the same identity conflict.

## Known limits

- Must be run as the Windows user that runs Plex; the settings live in that user's registry.
- If two drives swapped letters with each other, the fix reports it but does not change them.
- The failure alert is a desktop window only. It closes by itself after 12 hours;
  the result stays in `backup-history.log`. If the task never runs (for example
  nobody is signed in), there is no alert.
- Plex is stopped during a backup; anything playing, recording or scanning is interrupted.
- The mirror in `Data\` is a single copy. Only the database and registry are versioned.
- The `.reg` files contain the Plex account token; do not share the backup folder.
- The exe is unsigned; Windows SmartScreen may warn on first run.
- The window uses its own small Microsoft Edge profile in the temp folder
  (`%TEMP%\PlexBackupUI`). It can be deleted at any time.
- The registry is restored before the files. If the file copy then fails, run the
  restore again; the settings are already in place.
- If a backup is cut off by a power loss, `backup.lock` stays for up to 12 hours and
  blocks new runs; delete the file to continue sooner.

## Before 1.0.0 final

Everything below needs a real Windows PC with Plex Media Server. Tick each one off;
1.0.0 is this same build once they all pass.

1. Double-click the exe: the black-and-orange window opens, with no other window or
   sign-in prompt appearing next to it.
2. Settings > Run self-test: every line is PASS (WARN on the integrity check is fine
   while Plex is busy). Keep `PlexBackup-selftest.txt`.
3. Back up now to a folder on another drive: Plex stops and starts again, the result
   is "Completed", and the backup folder holds `Data`, `Registry`, `Versions`,
   `DriveMap.json`.
4. Open `DriveMap.json`: your libraries, drive letters and Plex version are listed.
5. Back up a second time: it finishes much faster and a second `PlexDB_*.zip` appears.
6. Settings > Schedule weekly backup: the task "Plex Backup" appears in Windows Task
   Scheduler, and no backup starts by itself right after scheduling.
7. Move to a new PC > Check: every drive and library folder shows [OK].
8. Restore, on a machine where losing the Plex setup does not matter: Plex comes back
   with libraries, watch state and posters.
9. Drive letter fix, on a spare or USB drive only: change its letter in Disk Management,
   run the exe as administrator, Fix puts it back.

## Release notes

### 1.0.0-rc1 (2026-12-10)
Release candidate after a full review and test pass.

Fixed:
- Scheduling a weekly backup for a time that had already passed today could make
  Windows run a backup immediately. The first run is now always in the future.
- The window could be joined by a browser extension's own welcome or sign-in tab,
  because it started in a fresh browser profile. Extensions, sync and bundled apps are
  now switched off for the window. (Likely cause of a reported sign-in prompt; not yet
  confirmed on the PC where it happened.)
- Free-space check on network (UNC) backup folders.

Added safety:
- Restore refuses a folder without a Plex library database instead of emptying Plex.
- Restore checks that the chosen database version exists before changing anything.
- An interrupted file copy marks the backup as incomplete; restore asks (or refuses,
  from the window) until a backup completes.
- A lock prevents two backups or restores on the same folder at once.
- The backup folder may not be inside the Plex data folder.
- A relative backup folder is turned into a full path.

Testing:
- 54 automated tests (was 37), including end-to-end cycles with simulated Windows tools.
- Six fuzz targets, about 1.4 million inputs, no failures.
- Race detector and 15 randomised-order repeats: clean.
- 600 MB database version round trip.

### 0.12.0 (2026-12-09)
- Folder picker: "Change" next to the backup folder on the main screen and "Browse" in
  Settings. It can create a `PlexBackup` folder inside the folder you choose and marks
  folders that already hold a backup.

### 0.11.1 (2026-12-09)
- Black and orange theme for the window.

### 0.11.0 (2026-12-09)
- New window (dashboard layout): status cards, Back up now, Restore, Move to a new PC,
  live output, history and Settings. Double-clicking the exe now opens it.
- The console menu moved to `PlexBackup.exe menu`. Command-line use is unchanged.
- Settings are remembered in `PlexBackup.json` next to the exe.
- Restore from the window stops on drive or version problems unless "restore anyway" is ticked.
- Helper programs run hidden in window mode (no console windows flashing).
- Test suite extended to 36 tests.

### 0.10.0 (2026-12-09)
- Everything is in English: menu, messages, logs, documentation, source.
- New self-test (`T` / `selftest`) that verifies the Windows-specific parts on the
  real machine without changing anything.
- Fixed: reading the Plex version from the exe used a wrong query and would have
  returned nothing.
- Corrupt database copies are now named `CORRUPT_PlexDB_<date>.zip`.
- Day names for scheduling accept 1-7 or English names.
- Test suite extended to 28 tests.

### 0.9.1 (2026-12-09)
- Desktop error window when an automatic backup fails (`-notify`).

### 0.9.0 (2026-12-09)
- Database integrity check before backup; a corrupt database never replaces good versions.
- Free-space check at the destination.
- Plex version recorded in the backup; warning when restoring onto an older Plex.
- A missed weekly backup runs as soon as the computer is back on.
- Version number shown in the menu and by `version`.

### 0.8.0 (2026-12-09)
- Renamed to Plex Backup; default backup folder `PlexBackup`.
- Dated database versions (last 8) and version choice on restore.
- Weekly automatic backup: schedule and remove.
- `backup-history.log`.

### 0.7.0 (2026-12-09)
- First single-file exe: menu, backup, drive match check, letter fix, restore.
- Options for logs and Cache.

### 0.2.0 / 0.1.0 (2026-12-09)
- PowerShell scripts: backup, drive map, drive match check.
