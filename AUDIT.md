# Audit register

Independent audit of all six tools, 22 December 2026, on top of commit `560e2ce`.
Update this file when an item changes state; don't delete rows.

**Verdict: GO.** Released again on 22 December 2026 as 1.0.0, after the Windows test passed on
this code (57 of 57, run 51056179390 on `2d2d18f`). First use on a Windows 10/11 PC with a large library is
still unproven: do the README "First-run checklist" once. All earlier downloads were removed;
copies of Plex Backup from before that date are a NO-GO: they contain PB-01, PB-02, PB-03 and
PB-11, which can lose or lock away data.

How things were checked, in falling order of strength:

- **WIN**: ran on real Windows Server with a real, small Plex (GitHub Actions runs 50912957385 on `560e2ce`, 50941041677 on `c6c96fd`, 50947868440 on `2962184`, 50955441201 on `33c6353`, 51043996274 on `adfc1cc` and 51056179390 on `2d2d18f`).
- **SIM**: automated test on Linux with simulated Windows tools or simulated Plex servers. The test failed before the fix and passes after it.
- **FAULT**: the fix was broken on purpose and the tests noticed.
- **READ**: read in the code only.

No test has run on a physical Windows 10/11 PC, or with a large real library.

## Confirmed defects found in this audit (all fixed here)

P0 = certain data loss, P1 = data loss or no usable backup in a plausible case, P2 = wrong or misleading result, P3 = minor. Confidence is high for all: each was reproduced.

| ID | Sev | Where | What happened | Root cause | Fix | Evidence | Status |
|---|---|---|---|---|---|---|---|
| PB-01 | P1 | `main.go` doBackup, `lastServerID` | Reinstalled or different Plex: the next (weekly) backup replaced the good backup | No check which server a folder belongs to | Refuses another server's folder, and an empty Plex over a backup that has libraries | SIM, FAULT | Fixed; other server refused on WIN, empty Plex SIM only |
| PB-02 | P1 | `main.go` `filesIn` | Backup folder with `[ ]` in its path: backup says OK, restore finds nothing, old files never pruned | `filepath.Glob` reads `[ ]` as a pattern | List and match names instead | SIM, FAULT | Fixed, WIN |
| PB-03 | P1 | `main.go` `taskArgs` | Backup to a whole drive (`E:\`): the weekly backup never ran properly, without an alert | `"E:\"` escapes the closing quote | Double the last backslash | SIM, FAULT | Fixed; task text correct on WIN, a run to a whole drive not tried |
| PB-11 | P1 | `main.go` `isBackupFolder` | A folder of yours holding `Versions` and `Data` was taken for a backup; files in `Data` were deleted | A folder name counted as proof | Needs a file that Plex Backup wrote | SIM, FAULT | Fixed |
| PB-04 | P2 | `main.go` `normalPriority` | After the weekly backup Plex kept running at low CPU and disk priority | Windows tasks default to priority 7; children inherit it | Task priority 4 | SIM, FAULT (task text only) | Fixed, WIN |
| PB-05 | P2 | `main.go` `linkedDirs` | `Metadata` moved to another disk by a link was left out, yet "verified" | robocopy `/XJ` skips links, silently | Named in the result and on restore; not called verified | SIM, FAULT | Fixed, WIN |
| PB-06 | P2 | `main.go` doBackup | "Verified" was about the original, never the copy | Only the source was checked | Checks the copy; a bad copy is copied again next time | SIM, FAULT | Fixed; good copy on WIN, damaged copy SIM only |
| PB-07 | P2 | `gui.go` `currentSchedule` | Weekly task kept the old folder after you changed it, window said all fine | Task settings never compared | Window says the task is outdated | SIM, FAULT | Fixed |
| PB-10 | P2 | `main.go` `prune`, `LastChecked` | Eight backups that couldn't be checked pushed out the last checked database | Pruning by date only | Last checked version is always kept | SIM, FAULT | Fixed |
| PB-08 | P3 | `main.go` `driveRoot` | `E:` meant "current folder on E:" | Windows path rule | Read as `E:\` | SIM, FAULT | Fixed |
| PB-09 | P3 | `main.go` `acquireLock`, `sys_windows.go` | Lock from another PC or account was removed | Process looked up on this PC only | Lock names the PC; "access denied" means alive | SIM, FAULT | Fixed; another PC or account SIM only |
| PB-12 | P3 | `main.go` `createTask` | Two runs at once could swap weekly tasks (made tests fail at random: 6 of 18 runs under load, 0 of 24 after) | One fixed temp file name | Unique name | SIM | Fixed |
| PB-13 | P2 | `acquireLock` | After a power cut, "another backup is already using this folder" for up to 12 hours, also for Undo restore. The reverse too: a run of more than 12 hours lost its lock | Windows gives a dead program's number to another one; locks were dropped by age alone | The lock's writer must have started before the lock; a living writer keeps it however long it takes | SIM, FAULT | Fixed, WIN |
| PB-14 | P2 | `gui.go` `currentSchedule` | "Check schedule" never went away if the folder was typed with a `\` at the end (came with PB-07) | Two spellings of one folder compared | One spelling (`cleanDest`) | SIM, FAULT | Fixed |
| PB-15 | P3 | `gui.go` `browse` | Folder picker called any folder with `Versions` inside a backup (left over from PB-11) | Rule existed twice | Same rule as the backup | SIM, FAULT | Fixed |
| PB-16 | P3 | `gui.go` `saveSettings` | A power cut while saving could empty the settings, so the backup folder fell back to the default | Written in place | Replaced in one step; new database versions are flushed to disk before old ones go | SIM, FAULT | Fixed |
| PB-17 | P2 | `sys_windows.go` `keepAwake` | The PC could go to sleep during a night backup and leave Plex stopped | Nothing told Windows to stay awake | Kept awake during backup, restore and undo; the screen may turn off | SIM, FAULT | Fixed, WIN |
| PB-18 | P2 | `buildTaskXML` | Windows ended a weekly backup after 12 hours, with Plex stopped | Time limit in the task | 72 hours | SIM, FAULT | Fixed |
| PB-19 | P3 | `robocopyArgs` | On NAS boxes that round file times, a weekly backup could copy everything again, with Plex stopped | The copy tool compared times exactly | Two seconds of tolerance (`/FFT`) | FAULT (option only); reports from NAS users. **Not reproduced**: first claimed for exFAT disks too, but WIN shows Windows copies nothing again there, with or without the option | Fixed as a precaution, no NAS tested |
| PB-20 | P2 | `doBackup`, `preCopyArgs` | Plex was stopped for the whole first copy, hours for a big library | Everything was copied after stopping Plex | All but the live databases is copied first, while Plex runs; the mirror afterwards sets differences right | SIM, FAULT | Fixed, WIN |
| PB-21 | P3 | `damagedMark` | On FAT and exFAT the mark that makes a damaged copy be replaced could not be set (came with PB-06) | Date before 1980 | A date those disks can store | SIM (date only) | Fixed |
| PB-22 | P2 | `dirSize`, `doRestore` | Plex folder itself moved to another disk by a link: the free-space check before a backup saw almost nothing to copy, and a restore put the whole library on the old (small) disk without a word, after measuring the wrong one | The link was not followed when counting; free space was asked behind the link | Counted through the link; a restore names the link and measures the disk it writes to | SIM, FAULT | Fixed, WIN (backup and restore through a junction; the full disk SIM only) |
| PB-23 | P3 | `doBackup` | A network drive that is offline could keep Plex stopped longer | Drives and Plex version were read after Plex stopped | Read before | SIM | Fixed; the length of the wait not measured |
| PB-24 | P2 | `doRestore` | Plex opened during a restore: "restore complete", though Plex had written into files that were still being put back | Checked for a backup, not for a restore | Plex is closed, everything is put back, and you are told to try again | SIM | Fixed |
| WEB-01 | P2 | `pickConnection`, all four tools | With a server shared with you, its access token could be sent to, and the wrong server read on, your own network | Any machine that answered was accepted | Machine must identify as that server; no token over plain http before that | SIM, FAULT | Fixed |
| WEB-02 | P2 | Missing Movies, Movie Picks | Film with two IMDb IDs on Wikidata shown as missing or suggested although owned | Only one ID kept | All IDs count | SIM | Fixed |
| WEB-03 | P2 | Missing Movies | Film without an IMDb ID on Wikidata always "missing" | Title match only if Plex had no ID | Title and year used when either side has none | SIM | Fixed |
| WEB-04 | P2 | Missing Movies, Movie Picks | Titles in Japanese, Cyrillic, etc. all matched each other | Comparison dropped non-Latin letters | Unicode letters kept | SIM, FAULT | Fixed |
| WEB-05 | P3 | Movie Paths | Extended cuts called "mixed-up, split in Plex" | Length difference only | "Different cut" label | SIM, FAULT | Fixed |
| WEB-06 | P3 | all | Three labels below the 4.5:1 contrast guideline | Faded text | Lighter colours | axe scan | Fixed |
| WEB-07 | P3 | all four tools | Every server that was offline (a friend's, for example) added about 6 seconds to a read | Asked one after another | Asked all at once | SIM (four waits before, one after) | Fixed |
| WEB-08 | P2 | File Paths, Missing Seasons | Search for "istanbul" did not find "İstanbul", "kis" not "Kış" | Browsers turn İ into two characters; accents were compared | Search ignores capitals and accents | SIM | Fixed |
| WEB-09 | P3 | File Paths | A one-letter search in a big TV library froze the page for 1.3 to 1.5 s per letter (1,000 shows, 60,000 episodes) | Drew every matching episode, 130,000 elements | Shows with over 30 matches stay closed with a count; names are prepared once. 0.07 s | measured in Chrome | Fixed |
| WEB-10 | P3 | Plex Tools | Big libraries were read one page after another | - | Four pages at a time: 60 pages of 0.2 s took 11.6 s, now 3.5 s | SIM, measured | Fixed |
| WEB-11 | P2 | Movie Picks | A film you own could be suggested if Plex has no IMDb ID for it | Compared by ID only | Title and year used for those | SIM | Fixed |
| WEB-12 | P3 | Movie Picks | Films longer than 6 h 40 min were taken for shorts and left out | Any length above 400 was read as seconds | Above 1,000 | SIM | Fixed |
| WEB-13 | P3 | Missing Movies | A film whose date Wikidata lists as "unknown" broke the order "newest first"; a short with its length in seconds counted as a full film | Values not checked | Checked | SIM | Fixed |
| WEB-14 | P2 | Missing Seasons | An announced season without a date was "missing" although none of its episodes is out | Only the season's own date was read | Its first episode's date is used | SIM | Fixed |
| WEB-15 | P3 | Missing Movies, Movie Picks | Films were looked up on Wikidata one batch after another | - | Two batches at a time (Wikidata allows five) | SIM: half as many waits; not timed against the real Wikidata | Improved |

PB-22 to PB-24 and WEB-11 to WEB-15 come from a fourth pass on 22 December 2026, after commit
`dfa1819`. No existing test was changed.

PB-19 to PB-21 and WEB-08 to WEB-10 come from a third pass on 22 December 2026, after commit
`e523dd8`. One test changed on purpose: "nothing may be copied while Plex is running" is now
"the database may not be copied while Plex is running" (PB-20).

PB-13 to PB-18 and WEB-07 come from a second pass on 22 December 2026, after commit `e237b93`.
At the same time: unused code and styles removed from three tools (29 screenshots before and after are identical apart from the clock), `main.go` split into eight files without changing a line.

My own first fixes were reviewed a second time. Four mistakes were found and corrected: a wrong clock could hide PB-01; the first correction then blocked folders that had changed server long ago; a damaged copy was never copied again; servers that need a token for `/identity` were not reachable.

## Historical fixes, checked again

| Earlier fix | Result | Evidence |
|---|---|---|
| Wrong backup folder can delete files (P0) | **PARTIALLY FIXED**, completed by PB-11 | SIM, FAULT |
| Restore: exact registry, old folder kept, undo (P0) | VERIFIED FIXED (undo itself: SIM only) | WIN, FAULT |
| Tampered `.reg` refused (P0) | VERIFIED FIXED | SIM, fuzz, FAULT |
| Rotation removes good versions (P0) | **PARTIALLY FIXED**, completed by PB-10 | SIM, FAULT |
| Restore uses newest good zip (P1) | VERIFIED FIXED | SIM, FAULT |
| "Verified" is honest (P1) | **PARTIALLY FIXED**, completed by PB-05, PB-06 | SIM, FAULT |
| Plex under another account or as a service (P1) | VERIFIED FIXED in logic; a real service or other account is UNVERIFIED | FAULT |
| Plex restarting during the copy (P1) | VERIFIED FIXED | SIM, FAULT |
| Plex is only restarted if it ran (P1) | VERIFIED FIXED | WIN, FAULT |
| Drive-letter fix guards (P1) | VERIFIED FIXED; missing test added | WIN, FAULT |
| Stale lock (P1) | **INCORRECTLY FIXED** for a folder shared by PCs, corrected by PB-09 | SIM, FAULT |
| Damaged database replaced the drive map | VERIFIED FIXED | WIN, FAULT |
| Weekly task runs another exe copy (P2) | **PARTIALLY FIXED**, completed by PB-07 | SIM, FAULT |
| Window: token, Host check, confirmation (P2) | VERIFIED FIXED | WIN (page opens), FAULT |
| Edge shows a Claude sign-in | UNVERIFIED, never reproduced | - |
| Missing Seasons token only per tab | OBSOLETE: replaced by "Keep me signed in" at Ilker's request | - |
| Missing Movies: stricter matching | **PARTIALLY FIXED**, completed by WEB-02 to 04 | SIM |
| Movie Paths: Set 1/Set 2 not copies | **PARTIALLY FIXED**, completed by WEB-05 | SIM |
| Movie Paths: extras, identical, paging, double counting, two servers | VERIFIED FIXED (every filter count equals the rows shown and copied) | SIM |
| Movie Picks: 1,500-film cap, re-release years, unreleased films | VERIFIED FIXED | SIM, FAULT (years) |
| Plex Tools: one sign-in, one read shared by all tools | VERIFIED FIXED | SIM |

REGRESSED: none found. STILL OPEN: none of the earlier confirmed defects.

## Suspected or accepted risks

Fixed on 22 December 2026, after the audit: R-01, R-03, R-04, R-07. The others are open unless closed.

| ID | Sev | Type | Risk | Next step |
|---|---|---|---|---|
| R-01 | P2 | Fixed, **not proven on Windows** | Restore or backup run as administrator started Plex as administrator; later backups refused to run | Now started through the desktop with normal rights; if that fails it says so. SIM, FAULT. Needs one try on a normal PC |
| R-02 | - | Closed | Plex started by the weekly task might be closed when the task ends | Not the case: Plex kept running at normal priority (WIN) |
| R-03 | P2 | Fixed | Power loss in the middle of a restore: no undo, and the next backup could save the half-restored library | A journal file; **Undo restore** in the window, `undo-restore` on the command line; backup and restore refused until then. SIM (cut at 5 points and during the undo), FAULT, WIN (a real restore killed half way, then undone) |
| R-04 | P2 | Fixed | No warning in the window about old backups; with the backup drive unplugged it said "No backup yet" | Red after 8 days, and "Backup drive not found". SIM, FAULT, checked in Chrome |
| R-05 | P2 | Architectural | Backups hold the Plex token unencrypted (documented) | Ilker's decision; needs a recovery plan first |
| R-06 | P3 | Suspected | Volumes mounted in a folder without a letter are reported as not attached | Test with such a volume |
| R-07 | P3 | Fixed | Free space for a restore was measured on the wrong drive if the data folder moves | Measured on the drive the backup names, and again after the import. SIM, FAULT |
| R-08 | P3 | Architectural | Links deeper than three levels are not noticed (documented) | Accept |
| R-09 | P3 | Product | Missing Seasons lists a show twice if it is in two libraries | Ilker's decision |
| R-10 | P3 | Architectural | Saved sign-in can be read by other HTML files opened from disk in the same browser (documented) | Accept, or host the page |
| R-11 | P3 | Product | Missing Movies and Movie Picks depend on Wikidata being right and online | Accept |

## Tests

| | Before | After |
|---|---|---|
| Go tests, coverage | pass, 81.8% | pass (also with the race detector), 85.3% |
| Faults planted in Plex Backup that no test noticed | 16 of 41 | 2 of 112 (a warning line on screen, and a speed-up that only shows on Windows) |
| Browser-tool tests | 14 | 35; all 9 planted faults noticed (fourth pass not included) |
| Go tests under load (including new ones) | failed 6 of 18 before the PB-12 fix | failed 0 of 24 |
| Browser tests in GitHub Actions | none | `.github/workflows/web-tools.yml`; now also `test/browser.py`, 27 checks in a real Chrome, all pass |
| Windows test | 34 checks | 57 checks, all pass |

No test was weakened or removed. A few were edited because function parameters changed. Two were changed on purpose: one took an empty `Versions` folder for a backup (PB-15), one used 13 hours as "long ago" for a lock (now 72, PB-13).

## Coverage

| Files | Reviewed | Tested |
|---|---|---|
| `plex-backup/main.go` and the files split from it, `gui.go` | all | SIM, WIN |
| `plex-backup/sys_windows.go` | all | WIN only |
| `plex-backup/ui.html` | all | page served in tests; status texts and Undo restore clicked through in Chrome; the other buttons in an earlier session only |
| Four browser tools, `shell.html`, `build.mjs` | all | node tests, plus Chrome against simulated Plex servers, with hostile titles: no script ran |
| Workflows, `windows.ps1`, READMEs, HANDOFFs | all | `windows.ps1` run in full |

Not tested: a real Plex account or server with the browser tools during this audit; Firefox, Safari, real phones; Windows 10/11; network-share backups; Plex as a service; libraries above 621 MB; watch history and posters after a real restore of a big library.

## Technical debt

- The sign-in and connection code exists in four copies, one per tool; `build.mjs` merges them by text replacement (it stops if something no longer fits).

## Roadmap

1. Done 22 December 2026: pushed, Windows test passed.
2. Done 22 December 2026: released again as 1.0.0, older releases removed.
3. Run the README "First-run checklist" once on ilker-p15, backup steps only.
4. Done 22 December 2026: R-01, R-03, R-04, R-07. Try R-01 once on a normal PC.
5. Done 22 December 2026: browser checks are in the repository (`test/browser.py`).
