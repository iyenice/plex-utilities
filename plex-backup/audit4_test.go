//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// movePlexFolder does what people do when C: is full: move the Plex folder to
// another disk and leave a link in its old place.
func movePlexFolder(t *testing.T, f *fakeWin) (real string) {
	t.Helper()
	real = filepath.Join(t.TempDir(), "BigDisk", "PlexData")
	os.MkdirAll(filepath.Dir(real), 0755)
	if err := os.Rename(f.dataDir, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, f.dataDir); err != nil {
		t.Fatal(err)
	}
	return real
}

func isLink(p string) bool { _, err := os.Readlink(p); return err == nil }

// PB-22: the first backup must know how much there is to copy.
func TestSpaceCheckSeesThroughALinkedPlexFolder(t *testing.T) {
	f := newFakeWin(t)
	plain := dirSize(f.dataDir, nil)
	movePlexFolder(t, f)
	if got := dirSize(f.dataDir, nil); got != plain || got == 0 {
		t.Fatalf("%d bytes counted, want %d", got, plain)
	}
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if !backupHasDatabase(filepath.Join(f.dest, "Data")) {
		t.Fatal("no database in the backup")
	}
}

// PB-22: a restore makes a real folder where the link is, so that disk needs the
// space, and the user must hear about it.
func TestRestoreOverALinkedPlexFolder(t *testing.T) {
	f := newFakeWin(t)
	real := movePlexFolder(t, f)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.nextWeek()
	home := filepath.Dir(f.dataDir)
	small := false
	freeSpaceFn = func(p string) (uint64, bool) {
		if small && p == home {
			return 1 << 20, true // C: is full, the big disk is not
		}
		return 500 << 30, true
	}
	o := f.opts()
	o.yes = true

	small = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("restore onto a full disk: %v", err)
	}
	small = false
	o.strict = true // the window, without "restore anyway"
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("not told that the library moves to another disk: %v", err)
	}
	if !isLink(f.dataDir) {
		t.Fatal("the link was touched")
	}

	// a restore that fails later puts the link back
	o.strict = false
	write(t, filepath.Join(f.state, "integrity"), "broken\n")
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("%v", err)
	}
	if !isLink(f.dataDir) || !backupHasDatabase(real) {
		t.Fatal("the link was not put back")
	}
	write(t, filepath.Join(f.state, "integrity"), "ok\n")
	f.nextWeek()
	if err := run("restore", o); err != nil {
		t.Fatal(err)
	}
	if isLink(f.dataDir) || !backupHasDatabase(f.dataDir) || !backupHasDatabase(real) {
		t.Fatal("want a real folder with the library, and the old files untouched")
	}
}

// PB-23: Windows can take many seconds over a network drive that is offline, so
// the drives are listed before Plex stops.
func TestDrivesAreListedWhilePlexStillRuns(t *testing.T) {
	f := newFakeWin(t)
	asked, late := 0, 0
	note := func() {
		asked++
		if exists(filepath.Join(f.state, "killed")) && !exists(filepath.Join(f.state, "plex-started")) {
			late++
		}
	}
	listDrivesFn = func() []Drive { note(); return []Drive{dC, dE, dF} }
	plexVersionFn = func(string) string { note(); return "1.41.3.9314" }
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if m, err := loadMap(f.dest); asked < 2 || late > 0 || err != nil || len(m.Drives) != 3 || m.PlexVersion == "" {
		t.Fatalf("asked %d times, %d of them with Plex stopped, map %+v %v", asked, late, m, err)
	}
}

// PB-24: Plex opened while the files are being put back writes into them.
func TestPlexOpenedDuringARestore(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.nextWeek()
	write(t, filepath.Join(f.dataDir, "mine.txt"), "now")
	opened := false
	was := restoreStepFn
	t.Cleanup(func() { restoreStepFn = was })
	restoreStepFn = func(step string) {
		if step == "files" && !opened {
			opened = true
			os.Remove(filepath.Join(f.state, "killed")) // Plex runs again
		}
	}
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "put back") || !strings.Contains(err.Error(), "started") {
		t.Fatalf("restore reported: %v", err)
	}
	if !opened || !exists(filepath.Join(f.dataDir, "mine.txt")) || exists(filepath.Join(f.dest, restoreJournalFile)) {
		t.Fatal("not everything was put back")
	}
	if err := run("restore", o); err != nil {
		t.Fatalf("second try: %v", err)
	}
}
