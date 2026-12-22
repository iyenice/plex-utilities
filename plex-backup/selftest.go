package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ---------- SELF-TEST ----------

// doSelfTest exercises the Windows-specific parts without changing anything:
// it does not stop Plex, does not touch the real backup, and cleans up after
// itself. The report is also written next to the exe.
func doSelfTest(o options) error {
	var buf bytes.Buffer
	w := io.MultiWriter(os.Stdout, &buf)
	fails, warns := 0, 0
	check := func(name string, ok bool, detail string) {
		st := "PASS"
		if !ok {
			st = "FAIL"
			fails++
		}
		if detail != "" {
			detail = ": " + detail
		}
		fmt.Fprintf(w, "[%s] %s%s\n", st, name, detail)
	}
	warn := func(name, detail string) {
		warns++
		fmt.Fprintf(w, "[WARN] %s: %s\n", name, detail)
	}
	info := func(name, detail string) { fmt.Fprintf(w, "[INFO] %s: %s\n", name, detail) }

	host, _ := os.Hostname()
	fmt.Fprintf(w, "Plex Backup v%s self-test - %s - %s\n\n", appVersion, host, time.Now().Format("2006-01-02 15:04"))

	tmp, err := os.MkdirTemp("", "plexbackup-selftest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	// Plex installation
	check("Plex registry key readable (HKCU)", regKeyExistsFn(), "")
	dataDir := plexDataDir()
	check("Plex data folder exists", exists(dataDir), dataDir)
	running, exe := runningPlexFn()
	info("Plex running", fmt.Sprint(running))
	if exe == "" {
		exe = findPlexFile("", "Plex Media Server.exe")
	}
	check("Plex executable found", exe != "", exe)
	v := plexVersionFn(exe)
	check("Plex version readable", v != "", v)

	// drives
	drives := listDrivesFn()
	check("Drives enumerated", len(drives) > 0, fmt.Sprintf("%d", len(drives)))
	for _, d := range drives {
		info("  drive", fmt.Sprintf("%s type=%s serial=%s label='%s' size=%.1fGB unc=%s", d.Letter, d.Type, d.Serial, d.Label, d.SizeGB, d.UNC))
		if d.Type == "Local" && d.Serial == "" {
			warn("  drive "+d.Letter, "no serial number (empty card reader?)")
		}
	}
	free, ok := freeSpaceFn(tmp)
	check("Free space readable", ok, fmt.Sprintf("%.1f GB in temp folder", gb(free)))
	sys := os.Getenv("SystemDrive")
	check("Volume ID lookup (used by the letter fix)", volumeNameFn(sys) != "", sys)

	// database
	sqlite := findPlexFile(exe, "Plex SQLite.exe")
	check("Plex SQLite found", sqlite != "", sqlite)
	libs, lerr := readLibraries(dataDir, exe)
	if lerr != nil {
		check("Library paths read from the database", false, lerr.Error())
	} else {
		check("Library paths read from the database", true, fmt.Sprintf("%d", len(libs)))
	}
	for _, l := range libs {
		check("  library folder reachable", existsFn(l.Path), l.Library+" -> "+l.Path)
	}
	switch st := checkDatabases(sqlite, dbDirOf(dataDir)); st {
	case dbOK:
		check("Database integrity check", true, "ok")
	case dbCorrupt:
		check("Database integrity check", false, "DATABASE REPORTED CORRUPT")
	default:
		warn("Database integrity check", "could not run (normal if Plex is busy; it runs with Plex stopped during a real backup)")
	}

	// registry export
	if regKeyExistsFn() {
		rf := filepath.Join(tmp, "test.reg")
		out, err := command("reg", "export", regKeyExe, rf, "/y").CombinedOutput()
		fi, _ := os.Stat(rf)
		check("Registry export (reg.exe)", err == nil && fi != nil && fi.Size() > 100, strings.TrimSpace(string(out)))
	}

	// robocopy mirror behaviour
	src, dst := filepath.Join(tmp, "src"), filepath.Join(tmp, "dst")
	os.MkdirAll(filepath.Join(src, "sub dir"), 0755)
	os.MkdirAll(filepath.Join(src, "Cache"), 0755)
	os.MkdirAll(filepath.Join(dst, "Cache"), 0755)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("a"), 0644)
	os.WriteFile(filepath.Join(src, "sub dir", "b.txt"), []byte("b"), 0644)
	os.WriteFile(filepath.Join(src, "Cache", "c.txt"), []byte("c"), 0644)
	os.WriteFile(filepath.Join(dst, "stale.txt"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(dst, "Cache", "keep.txt"), []byte("k"), 0644)
	saved := robocopyOut
	robocopyOut = io.Discard
	rerr := robocopy(src, dst, []string{"Cache"}, filepath.Join(tmp, "robo.log"))
	robocopyOut = saved
	check("Robocopy runs", rerr == nil, fmt.Sprint(rerr))
	check("  copies files and subfolders", exists(filepath.Join(dst, "a.txt")) && exists(filepath.Join(dst, "sub dir", "b.txt")), "")
	check("  removes files deleted at the source", !exists(filepath.Join(dst, "stale.txt")), "")
	check("  skips excluded folder", !exists(filepath.Join(dst, "Cache", "c.txt")), "")
	check("  leaves excluded folder at the target alone", exists(filepath.Join(dst, "Cache", "keep.txt")), "")
	lf, _ := os.Stat(filepath.Join(tmp, "robo.log"))
	check("  writes a log", lf != nil && lf.Size() > 0, "")

	// zip round trip
	zsrc, zdst := filepath.Join(tmp, "zsrc"), filepath.Join(tmp, "zdst")
	os.MkdirAll(zsrc, 0755)
	os.WriteFile(filepath.Join(zsrc, dbBaseNames[0]), bytes.Repeat([]byte("plex"), 10000), 0644)
	zp, zerr := createDBVersion(zsrc, filepath.Join(tmp, "ver"), "selftest")
	if zerr == nil {
		zerr = extractDBVersion(zp, zdst)
	}
	back, _ := os.ReadFile(filepath.Join(zdst, dbBaseNames[0]))
	check("Database zip round trip", zerr == nil && len(back) == 40000, fmt.Sprint(zerr))

	// scheduled task
	tn := taskName + " SelfTest"
	self, _ := os.Executable()
	catchUp, terr := createTask(tn, self, "version", "SUN", "04:00")
	check("Scheduled task can be created", terr == nil, fmt.Sprint(terr))
	if terr == nil {
		if !catchUp {
			warn("Scheduled task", "created in basic mode only (missed runs will not catch up)")
		} else {
			check("  with catch-up for missed runs", true, "")
		}
		_, qerr := command("schtasks", "/Query", "/TN", tn).CombinedOutput()
		check("  task is visible to Task Scheduler", qerr == nil, "")
		check("  task can be removed", deleteTask(tn) == nil, "")
	}

	if o.notify {
		alertFn("Plex Backup - self-test", "This is what a backup failure alert looks like.")
		info("Desktop alert", "shown")
	}

	fmt.Fprintf(w, "\nRESULT: %d failed, %d warnings.\n", fails, warns)
	report := filepath.Join(filepath.Dir(self), "PlexBackup-selftest.txt")
	if os.WriteFile(report, buf.Bytes(), 0644) == nil {
		fmt.Println("Report saved to", report)
	}
	if fails > 0 {
		return fmt.Errorf("self-test: %d check(s) failed", fails)
	}
	return nil
}
