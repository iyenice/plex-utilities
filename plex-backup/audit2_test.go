//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func lockText(pid int, started time.Time) string {
	host, _ := os.Hostname()
	return fmt.Sprintf("pid %d, computer %s, started %s\r\n", pid, host, started.Format("2006-01-02 15:04:05"))
}

// PB-13: a run that is still going keeps its lock, however long it takes.
func TestLockOfALongBackupHolds(t *testing.T) {
	f := newFakeWin(t)
	p := filepath.Join(f.dest, lockFile)
	start := time.Now().Add(-lockMaxAge - time.Hour)
	write(t, p, lockText(os.Getpid(), start))
	os.Chtimes(p, start, start)
	if err := run("backup", f.opts()); err == nil || !strings.Contains(err.Error(), "another backup") {
		t.Fatalf("a second backup started into the same folder: %v", err)
	}
}

// PB-14: the folder was typed with a slash at the end.
func TestScheduleIsNotOutdatedBecauseOfASlash(t *testing.T) {
	f := newFakeWin(t)
	o := f.opts()
	o.day, o.at = "7", "04:00"
	o.dest += string(filepath.Separator)
	if err := run("schedule", o); err != nil {
		t.Fatal(err)
	}
	if s := currentSchedule(o); s == nil || s.Outdated {
		t.Fatalf("the window keeps asking to schedule again: %+v", s)
	}
}

// PB-15: the folder picker and the backup agree on what a backup folder is.
func TestPickerDoesNotTakeAVersionsFolderForABackup(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "Versions"), 0755)
	if browse(d).HasBackup {
		t.Fatal("any folder with Versions inside is shown as a backup")
	}
	write(t, filepath.Join(d, "Versions", "PlexDB_2026-12-06_040000.zip"), "x")
	if !browse(d).HasBackup {
		t.Fatal("a real backup is not recognised")
	}
}

// PB-16: a power cut while saving must not leave half a settings file.
func TestSettingsAreReplacedInOneStep(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "PlexBackup.json")
	if err := saveSettings(p, Settings{Dest: "/a"}); err != nil {
		t.Fatal(err)
	}
	old, _ := os.Open(p) // the old file must stay whole until the new one is complete
	defer old.Close()
	if err := saveSettings(p, Settings{Dest: "/bb"}); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4096)
	n, _ := old.Read(b)
	if !strings.Contains(string(b[:n]), `"/a"`) || loadSettings(p).Dest != "/bb" {
		t.Fatalf("the file was overwritten in place: %s", b[:n])
	}
}

// PB-13: after a power cut another program may have the dead run's process number.
func TestLockOfADeadRunWhoseNumberWasReused(t *testing.T) {
	f := newFakeWin(t)
	defer func() { processStartFn = processStart }()
	boot := time.Now().Add(-10 * time.Minute)
	processStartFn = func(int) (time.Time, bool) { return boot, true } // some other program
	p := filepath.Join(f.dest, lockFile)
	write(t, p, lockText(4242, boot.Add(-time.Hour)))
	if err := run("backup", f.opts()); err != nil {
		t.Fatalf("blocked by a program that is not Plex Backup: %v", err)
	}
	write(t, p, lockText(4242, boot.Add(time.Minute))) // written by that program: it is Plex Backup
	if err := run("backup", f.opts()); err == nil {
		t.Fatal("a running backup lost its lock")
	}
}

// PB-17: the PC stays awake while Plex is stopped, and may sleep afterwards.
func TestPCStaysAwakeDuringABackup(t *testing.T) {
	f := newFakeWin(t)
	defer func() { keepAwakeFn = keepAwake }()
	state := ""
	keepAwakeFn = func() func() { state += "on "; return func() { state += "off " } }
	integ := integrityFn
	defer func() { integrityFn = integ }()
	integrityFn = func(a, b string) string { state += "work "; return dbOK }
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(state, "on work") || !strings.HasSuffix(state, "work off ") {
		t.Fatal(state)
	}
}

// PB-18: a task that is ended by Windows leaves Plex stopped, so give it time.
func TestWeeklyTaskHasTimeForALongBackup(t *testing.T) {
	if !strings.Contains(buildTaskXML("x", "", "Sunday", "04:00", time.Now()), "<ExecutionTimeLimit>PT72H<") {
		t.Fatal("a backup of more than 12 hours is ended half way")
	}
}

// The window is told about a backup and a restore that were cut off.
func TestStatusTellsAboutUnfinishedWork(t *testing.T) {
	g, srv, dest := guiSetup(t)
	want := func(incomplete, unfinished bool) {
		t.Helper()
		_, s := call(t, srv, g.token, "GET", "/api/status", nil)
		if s["incomplete"] != incomplete || s["unfinished"] != unfinished {
			t.Fatalf("incomplete %v, unfinished %v", s["incomplete"], s["unfinished"])
		}
	}
	want(false, false)
	write(t, filepath.Join(dest, incompleteFlag), "x")
	want(true, false)
	host, _ := os.Hostname()
	write(t, filepath.Join(dest, restoreJournalFile), fmt.Sprintf(`{"Computer":%q}`, host))
	want(true, true)
}
