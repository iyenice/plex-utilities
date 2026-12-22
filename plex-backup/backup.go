package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ---------- robocopy ----------

func robocopyArgs(src, dst string, excludeDirs []string) []string {
	args := []string{src, dst, "/MIR", "/XJ", "/FFT", "/R:1", "/W:1", "/MT:16", "/NFL", "/NDL", "/NP"}
	return append(args, excludeArgs(src, dst, excludeDirs)...)
}

// preCopyArgs: everything but the live databases, for while Plex still runs. Nothing
// is deleted, and files in use are skipped; the mirror afterwards sets all of it right.
func preCopyArgs(src, dst string, excludeDirs []string) []string {
	args := []string{src, dst, "/E", "/XJ", "/FFT", "/R:0", "/W:0", "/MT:16", "/NFL", "/NDL", "/NP", "/XF"}
	args = append(args, dbFileNames()...)
	return append(args, excludeArgs(src, dst, excludeDirs)...)
}

func excludeArgs(src, dst string, excludeDirs []string) (args []string) {
	if len(excludeDirs) > 0 {
		args = append(args, "/XD")
		for _, d := range excludeDirs {
			// both source and destination path: not copied, and not purged at the destination
			args = append(args, filepath.Join(src, d), filepath.Join(dst, d))
		}
	}
	return args
}

func robocopy(src, dst string, excludeDirs []string, logFile string) error {
	return runRobocopy(robocopyArgs(src, dst, excludeDirs), logFile)
}

var preCopyFn = func(src, dst string, excludeDirs []string, logFile string) error { // replaced in tests
	return runRobocopy(preCopyArgs(src, dst, excludeDirs), logFile)
}

func runRobocopy(args []string, logFile string) error {
	cmd := command("robocopy", args...)
	w := robocopyOut
	if logFile != "" {
		if f, err := os.Create(logFile); err == nil {
			defer f.Close()
			w = io.MultiWriter(robocopyOut, f)
		}
	}
	cmd.Stdout, cmd.Stderr = w, w
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() < 8 { // robocopy: 0-7 mean success
			return nil
		}
		return fmt.Errorf("robocopy failed with exit code %d", ee.ExitCode())
	}
	return err
}

func excludes(o options) []string {
	ex := []string{"Updates"}
	if !o.cache {
		ex = append(ex, "Cache")
	}
	if !o.logs {
		ex = append(ex, "Logs", "Crash Reports", "Diagnostics")
	}
	return ex
}

// filesIn lists the files in dir whose name matches pattern, sorted by name.
// (filepath.Glob would treat [ ] in the folder's own path as wildcards.)
func filesIn(dir, pattern string) []string {
	var out []string
	entries, _ := os.ReadDir(dir) // sorted by name
	for _, e := range entries {
		if ok, _ := filepath.Match(pattern, e.Name()); ok {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func prune(dir, pattern string, keep int, except ...string) {
	files := filesIn(dir, pattern) // names carry a sortable timestamp
	for i := 0; i < len(files)-keep; i++ {
		if !slices.Contains(except, filepath.Base(files[i])) {
			os.Remove(files[i])
		}
	}
}

// ---------- free space ----------

// dirSize: total size of a folder, skipping the excluded top-level folders.
func dirSize(root string, excludeTop []string) uint64 {
	skip := map[string]bool{}
	for _, e := range excludeTop {
		skip[filepath.Join(root, e)] = true
	}
	var total uint64
	// with a separator at the end a root that is itself a link is followed
	filepath.WalkDir(root+string(filepath.Separator), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[p] {
				return filepath.SkipDir
			}
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += uint64(fi.Size())
		}
		return nil
	})
	return total
}

func isEmptyDir(p string) bool {
	e, err := os.ReadDir(p)
	return err != nil || len(e) == 0
}

// neededSpace: database zip (worst case: no compression) + all data on a first
// backup + 1 GB margin.
func neededSpace(dbSize, firstRun uint64) uint64 {
	return dbSize + firstRun + 1<<30
}

func gb(b uint64) float64 { return float64(b) / (1 << 30) }

func spaceCheck(o options, dataDir, dataDst string) error {
	free, ok := freeSpaceFn(o.dest)
	if !ok {
		fmt.Println("WARNING: could not read free space at the destination; check skipped.")
		return nil
	}
	var dbSize, first uint64
	for _, n := range dbFileNames() {
		if fi, err := os.Stat(filepath.Join(dbDirOf(dataDir), n)); err == nil {
			dbSize += uint64(fi.Size())
		}
	}
	if isEmptyDir(dataDst) {
		fmt.Println("First backup: calculating required space...")
		first = dirSize(dataDir, excludes(o))
	}
	need := neededSpace(dbSize, first)
	fmt.Printf("Free space   : %.1f GB (about %.1f GB needed)\n", gb(free), gb(need))
	if free < need {
		return fmt.Errorf("not enough free space at the destination: %.1f GB free, about %.1f GB needed", gb(free), gb(need))
	}
	return nil
}

// compareVersions compares versions such as "1.41.3.9314" (-1, 0, 1).
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ---------- BACKUP ----------

const manifestFile = "backup-manifest.json"

// Manifest is written last, only when a backup has fully succeeded. It is the
// evidence of what the backup holds.
type Manifest struct {
	App, Created, Computer, PlexVersion, DataDir string
	Database                                     string // zip in Versions
	DatabaseSHA256                               string
	Integrity                                    string // ok | unknown
	Registry                                     string
	Verified                                     bool
	NotIncluded                                  []string `json:",omitempty"` // linked folders
	LastChecked                                  string   `json:",omitempty"` // newest zip that passed Plex's own check
}

// loadManifest reads the last finished backup's manifest; empty if there is none.
func loadManifest(dest string) (m Manifest) {
	b, _ := os.ReadFile(filepath.Join(dest, manifestFile))
	if json.Unmarshal(b, &m) != nil {
		return Manifest{}
	}
	return m
}

func writeJSONFile(path string, v any) error {
	js, _ := json.MarshalIndent(v, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, js, 0644); err != nil {
		os.Remove(tmp)
		return err
	}
	flushFile(tmp) // or a power cut could leave an empty file under the final name
	return os.Rename(tmp, path)
}

// flushFile makes sure a file is on the disk, not only in Windows' memory.
func flushFile(path string) {
	if f, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
		f.Sync()
		f.Close()
	}
}

// damagedMark dates a damaged copy so that the next backup replaces it.
var damagedMark = time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)

func doBackup(o options) (summary string, err error) {
	if unfinishedRestore(o.dest) {
		return "", errUnfinished
	}
	dataDir := plexDataDir()
	if !backupHasDatabase(dataDir) {
		return "", fmt.Errorf("no Plex library database in %s. Is Plex installed for this Windows user?", dataDir)
	}
	if !regKeyExistsFn() {
		return "", errors.New("Plex's settings were not found in this Windows user's registry. Run Plex Backup as the Windows user that runs Plex")
	}
	if plexForeignFn() {
		return "", errors.New("Plex is running under another Windows account, as a service, or with administrator rights. Run Plex Backup the same way, or stop that Plex first")
	}
	fmt.Println("Data folder  :", dataDir)
	fmt.Println("Destination  :", o.dest)
	if err := checkBackupDest(o.dest, dataDir); err != nil {
		return "", err
	}

	dataDst := filepath.Join(o.dest, "Data")
	regDst := filepath.Join(o.dest, "Registry")
	logDst := filepath.Join(o.dest, "Logs")
	verDst := filepath.Join(o.dest, "Versions")
	for _, d := range []string{dataDst, regDst, logDst, verDst} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return "", err
		}
	}
	release, err := acquireLock(o.dest)
	if err != nil {
		return "", err
	}
	defer release()
	for _, f := range filesIn(verDst, "*.tmp") { // half-written zips from a run that was cut off
		os.Remove(f)
	}
	if err := spaceCheck(o, dataDir, dataDst); err != nil {
		return "", err
	}
	stamp := nowFn().Format("2006-01-02_150405")
	linked := linkedDirs(dataDir, excludes(o))
	if len(linked) > 0 {
		fmt.Printf("WARNING: these folders are links to another place and are NOT in the backup: %s\n", strings.Join(linked, ", "))
	}

	wasRunning, plexExe := runningPlexFn()
	if plexExe == "" {
		plexExe = findPlexFile("", "Plex Media Server.exe")
	}
	// The first copy can take hours, nearly all of it posters and other artwork. That
	// part is copied while Plex still runs; Plex then only stops for the rest.
	flag := filepath.Join(o.dest, incompleteFlag)
	markIncomplete := func() {
		os.WriteFile(flag, []byte("A backup started on "+stamp+" and did not finish.\r\nThe copy in the Data folder may be incomplete. Run a backup again; this file disappears when one completes.\r\n"), 0644)
	}
	if wasRunning && !backupHasDatabase(dataDst) {
		fmt.Println("First backup: copying posters and other files while Plex keeps running (this can take a long time)...")
		markIncomplete()
		if err := preCopyFn(dataDir, dataDst, excludes(o), filepath.Join(logDst, "first-copy_"+stamp+".log")); err != nil {
			fmt.Printf("Some files could not be copied while Plex runs (%v). They are copied next, with Plex stopped.\n", err)
		}
	}
	restarted := false
	restart := func() {
		if wasRunning && !o.noRestart && !restarted {
			restarted = true
			startPlex(plexExe)
		}
	}
	// before Plex stops: a network drive that is offline can hold Windows up here
	drives, version := listDrivesFn(), plexVersionFn(plexExe)
	if wasRunning {
		if err := stopPlex(); err != nil {
			return "", err
		}
		defer restart() // error paths
	}

	// 1) registry
	regFile := filepath.Join(regDst, "PlexMediaServer_"+stamp+".reg")
	if out, err := command("reg", "export", regKeyExe, regFile, "/y").CombinedOutput(); err != nil {
		os.Remove(regFile)
		return "", fmt.Errorf("registry export failed: %v %s", err, strings.TrimSpace(string(out)))
	}
	if err := validateReg(regFile); err != nil {
		os.Remove(regFile)
		return "", fmt.Errorf("the registry export is not usable: %v", err)
	}
	if was, now := lastServerID(o.dest, regFile), serverID(regFile); was != "" && now != "" && was != now {
		os.Remove(regFile) // a restore uses the newest export
		return "", errors.New("this folder holds the backup of another Plex server, and backing up here would replace it. To bring that server to this computer, use Restore. To back up this Plex, choose another backup folder")
	}
	flushFile(regFile)
	fmt.Println("Registry     :", regFile)

	// 2) integrity first: a corrupt database must not touch the mirror, nor replace
	// the drive map with one that has lost its library folders
	fmt.Println("Checking database integrity...")
	status := checkDatabases(findPlexFile(plexExe, "Plex SQLite.exe"), dbDirOf(dataDir))
	if status == dbCorrupt {
		_, _, err := versionStep(dbDirOf(dataDir), verDst, stamp, status)
		return "", err
	}

	// 3) drive map
	host, _ := os.Hostname()
	libs, libErr := readLibraries(dataDir, plexExe)
	if old, err := loadMap(o.dest); libErr == nil && len(libs) == 0 && err == nil && len(old.Libraries) > 0 {
		os.Remove(regFile)
		return "", fmt.Errorf("Plex has no libraries, but the last backup has %d library folders. Backing up now would replace a good backup with an empty one. To get the libraries back, use Restore. If Plex is meant to be empty, choose another backup folder", len(old.Libraries))
	}
	m := DriveMap{
		Created:      nowFn().Format("2006-01-02T15:04:05"),
		ComputerName: host,
		PlexVersion:  version,
		Libraries:    libs,
		Drives:       drives,
	}
	if libErr != nil {
		if old, err := loadMap(o.dest); err == nil { // keep what the last good backup knew
			m.Libraries = old.Libraries
		}
		fmt.Printf("WARNING: could not read library paths (%v). Kept %d from the last backup; all drives were recorded.\n", libErr, len(m.Libraries))
	} else if len(libs) == 0 {
		fmt.Println("Plex has no libraries yet. All drives were recorded.")
	}
	if m.PlexVersion != "" {
		fmt.Println("Plex version :", m.PlexVersion)
	}
	mapFile := filepath.Join(o.dest, "DriveMap.json")
	if err := writeJSONFile(mapFile, m); err != nil {
		return "", err
	}
	fmt.Printf("Drive map    : %s (%d library paths, %d drives)\n", mapFile, len(m.Libraries), len(m.Drives))

	// 4) data folder mirror. The flag marks the mirror as half-updated until the
	// copy finishes; the database versions are not affected by the mirror.
	fmt.Println("Copying files...")
	markIncomplete()
	if err := robocopy(dataDir, dataDst, excludes(o), filepath.Join(logDst, "backup_"+stamp+".log")); err != nil {
		return "", fmt.Errorf("copying files failed (%v); the copy in Data may be incomplete, run the backup again", err)
	}
	if running, _ := runningPlexFn(); running {
		return "", errors.New("Plex started again while files were being copied (another program or service restarted it), so the copy may not be consistent. Run the backup again")
	}
	if !backupHasDatabase(dataDst) {
		return "", errors.New("the copy finished but the library database is missing from it; the backup is not usable")
	}

	// 5) Plex can run again: the database version is made from the finished copy,
	// which was taken while Plex was stopped.
	restart()
	fmt.Println("Checking the copy...")
	switch checkDatabases(findPlexFile(plexExe, "Plex SQLite.exe"), dbDirOf(dataDst)) {
	case dbCorrupt:
		// same size and date as the original: without this, robocopy would never copy it again
		for _, n := range dbFileNames() {
			os.Chtimes(filepath.Join(dbDirOf(dataDst), n), damagedMark, damagedMark)
		}
		return "", errors.New("the copy of the database on the backup drive is damaged, although Plex's own database is fine. Check the backup drive. Older database versions were kept")
	case dbUnknown:
		status = dbUnknown
	}
	zp, sum, err := versionStep(dbDirOf(dataDst), verDst, stamp, status)
	if err != nil {
		return "", err
	}

	// 6) completion: manifest last, then remove old copies
	man := Manifest{App: appVersion, Created: m.Created, Computer: host, PlexVersion: m.PlexVersion, DataDir: dataDir,
		Database: filepath.Base(zp), DatabaseSHA256: sum, Integrity: status, Registry: filepath.Base(regFile), Verified: status == dbOK && len(linked) == 0, NotIncluded: linked}
	man.LastChecked = man.Database
	if status != dbOK {
		old := loadManifest(o.dest)
		man.LastChecked = old.LastChecked
		if old.LastChecked == "" && old.Integrity == dbOK { // written before LastChecked existed
			man.LastChecked = old.Database
		}
	}
	if err := writeJSONFile(filepath.Join(o.dest, manifestFile), man); err != nil {
		return "", fmt.Errorf("could not write %s: %v", manifestFile, err)
	}
	os.Remove(flag)
	prune(verDst, "PlexDB_*.zip", o.keep, man.LastChecked)
	prune(regDst, "PlexMediaServer_*.reg", keepReg)
	prune(logDst, "backup_*.log", keepLogs)
	if man.Verified {
		fmt.Println("\nBACKUP COMPLETE AND VERIFIED.")
		return "verified", nil
	}
	if len(linked) > 0 {
		fmt.Println("\nBACKUP DONE, BUT NOT COMPLETE: linked folders are not in it: " + strings.Join(linked, ", "))
		return "without linked folders (copy these yourself): " + strings.Join(linked, ", "), nil
	}
	fmt.Println("\nBACKUP COMPLETE, NOT VERIFIED: the database integrity check could not run.")
	return "not verified (integrity check unavailable)", nil
}
