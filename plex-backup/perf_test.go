//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestPerfDatabaseVersion times the steps that run while Plex is stopped.
// Run with PLEXBACKUP_PERF=/path/to/folder-with-library.db.
func TestPerfDatabaseVersion(t *testing.T) {
	src := os.Getenv("PLEXBACKUP_PERF")
	if src == "" {
		t.Skip("set PLEXBACKUP_PERF")
	}
	{
		ver := t.TempDir()
		t0 := time.Now()
		zp, err := createDBVersion(src, ver, "perf")
		t1 := time.Now()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := verifyZip(zp); err != nil {
			t.Fatal(err)
		}
		t2 := time.Now()
		fi, _ := os.Stat(zp)
		in, _ := os.Stat(filepath.Join(src, libDB))
		t.Logf("zip %5.1fs  verify %4.1fs  %d MB -> %d MB", t1.Sub(t0).Seconds(), t2.Sub(t1).Seconds(), in.Size()>>20, fi.Size()>>20)
	}
}
