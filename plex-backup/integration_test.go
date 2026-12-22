//go:build !windows

package main

// End-to-end tests of the backup engine. Windows' helper programs (reg,
// robocopy, taskkill, schtasks) and Plex's own files are replaced by small
// fakes that behave like the real ones, so a full backup -> change -> backup ->
// disaster -> restore cycle can run here and be compared file by file.

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

const fakeRobocopy = `#!/usr/bin/env python3
import sys, os, shutil
a = sys.argv[1:]
src, dst = a[0], a[1]
mirror = '/MIR' in a
assert mirror or '/E' in a, 'neither mirror nor copy'
open(os.environ['FAKE_STATE'] + '/copies', 'a').write(('mirror' if mirror else 'copy') + (' offline' if os.path.exists(os.environ['FAKE_STATE'] + '/killed') else ' online') + '\n')
xd = []
if '/XD' in a:
    xd = [os.path.normpath(p) for p in a[a.index('/XD') + 1:]]   # /XD is the last option
xf = a[a.index('/XF') + 1:a.index('/XD') if '/XD' in a else None] if '/XF' in a else []
def ex(p): return os.path.normpath(p) in xd
if not os.path.isdir(src):
    print('ERROR: source missing'); sys.exit(16)
if os.environ.get('FAKE_ROBOCOPY_FAIL'):
    os.makedirs(dst, exist_ok=True)
    open(os.path.join(dst, 'half-copied.tmp'), 'w').write('x')
    print('ERROR: copy failed'); sys.exit(8)
copied = 0
for root, dirs, files in os.walk(src):
    dirs[:] = [d for d in dirs if not ex(os.path.join(root, d))]
    troot = os.path.normpath(os.path.join(dst, os.path.relpath(root, src)))
    os.makedirs(troot, exist_ok=True)
    for f in files:
        if f in xf: continue
        s, t = os.path.join(root, f), os.path.join(troot, f)
        if not os.path.exists(t) or open(s, 'rb').read() != open(t, 'rb').read():
            shutil.copy2(s, t); copied += 1
for root, dirs, files in os.walk(dst) if mirror else ():
    dirs[:] = [d for d in dirs if not ex(os.path.join(root, d))]
    sroot = os.path.normpath(os.path.join(src, os.path.relpath(root, dst)))
    for f in files:
        if not os.path.exists(os.path.join(sroot, f)):
            os.remove(os.path.join(root, f))
    for d in list(dirs):
        if not os.path.isdir(os.path.join(sroot, d)):
            shutil.rmtree(os.path.join(root, d)); dirs.remove(d)
print('files copied:', copied)
sys.exit(1 if copied else 0)   # like robocopy: 1 = files were copied (success)
`

// fakeReg keeps the Plex key's values in $FAKE_STATE/registry and writes and
// reads UTF-16 files with a byte-order mark, like reg.exe.
const fakeReg = `#!/bin/sh
R="$FAKE_STATE/registry"
echo "$@" >> "$FAKE_STATE/reg.log"
case "$1" in
  export)
    [ -f "$R" ] || { echo "ERROR: The system was unable to find the specified registry key or value."; exit 1; }
    { printf 'Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server]\r\n'; cat "$R"; } | iconv -f UTF-8 -t UTF-16 > "$3" ;;
  import)
    [ -n "$FAKE_REG_IMPORT_FAIL" ] && { echo "ERROR: Error accessing the registry."; exit 1; }
    iconv -f UTF-16 -t UTF-8 "$2" | tr -d '\r' | grep -v -e '^Windows Registry' -e '^\[' -e '^$' > "$R" ;;
  delete) [ -f "$R" ] || exit 1; rm -f "$R" ;;
  *) exit 1 ;;
esac
`

const fakeTaskkill = `#!/bin/sh
echo "$@" >> "$FAKE_STATE/taskkill.log"
# a polite close (no /F) only works when Plex is not ignoring it
if [ "$1" = "/F" ] || [ -z "$FAKE_IGNORE_POLITE" ]; then touch "$FAKE_STATE/killed"; fi
`

const fakeSchtasks = `#!/bin/sh
echo "$@" >> "$FAKE_STATE/schtasks.log"
case "$1" in
  /Create)
    if [ "$4" = "/XML" ]; then
      [ -n "$FAKE_SCHTASKS_NOXML" ] && { echo "ERROR: The task XML is malformed."; exit 1; }
      iconv -f UTF-16 -t UTF-8 "$5" > "$FAKE_STATE/task.xml"
    else
      echo basic > "$FAKE_STATE/task.basic"
    fi ;;
  /Query) [ -f "$FAKE_STATE/task.xml" ] && cat "$FAKE_STATE/task.xml" || { echo "ERROR: The system cannot find the file specified."; exit 1; } ;;
  /Delete) [ -f "$FAKE_STATE/task.xml" ] || [ -f "$FAKE_STATE/task.basic" ] || { echo "ERROR: not found"; exit 1; }; rm -f "$FAKE_STATE/task.xml" "$FAKE_STATE/task.basic" ;;
esac
`

const fakeSQLite = `#!/bin/sh
for a in "$@"; do
  case "$a" in *integrity_check*) cat "$FAKE_STATE/integrity"; exit 0 ;; esac
done
printf 'Movies\tE:\\Movies\r\nTV Shows\tF:\\Shows\r\n'
`

const fakePlex = `#!/bin/sh
touch "$FAKE_STATE/plex-started"
`

type fakeWin struct {
	t        *testing.T
	state    string // fake machine state (markers, logs)
	dataDir  string // Plex data folder
	dest     string // backup folder
	plexExe  string
	free     uint64
	running  bool
	stuck    bool // Plex never stops (e.g. a service restarts it)
	foreign  bool // Plex runs under another Windows account
	alerts   []string
	fakeTime time.Time
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func newFakeWin(t *testing.T) *fakeWin {
	t.Helper()
	for _, tool := range []string{"python3", "iconv", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs " + tool)
		}
	}
	root := t.TempDir()
	f := &fakeWin{t: t, state: filepath.Join(root, "state"), dest: filepath.Join(root, "backupdrive", "PlexBackup"),
		free: 500 << 30, running: true, fakeTime: time.Date(2026, 12, 6, 4, 0, 0, 0, time.Local)}
	bin := filepath.Join(root, "bin")
	os.MkdirAll(f.state, 0755)
	os.MkdirAll(bin, 0755)
	for name, body := range map[string]string{"robocopy": fakeRobocopy, "reg": fakeReg, "taskkill": fakeTaskkill, "schtasks": fakeSchtasks} {
		os.WriteFile(filepath.Join(bin, name), []byte(body), 0755)
	}
	inst := filepath.Join(root, "Program Files", "Plex", "Plex Media Server")
	os.MkdirAll(inst, 0755)
	f.plexExe = filepath.Join(inst, "Plex Media Server.exe")
	os.WriteFile(f.plexExe, []byte(fakePlex), 0755)
	os.WriteFile(filepath.Join(inst, "Plex SQLite.exe"), []byte(fakeSQLite), 0755)
	write(t, filepath.Join(f.state, "integrity"), "ok\n")
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="OldServer"`+"\n")

	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_STATE", f.state)
	t.Setenv("ProgramFiles", filepath.Join(root, "Program Files"))
	t.Setenv("ProgramW6432", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "Users", "ilker", "AppData", "Local"))
	t.Setenv("SystemDrive", "C:")
	f.dataDir = filepath.Join(root, "Users", "ilker", "AppData", "Local", "Plex Media Server")

	// a realistic Plex data folder
	db := dbDirOf(f.dataDir)
	write(t, filepath.Join(db, libDB), "library-v1")
	write(t, filepath.Join(db, libDB+"-wal"), "wal-v1")
	write(t, filepath.Join(db, "com.plexapp.plugins.library.blobs.db"), "blobs-v1")
	write(t, filepath.Join(db, libDB+"-2026-12-01"), "plex own backup")
	write(t, filepath.Join(f.dataDir, "Metadata", "Movies", "a", "poster.jpg"), "poster-v1")
	write(t, filepath.Join(f.dataDir, "Metadata", "Movies", "b", "poster.jpg"), "poster-b")
	write(t, filepath.Join(f.dataDir, "Metadata", "Movies", "b", "Cache", "nested.bin"), "nested cache is real data")
	write(t, filepath.Join(f.dataDir, "Media", "localhost", "thumb.bif"), "thumbs")
	write(t, filepath.Join(f.dataDir, "Plug-in Support", "Preferences", "agent.xml"), "<prefs/>")
	write(t, filepath.Join(f.dataDir, "Cache", "big.tmp"), "cache")
	write(t, filepath.Join(f.dataDir, "Logs", "Plex Media Server.log"), "log")
	write(t, filepath.Join(f.dataDir, "Crash Reports", "1", "dump.dmp"), "dump")
	write(t, filepath.Join(f.dataDir, "Updates", "installer.exe"), "installer")

	regKeyExistsFn = func() bool { return exists(filepath.Join(f.state, "registry")) }
	plexForeignFn = func() bool { return f.foreign }
	regStringFn = func(string) string { return "" }
	runningPlexFn = func() (bool, string) {
		if !f.running || (!f.stuck && exists(filepath.Join(f.state, "killed"))) {
			return false, ""
		}
		return true, f.plexExe
	}
	listDrivesFn = func() []Drive { return []Drive{dC, dE, dF} }
	existsFn = func(p string) bool { return strings.HasPrefix(p, `E:\`) || strings.HasPrefix(p, `F:\`) || exists(p) }
	plexVersionFn = func(string) string { return "1.41.3.9314" }
	freeSpaceFn = func(string) (uint64, bool) { return f.free, true }
	volumeNameFn = func(string) string { return `\\?\Volume{fake}\` }
	alertFn = func(title, text string) { f.alerts = append(f.alerts, title+"|"+text) }
	nowFn = func() time.Time { return f.fakeTime }
	stopPoll = time.Millisecond
	robocopyOut = io.Discard
	t.Cleanup(func() {
		regKeyExistsFn, regStringFn, runningPlexFn, listDrivesFn, existsFn = regKeyExists, regString, runningPlex, listDrives, exists
		plexForeignFn = plexForeign
		plexVersionFn, freeSpaceFn, volumeNameFn, alertFn, nowFn = plexVersion, freeSpace, volumeName, alertBox, time.Now
		stopPoll, robocopyOut = time.Second, os.Stdout
	})
	return f
}

func (f *fakeWin) opts() options { return options{dest: f.dest, keep: 8} }

// plexStarted waits for the fake Plex to be launched, then clears the marker.
func (f *fakeWin) plexStarted() bool {
	m := filepath.Join(f.state, "plex-started")
	for i := 0; i < 200; i++ {
		if exists(m) {
			os.Remove(m)
			os.Remove(filepath.Join(f.state, "killed")) // Plex is running again
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func (f *fakeWin) nextWeek() { f.fakeTime = f.fakeTime.AddDate(0, 0, 7) }

// tree returns every file under root as "relative/path=content".
func tree(root string) []string {
	var out []string
	filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel)+"="+read(p))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func has(list []string, prefix string) bool {
	for _, l := range list {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func TestE2EBackupChangeRestoreCycle(t *testing.T) {
	f := newFakeWin(t)

	// ---- first backup ----
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(f.state, "taskkill.log")) || !f.plexStarted() {
		t.Fatal("Plex must be stopped for the backup and started again afterwards")
	}
	mirror := tree(filepath.Join(f.dest, "Data"))
	for _, want := range []string{
		"Plug-in Support/Databases/" + libDB + "=library-v1",
		"Plug-in Support/Databases/" + libDB + "-wal=wal-v1",
		"Plug-in Support/Databases/" + libDB + "-2026-12-01=plex own backup",
		"Metadata/Movies/a/poster.jpg=poster-v1",
		"Metadata/Movies/b/Cache/nested.bin=nested cache is real data", // only the TOP-LEVEL Cache is skipped
		"Media/localhost/thumb.bif=thumbs",
		"Plug-in Support/Preferences/agent.xml=<prefs/>",
	} {
		if !has(mirror, want) {
			t.Errorf("mirror is missing %s", want)
		}
	}
	for _, skipped := range []string{"Cache/", "Logs/", "Crash Reports/", "Updates/"} {
		if has(mirror, skipped) {
			t.Errorf("%s must not be in the backup", skipped)
		}
	}
	regs, _ := filepath.Glob(filepath.Join(f.dest, "Registry", "PlexMediaServer_2026-12-06_040000.reg"))
	if len(regs) != 1 || !strings.Contains(utf16ToString([]byte(read(regs[0]))), `[HKEY_CURRENT_USER\Software\Plex, Inc.\Plex Media Server]`) {
		t.Fatalf("registry export: %v", regs)
	}
	m, err := loadMap(f.dest)
	if err != nil || len(m.Libraries) != 2 || m.Libraries[1].Path != `F:\Shows` || m.PlexVersion != "1.41.3.9314" || len(m.Drives) != 3 {
		t.Fatalf("drive map: %+v %v", m, err)
	}
	if v := listVersions(f.dest); len(v) != 1 || filepath.Base(v[0]) != "PlexDB_2026-12-06_040000.zip" {
		t.Fatalf("versions: %v", v)
	}
	if exists(filepath.Join(f.dest, incompleteFlag)) || exists(filepath.Join(f.dest, lockFile)) {
		t.Fatal("flag or lock left behind after a good backup")
	}
	if h := parseHistory(read(filepath.Join(f.dest, "backup-history.log")), 8); len(h) != 1 || !h[0].OK {
		t.Fatalf("history: %+v", h)
	}
	logs, _ := filepath.Glob(filepath.Join(f.dest, "Logs", "backup_*.log"))
	if len(logs) != 1 || !strings.Contains(read(logs[0]), "files copied") {
		t.Fatalf("copy log: %v", logs)
	}

	// ---- a week later: the library changed ----
	f.nextWeek()
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "library-v2")
	os.Remove(filepath.Join(dbDirOf(f.dataDir), libDB+"-wal")) // Plex checkpointed it
	write(t, filepath.Join(f.dataDir, "Metadata", "Movies", "a", "poster.jpg"), "poster-v2")
	os.RemoveAll(filepath.Join(f.dataDir, "Metadata", "Movies", "b")) // movie removed
	write(t, filepath.Join(f.dataDir, "Metadata", "Movies", "c", "poster.jpg"), "poster-c")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	mirror = tree(filepath.Join(f.dest, "Data"))
	if !has(mirror, "Metadata/Movies/a/poster.jpg=poster-v2") || !has(mirror, "Metadata/Movies/c/poster.jpg=poster-c") ||
		has(mirror, "Metadata/Movies/b/") || has(mirror, "Plug-in Support/Databases/"+libDB+"-wal") ||
		!has(mirror, "Plug-in Support/Databases/"+libDB+"=library-v2") {
		t.Fatalf("mirror did not follow the changes:\n%s", strings.Join(mirror, "\n"))
	}
	if v := listVersions(f.dest); len(v) != 2 {
		t.Fatalf("versions: %v", v)
	}

	// ---- disaster on a new machine: fresh Plex with its own junk ----
	want := tree(filepath.Join(f.dest, "Data"))
	os.RemoveAll(f.dataDir)
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "fresh empty library")
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB+"-shm"), "stale shm")
	write(t, filepath.Join(f.dataDir, "Metadata", "junk.txt"), "junk from the fresh install")
	write(t, filepath.Join(f.dataDir, "Cache", "new-cache.tmp"), "keep me")
	write(t, filepath.Join(f.dataDir, "Logs", "new.log"), "keep me too")
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="FreshInstall"`+"\n")
	freshInstall := tree(f.dataDir)

	// ---- restore the latest backup ----
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err != nil {
		t.Fatal(err)
	}
	if !f.plexStarted() {
		t.Fatal("Plex must be started after a restore")
	}
	if got := tree(f.dataDir); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("restored data differs from the backup.\nwant:\n%s\ngot:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
	if reg := read(filepath.Join(f.state, "registry")); !strings.Contains(reg, "OldServer") || strings.Contains(reg, "FreshInstall") {
		t.Fatalf("the Plex key must be exactly the backed-up one, not a merge: %s", reg)
	}
	// everything that was there before is kept for an undo
	aside := f.dataDir + ".before-restore-2026-12-13_040000"
	if strings.Join(tree(aside), "\n") != strings.Join(freshInstall, "\n") {
		t.Fatalf("the previous Plex folder must be kept unchanged:\n%s", strings.Join(tree(aside), "\n"))
	}
	if b, _ := os.ReadFile(filepath.Join(f.dest, "Registry", "BeforeRestore_2026-12-13_040000.reg")); !strings.Contains(utf16ToString(b), "FreshInstall") {
		t.Fatal("the previous Plex settings must be saved before the restore")
	}
	if log := read(filepath.Join(f.state, "taskkill.log")); !strings.HasPrefix(log, "/IM Plex Media Server.exe\n") {
		t.Fatalf("Plex must first be asked to close politely:\n%s", log)
	}

	// ---- roll the database back to the first version ----
	o.version = "PlexDB_2026-12-06_040000.zip"
	if err := run("restore", o); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	db := dbDirOf(f.dataDir)
	if read(filepath.Join(db, libDB)) != "library-v1" || read(filepath.Join(db, libDB+"-wal")) != "wal-v1" ||
		read(filepath.Join(db, "com.plexapp.plugins.library.blobs.db")) != "blobs-v1" {
		t.Fatalf("database rollback failed: %s / %s", read(filepath.Join(db, libDB)), read(filepath.Join(db, libDB+"-wal")))
	}
	if read(filepath.Join(f.dataDir, "Metadata", "Movies", "a", "poster.jpg")) != "poster-v2" {
		t.Fatal("a database rollback must not touch the mirrored posters")
	}
	if exists(filepath.Join(f.dest, lockFile)) {
		t.Fatal("lock left behind after restore")
	}
}

func TestE2ECorruptDatabaseNeverOverwritesGoodBackup(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	good := tree(filepath.Join(f.dest, "Data"))
	goodMap, _ := os.ReadFile(filepath.Join(f.dest, "DriveMap.json"))

	f.nextWeek()
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "GARBAGE")
	write(t, filepath.Join(f.dataDir, "Metadata", "Movies", "a", "poster.jpg"), "poster-after-corruption")
	write(t, filepath.Join(f.state, "integrity"), "Error: database disk image is malformed\n")
	o := f.opts()
	o.notify = true
	err := run("backup", o)
	if err == nil || !strings.Contains(err.Error(), "CORRUPT") {
		t.Fatalf("expected a corruption error, got %v", err)
	}
	if !f.plexStarted() {
		t.Fatal("Plex must be started again even when the backup fails")
	}
	if strings.Join(tree(filepath.Join(f.dest, "Data")), "\n") != strings.Join(good, "\n") {
		t.Fatal("the mirror changed although the database was corrupt")
	}
	if now, _ := os.ReadFile(filepath.Join(f.dest, "DriveMap.json")); len(goodMap) == 0 || string(now) != string(goodMap) {
		t.Fatal("the drive map was replaced although the database was corrupt; its library folders are needed to repair drive letters")
	}
	goodV := listVersions(f.dest)
	bad, _ := filepath.Glob(filepath.Join(f.dest, "Versions", "CORRUPT_PlexDB_*.zip"))
	if len(goodV) != 1 || len(bad) != 1 {
		t.Fatalf("good=%v corrupt=%v", goodV, bad)
	}
	if len(f.alerts) != 1 || !strings.Contains(f.alerts[0], "backup failed") {
		t.Fatalf("alerts: %v", f.alerts)
	}
	h := parseHistory(read(filepath.Join(f.dest, "backup-history.log")), 8)
	if len(h) != 2 || h[0].OK || !h[1].OK {
		t.Fatalf("history: %+v", h)
	}
	if exists(filepath.Join(f.dest, incompleteFlag)) || exists(filepath.Join(f.dest, lockFile)) {
		t.Fatal("flag or lock left behind")
	}

	// the database is repaired: the next backup works again and prunes nothing good
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "library-repaired")
	write(t, filepath.Join(f.state, "integrity"), "ok\n")
	f.nextWeek()
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if v := listVersions(f.dest); len(v) != 2 {
		t.Fatalf("%v", v)
	}
}

func TestE2EFailedCopyIsFlaggedAndBlocksStrictRestore(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	f.nextWeek()
	t.Setenv("FAKE_ROBOCOPY_FAIL", "1")
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "copying files failed") {
		t.Fatalf("%v", err)
	}
	f.plexStarted()
	if !exists(filepath.Join(f.dest, incompleteFlag)) {
		t.Fatal("an interrupted copy must leave the incomplete flag")
	}
	before := tree(f.dataDir)
	o := f.opts()
	o.yes, o.strict = true, true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("strict restore must refuse an incomplete backup: %v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") || strings.Contains(read(filepath.Join(f.state, "reg.log")), "import") {
		t.Fatal("a refused restore must not change anything")
	}
	t.Setenv("FAKE_ROBOCOPY_FAIL", "")
	f.nextWeek()
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(f.dest, incompleteFlag)) || has(tree(filepath.Join(f.dest, "Data")), "half-copied.tmp") {
		t.Fatal("a completed backup must clear the flag and the leftovers")
	}
}

func TestE2EGuards(t *testing.T) {
	f := newFakeWin(t)

	// not enough space: refused before Plex is touched
	f.free = 1 << 20
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "free space") {
		t.Fatalf("%v", err)
	}
	if exists(filepath.Join(f.state, "killed")) || exists(filepath.Join(f.dest, lockFile)) {
		t.Fatal("Plex was stopped (or the lock left) although the backup could not start")
	}
	f.free = 500 << 30

	// backup folder inside the Plex data folder
	o := f.opts()
	o.dest = filepath.Join(f.dataDir, "Backups")
	if err := run("backup", o); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("%v", err)
	}
	if exists(o.dest) {
		t.Fatal("nothing may be created inside the Plex data folder")
	}

	// a second run while one is in progress
	os.MkdirAll(f.dest, 0755)
	write(t, filepath.Join(f.dest, lockFile), "pid 1")
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "already using") {
		t.Fatalf("%v", err)
	}
	if exists(filepath.Join(f.state, "killed")) {
		t.Fatal("Plex was stopped although the backup was refused")
	}
	// a lock left by a run that was cut off long ago is ignored
	old := time.Now().Add(-lockMaxAge - time.Hour)
	os.Chtimes(filepath.Join(f.dest, lockFile), old, old)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()

	// restore from a folder that is not a complete backup: nothing is touched
	before := tree(f.dataDir)
	empty := filepath.Join(t.TempDir(), "PlexBackup")
	os.MkdirAll(filepath.Join(empty, "Data", "Metadata"), 0755)
	if err := run("restore", options{dest: empty, yes: true}); err == nil || !strings.Contains(err.Error(), "no Plex library database") {
		t.Fatalf("%v", err)
	}
	// a database version that does not exist
	ro := f.opts()
	ro.yes, ro.version = true, "PlexDB_1999-01-01_000000.zip"
	if err := run("restore", ro); err == nil || !strings.Contains(err.Error(), "version not found") {
		t.Fatalf("%v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") || exists(filepath.Join(f.state, "killed")) {
		t.Fatal("a refused restore must not change anything or stop Plex")
	}
}

func TestE2EOptionsAndRetention(t *testing.T) {
	f := newFakeWin(t)
	f.running = false // Plex not running: must not be started afterwards
	o := f.opts()
	o.logs, o.cache, o.keep = true, true, 3
	for i := 0; i < 5; i++ {
		write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "library-week-"+string(rune('1'+i)))
		if err := run("backup", o); err != nil {
			t.Fatal(err)
		}
		f.nextWeek()
	}
	if exists(filepath.Join(f.state, "taskkill.log")) || exists(filepath.Join(f.state, "plex-started")) {
		t.Fatal("Plex was not running: it must be neither stopped nor started")
	}
	mirror := tree(filepath.Join(f.dest, "Data"))
	if !has(mirror, "Cache/big.tmp") || !has(mirror, "Logs/") || !has(mirror, "Crash Reports/") || has(mirror, "Updates/") {
		t.Fatalf("options not honoured:\n%s", strings.Join(mirror, "\n"))
	}
	v := listVersions(f.dest)
	if len(v) != 3 || filepath.Base(v[0]) != "PlexDB_2026-12-20_040000.zip" {
		t.Fatalf("retention: %v", v)
	}
	if regs, _ := filepath.Glob(filepath.Join(f.dest, "Registry", "*.reg")); len(regs) != 5 {
		t.Fatalf("registry copies: %d", len(regs))
	}
	// the newest version really holds the newest database
	dst := t.TempDir()
	if err := extractDBVersion(v[2], dst); err != nil || read(filepath.Join(dst, libDB)) != "library-week-5" {
		t.Fatalf("%v %s", err, read(filepath.Join(dst, libDB)))
	}
}

func TestE2ERestoreStopsOnMovedDrives(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	// new machine: the movie drive came up as G:
	moved := []Drive{dC, mv(dE, "G:"), dF}
	listDrivesFn = func() []Drive { return append([]Drive(nil), moved...) }
	existsFn = func(p string) bool { return strings.HasPrefix(p, `F:\`) || strings.HasPrefix(p, `G:\`) || exists(p) }
	before := tree(f.dataDir)
	o := f.opts()
	o.yes, o.strict = true, true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "drive problems") {
		t.Fatalf("%v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") || exists(filepath.Join(f.state, "killed")) {
		t.Fatal("restore must not start when drives do not match")
	}
	// fix the letter, then the same restore goes through
	changeLetterFn = func(cur, want string) error {
		for i := range moved {
			if moved[i].Letter == cur {
				moved[i].Letter = want
			}
		}
		existsFn = func(p string) bool { return strings.HasPrefix(p, `E:\`) || strings.HasPrefix(p, `F:\`) || exists(p) }
		return nil
	}
	t.Cleanup(func() { changeLetterFn = changeLetter })
	fo := f.opts()
	fo.yes = true
	if err := run("fix", fo); err != nil {
		t.Fatal(err)
	}
	if err := run("check", f.opts()); err != nil {
		t.Fatal(err)
	}
	if err := run("restore", o); err != nil {
		t.Fatal(err)
	}
}

func TestE2EScheduleAndSelfTest(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.day, o.at = "sunday", "4:00"
	if err := run("schedule", o); err != nil {
		t.Fatal(err)
	}
	xml := read(filepath.Join(f.state, "task.xml"))
	if !strings.Contains(xml, "<Sunday />") || !strings.Contains(xml, "<StartWhenAvailable>true</StartWhenAvailable>") ||
		!strings.Contains(xml, "-notify") || !strings.Contains(xml, f.dest) {
		t.Fatalf("task definition:\n%s", xml)
	}
	if s := currentSchedule(o); s == nil || s.Day != "Sunday" || s.Time != "04:00" || s.Next == "" {
		t.Fatalf("schedule read back: %+v", s)
	}
	if err := run("unschedule", o); err != nil {
		t.Fatal(err)
	}
	if currentSchedule(o) != nil {
		t.Fatal("schedule still reported after removal")
	}
	if err := run("unschedule", o); err == nil {
		t.Fatal("removing a missing task must report an error")
	}
	// Windows refuses the XML form: fall back to a plain weekly task
	t.Setenv("FAKE_SCHTASKS_NOXML", "1")
	if err := run("schedule", o); err != nil {
		t.Fatal(err)
	}
	log := read(filepath.Join(f.state, "schtasks.log"))
	if !exists(filepath.Join(f.state, "task.basic")) || !strings.Contains(log, "/SC WEEKLY /D SUN /ST 04:00") {
		t.Fatalf("fallback not used:\n%s", log)
	}
	t.Setenv("FAKE_SCHTASKS_NOXML", "")
	run("unschedule", o)

	// the self-test passes on a healthy machine and leaves nothing behind
	if err := run("selftest", f.opts()); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(f.state, "task.xml")) || exists(filepath.Join(f.state, "killed")) || exists(f.dest) {
		t.Fatal("the self-test must not leave a task, stop Plex or create the backup folder")
	}
	// ... and fails loudly when the database is corrupt
	write(t, filepath.Join(f.state, "integrity"), "Error: database disk image is malformed\n")
	if err := run("selftest", f.opts()); err == nil {
		t.Fatal("self-test must fail on a corrupt database")
	}
}

func TestE2EWindowDrivesARealBackup(t *testing.T) {
	f := newFakeWin(t)
	g, srv, _ := guiSetup(t)
	saveSettings(g.setPath, Settings{Dest: f.dest})
	if code, _ := call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "backup"}); code != 200 {
		t.Fatalf("start: %d", code)
	}
	for i := 0; ; i++ {
		_, j := call(t, srv, g.token, "GET", "/api/job", nil)
		if j["done"] == true {
			if j["error"] != "" {
				t.Fatalf("backup from the window failed: %v", j["error"])
			}
			break
		}
		if i > 500 {
			t.Fatal("backup never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, s := call(t, srv, g.token, "GET", "/api/status", nil)
	h := s["history"].([]any)
	if len(h) != 1 || h[0].(map[string]any)["ok"] != true || s["hasBackup"] != true || s["incomplete"] != false || len(s["versions"].([]any)) != 1 {
		t.Fatalf("status after backup: %v", s)
	}
}

func TestE2EPlexThatWillNotStop(t *testing.T) {
	f := newFakeWin(t)
	f.stuck = true
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "did not close") {
		t.Fatalf("%v", err)
	}
	if backupHasDatabase(filepath.Join(f.dest, "Data")) || strings.Contains(copies(f), "mirror") || len(listVersions(f.dest)) != 0 {
		t.Fatal("the database may not be copied while Plex is still running")
	}
	if listVersions(f.dest) != nil || exists(filepath.Join(f.dest, lockFile)) || exists(filepath.Join(f.state, "plex-started")) {
		t.Fatal("no version, no leftover lock, and no second Plex start")
	}
	if !strings.Contains(read(filepath.Join(f.state, "taskkill.log")), "/F /IM Plex Media Server.exe") {
		t.Fatal("a force close must be tried before giving up")
	}

	// a restore stops before touching anything
	f.stuck = false
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	f.stuck = true
	before := tree(f.dataDir)
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "did not close") {
		t.Fatalf("%v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") || strings.Contains(read(filepath.Join(f.state, "reg.log")), "import") {
		t.Fatal("a restore that cannot stop Plex must change nothing")
	}
}

func TestE2EPoliteCloseIgnoredThenForced(t *testing.T) {
	f := newFakeWin(t)
	t.Setenv("FAKE_IGNORE_POLITE", "1")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	log := read(filepath.Join(f.state, "taskkill.log"))
	if !strings.HasPrefix(log, "/IM Plex Media Server.exe\n/F /IM Plex Media Server.exe") {
		t.Fatalf("expected a polite close, then a forced one:\n%s", log)
	}
}

func utf16ToString(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		return string(utf16.Decode(u))
	}
	return string(b)
}
