//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func copies(f *fakeWin) string {
	return strings.ReplaceAll(strings.TrimSpace(read(filepath.Join(f.state, "copies"))), "\n", ", ")
}

// PB-19: USB disks (exFAT, FAT) and many NAS boxes store rounded file times. Without
// /FFT every file looks changed there and is copied again each week, Plex stopped.
func TestCopyAllowsForRoundedFileTimes(t *testing.T) {
	for _, a := range [][]string{robocopyArgs("s", "d", nil), preCopyArgs("s", "d", nil)} {
		if !slices.Contains(a, "/FFT") {
			t.Fatal(a)
		}
	}
}

// PB-20: the first copy can take hours; all but the databases is copied while Plex runs.
func TestFirstBackupCopiesMostWhilePlexRuns(t *testing.T) {
	f := newFakeWin(t)
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if got := copies(f); got != "copy online, mirror offline" {
		t.Fatal(got)
	}
	want := slices.DeleteFunc(tree(f.dataDir), func(p string) bool {
		top := strings.Split(p, string(filepath.Separator))[0]
		return top == "Updates" || top == "Cache" || top == "Logs" || top == "Crash Reports"
	})
	if got := tree(filepath.Join(f.dest, "Data")); len(got) != len(want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	f.plexStarted()
	f.nextWeek()
	os.Remove(filepath.Join(f.state, "copies"))
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if got := copies(f); got != "mirror offline" {
		t.Fatalf("a weekly backup needs one pass: %s", got)
	}
}

func TestNoEarlyCopyWhenPlexIsStopped(t *testing.T) {
	f := newFakeWin(t)
	f.running = false
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if got := copies(f); got != "mirror offline" && got != "mirror online" {
		t.Fatal(got)
	}
}

func TestEarlyCopyLeavesTheLiveDatabaseAlone(t *testing.T) {
	a := preCopyArgs("s", "d", []string{"Cache"})
	i, j := slices.Index(a, "/XF"), slices.Index(a, "/XD")
	if slices.Contains(a, "/MIR") || slices.Contains(a, "/PURGE") || i < 0 || j < i || !slices.Equal(a[i+1:j], dbFileNames()) {
		t.Fatal(a)
	}
	if !slices.Contains(a, "/R:0") {
		t.Fatal("files that Plex holds open must not slow the early copy down", a)
	}
}

// The PC is switched off during the early copy: the next run goes on, it does not
// take the half-filled Data folder for someone else's.
func TestEarlyCopyThatWasCutOffIsContinued(t *testing.T) {
	f := newFakeWin(t)
	early := preCopyFn
	defer func() { preCopyFn = early }()
	preCopyFn = func(src, dst string, ex []string, log string) error {
		write(t, filepath.Join(dst, "Metadata", "Movies", "a", "poster.jpg"), "half")
		panic("power cut")
	}
	func() {
		defer func() { recover() }()
		run("backup", f.opts())
	}()
	preCopyFn = early
	if f.plexStarted() || exists(filepath.Join(f.state, "killed")) {
		t.Fatal("Plex was stopped before the early copy was over")
	}
	os.Remove(filepath.Join(f.dest, "backup-history.log")) // a power cut writes no history
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
	if got := read(filepath.Join(f.dest, "Data", "Metadata", "Movies", "a", "poster.jpg")); got != "poster-v1" {
		t.Fatal(got)
	}
}

// Problems in the early copy (a file in use) are left to the real one.
func TestEarlyCopyProblemsDoNotStopTheBackup(t *testing.T) {
	f := newFakeWin(t)
	early := preCopyFn
	defer func() { preCopyFn = early }()
	preCopyFn = func(src, dst string, ex []string, log string) error { return os.ErrPermission }
	if err := run("backup", f.opts()); err != nil {
		t.Fatal(err)
	}
}

// PB-21: FAT and exFAT disks cannot store a date before 1980, so the mark that makes
// a damaged copy be replaced must be later.
func TestDamagedCopyMarkFitsOnAUSBDisk(t *testing.T) {
	if damagedMark.Before(time.Date(1980, 1, 2, 0, 0, 0, 0, time.UTC)) || damagedMark.After(time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(damagedMark)
	}
}
