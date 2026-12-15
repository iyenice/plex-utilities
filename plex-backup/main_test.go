package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- fake environment for the drive-match logic ----------

type env struct {
	now     []Drive
	changes [][2]string
	missing map[string]bool
	failFix bool
}

func setup(t *testing.T, m DriveMap, bom bool, now []Drive) (string, *env) {
	t.Helper()
	dir := t.TempDir()
	js, _ := json.Marshal(m)
	if bom {
		js = append([]byte{0xEF, 0xBB, 0xBF}, js...)
	}
	os.WriteFile(filepath.Join(dir, "DriveMap.json"), js, 0644)
	e := &env{now: now, missing: map[string]bool{}}
	listDrivesFn = func() []Drive { return append([]Drive(nil), e.now...) }
	changeLetterFn = func(cur, want string) error {
		if e.failFix {
			return errors.New("access denied")
		}
		e.changes = append(e.changes, [2]string{cur, want})
		for i := range e.now {
			if e.now[i].Letter == cur {
				e.now[i].Letter = want
			}
		}
		return nil
	}
	existsFn = func(p string) bool {
		if e.missing[p] {
			return false
		}
		for _, d := range e.now { // is the path on a drive letter that exists right now?
			if strings.HasPrefix(strings.ToUpper(p), d.Letter) {
				return true
			}
		}
		return strings.HasPrefix(p, `\\`)
	}
	t.Cleanup(func() { listDrivesFn, changeLetterFn, existsFn = listDrives, changeLetter, exists })
	t.Setenv("SystemDrive", "C:")
	return dir, e
}

var (
	dC   = Drive{Letter: "C:", Serial: "AAAA0001", Label: "System", Type: "Local", SizeGB: 500}
	dE   = Drive{Letter: "E:", Serial: "BBBB0002", Label: "Movies", Type: "Local", SizeGB: 8000}
	dF   = Drive{Letter: "F:", Serial: "CCCC0003", Label: "Shows", Type: "Local", SizeGB: 4000}
	dZ   = Drive{Letter: "Z:", Type: "Network", UNC: `\\NAS\video`}
	libs = []Library{{"Movies", `E:\Movies`}, {"TV Shows", `F:\Shows`}, {"Müzik", `e:\Müzik`}}
)

func base() DriveMap {
	return DriveMap{Created: "2026-12-09T15:00:00", ComputerName: "OLD", Libraries: libs, Drives: []Drive{dC, dE, dF}}
}

func mv(d Drive, l string) Drive { d.Letter = l; return d }

func TestAllMatch(t *testing.T) {
	dir, e := setup(t, base(), false, []Drive{dC, dE, dF})
	n, err := checkDrives(dir, false)
	if err != nil || n != 0 || len(e.changes) != 0 {
		t.Fatalf("n=%d err=%v changes=%v", n, err, e.changes)
	}
}

func TestMapWithBOM(t *testing.T) {
	dir, _ := setup(t, base(), true, []Drive{dC, dE, dF})
	if n, err := checkDrives(dir, false); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestShiftedNoFix(t *testing.T) {
	// E became G on the new machine: 1 drive problem + the 2 library folders on it
	dir, e := setup(t, base(), false, []Drive{dC, mv(dE, "G:"), dF})
	n, _ := checkDrives(dir, false)
	if n != 3 || len(e.changes) != 0 {
		t.Fatalf("n=%d changes=%v", n, e.changes)
	}
}

func TestShiftedFix(t *testing.T) {
	dir, e := setup(t, base(), false, []Drive{dC, mv(dE, "G:"), dF})
	n, _ := checkDrives(dir, true)
	if n != 0 || len(e.changes) != 1 || e.changes[0] != [2]string{"G:", "E:"} {
		t.Fatalf("n=%d changes=%v", n, e.changes)
	}
}

func TestFixFailsIsReported(t *testing.T) {
	dir, e := setup(t, base(), false, []Drive{dC, mv(dE, "G:"), dF})
	e.failFix = true
	if n, _ := checkDrives(dir, true); n != 3 { // drive + its 2 folders still unreachable
		t.Fatalf("n=%d", n)
	}
}

func TestFixTargetOccupied(t *testing.T) {
	// another drive took E, the real one is at G: must not touch anything
	other := Drive{Letter: "E:", Serial: "DDDD0009", Label: "USB", Type: "Local"}
	dir, e := setup(t, base(), false, []Drive{dC, other, mv(dE, "G:"), dF})
	n, _ := checkDrives(dir, true)
	if n == 0 || len(e.changes) != 0 {
		t.Fatalf("n=%d changes=%v", n, e.changes)
	}
}

func TestSwappedLetters(t *testing.T) {
	// E and F swapped: no automatic fix, problems reported
	dir, e := setup(t, base(), false, []Drive{dC, mv(dE, "F:"), mv(dF, "E:")})
	n, _ := checkDrives(dir, true)
	if n < 2 || len(e.changes) != 0 {
		t.Fatalf("n=%d changes=%v", n, e.changes)
	}
}

func TestDriveMissing(t *testing.T) {
	dir, _ := setup(t, base(), false, []Drive{dC, dE})
	if n, _ := checkDrives(dir, true); n != 2 { // drive missing + its folder
		t.Fatalf("n=%d", n)
	}
}

func TestSameLabelDifferentSerial(t *testing.T) {
	fake := Drive{Letter: "E:", Serial: "EEEE0000", Label: "Movies", Type: "Local"}
	dir, e := setup(t, base(), false, []Drive{dC, fake, dF})
	n, _ := checkDrives(dir, true)
	if n != 1 || len(e.changes) != 0 { // serial differs: count a problem, leave the letter alone
		t.Fatalf("n=%d changes=%v", n, e.changes)
	}
}

func TestFolderMissingOnMatchedDrive(t *testing.T) {
	dir, e := setup(t, base(), false, []Drive{dC, dE, dF})
	e.missing[`F:\Shows`] = true
	if n, _ := checkDrives(dir, false); n != 1 {
		t.Fatalf("n=%d", n)
	}
}

func TestNetworkDrives(t *testing.T) {
	m := base()
	m.Drives = append(m.Drives, dZ)
	m.Libraries = append(m.Libraries, Library{"Archive", `Z:\archive`}, Library{"UNC", `\\NAS\video\x`})
	dir, _ := setup(t, m, false, []Drive{dC, dE, dF, dZ})
	if n, _ := checkDrives(dir, false); n != 0 {
		t.Fatalf("ok case n=%d", n)
	}
	wrong := dZ
	wrong.UNC = `\\OTHER\share`
	dir, e := setup(t, m, false, []Drive{dC, dE, dF, wrong})
	n, _ := checkDrives(dir, true)
	if n != 1 || len(e.changes) != 0 {
		t.Fatalf("wrong share n=%d changes=%v", n, e.changes)
	}
	dir, e = setup(t, m, false, []Drive{dC, dE, dF}) // not mapped at all
	e.missing[`Z:\archive`] = true
	if n, _ := checkDrives(dir, true); n != 2 || len(e.changes) != 0 {
		t.Fatalf("unmapped n=%d changes=%v", n, e.changes)
	}
}

func TestNoLibrariesChecksAllButSystem(t *testing.T) {
	m := base()
	m.Libraries = nil
	dir, e := setup(t, m, false, []Drive{mv(dC, "D:"), dE, mv(dF, "H:")})
	n, _ := checkDrives(dir, true)
	// C is not checked; F moved to H and gets fixed
	if n != 0 || len(e.changes) != 1 || e.changes[0] != [2]string{"H:", "F:"} {
		t.Fatalf("n=%d changes=%v", n, e.changes)
	}
}

func TestMissingMapFile(t *testing.T) {
	if _, err := checkDrives(t.TempDir(), false); err == nil {
		t.Fatal("expected an error")
	}
	bad := t.TempDir()
	os.WriteFile(filepath.Join(bad, "DriveMap.json"), []byte("{not json"), 0644)
	if _, err := checkDrives(bad, false); err == nil {
		t.Fatal("expected an error for invalid JSON")
	}
}

// ---------- parsing and small helpers ----------

func TestParseLibraries(t *testing.T) {
	got := parseLibraries("Movies\tE:\\Movies\r\nTürkçe Diziler\tF:\\Diziler ve Şovlar\r\n\r\nbroken line\r\nA|B\tG:\\x\ty\r\n")
	if len(got) != 3 || got[1].Library != "Türkçe Diziler" || got[1].Path != `F:\Diziler ve Şovlar` || got[2].Path != "G:\\x\ty" {
		t.Fatalf("%+v", got)
	}
}

func TestPrune(t *testing.T) {
	d := t.TempDir()
	for i := 1; i <= 7; i++ {
		os.WriteFile(filepath.Join(d, fmt.Sprintf("PlexMediaServer_2026-12-%02d_120000.reg", i)), nil, 0644)
	}
	os.WriteFile(filepath.Join(d, "other.txt"), nil, 0644)
	prune(d, "PlexMediaServer_*.reg", 5)
	left, _ := filepath.Glob(filepath.Join(d, "*.reg"))
	if len(left) != 5 || !strings.Contains(left[0], "12-03") || !exists(filepath.Join(d, "other.txt")) {
		t.Fatalf("%v", left)
	}
	prune(d, "PlexMediaServer_*.reg", 50) // keep more than exist: nothing removed
	if left, _ = filepath.Glob(filepath.Join(d, "*.reg")); len(left) != 5 {
		t.Fatalf("%v", left)
	}
}

func TestExcludesAndRobocopyArgs(t *testing.T) {
	if def := strings.Join(excludes(options{}), ","); def != "Updates,Cache,Logs,Crash Reports,Diagnostics" {
		t.Fatal(def)
	}
	if all := strings.Join(excludes(options{cache: true, logs: true}), ","); all != "Updates" {
		t.Fatal(all)
	}
	a := robocopyArgs("S", "D", []string{"Cache"})
	j := strings.Join(a, "|")
	if a[0] != "S" || a[1] != "D" || !strings.Contains(j, "/MIR") ||
		!strings.HasSuffix(j, "/XD|"+filepath.Join("S", "Cache")+"|"+filepath.Join("D", "Cache")) {
		t.Fatal(j)
	}
	if strings.Contains(strings.Join(robocopyArgs("S", "D", nil), "|"), "/XD") {
		t.Fatal("/XD must not appear with an empty list")
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		w    int
	}{{"1.41.3.9314", "1.41.3.9314", 0}, {"1.40.9.1", "1.41.0.0", -1}, {"1.41.10.0", "1.41.9.0", 1}, {"1.41", "1.41.0.1", -1}} {
		if g := compareVersions(c.a, c.b); g != c.w {
			t.Errorf("%s vs %s = %d", c.a, c.b, g)
		}
	}
}

// ---------- database versions ----------

const libDB = "com.plexapp.plugins.library.db"

func TestDBVersionRoundTrip(t *testing.T) {
	src, ver, dst := t.TempDir(), filepath.Join(t.TempDir(), "Versions"), t.TempDir()
	os.WriteFile(filepath.Join(src, libDB), []byte(strings.Repeat("old-db ", 5000)), 0644)
	os.WriteFile(filepath.Join(src, libDB+"-wal"), []byte("wal"), 0644)
	os.WriteFile(filepath.Join(src, "com.plexapp.plugins.library.blobs.db"), []byte("blobs"), 0644)
	os.WriteFile(filepath.Join(src, libDB+"-2026-12-01"), []byte("plex's own backup"), 0644)
	zp, err := createDBVersion(src, ver, "2026-12-09_040000")
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(zp); fi == nil || fi.Size() > 2000 {
		t.Fatalf("zip missing or not compressed: %v", fi)
	}
	if exists(zp + ".tmp") {
		t.Fatal("temp file left behind")
	}
	// the target has a newer/corrupt db and a stale -shm
	os.WriteFile(filepath.Join(dst, libDB), []byte("corrupt"), 0644)
	os.WriteFile(filepath.Join(dst, libDB+"-shm"), []byte("stale"), 0644)
	os.WriteFile(filepath.Join(dst, "other.db"), []byte("leave me"), 0644)
	if err := extractDBVersion(zp, dst); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dst, libDB))
	w, _ := os.ReadFile(filepath.Join(dst, libDB+"-wal"))
	if len(b) != 35000 || !strings.HasPrefix(string(b), "old-db") || string(w) != "wal" {
		t.Fatal("content did not come back")
	}
	if exists(filepath.Join(dst, libDB+"-shm")) {
		t.Fatal("stale -shm should have been removed")
	}
	if !exists(filepath.Join(dst, "other.db")) || exists(filepath.Join(dst, libDB+"-2026-12-01")) {
		t.Fatal("unrelated files were touched, or Plex's own backup got into the zip")
	}
}

func TestDBVersionErrors(t *testing.T) {
	if _, err := createDBVersion(t.TempDir(), t.TempDir(), "x"); err == nil {
		t.Fatal("expected an error when there is no database")
	}
	// a zip without a database must not delete the existing database
	dst := t.TempDir()
	os.WriteFile(filepath.Join(dst, libDB), []byte("healthy"), 0644)
	bad := filepath.Join(t.TempDir(), "bad.zip")
	os.WriteFile(bad, []byte("PK\x05\x06"+strings.Repeat("\x00", 18)), 0644)
	if err := extractDBVersion(bad, dst); err == nil {
		t.Fatal("expected an error")
	}
	if err := extractDBVersion(filepath.Join(dst, "missing.zip"), dst); err == nil {
		t.Fatal("expected an error for a missing zip")
	}
	if b, _ := os.ReadFile(filepath.Join(dst, libDB)); string(b) != "healthy" {
		t.Fatal("existing database was removed")
	}
}

// step runs versionStep and then the rotation that doBackup does after success.
func step(t *testing.T, src, ver, stamp string, keep int, status string) error {
	t.Helper()
	_, _, err := versionStep(src, ver, stamp, status)
	if err == nil {
		prune(ver, "PlexDB_*.zip", keep)
	}
	return err
}

func TestVersionRetention(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(src, libDB), []byte("x"), 0644)
	for i := 1; i <= 11; i++ {
		if err := step(t, src, filepath.Join(dest, "Versions"), fmt.Sprintf("2026-10-%02d_040000", i), 8, dbOK); err != nil {
			t.Fatal(err)
		}
	}
	v := listVersions(dest)
	if len(v) != 8 || !strings.Contains(v[0], "10-04") || !strings.Contains(v[7], "10-11") {
		t.Fatalf("%v", v)
	}
}

func TestParseIntegrity(t *testing.T) {
	cases := []struct {
		out  string
		err  error
		want string
	}{
		{"ok\r\n", nil, dbOK},
		{"*** in database main ***\nPage 5: btreeInitPage() returns error code 11\n", nil, dbCorrupt},
		{"Error: database disk image is malformed\n", errors.New("exit 11"), dbCorrupt},
		{"Error: file is not a database\n", errors.New("exit 26"), dbCorrupt},
		{"Error: database is locked\n", errors.New("exit 5"), dbUnknown},
		{"Error: unable to open database file\n", errors.New("exit 14"), dbUnknown},
		{"", errors.New("exec failed"), dbUnknown},
		{"", nil, dbUnknown},
	}
	for _, c := range cases {
		if got := parseIntegrity(c.out, c.err); got != c.want {
			t.Errorf("%q -> %s, want %s", c.out, got, c.want)
		}
	}
}

func TestCorruptDatabaseKeepsGoodVersions(t *testing.T) {
	src, ver := t.TempDir(), filepath.Join(t.TempDir(), "Versions")
	os.WriteFile(filepath.Join(src, libDB), []byte("x"), 0644)
	for _, d := range []string{"01", "02", "03"} {
		if err := step(t, src, ver, "2026-11-"+d+"_040000", 3, dbOK); err != nil {
			t.Fatal(err)
		}
	}
	// 4 corrupt weeks: all 3 good versions stay, at most 2 corrupt copies are kept
	for _, d := range []string{"08", "15", "22", "29"} {
		if err := step(t, src, ver, "2026-11-"+d+"_040000", 3, dbCorrupt); err == nil {
			t.Fatal("expected an error for a corrupt database")
		}
	}
	good, _ := filepath.Glob(filepath.Join(ver, "PlexDB_*.zip"))
	bad, _ := filepath.Glob(filepath.Join(ver, "CORRUPT_PlexDB_*.zip"))
	if len(good) != 3 || len(bad) != 2 || len(listVersions(filepath.Dir(ver))) != 3 {
		t.Fatalf("good=%v bad=%v", good, bad)
	}
	// if the check could not run, the version is still taken
	if err := step(t, src, ver, "2026-12-06_040000", 3, dbUnknown); err != nil {
		t.Fatal(err)
	}
	good, _ = filepath.Glob(filepath.Join(ver, "PlexDB_*.zip"))
	if len(good) != 3 || !strings.Contains(good[2], "12-06") {
		t.Fatalf("%v", good)
	}
}

// ---------- free space ----------

func TestSpace(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Metadata", "Cache"), 0755)
	os.MkdirAll(filepath.Join(root, "Cache"), 0755)
	os.WriteFile(filepath.Join(root, "Metadata", "a"), make([]byte, 1000), 0644)
	os.WriteFile(filepath.Join(root, "Metadata", "Cache", "b"), make([]byte, 300), 0644) // nested same name: counted
	os.WriteFile(filepath.Join(root, "Cache", "c"), make([]byte, 5000), 0644)            // top level: skipped
	if n := dirSize(root, []string{"Cache"}); n != 1300 {
		t.Fatalf("dirSize=%d", n)
	}
	if neededSpace(100, 0) != 100+1<<30 || neededSpace(100, 50) != 150+1<<30 {
		t.Fatal("neededSpace")
	}

	dataDir, dest := t.TempDir(), t.TempDir()
	os.MkdirAll(dbDirOf(dataDir), 0755)
	os.WriteFile(filepath.Join(dbDirOf(dataDir), libDB), make([]byte, 4096), 0644)
	o := options{dest: dest}
	defer func() { freeSpaceFn = freeSpace }()
	freeSpaceFn = func(string) (uint64, bool) { return 500 << 20, true } // 500 MB
	if err := spaceCheck(o, dataDir, filepath.Join(dest, "Data")); err == nil {
		t.Fatal("expected an error when space is short")
	}
	freeSpaceFn = func(string) (uint64, bool) { return 50 << 30, true }
	if err := spaceCheck(o, dataDir, filepath.Join(dest, "Data")); err != nil {
		t.Fatal(err)
	}
	freeSpaceFn = func(string) (uint64, bool) { return 0, false } // unreadable: do not block
	if err := spaceCheck(o, dataDir, filepath.Join(dest, "Data")); err != nil {
		t.Fatal(err)
	}
}

// ---------- scheduling ----------

func TestScheduleHelpers(t *testing.T) {
	c := taskArgs(options{dest: `D:\Tools\PlexBackup`, keep: 8, logs: true, cache: true})
	if c != `backup -dest "D:\Tools\PlexBackup" -keep 8 -notify -logs -cache` {
		t.Fatal(c)
	}
	for in, want := range map[string]string{"4:00": "04:00", "04.30": "04:30", "23:59": "23:59", " 0:05 ": "00:05"} {
		if got, err := parseTime(in); err != nil || got != want {
			t.Fatalf("%s -> %s %v", in, got, err)
		}
	}
	for _, bad := range []string{"25:00", "4pm", "", "12:60"} {
		if _, err := parseTime(bad); err == nil {
			t.Fatalf("invalid time accepted: %q", bad)
		}
	}
	if dayCodes["7"] != "SUN" || dayCodes["sunday"] != "SUN" || dayCodes["1"] != "MON" || len(dayNames) != 7 {
		t.Fatal("day codes")
	}
	for code := range dayNames { // every code that can be produced has a full name
		found := false
		for _, v := range dayCodes {
			found = found || v == code
		}
		if !found {
			t.Fatal(code)
		}
	}
	if err := doSchedule(options{day: "someday", at: "04:00"}); err == nil {
		t.Fatal("invalid day accepted")
	}
	if err := doSchedule(options{day: "7", at: "nope"}); err == nil {
		t.Fatal("invalid time accepted")
	}
}

func TestTaskXML(t *testing.T) {
	x := buildTaskXML(`D:\A & B\PlexBackup.exe`, taskArgs(options{dest: `D:\A & B\PlexBackup`, keep: 8}), "Sunday", "04:00",
		time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC))
	var task struct {
		Triggers struct {
			CalendarTrigger struct {
				StartBoundary  string
				ScheduleByWeek struct {
					DaysOfWeek struct{ Sunday *struct{} }
				}
			}
		}
		Settings struct{ StartWhenAvailable bool }
		Actions  struct {
			Exec struct{ Command, Arguments string }
		}
	}
	// encoding/xml cannot read the UTF-16 declaration; the body is the same
	if err := xml.Unmarshal([]byte(strings.Replace(x, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)), &task); err != nil {
		t.Fatal(err)
	}
	if task.Triggers.CalendarTrigger.StartBoundary != "2026-12-10T04:00:00" ||
		task.Triggers.CalendarTrigger.ScheduleByWeek.DaysOfWeek.Sunday == nil ||
		!task.Settings.StartWhenAvailable ||
		task.Actions.Exec.Command != `D:\A & B\PlexBackup.exe` ||
		task.Actions.Exec.Arguments != `backup -dest "D:\A & B\PlexBackup" -keep 8 -notify` {
		t.Fatalf("%+v", task)
	}
	b := utf16File("aç")
	if len(b) != 6 || b[0] != 0xFF || b[1] != 0xFE || b[2] != 'a' || b[3] != 0 || b[4] != 0xE7 {
		t.Fatalf("% x", b)
	}
}

// ---------- command level ----------

func TestFailureAlertAndHistory(t *testing.T) {
	var got []string
	defer func() { alertFn = alertBox }()
	alertFn = func(title, text string) { got = append(got, title+"|"+text) }
	t.Setenv("LOCALAPPDATA", filepath.Join(t.TempDir(), "none")) // no Plex data folder -> backup fails
	dest := t.TempDir()
	if err := run("backup", options{dest: dest}); err == nil || len(got) != 0 {
		t.Fatalf("no alert expected without -notify: %v %v", err, got)
	}
	if err := run("backup", options{dest: dest, notify: true}); err == nil || len(got) != 1 ||
		!strings.Contains(got[0], "backup failed") || !strings.Contains(got[0], "backup-history.log") {
		t.Fatalf("%v %v", err, got)
	}
	h, _ := os.ReadFile(filepath.Join(dest, "backup-history.log"))
	if strings.Count(string(h), "ERROR:") != 2 {
		t.Fatalf("history: %s", h)
	}
	if err := run("nonsense", options{dest: dest}); err == nil {
		t.Fatal("unknown command accepted")
	}
}

func TestRestoreRefusesWithoutBackup(t *testing.T) {
	if err := run("restore", options{dest: t.TempDir(), yes: true}); err == nil || !strings.Contains(err.Error(), "no Plex library database") {
		t.Fatalf("%v", err)
	}
}

func TestEverythingIsEnglishASCII(t *testing.T) {
	// user-facing source must stay ASCII (no leftover non-English strings)
	for _, f := range []string{"main.go", "gui.go", "ui.html", "sys_windows.go", "sys_other.go", "README.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range b {
			if c > 127 {
				t.Fatalf("%s: non-ASCII byte at offset %d", f, i)
			}
		}
	}
	_ = io.Discard
}
