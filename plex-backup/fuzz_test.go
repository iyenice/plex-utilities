package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The parsers below read text that comes from outside the program (tool
// output, files in the backup folder). They must never crash on any input.

func FuzzParseLibraries(f *testing.F) {
	f.Add("Movies\tE:\\Movies\r\nTV\tF:\\TV\r\n")
	f.Add("\t\t\t\n\r\n")
	f.Fuzz(func(t *testing.T, s string) {
		for _, l := range parseLibraries(s) {
			if l.Path == "" || strings.ContainsAny(l.Library, "\n") {
				t.Fatalf("bad row %+v", l)
			}
		}
	})
}

func FuzzParseIntegrity(f *testing.F) {
	f.Add("ok\n", false)
	f.Add("Error: database disk image is malformed", true)
	f.Fuzz(func(t *testing.T, s string, failed bool) {
		var err error
		if failed {
			err = errors.New("exit")
		}
		switch got := parseIntegrity(s, err); got {
		case dbOK:
			if strings.TrimSpace(s) != "ok" {
				t.Fatalf("%q reported healthy", s)
			}
		case dbCorrupt, dbUnknown:
		default:
			t.Fatalf("unexpected status %q", got)
		}
	})
}

func FuzzParseHistory(f *testing.F) {
	f.Add("2026-12-06 04:00:00  OK\r\n2026-12-13 04:00:00  ERROR: x\r\n")
	f.Add("2026-12-06 04:00:00  ")
	f.Fuzz(func(t *testing.T, s string) {
		rows := parseHistory(s, 8)
		if len(rows) > 8 {
			t.Fatal("limit ignored")
		}
		for _, r := range rows {
			if len(r.Time) != 16 {
				t.Fatalf("bad time %q", r.Time)
			}
		}
	})
}

func FuzzParseTaskXML(f *testing.F) {
	f.Add(buildTaskXML(`C:\a.exe`, "backup", "Sunday", "04:00", time.Unix(0, 0)))
	f.Add("<Task><Triggers><CalendarTrigger><StartBoundary>x</StartBoundary></CalendarTrigger></Triggers></Task>")
	f.Fuzz(func(t *testing.T, s string) {
		day, at, _, _, ok := parseTask(s)
		if ok && (day == "" || len(at) != 5) {
			t.Fatalf("accepted %q %q", day, at)
		}
		nextRun(day, at, time.Unix(1e9, 0))
	})
}

func FuzzSmallParsers(f *testing.F) {
	f.Add("04:00", "1.41.3.9314", "1.41")
	f.Fuzz(func(t *testing.T, a, b, c string) {
		if v, err := parseTime(a); err == nil && len(v) != 5 {
			t.Fatalf("parseTime(%q) = %q", a, v)
		}
		if compareVersions(b, c) != -compareVersions(c, b) {
			t.Fatalf("compareVersions not symmetric for %q %q", b, c)
		}
		startBoundary(time.Unix(1e9, 0), a)
		normalize(Settings{Dest: a, Day: b, Time: c})
		insideOf(a, b)
	})
}

func FuzzTaskXMLEscaping(f *testing.F) {
	f.Add(`C:\A & B\<x>"y'.exe`, `backup -dest "D:\x & y"`)
	f.Fuzz(func(t *testing.T, exe, args string) {
		if !strings.Contains(buildTaskXML(exe, args, "Sunday", "04:00", time.Unix(0, 0)), "<StartWhenAvailable>true") {
			t.Fatal("template damaged")
		}
		x := buildTaskXML(exe, args, "Sunday", "04:00", time.Unix(0, 0))
		// whatever the paths contain, they must not be able to add or close elements
		if strings.Count(x, "<Exec>") != 1 || strings.Count(x, "</Task>") != 1 || strings.Count(x, "<Command>") != 1 {
			t.Fatalf("path text broke out of its element:\n%s", x)
		}
	})
}

func TestStartBoundaryNeverInThePast(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC) // a Sunday, 10:00
	if got := startBoundary(now, "23:00"); got != "2026-12-13T23:00:00" {
		t.Fatal(got) // later today: tonight's run still counts
	}
	if got := startBoundary(now, "04:00"); got != "2026-12-14T04:00:00" {
		t.Fatal(got) // already passed today: must not look like a missed run
	}
	if got := startBoundary(now, "10:00"); got != "2026-12-14T10:00:00" {
		t.Fatal(got)
	}
}

func TestInsideOf(t *testing.T) {
	sep := string(filepath.Separator)
	base := sep + "Users" + sep + "x" + sep + "Plex Media Server"
	for child, want := range map[string]bool{
		base:                               true,
		base + sep + "Backups":             true,
		strings.ToUpper(base) + sep + "b":  true, // Windows paths ignore case
		base + " Backup":                   false,
		filepath.Dir(base):                 false,
		sep + "Other" + sep + "PlexBackup": false,
		base + sep + ".." + sep + "Other":  false,
	} {
		if got := insideOf(child, base); got != want {
			t.Errorf("insideOf(%q) = %v, want %v", child, got, want)
		}
	}
}

func TestLock(t *testing.T) {
	d := t.TempDir()
	release, err := acquireLock(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireLock(d); err == nil {
		t.Fatal("second lock must be refused")
	}
	release()
	if exists(filepath.Join(d, lockFile)) {
		t.Fatal("release did not remove the lock")
	}
	if _, err := acquireLock(filepath.Join(d, "missing", "folder")); err == nil || strings.Contains(err.Error(), "already using") {
		t.Fatalf("an unwritable folder must give a clear error: %v", err)
	}
}

func TestLargeDatabaseVersion(t *testing.T) {
	if os.Getenv("PLEXBACKUP_BIG") == "" {
		t.Skip("set PLEXBACKUP_BIG=1 to run the 600 MB round trip")
	}
	src, dst := t.TempDir(), t.TempDir()
	f, _ := os.Create(filepath.Join(src, libDB))
	chunk := []byte(strings.Repeat("plex-library-page-", 58254)) // ~1 MB
	for i := 0; i < 600; i++ {
		chunk[0] = byte(i)
		f.Write(chunk)
	}
	f.Close()
	zp, err := createDBVersion(src, filepath.Join(dst, "v"), "big")
	if err != nil {
		t.Fatal(err)
	}
	if err := extractDBVersion(zp, dst); err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(filepath.Join(src, libDB))
	b, _ := os.Stat(filepath.Join(dst, libDB))
	if a.Size() != b.Size() {
		t.Fatalf("%d != %d", a.Size(), b.Size())
	}
}

// FuzzValidateReg: a backup's .reg file is untrusted input. Whatever it holds,
// an accepted file may only name sections inside the Plex key.
func FuzzValidateReg(f *testing.F) {
	f.Add("Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server]\r\n\"A\"=\"b\"\r\n")
	f.Add("Windows Registry Editor Version 5.00\r\n[HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server\\..\\..\\Microsoft]\r\n")
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, body string) {
		p := filepath.Join(dir, "x.reg")
		os.WriteFile(p, []byte(body), 0644)
		if validateReg(p) != nil {
			return
		}
		key := strings.ToLower(`[HKEY_CURRENT_USER\` + regSubKey)
		for _, l := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n")[1:] {
			if strings.HasPrefix(l, "[") && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(l)), key) {
				t.Fatalf("accepted a section outside Plex: %q", l)
			}
		}
	})
}
