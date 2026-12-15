# Plex Backup v1.0.2-rc1

Portable backup and migration tool for Plex Media Server on Windows.
One file (`PlexBackup.exe`), no installation, no dependencies.

> Release candidate. 76 automated tests pass (full backup, restore and rollback
> cycles with simulated Windows tools, fault injection, fuzzing, race detection) plus
> browser click-throughs of the window. **It has not yet run on Windows or against a
> real Plex Media Server.** See "Qualification status" below.

## Features

### Backup
- Stops Plex, copies its settings and data, and starts Plex again as soon as the
  copy is finished (only if it was running before).
- Exports the Plex registry settings to a dated `.reg` file (last 8 kept).
- Saves the database as a dated zip version (last 8 kept; change with `-keep`).
- Mirrors the data folder (posters, metadata, plug-ins, codecs) to the backup;
  later runs copy only files that changed.
- Checks database integrity before backing up. If the database is corrupt, good
  versions and the mirror are left untouched, the corrupt copy is saved with a
  `CORRUPT_` prefix, and the backup reports an error.
- Checks free space at the destination before starting.
- Refuses a backup folder that overlaps the Plex data folder (either way, also
  through links), and a folder whose existing `Data` subfolder Plex Backup did not
  create, so a wrong folder choice cannot delete your files.
- Refuses to run if Plex's settings are not in this Windows user's registry, or if
  Plex runs under another account, as a service, or with administrator rights.
- Stops with an error if Plex starts again during the copy.
- Only one backup or restore can use a backup folder at a time (`backup.lock`).
- If the file copy is cut off, the backup folder is marked `BACKUP-INCOMPLETE.txt`
  until a later backup completes.
- Records library paths, drive serial numbers and the Plex version in `DriveMap.json`.
- Optional: logs and crash reports, the Cache folder.
- Every new database version is read back (all checksums) before anything older
  is removed; old versions, registry exports and logs are removed only after the
  whole backup has succeeded.
- Writes `backup-manifest.json` last, only when a backup has fully succeeded: the
  database version, its SHA-256, the integrity result and the registry export.
- A backup is **verified** only when Plex's own SQLite confirmed both databases are
  intact. If that check cannot run, the backup is kept but shown as
  "Completed, not verified". A corrupt database stops the backup.
- Writes the result of every run to `backup-history.log`.

### Automatic backup
- Creates and removes a weekly scheduled task (you choose day and time).
- If the computer is off at that time, the backup runs as soon as possible afterwards.
- If an automatic backup fails, an error window appears on the desktop and stays
  until dismissed.

### Migration
- Drive match check: finds each media drive by serial number, reports whether its
  letter changed and whether every library folder is reachable.
- Drive letter fix: moves a drive back to its old letter (needs administrator). It
  asks first, never touches the Windows system drive, refuses when two drives share a
  serial number (cloned drives), and checks afterwards that the change really
  happened.
  Does nothing if the target letter is in use.
- Checks that network drives are mapped to the same share.

### Restore
- Checks the backup first (library database present, newest database version reads
  back, registry export only touches the Plex key, free space) and changes nothing
  if a check fails.
- Keeps the current installation for an undo: the current Plex settings are saved
  as `Registry\BeforeRestore_<date>.reg` and the current Plex folder is renamed to
  `Plex Media Server.before-restore-<date>` (nothing is deleted).
- Replaces the Plex registry key exactly (no merge of old and new values), copies the
  backup into a fresh Plex folder, and takes the database from the newest database
  version (or the one you choose), then runs Plex's integrity check on it.
- If any step fails, it puts the previous folder and settings back automatically and
  says so; if even that fails, it says exactly what to rename or import by hand.
- Starts Plex afterwards only if it was running before.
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

## Command line

```
PlexBackup.exe                                   (opens the window)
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
| Proof of the last complete backup | | `backup-manifest.json` |

Not backed up: `Updates\` (never); `Cache\` (unless option 9); `Logs\`,
`Crash Reports\`, `Diagnostics\` (unless option 8); the media files themselves and
local posters/subtitles stored next to them.

If Plex's data folder was moved (registry value `LocalAppDataPath`), that location is used.

## Typical use

**Regular backup:** run the exe, open Settings and run the self-test once, then
press Back up now, and schedule the weekly backup in Settings. Put the backup folder on a different physical
drive than Plex.

**Moving to a new computer:** back up on the old machine. On the new machine
install Plex, attach the media drives, run the same exe next to the same `PlexBackup`
folder and press Move to a new PC: check the drives, fix letters if one changed (run the
exe as administrator for that), then restore.
Shut down Plex on the old machine afterwards: two servers with the same identity conflict.

## Known limits

- Must be run as the same Windows user as Plex. Plex running as a service, under
  another account or elevated is detected and refused, not supported.
- A backup or restore cannot be cancelled once started. Closing the window does not
  stop it.
- Plex is stopped while its files are copied; anything playing, recording or
  scanning is interrupted. Plex is asked to close first and forced after 10 seconds.
- The mirror in `Data\` is a single copy that is updated in place. The database and
  registry are versioned; posters and metadata are not. If a backup is cut off,
  `BACKUP-INCOMPLETE.txt` marks the mirror until the next good backup, and a restore
  still takes the database from its last good version.
- A restore needs free space for a second copy of the Plex folder, because the
  current one is kept. Delete `Plex Media Server.before-restore-<date>` once you are
  happy with the restore.
- **The backup contains your Plex account token** (in the `.reg` files). Anyone who
  can read the backup folder can use your Plex account. Keep it on a drive only you
  can read and never share it. Plex Backup does not encrypt it.
- If two drives swapped letters with each other, the fix reports it but does not change them.
- The failure alert is a desktop window. If the scheduled task cannot run at all (for
  example nobody is signed in, or the exe was moved), there is no alert; the window
  warns when the task points to another copy of the exe.
- The exe is unsigned; Windows SmartScreen may warn on first run.
- Files the app creates sit next to the exe: `PlexBackup.json`, the `PlexBackupUI`
  browser profile and `PlexBackup-selftest.txt`. The exe folder must be writable. The
  self-test and the schedule step use the Windows temp folder briefly and clean up.
  The weekly task lives in Windows Task Scheduler.

## Qualification status

| Area | Status |
|---|---|
| Backup, restore, rollback, retention, drive check logic | Tested with simulated `reg`, `robocopy`, `taskkill`, `schtasks` and Plex SQLite |
| Windows API calls (registry, drives, processes, letters, version info) | UNVERIFIED on Windows |
| Real Plex Media Server backup and restore | UNVERIFIED |
| Task Scheduler, desktop alert, Edge window | UNVERIFIED on Windows |
| Earlier report of a Claude sign-in prompt next to the window | UNVERIFIED (not reproduced) |

## Performance

Measured on a 621 MB SQLite database (cloud test machine): building the zipped
database version takes about 13 to 14 s and reading it back about 4.5 s. Since 1.0.2
both happen after Plex has been started again, so Plex's downtime no longer includes
them. Real Windows timings are not yet measured.

## First-run checklist

Worth doing once on each PC, in this order:

Restore and the drive-letter fix belong on a spare PC or a virtual machine with a test
Plex, not on your everyday Plex.

1. Double-click the exe: the black-and-orange window opens, with no other window or
   sign-in prompt appearing next to it.
2. Settings > Run self-test: every line is PASS (WARN on the integrity check is fine
   while Plex is busy). Keep `PlexBackup-selftest.txt`.
3. Back up now to a folder on another drive: Plex stops and starts again, the result
   is "Completed and verified", and the backup folder holds `Data`, `Registry`, `Versions`,
   `DriveMap.json`, `backup-manifest.json`.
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

### 1.0.2-rc1 (2026-12-15, not released)
From a full engineering audit.

Safety (data loss):
- A wrong backup folder can no longer delete files: overlapping folders (also via
  links) and folders with a foreign `Data` subfolder are refused.
- Restore keeps the whole current installation (folder renamed, settings exported)
  and rolls back automatically if any step fails. 1.0.1 kept only the database.
- Restore replaces the Plex registry key exactly instead of merging, and refuses a
  `.reg` file that touches anything outside the Plex key.
- Restore takes the database from a verified database version, not from the mirror,
  which may be half-updated after an interrupted backup.
- Old database versions are removed only after a new one reads back correctly and
  the whole backup has succeeded.

Correctness:
- Backups whose integrity check could not run are shown as "not verified" instead of
  plain "completed"; both databases are checked, not only the main one.
- `backup-manifest.json` records each complete backup.
- Refuses Plex running under another account, as a service, or elevated; refuses to
  back up without Plex's registry settings.
- Detects Plex starting again during the copy.
- Restore starts Plex afterwards only if it was running before.
- A lock left by a crashed run is cleared as soon as that process is gone.
- Drive letter fix asks first, never touches the system drive, refuses ambiguous
  (cloned) serial numbers and checks the result.

Other:
- Plex downtime during a backup is shorter: the database zip is built after Plex is
  back up (about 14 s less per 600 MB of database).
- Scheduled backups run without a console window; the window warns when the weekly
  task points to another copy of the exe.
- Window: stricter local-server checks (Host header, content security policy).
- The exe folder must be writable; otherwise the window says so instead of failing.

### 1.0.1 (2026-12-14)
- Backup and restore stop with a clear message if Plex does not close, instead of
  copying while Plex is still running.
- Plex is asked to close normally first and only forced after 10 seconds.
- Restore first saves the current library as a `_before-restore` database version.
- The window's browser profile now sits next to the exe (portable) instead of the
  temp folder.
- The text menu (`PlexBackup.exe menu`) is removed; the window and the command line
  cover everything it did.

### 1.0.0 (2026-12-12)
First release.
