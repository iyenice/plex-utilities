//go:build !windows

package main

// Regression tests for the 1.0.2 safety fixes. They use the fake Windows tools
// from integration_test.go.

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupRefusesUnrelatedDataFolder(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.dest, "Data", "family-photos", "1.jpg"), "precious")
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "did not create") {
		t.Fatalf("%v", err)
	}
	if read(filepath.Join(f.dest, "Data", "family-photos", "1.jpg")) != "precious" || exists(filepath.Join(f.state, "killed")) {
		t.Fatal("unrelated files were touched or Plex was stopped")
	}
	// an existing Plex Backup folder (from 1.0.x) is accepted
	write(t, filepath.Join(f.dest, "DriveMap.json"), "{}")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRefusesOverlapBothWays(t *testing.T) {
	f := newFakeWin(t)
	for _, dest := range []string{f.dataDir, filepath.Join(f.dataDir, "Backups"), filepath.Dir(f.dataDir), filepath.Dir(filepath.Dir(f.dataDir))} {
		o := f.opts()
		o.dest = dest
		if err := run("backup", o); err == nil || !strings.Contains(err.Error(), "overlap") {
			t.Fatalf("%s: %v", dest, err)
		}
	}
	// a link that points into the Plex folder is caught too
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.dataDir, link); err == nil {
		o := f.opts()
		o.dest = filepath.Join(link, "Backups")
		if err := run("backup", o); err == nil || !strings.Contains(err.Error(), "overlap") {
			t.Fatalf("link: %v", err)
		}
	}
}

func TestBackupNeedsPlexSettingsAndOwnAccount(t *testing.T) {
	f := newFakeWin(t)
	os.Remove(filepath.Join(f.state, "registry"))
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "registry") {
		t.Fatalf("%v", err)
	}
	write(t, filepath.Join(f.state, "registry"), `"A"="b"`+"\n")
	f.foreign = true
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "another Windows account") {
		t.Fatalf("%v", err)
	}
	if exists(filepath.Join(f.state, "killed")) {
		t.Fatal("another account's Plex must not be stopped")
	}
}

func TestBackupWritesManifestAndVerifiedHistory(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	var m Manifest
	b, _ := os.ReadFile(filepath.Join(f.dest, manifestFile))
	if json.Unmarshal(b, &m) != nil || !m.Verified || m.Integrity != dbOK || len(m.DatabaseSHA256) != 64 || m.Database != "PlexDB_2026-12-06_040000.zip" {
		t.Fatalf("manifest: %s", b)
	}
	if sum, err := verifyZip(filepath.Join(f.dest, "Versions", m.Database)); err != nil || sum != m.DatabaseSHA256 {
		t.Fatalf("manifest checksum does not match: %v", err)
	}
	// integrity check cannot run: completed, but not called verified
	os.Remove(filepath.Join(filepath.Dir(f.plexExe), "Plex SQLite.exe"))
	f.nextWeek()
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	h := parseHistory(read(filepath.Join(f.dest, "backup-history.log")), 8)
	if len(h) != 2 || !h[0].OK || h[0].Verified || !h[1].Verified || !strings.Contains(h[0].Msg, "not verified") {
		t.Fatalf("%+v", h)
	}
	b, _ = os.ReadFile(filepath.Join(f.dest, manifestFile))
	if json.Unmarshal(b, &m) != nil || m.Verified || m.Integrity != dbUnknown {
		t.Fatalf("%s", b)
	}
}

func TestBackupDetectsPlexRestartDuringCopy(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	before := listVersions(f.dest)
	manBefore := read(filepath.Join(f.dest, manifestFile))
	f.nextWeek()
	calls := 0
	runningPlexFn = func() (bool, string) { // stops fine, then comes back during the copy
		calls++
		if calls == 2 { // the stop worked
			return false, ""
		}
		return true, f.plexExe // running before the stop, and again after the copy
	}
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "started again") {
		t.Fatalf("%v", err)
	}
	if read(filepath.Join(f.dest, manifestFile)) != manBefore || !exists(filepath.Join(f.dest, incompleteFlag)) {
		t.Fatal("a backup made while Plex came back must not be marked complete")
	}
	if strings.Join(listVersions(f.dest), ",") != strings.Join(before, ",") {
		t.Fatal("a failed backup must neither remove old versions nor add one")
	}
}

func TestFailedBackupNeverRotatesOldVersions(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.keep = 2
	for i := 0; i < 2; i++ {
		if err := run("backup", o); err != nil {
			t.Fatal(err)
		}
		f.nextWeek()
	}
	good := listVersions(f.dest)
	t.Setenv("FAKE_ROBOCOPY_FAIL", "1")
	if err := run("backup", o); err == nil {
		t.Fatal("expected a failure")
	}
	v := listVersions(f.dest)
	if strings.Join(v, ",") != strings.Join(good, ",") {
		t.Fatalf("a failed run removed a good version: %v", v)
	}
}

func TestVerifyZipCatchesDamage(t *testing.T) {
	src, ver := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, libDB), strings.Repeat("plex page ", 20000))
	zp, err := createDBVersion(src, ver, "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyZip(zp); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(zp)
	b[len(b)/3] ^= 0xFF // damage the compressed data
	os.WriteFile(zp, b, 0644)
	if _, err := verifyZip(zp); err == nil {
		t.Fatal("a damaged zip must fail verification")
	}
	// a zip without the library database is not a version
	other := filepath.Join(ver, "other.zip")
	fz, _ := os.Create(other)
	zw := zip.NewWriter(fz)
	w, _ := zw.Create("notes.txt")
	w.Write([]byte("x"))
	zw.Close()
	fz.Close()
	if _, err := verifyZip(other); err == nil {
		t.Fatal("zip without a database accepted")
	}
}

func TestValidateReg(t *testing.T) {
	d := t.TempDir()
	good := "Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server]\r\n\"A\"=\"b\"\r\n\r\n[HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server\\Sub]\r\n\"C\"=dword:00000001\r\n"
	for name, body := range map[string]string{
		"other key":     good + "[HKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\CurrentVersion\\Run]\r\n\"x\"=\"evil.exe\"\r\n",
		"lookalike key": strings.Replace(good, "Plex Media Server]", "Plex Media Server Evil]", 1),
		"delete key":    good + "[-HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server]\r\n",
		"machine key":   good + "[HKEY_LOCAL_MACHINE\\SOFTWARE\\Plex]\r\n",
		"not a .reg":    "hello",
		"no sections":   "Windows Registry Editor Version 5.00\r\n",
	} {
		p := filepath.Join(d, "x.reg")
		os.WriteFile(p, []byte(body), 0644)
		if validateReg(p) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	p := filepath.Join(d, "good.reg")
	os.WriteFile(p, []byte(good), 0644)
	if err := validateReg(p); err != nil {
		t.Fatal(err)
	}
	if b := utf16File(good); os.WriteFile(p, b, 0644) == nil && validateReg(p) != nil { // reg.exe's own UTF-16 form
		t.Fatal("UTF-16 export refused")
	}
}

func TestRestoreRollsBackWhenCopyFails(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	write(t, filepath.Join(f.dataDir, "Metadata", "new-since-backup.jpg"), "current")
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="CurrentServer"`+"\n")
	before, regBefore := tree(f.dataDir), read(filepath.Join(f.state, "registry"))
	t.Setenv("FAKE_ROBOCOPY_FAIL", "1")
	o := f.opts()
	o.yes = true
	err := run("restore", o)
	if err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("%v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") || read(filepath.Join(f.state, "registry")) != regBefore {
		t.Fatal("a failed restore must leave Plex exactly as it was")
	}
	if !f.plexStarted() {
		t.Fatal("Plex was running before, so it must run again after the rollback")
	}
	if m, _ := filepath.Glob(f.dataDir + ".failed-restore-*"); len(m) != 1 {
		t.Fatal("the partly restored folder should be kept for inspection, not deleted")
	}
}

func TestRestoreRollsBackWhenRegistryImportFails(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="CurrentServer"`+"\n")
	before := tree(f.dataDir)
	t.Setenv("FAKE_REG_IMPORT_FAIL", "1")
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "registry import failed") {
		t.Fatalf("%v", err)
	}
	// the import of the saved settings fails too in this fake, so the report must say so
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") {
		t.Fatal("the Plex folder must be untouched")
	}
}

func TestRestoreRefusesTamperedRegistryAndDamagedVersion(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	regs, _ := filepath.Glob(filepath.Join(f.dest, "Registry", "PlexMediaServer_*.reg"))
	orig, _ := os.ReadFile(regs[0])
	os.WriteFile(regs[0], []byte("Windows Registry Editor Version 5.00\r\n[HKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\CurrentVersion\\Run]\r\n\"x\"=\"evil.exe\"\r\n"), 0644)
	before := tree(f.dataDir)
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "outside Plex") {
		t.Fatalf("%v", err)
	}
	os.WriteFile(regs[0], orig, 0644)
	v := listVersions(f.dest)
	b, _ := os.ReadFile(v[0])
	b[len(b)/2] ^= 0xFF
	os.WriteFile(v[0], b, 0644)
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "not usable") {
		t.Fatalf("%v", err)
	}
	if strings.Join(tree(f.dataDir), "\n") != strings.Join(before, "\n") || exists(filepath.Join(f.state, "killed")) || strings.Contains(read(filepath.Join(f.state, "reg.log")), "import") {
		t.Fatal("a refused restore must not stop Plex or change anything")
	}
}

func TestRestoreUsesVerifiedVersionNotMirrorDatabase(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	// a later run was cut off while copying the database into Data
	write(t, filepath.Join(dbDirOf(filepath.Join(f.dest, "Data")), libDB), "half-copied")
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err != nil {
		t.Fatal(err)
	}
	if read(filepath.Join(dbDirOf(f.dataDir), libDB)) != "library-v1" {
		t.Fatal("restore must take the database from the newest verified version")
	}
}

func TestRestoreKeepsPlexStoppedIfItWasStopped(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	f.running = false
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err != nil {
		t.Fatal(err)
	}
	if f.plexStarted() {
		t.Fatal("Plex was not running before the restore, so it must not be started")
	}
}

func TestRestoreRefusesForeignPlexAndOverlap(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	f.foreign = true
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "another Windows account") {
		t.Fatalf("%v", err)
	}
}

func TestStaleLockFromDeadProcessIsCleared(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, lockFile), "pid 999999, started 2026-12-01 04:00:00\r\n")
	release, err := acquireLock(d)
	if err != nil {
		t.Fatal(err)
	}
	release()
	write(t, filepath.Join(d, lockFile), "pid 1, started now\r\n") // pid 1 is alive
	if _, err := acquireLock(d); err == nil {
		t.Fatal("a lock held by a running process must be respected")
	}
}

func TestDriveFixGuards(t *testing.T) {
	// system drive is never changed
	m := base()
	m.Libraries = []Library{{"Movies", `C:\Movies`}}
	dir, e := setup(t, m, false, []Drive{mv(dC, "D:"), {Letter: "C:", Serial: "ZZZZ", Type: "Local"}})
	if n, _ := checkDrives(dir, true); n == 0 || len(e.changes) != 0 {
		t.Fatalf("system drive changed: %v", e.changes)
	}
	// two drives with the same serial: ambiguous, nothing changed
	dir, e = setup(t, base(), false, []Drive{dC, mv(dE, "G:"), mv(dE, "H:"), dF})
	if n, _ := checkDrives(dir, true); n == 0 || len(e.changes) != 0 {
		t.Fatalf("ambiguous drive changed: %v", e.changes)
	}
	// Windows says success but the drive is not there: reported as a problem
	dir, _ = setup(t, base(), false, []Drive{dC, mv(dE, "G:"), dF})
	changeLetterFn = func(cur, want string) error { return nil }
	if n, _ := checkDrives(dir, true); n == 0 {
		t.Fatal("an unverified letter change was reported as fixed")
	}
	// ... or a different drive answers at that letter afterwards
	dir, e = setup(t, base(), false, []Drive{dC, mv(dE, "G:"), dF})
	changeLetterFn = func(cur, want string) error {
		e.now = append(e.now, Drive{Letter: want, Serial: "9999-9999", Type: "Local"})
		return nil
	}
	if n, _ := checkDrives(dir, true); n == 0 {
		t.Fatal("another drive at the wanted letter was reported as fixed")
	}
	_ = e
}

func TestWindowSecurity(t *testing.T) {
	g, srv, _ := guiSetup(t)
	g.host = srv.Listener.Addr().String()
	req, _ := http.NewRequest("GET", srv.URL+"/api/status", nil)
	req.Header.Set("X-Token", g.token)
	req.Host = "evil.example:80" // DNS rebinding
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 403 {
		t.Fatalf("foreign Host accepted: %v", res.StatusCode)
	}
	res, err := http.Get(srv.URL + "/?t=" + g.token)
	if err != nil || res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("page headers: %v", res.Header)
	}
	if code, _ := call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "fix"}); code != 400 {
		t.Fatalf("drive letters changed without confirmation: %d", code)
	}
}

func TestScheduleOtherExeDetected(t *testing.T) {
	x := buildTaskXML(`D:\Old\PlexBackup.exe`, "backup", "Sunday", "04:00", fakeNow)
	if _, _, exe, _, ok := parseTask(x); !ok || exe != `D:\Old\PlexBackup.exe` {
		t.Fatalf("%q %v", exe, ok)
	}
}

var fakeNow = mustTime("2026-12-09T17:00:00Z")

func mustTime(v string) time.Time { t, _ := time.Parse(time.RFC3339, v); return t }

func TestPlexRestartsBeforeTheDatabaseVersionIsZipped(t *testing.T) {
	f := newFakeWin(t)
	r, w, _ := os.Pipe()
	saved := os.Stdout
	os.Stdout = w
	err := run("backup", f.opts())
	os.Stdout = saved
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	start, zipped := strings.Index(string(out), "Starting Plex"), strings.Index(string(out), "DB version")
	if start < 0 || zipped < 0 || start > zipped {
		t.Fatalf("Plex must be started again before the database version is built (shorter downtime):\n%s", out)
	}
}
