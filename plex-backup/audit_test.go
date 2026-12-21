//go:build !windows

package main

// Regression tests from the 2026-12-22 audit. Each one failed on the code
// before its fix (ids refer to AUDIT.md).

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const idA, idB = `"ProcessedMachineIdentifier"="aaaa1111"`, `"ProcessedMachineIdentifier"="bbbb2222"`

// PB-01: a freshly installed Plex must not replace the backup of another server.
func TestBackupRefusesToReplaceAnotherServer(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.state, "registry"), idA+"\n")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	before := tree(filepath.Join(f.dest, "Data"))
	// new PC: same backup disk, new Plex, and "Back up now" instead of "Restore"
	f.nextWeek()
	write(t, filepath.Join(f.state, "registry"), idB+"\n")
	os.RemoveAll(filepath.Join(f.dataDir, "Metadata"))
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "empty-new-library")
	err := run("backup", f.opts())
	if strings.Join(before, "\n") != strings.Join(tree(filepath.Join(f.dest, "Data")), "\n") {
		t.Error("the old server's posters and database were wiped from the backup")
	}
	if err == nil || !strings.Contains(err.Error(), "another Plex server") {
		t.Fatalf("got %v", err)
	}
	if regs, _ := filepath.Glob(filepath.Join(f.dest, "Registry", "*.reg")); len(regs) != 1 {
		t.Fatalf("restore uses the newest .reg, so the new server's must not stay: %v", regs)
	}
	if !f.plexStarted() {
		t.Fatal("Plex must be started again")
	}
}

// PB-01: still noticed when the clock of the new PC is behind.
func TestAnotherServerIsNoticedWithAWrongClock(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.state, "registry"), idA+"\n")
	for i := 0; i < 2; i++ {
		if err := run("backup", f.opts()); err != nil {
			t.Fatal(err)
		}
		f.nextWeek()
	}
	f.fakeTime = f.fakeTime.AddDate(-5, 0, 0)
	write(t, filepath.Join(f.state, "registry"), idB+"\n")
	if err := run("backup", f.opts()); err == nil {
		t.Fatal("another server's backup was replaced")
	}
}

// PB-01: a folder that already holds an older server's exports keeps working for the server it now belongs to.
func TestFolderThatChangedServerLongAgoStillWorks(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.state, "registry"), idB+"\n")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filesIn(filepath.Join(f.dest, "Registry"), "PlexMediaServer_*.reg")[0])
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(f.dest, "Registry", "PlexMediaServer_2020-01-01_000000.reg")
	wide := func(s string) string { return strings.Join(strings.Split(s, ""), "\x00") } // exports are UTF-16
	write(t, old, strings.NewReplacer(wide("bbbb2222"), wide("aaaa1111"), "bbbb2222", "aaaa1111").Replace(string(b)))
	if serverID(old) != "aaaa1111" {
		t.Fatal("the test's old export is not readable")
	}
	f.nextWeek()
	if err := run("backup", f.opts()); err != nil {
		t.Fatalf("own server refused: %v", err)
	}
}

// PB-01: same server, but its libraries vanished (Plex recreated its database).
func TestBackupRefusesWhenAllLibrariesVanished(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.nextWeek()
	os.WriteFile(filepath.Join(filepath.Dir(f.plexExe), "Plex SQLite.exe"), []byte("#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in *integrity_check*) echo ok; exit 0 ;; esac; done\n"), 0755)
	os.RemoveAll(filepath.Join(f.dataDir, "Metadata"))
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "no libraries") {
		t.Fatalf("got %v", err)
	}
	if !exists(filepath.Join(f.dest, "Data", "Metadata", "Movies", "a", "poster.jpg")) {
		t.Fatal("posters were wiped from the backup")
	}
	if m, _ := loadMap(f.dest); len(m.Libraries) != 2 {
		t.Fatal("the drive map lost its library folders")
	}
}

// PB-02: [ ] in a folder name are wildcards to filepath.Glob.
func TestBackupFolderWithBracketsCanBeRestored(t *testing.T) {
	f := newFakeWin(t)
	f.dest = filepath.Join(filepath.Dir(f.dest), "Backups [Plex 2026]")
	o := f.opts()
	o.keep = 2
	for i := 0; i < 4; i++ {
		if err := run("backup", o); err != nil {
			t.Fatal(err)
		}
		f.plexStarted()
		f.nextWeek()
	}
	if v := listVersions(f.dest); len(v) != 2 {
		t.Errorf("versions seen: %d, want 2 (kept)", len(v))
	}
	o.yes = true
	if err := run("restore", o); err != nil {
		t.Fatalf("cannot restore: %v", err)
	}
}

// PB-03: "E:\" at the end of a quoted argument escapes the quote.
func TestTaskArgumentsSurviveATrailingBackslash(t *testing.T) {
	got := splitCommandLine(taskArgs(options{dest: `E:\`, keep: 8}))
	want := []string{"backup", "-dest", `E:\`, "-keep", "8", "-notify"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Windows would start the backup with %q", got)
	}
	if got := splitCommandLine(taskArgs(options{dest: `D:\My Backups`, keep: 3, logs: true})); len(got) != 7 || got[2] != `D:\My Backups` {
		t.Fatalf("%q", got)
	}
}

// splitCommandLine follows the documented CommandLineToArgvW rules.
func splitCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	inQ, any := false, false
	for i := 0; i < len(s); {
		n := 0
		for i+n < len(s) && s[i+n] == '\\' {
			n++
		}
		if n > 0 {
			if i+n < len(s) && s[i+n] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				i += n
				if n%2 == 1 {
					cur.WriteByte('"')
					i++
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i += n
			}
			any = true
			continue
		}
		switch c := s[i]; {
		case c == '"':
			inQ, any = !inQ, true
		case c == ' ' && !inQ:
			if any {
				out = append(out, cur.String())
				cur.Reset()
				any = false
			}
		default:
			cur.WriteByte(c)
			any = true
		}
		i++
	}
	if any {
		out = append(out, cur.String())
	}
	return out
}

// PB-04: Plex, restarted by the task, inherits the task's priority (default 7 = below normal, slow disk).
func TestScheduledTaskRunsAtNormalPriority(t *testing.T) {
	x := buildTaskXML("a.exe", "backup", "Sunday", "04:00", nowFn())
	if !strings.Contains(x, "<Priority>4</Priority>") {
		t.Fatal("the weekly task has no normal priority, so Plex would run slowed down after each weekly backup")
	}
}

// PB-05: folders moved to another disk with a link are skipped by robocopy /XJ.
func TestLinkedFoldersAreReported(t *testing.T) {
	f := newFakeWin(t)
	elsewhere := filepath.Join(t.TempDir(), "BigDisk", "Metadata")
	os.MkdirAll(filepath.Dir(elsewhere), 0755)
	if err := os.Rename(filepath.Join(f.dataDir, "Metadata"), elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(f.dataDir, "Metadata")); err != nil {
		t.Skip(err)
	}
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	var m Manifest
	json.Unmarshal([]byte(read(filepath.Join(f.dest, manifestFile))), &m)
	h := parseHistory(read(filepath.Join(f.dest, "backup-history.log")), 1)
	if m.Verified || h[0].Verified || !strings.Contains(h[0].Msg, "Metadata") {
		t.Fatalf("posters are not in the backup, yet it says verified=%v, history %+v", m.Verified, h[0])
	}
	// and a restore says so again
	r, w, _ := os.Pipe()
	stdout := os.Stdout
	os.Stdout = w
	o := f.opts()
	o.yes = true
	err := run("restore", o)
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil || !strings.Contains(string(out), "NOT in this backup; put them back yourself: Metadata") {
		t.Fatalf("restore: %v, no warning in: %s", err, out)
	}
}

// PB-06: "verified" must be about the copy, not only about the original.
func TestDamagedCopyIsNotCalledVerified(t *testing.T) {
	f := newFakeWin(t)
	old := integrityFn
	defer func() { integrityFn = old }()
	integrityFn = func(sqlite, db string) string {
		if strings.HasPrefix(db, f.dest) {
			return dbCorrupt // the backup disk damaged the copy
		}
		return dbOK
	}
	err := run("backup", f.opts())
	if err == nil || !strings.Contains(err.Error(), "copy") {
		t.Fatalf("a damaged copy was reported as a good backup: %v", err)
	}
	if v := listVersions(f.dest); len(v) != 0 {
		t.Fatalf("a damaged database was stored as a version: %v", v)
	}
	a, _ := os.Stat(filepath.Join(dbDirOf(f.dataDir), libDB))
	b, _ := os.Stat(filepath.Join(dbDirOf(filepath.Join(f.dest, "Data")), libDB))
	if a.ModTime().Equal(b.ModTime()) {
		t.Fatal("robocopy would skip the damaged copy next time: same size and date")
	}
}

// PB-07: after changing the backup folder the weekly task still uses the old one.
func TestScheduleWithOldSettingsIsNoticed(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.day, o.at = "7", "04:00"
	if err := run("schedule", o); err != nil {
		t.Fatal(err)
	}
	if s := currentSchedule(o); s == nil || s.Outdated {
		t.Fatalf("%+v", s)
	}
	o.dest = filepath.Join(t.TempDir(), "NewDisk")
	if s := currentSchedule(o); s == nil || !s.Outdated {
		t.Fatal("the window would say the weekly backup is fine while it writes to the old folder")
	}
}

// PB-08: "E:" means "the current folder on E:" to Windows, not its top.
func TestDriveLetterAloneMeansItsRoot(t *testing.T) {
	for in, want := range map[string]string{"E:": `E:\`, `E:\`: `E:\`, `E:\x`: `E:\x`, "": ""} {
		if got := driveRoot(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// PB-09: a lock made on another computer cannot be judged by looking for its process here.
func TestLockFromAnotherComputerIsRespected(t *testing.T) {
	f := newFakeWin(t)
	os.MkdirAll(f.dest, 0755)
	write(t, filepath.Join(f.dest, lockFile), "pid 999999, computer OTHER-PC, started now\r\n")
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "already using") {
		t.Fatalf("got %v", err)
	}
}

// ---- checks for faults the older tests did not notice (found by planting them) ----

func TestRestoreAsksAndCanBeCancelled(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.dataDir, "newer.txt"), "x")
	old := stdin
	defer func() { stdin = old }()
	stdin = bufio.NewReader(strings.NewReader("n\n"))
	if err := run("restore", f.opts()); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("got %v", err)
	}
	if !exists(filepath.Join(f.dataDir, "newer.txt")) {
		t.Fatal("cancelled, yet Plex was replaced")
	}
}

func TestLockIsHeldWhileCopying(t *testing.T) {
	f := newFakeWin(t)
	seen := false
	plexVersionFn = func(string) string { // called in the middle of a backup
		seen = exists(filepath.Join(f.dest, lockFile))
		return "1.41.3.9314"
	}
	if err := run("backup", f.opts()); err != nil || !seen {
		t.Fatalf("lock seen during the backup: %v, %v", seen, err)
	}
}

func TestOldSettingsAndLogsAreRotated(t *testing.T) {
	f := newFakeWin(t)
	f.running = false
	for i := 0; i < 12; i++ {
		if err := run("backup", f.opts()); err != nil {
			t.Fatal(err)
		}
		f.nextWeek()
	}
	if r, l := len(filesIn(filepath.Join(f.dest, "Registry"), "*.reg")), len(filesIn(filepath.Join(f.dest, "Logs"), "*.log")); r != keepReg || l != keepLogs {
		t.Fatalf("%d settings files (want %d), %d logs (want %d)", r, keepReg, l, keepLogs)
	}
}

func TestNoRestartOptionAndMirrorArguments(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.noRestart = true
	if err := run("backup", o); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(f.state, "plex-started")) || f.plexStarted() {
		t.Fatal("Plex was started although -norestart was given")
	}
	if a := strings.Join(robocopyArgs("s", "d", nil), " "); !strings.Contains(a, "/XJ") {
		t.Fatal("without /XJ a link that points to its own parent would be copied forever")
	}
}

func TestCopyThatCannotBeCheckedIsNotVerified(t *testing.T) {
	f := newFakeWin(t)
	old := integrityFn
	defer func() { integrityFn = old }()
	integrityFn = func(sqlite, db string) string {
		if strings.HasPrefix(db, f.dest) {
			return dbUnknown
		}
		return dbOK
	}
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if h := parseHistory(read(filepath.Join(f.dest, "backup-history.log")), 1); h[0].Verified {
		t.Fatal("called verified without checking the copy")
	}
}

func TestRestoreChecksSpaceAndDatabase(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	o := f.opts()
	o.yes = true
	before := strings.Join(tree(f.dataDir), "\n")
	f.free = 1 << 20
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "free space") {
		t.Fatalf("got %v", err)
	}
	f.free = 500 << 30
	old := integrityFn
	defer func() { integrityFn = old }()
	integrityFn = func(sqlite, db string) string { return dbCorrupt }
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("got %v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != before {
		t.Fatal("the previous Plex folder was not put back")
	}
	if l := read(filepath.Join(f.state, "reg.log")); !strings.Contains(l, "delete") || strings.Index(l, "delete") > strings.Index(l, "import") {
		t.Fatal("the old settings must be removed before the import, or old and new get mixed")
	}
}

func TestRestoredFolderInsideTheBackupIsRefused(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	n := 0
	regStringFn = func(string) string { // the imported settings name a data path inside the backup folder
		if strings.Contains(read(filepath.Join(f.state, "reg.log")), "import") {
			n++
			if n == 1 {
				return f.dest
			}
		}
		return ""
	}
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("got %v", err)
	}
	if !exists(filepath.Join(dbDirOf(f.dataDir), libDB)) {
		t.Fatal("Plex was not left as it was")
	}
}

func TestUnknownIdentityDoesNotBlockBackups(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.state, "registry"), idA+"\n")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.nextWeek()
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="x"`+"\n")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
}

func TestLinksBelowTheTopLevelAreFound(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Metadata"), 0755)
	os.MkdirAll(filepath.Join(root, "Cache"), 0755)
	if os.Symlink(t.TempDir(), filepath.Join(root, "Metadata", "Movies")) != nil {
		t.Skip("no links here")
	}
	os.Symlink(t.TempDir(), filepath.Join(root, "Cache", "x"))
	if got := linkedDirs(root, []string{"Cache"}); len(got) != 1 || got[0] != filepath.Join("Metadata", "Movies") {
		t.Fatalf("%q", got)
	}
}

func TestSystemDriveIsNeverMoved(t *testing.T) {
	f := newFakeWin(t)
	os.MkdirAll(f.dest, 0755)
	sys := dC
	writeJSONFile(filepath.Join(f.dest, "DriveMap.json"), DriveMap{Libraries: []Library{{"M", `G:\M`}}, Drives: []Drive{{Letter: "G:", Serial: sys.Serial, Type: "Local"}}})
	old := changeLetterFn
	defer func() { changeLetterFn = old }()
	changeLetterFn = func(a, b string) error { t.Fatalf("tried to move the Windows drive %s to %s", a, b); return nil }
	if n, err := checkDrives(f.dest, true); err != nil || n == 0 {
		t.Fatal(n, err)
	}
}

func TestWindowCannotNameAVersionOutsideTheBackup(t *testing.T) {
	g := newGUIServer(filepath.Join(t.TempDir(), "s.json"))
	got := make(chan options, 1)
	g.runFn = func(_ string, o options) error { got <- o; return nil }
	r := httptest.NewRequest("POST", "/api/run", strings.NewReader(`{"action":"restore","version":"../../../evil/PlexDB_x.zip"}`))
	r.Header.Set("X-Token", g.token)
	g.handler().ServeHTTP(httptest.NewRecorder(), r)
	if o := <-got; o.version != "PlexDB_x.zip" || !o.strict {
		t.Fatalf("%+v", o)
	}
}

// PB-01: which backup counts as the last one.
func TestLastServerID(t *testing.T) {
	d := t.TempDir()
	reg := func(stamp, id string) string {
		n := "PlexMediaServer_" + stamp + ".reg"
		write(t, filepath.Join(d, "Registry", n), id+"\n")
		return n
	}
	first := reg("2026-01-01_040000", idA)
	last := reg("2026-02-01_040000", idB)
	fresh := filepath.Join(d, "Registry", reg("2026-03-01_040000", idA))
	if got := lastServerID(d, fresh); got != "bbbb2222" {
		t.Fatalf("no manifest: newest earlier export decides, got %q", got)
	}
	write(t, filepath.Join(d, manifestFile), `{"Registry":"`+first+`"}`) // the clock was ahead when "last" was written
	if got := lastServerID(d, fresh); got != "aaaa1111" {
		t.Fatalf("the manifest's export decides, got %q", got)
	}
	write(t, filepath.Join(d, manifestFile), `{"Registry":"gone.reg"}`)
	if got := lastServerID(d, fresh); got != "bbbb2222" {
		t.Fatalf("manifest names a missing export (%s is the newest), got %q", last, got)
	}
}

// PB-10: weeks of backups that could not be checked must not push out the last checked database.
func TestLastVerifiedVersionIsKept(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	good := listVersions(f.dest)[0]
	os.Remove(filepath.Join(filepath.Dir(f.plexExe), "Plex SQLite.exe"))
	for i := 0; i < 10; i++ {
		f.nextWeek()
		if err := run("backup", f.opts()); err != nil {
			t.Fatal(err)
		}
	}
	if v := listVersions(f.dest); !exists(good) || len(v) != 9 {
		t.Fatalf("checked version kept: %v, versions: %d, want the 8 newest and the checked one", exists(good), len(v))
	}
}

// PB-10: folders made by 1.0.0 have no LastChecked in their manifest.
func TestLastVerifiedVersionIsKeptAfterUpdate(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	good, m := listVersions(f.dest)[0], loadManifest(f.dest)
	m.LastChecked = ""
	if err := writeJSONFile(filepath.Join(f.dest, manifestFile), m); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(filepath.Dir(f.plexExe), "Plex SQLite.exe"))
	f.nextWeek()
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if got := loadManifest(f.dest).LastChecked; got != filepath.Base(good) {
		t.Fatalf("LastChecked = %q, want %s", got, filepath.Base(good))
	}
}

// PB-11: a folder of the user's that happens to have Versions and Data inside is not a Plex Backup.
func TestVersionsFolderAloneIsNotAPlexBackup(t *testing.T) {
	f := newFakeWin(t)
	mine := filepath.Join(f.dest, "Data", "my-thesis.docx")
	write(t, mine, "years of work")
	write(t, filepath.Join(f.dest, "Versions", "v1.txt"), "x")
	if err := run("backup", f.opts()); err == nil || !exists(mine) {
		t.Fatalf("someone else's Data folder was mirrored over: err=%v, file still there=%v", err, exists(mine))
	}
}

// A new version that does not read back is dropped, and the older ones stay.
func TestUnreadableNewVersionIsDropped(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.keep = 1
	if err := run("backup", o); err != nil {
		t.Fatal(err)
	}
	before := listVersions(f.dest)
	verifyZipFn = func(string) (string, error) { return "", errors.New("CRC error") }
	defer func() { verifyZipFn = verifyZip }()
	f.nextWeek()
	if err := run("backup", o); err == nil {
		t.Fatal("a damaged version was accepted")
	}
	if after := listVersions(f.dest); len(after) != 1 || after[0] != before[0] {
		t.Fatalf("versions before %v, after %v", before, after)
	}
}
