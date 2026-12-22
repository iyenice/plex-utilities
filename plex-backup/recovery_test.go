//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// powerCut runs f and stops it dead at the given restore step.
func powerCut(t *testing.T, step string, f func() error) {
	t.Helper()
	restoreStepFn = func(s string) {
		if s == step {
			panic("power cut")
		}
	}
	defer func() {
		restoreStepFn = func(string) {}
		if recover() == nil {
			t.Fatalf("step %q never came", step)
		}
	}()
	err := f()
	t.Errorf("finished instead: %v", err)
}

// cutRestore: a backup, then newer data in Plex, then a restore cut off at step.
func cutRestore(t *testing.T, step string) (f *fakeWin, before []string, reg string) {
	f = newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	f.plexStarted()
	write(t, filepath.Join(dbDirOf(f.dataDir), libDB), "library-newer")
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="NewerName"`+"\n")
	before, reg = tree(f.dataDir), read(filepath.Join(f.state, "registry"))
	f.nextWeek()
	o := f.opts()
	o.yes = true
	powerCut(t, step, func() error { return run("restore", o) })
	return f, before, reg
}

var restoreSteps = []string{"journal", "registry", "target", "aside", "files"}

func TestPowerCutDuringRestoreCanBeUndone(t *testing.T) {
	for _, step := range restoreSteps {
		t.Run(step, func(t *testing.T) {
			f, before, reg := cutRestore(t, step)
			o := f.opts()
			o.yes = true
			mirror := tree(filepath.Join(f.dest, "Data"))
			if err := run("backup", o); !errors.Is(err, errUnfinished) {
				t.Fatalf("a half-restored Plex was backed up: %v", err)
			}
			if err := run("restore", o); !errors.Is(err, errUnfinished) {
				t.Fatalf("a second restore started: %v", err)
			}
			if !slices.Equal(mirror, tree(filepath.Join(f.dest, "Data"))) {
				t.Fatal("the backup changed")
			}
			if err := run("undo-restore", o); err != nil {
				t.Fatal(err)
			}
			if got := tree(f.dataDir); !slices.Equal(got, before) {
				t.Fatalf("library not as before:\n%v\n%v", got, before)
			}
			if got := read(filepath.Join(f.state, "registry")); got != reg {
				t.Fatalf("settings not as before: %q, want %q", got, reg)
			}
			if !f.plexStarted() {
				t.Fatal("Plex ran before the restore, so it should run again")
			}
			if err := run("undo-restore", o); err == nil || !strings.Contains(err.Error(), "no unfinished restore") {
				t.Fatalf("undo twice: %v", err)
			}
			if err := run("backup", o); err != nil {
				t.Fatalf("backups stay blocked: %v", err)
			}
		})
	}
}

// The undo is cut off after the folder is back but before the settings are.
func TestPowerCutDuringUndo(t *testing.T) {
	f, before, reg := cutRestore(t, "files")
	o := f.opts()
	o.yes = true
	t.Setenv("FAKE_REG_IMPORT_FAIL", "1")
	if err := run("undo-restore", o); err == nil || !unfinishedRestore(f.dest) {
		t.Fatalf("a failed undo must stay repeatable: %v", err)
	}
	os.Unsetenv("FAKE_REG_IMPORT_FAIL")
	if err := run("undo-restore", o); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tree(f.dataDir), before) || read(filepath.Join(f.state, "registry")) != reg {
		t.Fatal("not as before the restore")
	}
}

func TestPowerCutOnAComputerWithoutPlexData(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(f.dataDir) // new PC
	os.Remove(filepath.Join(f.state, "registry"))
	o := f.opts()
	o.yes = true
	f.nextWeek()
	powerCut(t, "files", func() error { return run("restore", o) })
	if err := run("undo-restore", o); err != nil {
		t.Fatal(err)
	}
	if exists(f.dataDir) || exists(filepath.Join(f.state, "registry")) {
		t.Fatal("there was no Plex data before, so none should be left in place")
	}
	if err := run("restore", o); err != nil {
		t.Fatalf("restore after the undo: %v", err)
	}
}

func TestFinishedOrFailedRestoreLeavesNoJournal(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.yes = true
	if err := run("backup", o); err != nil {
		t.Fatal(err)
	}
	f.nextWeek()
	if err := run("restore", o); err != nil || unfinishedRestore(f.dest) {
		t.Fatalf("restore: %v, journal left: %v", err, unfinishedRestore(f.dest))
	}
	f.nextWeek()
	write(t, filepath.Join(f.state, "integrity"), "broken\n")
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "put back") || unfinishedRestore(f.dest) {
		t.Fatalf("failed restore: %v, journal left: %v", err, unfinishedRestore(f.dest))
	}
}

func TestUndoRefusesWhatItShouldNotTouch(t *testing.T) {
	f, _, _ := cutRestore(t, "files")
	o := f.opts()
	o.yes = true
	path := filepath.Join(f.dest, restoreJournalFile)
	good, _ := loadJournal(f.dest)
	victim := filepath.Join(filepath.Dir(f.dest), "Photos")
	write(t, filepath.Join(victim, "a.jpg"), "x")
	try := func(name string, change func(j *restoreJournal), want string) {
		t.Helper()
		j := good
		change(&j)
		b, _ := json.Marshal(j)
		write(t, path, string(b))
		live := tree(filepath.Dir(f.dataDir))
		if err := run("undo-restore", o); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		if !slices.Equal(live, tree(filepath.Dir(f.dataDir))) || !exists(filepath.Join(victim, "a.jpg")) || !exists(path) {
			t.Errorf("%s: something was changed", name)
		}
	}
	try("other folder", func(j *restoreJournal) { j.Target, j.Aside = victim, "" }, "not Plex's")
	try("other aside", func(j *restoreJournal) { j.Aside = victim }, "not Plex's")
	try("path in the date", func(j *restoreJournal) { j.Started = "../../x" }, "not Plex's")
	try("settings elsewhere", func(j *restoreJournal) { j.RegBefore = "../evil.reg" }, "outside")
	try("settings missing", func(j *restoreJournal) { j.RegBefore = "BeforeRestore_x.reg" }, "not usable")
	try("other computer", func(j *restoreJournal) { j.Computer = "OTHERPC" }, "OTHERPC")
	try("drive missing", func(j *restoreJournal) {
		j.Target = filepath.Join(filepath.Dir(f.dest), "gone", "Plex Media Server")
		j.Aside = j.Target + ".before-restore-1"
	}, "attached")
	write(t, path, "")
	if err := run("undo-restore", o); err == nil || !strings.Contains(err.Error(), "by hand") || !unfinishedRestore(f.dest) {
		t.Errorf("empty journal: %v", err)
	}
	f.foreign = true
	b, _ := json.Marshal(good)
	write(t, path, string(b))
	if err := run("undo-restore", o); err == nil || !strings.Contains(err.Error(), "another Windows account") {
		t.Errorf("foreign Plex: %v", err)
	}
}

// Another PC that shares the backup folder keeps its own backups going.
func TestUnfinishedRestoreOnAnotherComputer(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.dest, restoreJournalFile), `{"Computer":"OTHERPC"}`)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
}

// R-07: the space that counts is on the drive the backup's own settings name.
func TestRestoreMeasuresTheRightDrive(t *testing.T) {
	f := newFakeWin(t)
	big := filepath.Join(t.TempDir(), "BigDisk")
	os.MkdirAll(big, 0755)
	regStringFn = func(string) string {
		if strings.Contains(read(filepath.Join(f.state, "registry")), "BigDisk") {
			return big
		}
		return ""
	}
	os.Rename(f.dataDir, filepath.Join(big, "Plex Media Server"))
	write(t, filepath.Join(f.state, "registry"), fmt.Sprintf(`"LocalAppDataPath"="%s"`, big)+"\n")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	// new PC: small system drive, empty big drive
	os.RemoveAll(filepath.Join(big, "Plex Media Server"))
	write(t, filepath.Join(f.state, "registry"), `"FriendlyName"="fresh"`+"\n")
	bigFree := uint64(500 << 30)
	freeSpaceFn = func(p string) (uint64, bool) {
		if strings.HasPrefix(p, big) {
			return bigFree, true
		}
		return 1 << 20, true
	}
	o := f.opts()
	o.yes = true
	f.nextWeek()
	bigFree = 1 << 20
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatalf("the target drive is full: %v", err)
	}
	bigFree = 500 << 30
	if err := run("restore", o); err != nil {
		t.Fatalf("the target drive has room: %v", err)
	}
}

// R-01: as administrator, Plex is started with normal rights, or it says so.
func TestPlexStartsWithNormalRights(t *testing.T) {
	f := newFakeWin(t)
	defer func() { startAsUserFn = startAsUser }()
	asked := ""
	startAsUserFn = func(exe string) bool { asked = exe; os.Remove(filepath.Join(f.state, "killed")); return true }
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if asked != f.plexExe || exists(filepath.Join(f.state, "plex-started")) {
		t.Fatalf("asked %q; started a second time as administrator: %v", asked, exists(filepath.Join(f.state, "plex-started")))
	}
	startAsUserFn = func(string) bool { return true } // Explorer did nothing
	f.nextWeek()
	if err := run("backup", f.opts()); err != nil || !f.plexStarted() {
		t.Fatalf("Plex was left stopped: %v", err)
	}
}

// R-04
func TestAgeOfTheLastGoodBackup(t *testing.T) {
	f := newFakeWin(t)
	f.fakeTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	for _, c := range []struct {
		hist string
		want int
	}{
		{"", -1},
		{"2026-12-20 04:00:00  ERROR: disk full\n", -1},
		{"2026-12-01 04:00:00  OK verified\n2026-12-20 04:00:00  ERROR: disk full\n", 21},
		{"2026-12-01 04:00:00  OK verified\n" + strings.Repeat("2026-12-20 04:00:00  ERROR: x\n", 50), 21},
		{"2026-12-22 04:00:00  OK not verified: x\n", 0},
		{"2027-12-22 04:00:00  OK verified\n", 0}, // clock was ahead
	} {
		if got := goodDaysAgo(c.hist); got != c.want {
			t.Errorf("%q: %d, want %d", c.hist, got, c.want)
		}
	}
}

// A path that cannot be read from the export is measured after the import, and undone.
func TestSpaceIsMeasuredAgainAfterTheImport(t *testing.T) {
	f := newFakeWin(t)
	write(t, filepath.Join(f.state, "registry"), `"LocalAppDataPath"=hex(2):42,00`+"\n")
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	before := tree(f.dataDir)
	f.free = 1 << 20
	f.nextWeek()
	o := f.opts()
	o.yes = true
	if err := run("restore", o); err == nil || !strings.Contains(err.Error(), "not enough free space") || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("restore into a full drive: %v", err)
	}
	if !slices.Equal(before, tree(f.dataDir)) || unfinishedRestore(f.dest) {
		t.Fatal("not as before")
	}
}
