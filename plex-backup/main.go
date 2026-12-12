// Plex Backup - portable backup / migration tool for Plex Media Server on Windows.
// Single exe, no installation. Uses only tools that ship with Windows (reg.exe,
// robocopy.exe, schtasks.exe) and Plex's own "Plex SQLite.exe".
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const appVersion = "1.0.0-rc1"

const (
	regSubKey = `Software\Plex, Inc.\Plex Media Server`
	regKeyExe = `HKCU\Software\Plex, Inc.\Plex Media Server`
	keepReg   = 8
	keepLogs  = 10
	taskName  = "Plex Backup"
)

var plexProcNames = []string{
	"Plex Media Server.exe", "PlexScriptHost.exe", "Plex Transcoder.exe",
	"Plex Tuner Service.exe", "Plex DLNA Server.exe", "PlexDlnaServer.exe",
	"Plex Media Scanner.exe", "Plex Relay.exe", "Plex Media Fingerprinter.exe",
}

var stdin = bufio.NewReader(os.Stdin)

// guiMode: running as a window without a console; helper programs are started
// hidden so no black console windows flash up.
var guiMode bool

func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	if guiMode {
		hideChild(cmd)
	}
	return cmd
}

// Hooks that tests replace with fakes.
var (
	listDrivesFn             = listDrives
	regKeyExistsFn           = regKeyExists
	regStringFn              = regString
	runningPlexFn            = runningPlex
	volumeNameFn             = volumeName
	nowFn                    = time.Now
	stopPoll                 = time.Second // how often to re-check that Plex has stopped
	changeLetterFn           = changeLetter
	existsFn                 = exists
	plexVersionFn            = plexVersion
	freeSpaceFn              = freeSpace
	integrityFn              = checkIntegrity
	alertFn                  = alertBox
	robocopyOut    io.Writer = os.Stdout
)

// ---------- data types (DriveMap.json) ----------

type Library struct {
	Library string
	Path    string
}

type Drive struct {
	Letter string // "E:"
	Serial string // "1A2B3C4D"
	Label  string
	Type   string // Local | Network
	UNC    string
	SizeGB float64
}

type DriveMap struct {
	Created      string
	ComputerName string
	PlexVersion  string
	Libraries    []Library
	Drives       []Drive
}

type options struct {
	dest      string
	cache     bool
	logs      bool
	noRestart bool
	notify    bool // show a desktop alert if the backup fails
	yes       bool
	strict    bool   // with yes: still refuse to restore when drive or version problems exist
	keep      int    // number of database versions to keep
	version   string // PlexDB_*.zip to restore
	day, at   string // schedule
}

// ---------- helpers ----------

func ask(prompt, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", prompt, def)
	} else {
		fmt.Printf("%s: ", prompt)
	}
	line, _ := stdin.ReadString('\n')
	line = strings.Trim(strings.TrimSpace(line), `"`)
	if line == "" {
		return def
	}
	return line
}

func confirm(prompt string) bool {
	a := strings.ToLower(ask(prompt+" (y/n)", "n"))
	return a == "y" || a == "yes"
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func plexDataDir() string {
	if c := regStringFn("LocalAppDataPath"); c != "" {
		return filepath.Join(c, "Plex Media Server")
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Plex Media Server")
}

func dbDirOf(dataDir string) string {
	return filepath.Join(dataDir, "Plug-in Support", "Databases")
}

// ---------- Plex processes ----------

func plexInstallDirs(hint string) []string {
	var dirs []string
	if hint != "" {
		dirs = append(dirs, filepath.Dir(hint))
	}
	for _, env := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
		if v := os.Getenv(env); v != "" {
			dirs = append(dirs, filepath.Join(v, "Plex", "Plex Media Server"))
		}
	}
	return dirs
}

func findPlexFile(hint, name string) string {
	for _, d := range plexInstallDirs(hint) {
		if p := filepath.Join(d, name); exists(p) {
			return p
		}
	}
	return ""
}

func stopPlex() {
	fmt.Println("Stopping Plex...")
	for _, n := range plexProcNames {
		command("taskkill", "/F", "/IM", n).Run() // fails if not running; harmless
	}
	for i := 0; i < 15; i++ {
		time.Sleep(stopPoll)
		if r, _ := runningPlexFn(); !r {
			break
		}
	}
	time.Sleep(2 * stopPoll)
}

func startPlex(exe string) {
	if exe == "" || !exists(exe) {
		fmt.Println("WARNING: Plex executable not found; start Plex manually.")
		return
	}
	fmt.Println("Starting Plex...")
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		fmt.Println("WARNING: could not start Plex:", err)
	}
}

func findDrive(ds []Drive, letter string) *Drive {
	for i := range ds {
		if strings.EqualFold(ds[i].Letter, letter) {
			return &ds[i]
		}
	}
	return nil
}

// ---------- library paths ----------

func readLibraries(dataDir, plexExeHint string) []Library {
	db := filepath.Join(dbDirOf(dataDir), dbBaseNames[0])
	sqlite := findPlexFile(plexExeHint, "Plex SQLite.exe")
	if sqlite == "" || !exists(db) {
		return nil
	}
	q := "SELECT ls.name || char(9) || sl.root_path FROM section_locations sl JOIN library_sections ls ON ls.id = sl.library_section_id;"
	out, err := command(sqlite, "-readonly", db, q).Output()
	if err != nil {
		return nil
	}
	return parseLibraries(string(out))
}

func parseLibraries(out string) []Library {
	var libs []Library
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		p := strings.SplitN(line, "\t", 2)
		if len(p) == 2 && p[1] != "" {
			libs = append(libs, Library{Library: p[0], Path: p[1]})
		}
	}
	return libs
}

// ---------- robocopy ----------

func robocopyArgs(src, dst string, excludeDirs []string) []string {
	args := []string{src, dst, "/MIR", "/XJ", "/R:1", "/W:1", "/MT:16", "/NFL", "/NDL", "/NP"}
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
	cmd := command("robocopy", robocopyArgs(src, dst, excludeDirs)...)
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

func prune(dir, pattern string, keep int) {
	files, _ := filepath.Glob(filepath.Join(dir, pattern))
	sort.Strings(files) // names carry a sortable timestamp
	for i := 0; i < len(files)-keep; i++ {
		os.Remove(files[i])
	}
}

// ---------- database versions ----------

var dbBaseNames = []string{"com.plexapp.plugins.library.db", "com.plexapp.plugins.library.blobs.db"}

// dbFileNames: the main database files plus their -wal/-shm companions
// (left behind when Plex is force-stopped; they must travel with the .db).
func dbFileNames() []string {
	var out []string
	for _, b := range dbBaseNames {
		for _, suf := range []string{"", "-wal", "-shm"} {
			out = append(out, b+suf)
		}
	}
	return out
}

// createDBVersion stores the database as a dated zip (call while Plex is stopped).
func createDBVersion(dbDir, verDir, stamp string) (string, error) {
	return createDBVersionNamed(dbDir, verDir, "PlexDB_"+stamp+".zip")
}

func createDBVersionNamed(dbDir, verDir, name string) (string, error) {
	var files []string
	for _, n := range dbFileNames() {
		if p := filepath.Join(dbDir, n); exists(p) {
			files = append(files, p)
		}
	}
	if len(files) == 0 {
		return "", errors.New("no database files found in " + dbDir)
	}
	if err := os.MkdirAll(verDir, 0755); err != nil {
		return "", err
	}
	final := filepath.Join(verDir, name)
	tmp := final + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	fail := func(e error) (string, error) {
		zw.Close()
		f.Close()
		os.Remove(tmp)
		return "", e
	}
	for _, p := range files {
		fi, err := os.Stat(p)
		if err != nil {
			return fail(err)
		}
		hdr, err := zip.FileInfoHeader(fi)
		if err != nil {
			return fail(err)
		}
		hdr.Name = filepath.Base(p)
		hdr.Method = zip.Deflate
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return fail(err)
		}
		src, err := os.Open(p)
		if err != nil {
			return fail(err)
		}
		_, err = io.Copy(w, src)
		src.Close()
		if err != nil {
			return fail(err)
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return final, nil
}

// extractDBVersion unpacks a version into the database folder, replacing the
// current db/-wal/-shm files. Nothing is touched if the zip has no Plex database.
func extractDBVersion(zipPath, dbDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	allowed := map[string]bool{}
	for _, n := range dbFileNames() {
		allowed[n] = true
	}
	found := false
	for _, zf := range r.File {
		if zf.Name == dbBaseNames[0] {
			found = true
		}
	}
	if !found {
		return errors.New("zip does not contain a Plex database: " + zipPath)
	}
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		return err
	}
	for n := range allowed { // a stale -wal/-shm next to a restored .db corrupts it
		os.Remove(filepath.Join(dbDir, n))
	}
	for _, zf := range r.File {
		if !allowed[zf.Name] {
			continue
		}
		src, err := zf.Open()
		if err != nil {
			return err
		}
		dst, err := os.Create(filepath.Join(dbDir, zf.Name))
		if err != nil {
			src.Close()
			return err
		}
		_, err = io.Copy(dst, src)
		src.Close()
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

const (
	dbOK      = "ok"
	dbCorrupt = "corrupt"
	dbUnknown = "unknown"
)

// checkIntegrity runs an integrity check with Plex's own SQLite tool.
func checkIntegrity(sqlite, db string) string {
	if sqlite == "" || !exists(db) {
		return dbUnknown
	}
	out, err := command(sqlite, "-readonly", db, "PRAGMA integrity_check;").CombinedOutput()
	return parseIntegrity(string(out), err)
}

// parseIntegrity reports "corrupt" only on a definite sign of corruption. If the
// check could not run (lock, access, tool error) it returns "unknown" so that a
// tooling problem never blocks backups.
func parseIntegrity(out string, runErr error) string {
	t := strings.TrimSpace(out)
	low := strings.ToLower(t)
	switch {
	case t == "ok":
		return dbOK
	case strings.Contains(low, "malformed") || strings.Contains(low, "not a database"):
		return dbCorrupt
	case runErr != nil || t == "" || strings.HasPrefix(low, "error"):
		return dbUnknown
	default: // integrity_check returned a list of problems
		return dbCorrupt
	}
}

// versionStep takes a dated version and prunes old ones when the database is
// healthy. When it is corrupt, the corrupt copy is kept under a separate name,
// good versions are left alone, and an error is returned (so the mirror is not
// updated either).
func versionStep(dbDir, verDir, stamp string, keep int, status string) error {
	switch status {
	case dbCorrupt:
		msg := "DATABASE IS CORRUPT: good versions and the mirror were left untouched; backup not updated."
		if zp, err := createDBVersionNamed(dbDir, verDir, "CORRUPT_PlexDB_"+stamp+".zip"); err == nil {
			msg += " Corrupt copy saved as " + zp
		}
		prune(verDir, "CORRUPT_PlexDB_*.zip", 2)
		return errors.New(msg)
	case dbUnknown:
		fmt.Println("WARNING: integrity check could not run (Plex SQLite missing or failed).")
	default:
		fmt.Println("Database is healthy.")
	}
	zp, err := createDBVersion(dbDir, verDir, stamp)
	if err != nil {
		return fmt.Errorf("could not save database version: %v", err)
	}
	fmt.Println("DB version   :", zp)
	prune(verDir, "PlexDB_*.zip", keep)
	return nil
}

func listVersions(dest string) []string {
	v, _ := filepath.Glob(filepath.Join(dest, "Versions", "PlexDB_*.zip"))
	sort.Strings(v)
	return v
}

func appendHistory(dest, msg string) {
	f, err := os.OpenFile(filepath.Join(dest, "backup-history.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s\r\n", time.Now().Format("2006-01-02 15:04:05"), msg)
}

// ---------- free space ----------

// dirSize: total size of a folder, skipping the excluded top-level folders.
func dirSize(root string, excludeTop []string) uint64 {
	skip := map[string]bool{}
	for _, e := range excludeTop {
		skip[filepath.Join(root, e)] = true
	}
	var total uint64
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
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

// ---------- scheduled task ----------

var dayCodes = map[string]string{
	"1": "MON", "2": "TUE", "3": "WED", "4": "THU", "5": "FRI", "6": "SAT", "7": "SUN",
	"mon": "MON", "tue": "TUE", "wed": "WED", "thu": "THU", "fri": "FRI", "sat": "SAT", "sun": "SUN",
	"monday": "MON", "tuesday": "TUE", "wednesday": "WED", "thursday": "THU",
	"friday": "FRI", "saturday": "SAT", "sunday": "SUN",
}

var dayNames = map[string]string{
	"MON": "Monday", "TUE": "Tuesday", "WED": "Wednesday", "THU": "Thursday",
	"FRI": "Friday", "SAT": "Saturday", "SUN": "Sunday",
}

func parseTime(s string) (string, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		if t, err = time.Parse("15.04", strings.TrimSpace(s)); err != nil {
			return "", errors.New("time must be HH:MM, 24-hour (example 04:00)")
		}
	}
	return t.Format("15:04"), nil
}

// taskArgs: the arguments the scheduled task passes to the exe.
func taskArgs(o options) string {
	c := fmt.Sprintf(`backup -dest "%s" -keep %d -notify`, o.dest, o.keep)
	if o.logs {
		c += " -logs"
	}
	if o.cache {
		c += " -cache"
	}
	return c
}

func xmlEsc(v string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(v))
	return b.String()
}

// startBoundary is the first moment the task may fire. It is never in the past:
// a past start combined with "run as soon as possible after a missed start"
// would make Windows run a backup right after the task is created.
func startBoundary(now time.Time, at string) string {
	d := now
	if hm, err := time.Parse("15:04", at); err == nil {
		today := time.Date(now.Year(), now.Month(), now.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
		if !today.After(now) {
			d = now.AddDate(0, 0, 1)
		}
	}
	return d.Format("2006-01-02") + "T" + at + ":00"
}

// buildTaskXML: weekly task definition that catches up a missed run as soon as
// possible (StartWhenAvailable).
func buildTaskXML(exe, args, dayName, at string, now time.Time) string {
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Plex Backup - weekly backup</Description></RegistrationInfo>
  <Triggers>
    <CalendarTrigger>
      <StartBoundary>` + startBoundary(now, at) + `</StartBoundary>
      <Enabled>true</Enabled>
      <ScheduleByWeek><DaysOfWeek><` + dayName + ` /></DaysOfWeek><WeeksInterval>1</WeeksInterval></ScheduleByWeek>
    </CalendarTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author"><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT12H</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>` + xmlEsc(exe) + `</Command><Arguments>` + xmlEsc(args) + `</Arguments></Exec>
  </Actions>
</Task>
`
}

func utf16File(text string) []byte {
	u := utf16.Encode([]rune(text))
	b := make([]byte, 0, 2+len(u)*2)
	b = append(b, 0xFF, 0xFE)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

// createTask registers a weekly task. It first tries the XML form (with
// catch-up); if Windows rejects that, it falls back to a plain weekly task.
func createTask(name, exe, args, day, at string) (catchUp bool, err error) {
	tmp := filepath.Join(os.TempDir(), "plexbackup-task.xml")
	if err := os.WriteFile(tmp, utf16File(buildTaskXML(exe, args, dayNames[day], at, time.Now())), 0644); err != nil {
		return false, err
	}
	out, err := command("schtasks", "/Create", "/TN", name, "/XML", tmp, "/F").CombinedOutput()
	os.Remove(tmp)
	if err == nil {
		return true, nil
	}
	first := strings.TrimSpace(string(out))
	tr := `"` + exe + `" ` + args
	if len(tr) > 261 {
		return false, fmt.Errorf("could not create the task: %s", first)
	}
	out, err = command("schtasks", "/Create", "/TN", name, "/TR", tr,
		"/SC", "WEEKLY", "/D", day, "/ST", at, "/F").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("could not create the task: %v %s (first attempt: %s)", err, strings.TrimSpace(string(out)), first)
	}
	return false, nil
}

func deleteTask(name string) error {
	out, err := command("schtasks", "/Delete", "/TN", name, "/F").CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}

func doSchedule(o options) error {
	day, ok := dayCodes[strings.ToLower(strings.TrimSpace(o.day))]
	if !ok {
		return errors.New("day not understood (1=Mon ... 7=Sun)")
	}
	at, err := parseTime(o.at)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	catchUp, err := createTask(taskName, exe, taskArgs(o), day, at)
	if err != nil {
		return err
	}
	fmt.Printf("Weekly backup scheduled: every %s at %s (task name: %s)\n", dayNames[day], at, taskName)
	if catchUp {
		fmt.Println("If the computer is off at that time, the backup runs as soon as possible after it is back on.")
	} else {
		fmt.Println("WARNING: the task was created in basic mode; a run missed while the computer is off is skipped.")
	}
	fmt.Println("Note: the task runs while this Windows user is signed in. Do not move the exe or the backup folder.")
	return nil
}

func doUnschedule() error {
	if err := deleteTask(taskName); err != nil {
		return fmt.Errorf("could not remove the task (it may not exist): %v", err)
	}
	fmt.Println("Weekly backup task removed.")
	return nil
}

// ---------- safety guards ----------

const (
	lockFile       = "backup.lock"
	incompleteFlag = "BACKUP-INCOMPLETE.txt"
	lockMaxAge     = 12 * time.Hour // same as the scheduled task's time limit
)

// insideOf reports whether child is parent or lies inside it (case-insensitive,
// as on Windows).
func insideOf(child, parent string) bool {
	c, p := strings.ToLower(filepath.Clean(child)), strings.ToLower(filepath.Clean(parent))
	if c == p {
		return true
	}
	rel, err := filepath.Rel(p, c)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// acquireLock stops two backups or restores from running on the same backup
// folder at once (for example the weekly task and a manual run).
func acquireLock(dest string) (release func(), err error) {
	p := filepath.Join(dest, lockFile)
	if fi, e := os.Stat(p); e == nil && time.Since(fi.ModTime()) > lockMaxAge {
		os.Remove(p) // left behind by a run that was cut off
	}
	f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if e != nil {
		if os.IsExist(e) {
			return nil, errors.New("another backup or restore is already using this backup folder. If none is running, delete " + p + " and try again")
		}
		return nil, fmt.Errorf("cannot write to the backup folder: %v", e)
	}
	fmt.Fprintf(f, "pid %d, started %s\r\n", os.Getpid(), time.Now().Format("2006-01-02 15:04:05"))
	f.Close()
	return func() { os.Remove(p) }, nil
}

// backupHasDatabase: a backup without the library database is incomplete (or
// not a Plex Backup folder at all); restoring from it would wipe Plex.
func backupHasDatabase(dataSrc string) bool {
	return exists(filepath.Join(dbDirOf(dataSrc), dbBaseNames[0]))
}

// ---------- BACKUP ----------

func doBackup(o options) error {
	dataDir := plexDataDir()
	if !exists(dataDir) {
		return fmt.Errorf("Plex data folder not found: %s", dataDir)
	}
	if !regKeyExistsFn() {
		fmt.Println("WARNING: Plex registry key not found. Does Plex run under this Windows user?")
	}
	fmt.Println("Data folder  :", dataDir)
	fmt.Println("Destination  :", o.dest)
	if insideOf(o.dest, dataDir) {
		return errors.New("the backup folder is inside the Plex data folder; choose a folder somewhere else")
	}

	dataDst := filepath.Join(o.dest, "Data")
	regDst := filepath.Join(o.dest, "Registry")
	logDst := filepath.Join(o.dest, "Logs")
	verDst := filepath.Join(o.dest, "Versions")
	for _, d := range []string{dataDst, regDst, logDst} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return err
		}
	}
	release, err := acquireLock(o.dest)
	if err != nil {
		return err
	}
	defer release()
	if err := spaceCheck(o, dataDir, dataDst); err != nil {
		return err
	}
	stamp := nowFn().Format("2006-01-02_150405")

	wasRunning, plexExe := runningPlexFn()
	if plexExe == "" {
		plexExe = findPlexFile("", "Plex Media Server.exe")
	}
	if wasRunning {
		stopPlex()
		if !o.noRestart {
			defer startPlex(plexExe)
		}
	}

	// 1) registry
	if regKeyExistsFn() {
		regFile := filepath.Join(regDst, "PlexMediaServer_"+stamp+".reg")
		if out, err := command("reg", "export", regKeyExe, regFile, "/y").CombinedOutput(); err != nil {
			return fmt.Errorf("registry export failed: %v %s", err, out)
		}
		fmt.Println("Registry     :", regFile)
		prune(regDst, "PlexMediaServer_*.reg", keepReg)
	}

	// 2) drive map
	host, _ := os.Hostname()
	m := DriveMap{
		Created:      time.Now().Format("2006-01-02T15:04:05"),
		ComputerName: host,
		PlexVersion:  plexVersionFn(plexExe),
		Libraries:    readLibraries(dataDir, plexExe),
		Drives:       listDrivesFn(),
	}
	if len(m.Libraries) == 0 {
		fmt.Println("WARNING: could not read library paths (Plex SQLite not found?). All drives were recorded.")
	}
	if m.PlexVersion != "" {
		fmt.Println("Plex version :", m.PlexVersion)
	}
	js, _ := json.MarshalIndent(m, "", "  ")
	mapFile := filepath.Join(o.dest, "DriveMap.json")
	if err := os.WriteFile(mapFile, js, 0644); err != nil {
		return err
	}
	fmt.Printf("Drive map    : %s (%d library paths, %d drives)\n", mapFile, len(m.Libraries), len(m.Drives))

	// 3) database version (dated zip) - lets you go back even if the mirror goes bad
	fmt.Println("Checking database integrity...")
	status := integrityFn(findPlexFile(plexExe, "Plex SQLite.exe"), filepath.Join(dbDirOf(dataDir), dbBaseNames[0]))
	if err := versionStep(dbDirOf(dataDir), verDst, stamp, o.keep, status); err != nil {
		return err
	}

	// 4) data folder mirror
	fmt.Println("Copying files (the first run can take a long time)...")
	// The flag marks the mirror as half-updated until the copy finishes, so a
	// restore never silently uses a copy that was cut off.
	flag := filepath.Join(o.dest, incompleteFlag)
	os.WriteFile(flag, []byte("A backup started on "+stamp+" and did not finish.\r\nThe copy in the Data folder may be incomplete. Run a backup again; this file disappears when one completes.\r\n"), 0644)
	if err := robocopy(dataDir, dataDst, excludes(o), filepath.Join(logDst, "backup_"+stamp+".log")); err != nil {
		return fmt.Errorf("copying files failed (%v); the copy in Data may be incomplete, run the backup again", err)
	}
	if !backupHasDatabase(dataDst) {
		return errors.New("the copy finished but the library database is missing from it; the backup is not usable")
	}
	os.Remove(flag)
	prune(logDst, "backup_*.log", keepLogs)
	fmt.Println("\nBACKUP COMPLETE.")
	return nil
}

// ---------- DRIVE CHECK ----------

func loadMap(dest string) (*DriveMap, error) {
	b, err := os.ReadFile(filepath.Join(dest, "DriveMap.json"))
	if err != nil {
		return nil, fmt.Errorf("cannot read DriveMap.json in %s: take a backup first", dest)
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	var m DriveMap
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// checkDrives returns the number of problems. With fix=true it moves drives
// whose letter changed back to their old letter.
func checkDrives(dest string, fix bool) (int, error) {
	m, err := loadMap(dest)
	if err != nil {
		return 0, err
	}
	fmt.Printf("Backup from: %s - %s\n\n", m.ComputerName, m.Created)

	sysDrive := strings.ToUpper(os.Getenv("SystemDrive"))
	seen := map[string]bool{}
	var letters []string
	add := func(l string) {
		l = strings.ToUpper(l)
		if !seen[l] {
			seen[l] = true
			letters = append(letters, l)
		}
	}
	if len(m.Libraries) > 0 {
		for _, l := range m.Libraries {
			if len(l.Path) >= 2 && l.Path[1] == ':' {
				add(l.Path[:2])
			}
		}
	} else {
		fmt.Println("WARNING: the backup has no library paths; checking every drive except the system drive.")
		for _, d := range m.Drives {
			if !strings.EqualFold(d.Letter, sysDrive) {
				add(d.Letter)
			}
		}
	}
	sort.Strings(letters)

	problems := 0
	for _, letter := range letters {
		old := findDrive(m.Drives, letter)
		if old == nil {
			fmt.Printf("[?]  %s  no record of this drive in the backup; only the folders will be checked.\n", letter)
			continue
		}
		now := listDrivesFn()
		at := findDrive(now, letter)
		desc := fmt.Sprintf("%s  (label: '%s', serial: %s, %.1f GB)", letter, old.Label, old.Serial, old.SizeGB)

		if old.Type == "Network" {
			if at != nil && strings.EqualFold(at.UNC, old.UNC) {
				fmt.Printf("[OK] %s -> %s\n", letter, old.UNC)
			} else {
				problems++
				fmt.Printf("[X]  %s  network drive is not connected, or is connected to a different share.\n", letter)
				fmt.Printf("       To fix:  net use %s \"%s\" /persistent:yes\n", letter, old.UNC)
			}
			continue
		}

		if at != nil && old.Serial != "" && at.Serial == old.Serial {
			fmt.Println("[OK]", desc)
			continue
		}
		var found *Drive
		if old.Serial != "" {
			for i := range now {
				if now[i].Serial == old.Serial && now[i].Type == "Local" {
					found = &now[i]
					break
				}
			}
		}
		if found == nil {
			problems++
			fmt.Printf("[X]  %s -> drive not found on this computer (not attached?)\n", desc)
			for _, d := range now {
				if old.Label != "" && d.Label == old.Label {
					fmt.Printf("       A drive with the same label exists: %s (different serial: %s). It may have been reformatted, or it is another drive.\n", d.Letter, d.Serial)
				}
			}
			continue
		}
		fmt.Printf("[!]  %s -> currently at %s\n", desc, found.Letter)
		if !fix {
			problems++
			fmt.Println("       Use \"Fix drive letters\" to correct this.")
			continue
		}
		if at != nil {
			problems++
			fmt.Printf("       Letter %s is in use by another drive ('%s'). Move that drive to another letter first.\n", letter, at.Label)
			continue
		}
		if err := changeLetterFn(found.Letter, letter); err != nil {
			problems++
			fmt.Println("       Could not fix:", err)
		} else {
			fmt.Printf("       Fixed: %s -> %s\n", found.Letter, letter)
		}
	}

	if len(m.Libraries) > 0 {
		fmt.Println("\nLibrary folders:")
		for _, l := range m.Libraries {
			if existsFn(l.Path) {
				fmt.Printf("[OK] %s: %s\n", l.Library, l.Path)
			} else {
				problems++
				fmt.Printf("[X]  %s: %s -> not reachable\n", l.Library, l.Path)
			}
		}
	}
	fmt.Println()
	if problems > 0 {
		fmt.Printf("%d PROBLEM(S) FOUND. Do not start Plex until they are resolved.\n", problems)
	} else {
		fmt.Println("All drives and folders match.")
	}
	return problems, nil
}

// ---------- RESTORE ----------

func doRestore(o options) error {
	dataSrc := filepath.Join(o.dest, "Data")
	if !exists(dataSrc) {
		return fmt.Errorf("no backup found at %s", dataSrc)
	}
	if !backupHasDatabase(dataSrc) {
		return fmt.Errorf("the backup at %s has no Plex library database: it is incomplete, or this is not a Plex Backup folder. Nothing was changed", o.dest)
	}
	if o.version != "" {
		zp := o.version
		if !filepath.IsAbs(zp) {
			zp = filepath.Join(o.dest, "Versions", zp)
		}
		if !exists(zp) {
			return fmt.Errorf("database version not found: %s. Nothing was changed", zp)
		}
	}
	release, err := acquireLock(o.dest)
	if err != nil {
		return err
	}
	defer release()
	regs, _ := filepath.Glob(filepath.Join(o.dest, "Registry", "PlexMediaServer_*.reg"))
	sort.Strings(regs)

	plexExe := findPlexFile("", "Plex Media Server.exe")
	wasRunning, running := runningPlexFn()
	if running != "" {
		plexExe = running
	}
	if plexExe == "" {
		fmt.Println("WARNING: Plex Media Server does not appear to be installed. Install Plex first.")
	}

	fmt.Println("This OVERWRITES the Plex settings and library on this computer.")
	if !o.yes && !confirm("Continue?") {
		return errors.New("cancelled")
	}

	if m, err := loadMap(o.dest); err == nil && m.PlexVersion != "" && plexExe != "" {
		if cur := plexVersionFn(plexExe); cur != "" && compareVersions(cur, m.PlexVersion) < 0 {
			fmt.Printf("WARNING: installed Plex (%s) is older than the version the backup was taken from (%s). Update Plex first.\n", cur, m.PlexVersion)
			if o.strict {
				return errors.New("installed Plex is older than the backup: update Plex first, or tick \"restore anyway\"")
			}
			if !o.yes && !confirm("Continue anyway?") {
				return errors.New("cancelled (update Plex first)")
			}
		}
	}

	if exists(filepath.Join(o.dest, incompleteFlag)) {
		fmt.Println("WARNING: the last backup did not finish, so the copy in Data may be incomplete.")
		if o.strict {
			return errors.New("the last backup did not finish: run a backup first, or tick \"restore anyway\"")
		}
		if !o.yes && !confirm("Restore from it anyway?") {
			return errors.New("cancelled (run a backup first)")
		}
	}

	// drive check first: if there are problems, ask before touching anything
	if exists(filepath.Join(o.dest, "DriveMap.json")) {
		fmt.Println("\n--- Drive match check ---")
		problems, err := checkDrives(o.dest, false)
		if err != nil {
			return err
		}
		if problems > 0 && o.strict {
			return errors.New("drive problems found: fix the drives first, or tick \"restore anyway\"")
		}
		if problems > 0 && !o.yes && !confirm("There are drive problems. Restore anyway?") {
			return errors.New("cancelled (fix the drives first)")
		}
	}

	if wasRunning {
		stopPlex()
	}

	if len(regs) > 0 {
		latest := regs[len(regs)-1]
		if out, err := command("reg", "import", latest).CombinedOutput(); err != nil {
			return fmt.Errorf("registry import failed: %v %s", err, out)
		}
		fmt.Println("Registry restored from:", latest)
	} else {
		fmt.Println("WARNING: the backup has no registry file; only the data folder will be restored.")
	}

	dataDir := plexDataDir() // after the registry import: honours a custom data path
	if vol := filepath.VolumeName(dataDir); vol != "" && !exists(vol+`\`) {
		return fmt.Errorf("the Plex data folder is on %s but that drive does not exist: %s", vol, dataDir)
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return err
	}
	fmt.Println("Data folder  :", dataDir)
	fmt.Println("Restoring files...")
	// Folders that are not in the backup (regenerated ones) are excluded so they
	// are not purged at the target.
	var keep []string
	for _, d := range []string{"Updates", "Cache", "Logs", "Crash Reports", "Diagnostics"} {
		if !exists(filepath.Join(dataSrc, d)) {
			keep = append(keep, d)
		}
	}
	if err := robocopy(dataSrc, dataDir, keep, ""); err != nil {
		return err
	}
	if o.version != "" {
		zp := o.version
		if !filepath.IsAbs(zp) {
			zp = filepath.Join(o.dest, "Versions", zp)
		}
		if err := extractDBVersion(zp, dbDirOf(dataDir)); err != nil {
			return fmt.Errorf("could not restore the database version: %v", err)
		}
		fmt.Println("Database rolled back to:", filepath.Base(zp))
	}
	fmt.Println("\nRESTORE COMPLETE.")
	if !o.noRestart {
		startPlex(plexExe)
	}
	return nil
}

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
	libs := readLibraries(dataDir, exe)
	check("Library paths read from the database", len(libs) > 0, fmt.Sprintf("%d", len(libs)))
	for _, l := range libs {
		check("  library folder reachable", existsFn(l.Path), l.Library+" -> "+l.Path)
	}
	switch st := integrityFn(sqlite, filepath.Join(dbDirOf(dataDir), dbBaseNames[0])); st {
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

// ---------- main program ----------

func defaultDest() string {
	exe, err := os.Executable()
	if err != nil {
		return "PlexBackup"
	}
	return filepath.Join(filepath.Dir(exe), "PlexBackup")
}

func run(cmd string, o options) error {
	o.dest = filepath.Clean(o.dest)
	if abs, err := filepath.Abs(o.dest); err == nil {
		o.dest = abs
	}
	if o.keep < 1 {
		o.keep = 8
	}
	switch cmd {
	case "backup":
		err := doBackup(o)
		if err != nil {
			appendHistory(o.dest, "ERROR: "+err.Error())
			if o.notify {
				alertFn("Plex Backup - backup failed",
					err.Error()+"\n\nTime: "+time.Now().Format("2006-01-02 15:04")+"\nLog: "+filepath.Join(o.dest, "backup-history.log"))
			}
		} else {
			appendHistory(o.dest, "OK")
		}
		return err
	case "schedule":
		return doSchedule(o)
	case "unschedule":
		return doUnschedule()
	case "check":
		n, err := checkDrives(o.dest, false)
		if err == nil && n > 0 {
			return errors.New("drive match problems found")
		}
		return err
	case "fix":
		n, err := checkDrives(o.dest, true)
		if err == nil && n > 0 {
			return errors.New("some drive problems could not be fixed")
		}
		return err
	case "restore":
		return doRestore(o)
	case "selftest":
		return doSelfTest(o)
	}
	return fmt.Errorf("unknown command: %s", cmd)
}

func onOff(b bool) string {
	if b {
		return "ON"
	}
	return "off"
}

func menu() {
	o := options{dest: defaultDest(), keep: 8}
	for {
		fmt.Println()
		fmt.Println("======= PLEX BACKUP v" + appVersion + " =======")
		fmt.Println(" Backup folder:", o.dest)
		fmt.Println("-----------------------------------")
		fmt.Println(" 1) Back up now")
		fmt.Println(" 2) Schedule weekly backup")
		fmt.Println(" 3) Remove weekly backup")
		fmt.Println(" 4) Check drive match")
		fmt.Println(" 5) Fix drive letters (run as administrator)")
		fmt.Println(" 6) Restore")
		fmt.Println(" 7) Change backup folder")
		fmt.Printf(" 8) Include logs and crash reports: %s\n", onOff(o.logs))
		fmt.Printf(" 9) Include Cache folder: %s\n", onOff(o.cache))
		fmt.Println(" T) Self-test (changes nothing)")
		fmt.Println(" 0) Exit")
		var err error
		switch strings.ToLower(ask("Choice", "")) {
		case "1":
			err = run("backup", o)
		case "2":
			o.day = ask("Day (1=Mon 2=Tue 3=Wed 4=Thu 5=Fri 6=Sat 7=Sun)", "7")
			o.at = ask("Time (24h)", "04:00")
			err = run("schedule", o)
		case "3":
			err = run("unschedule", o)
		case "4":
			err = run("check", o)
		case "5":
			err = run("fix", o)
		case "6":
			r := o
			if vs := listVersions(o.dest); len(vs) > 0 {
				fmt.Println("Database versions:")
				fmt.Println("  0) Latest backup (recommended)")
				for i, v := range vs {
					fmt.Printf("  %d) %s\n", i+1, filepath.Base(v))
				}
				var n int
				fmt.Sscanf(ask("Which version", "0"), "%d", &n)
				if n >= 1 && n <= len(vs) {
					r.version = vs[n-1]
				}
			}
			err = run("restore", r)
		case "7":
			o.dest = ask("Backup folder", o.dest)
		case "8":
			o.logs = !o.logs
		case "9":
			o.cache = !o.cache
		case "t":
			err = run("selftest", o)
		case "0", "q":
			return
		}
		if err != nil {
			fmt.Println("\nERROR:", err)
		}
	}
}

func main() {
	if len(os.Args) < 2 {
		runGUI()
		return
	}
	cmd := strings.ToLower(os.Args[1])
	if cmd == "menu" {
		menu()
		return
	}
	if cmd == "version" || cmd == "-v" || cmd == "--version" {
		fmt.Println("Plex Backup v" + appVersion)
		return
	}
	if cmd == "-h" || cmd == "--help" || cmd == "/?" || cmd == "help" {
		fmt.Println("Plex Backup v" + appVersion)
		fmt.Println(`Usage:
  PlexBackup.exe                         open the window
  PlexBackup.exe menu                    text menu in the console
  PlexBackup.exe backup     [-dest DIR] [-keep 8] [-logs] [-cache] [-norestart] [-notify]
  PlexBackup.exe schedule   [-dest DIR] [-day 7] [-time 04:00] [-keep 8] [-logs] [-cache]
  PlexBackup.exe unschedule
  PlexBackup.exe check      [-dest DIR]
  PlexBackup.exe fix        [-dest DIR]          (administrator)
  PlexBackup.exe restore    [-dest DIR] [-version PlexDB_....zip] [-yes] [-norestart]
  PlexBackup.exe selftest   [-notify]
  PlexBackup.exe version
Without -dest, the PlexBackup folder next to the exe is used.`)
		return
	}
	var o options
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.StringVar(&o.dest, "dest", defaultDest(), "backup folder")
	fs.BoolVar(&o.logs, "logs", false, "include logs and crash reports")
	fs.BoolVar(&o.cache, "cache", false, "include the Cache folder")
	fs.BoolVar(&o.noRestart, "norestart", false, "do not start Plex afterwards")
	fs.BoolVar(&o.notify, "notify", false, "show a desktop alert if the backup fails")
	fs.BoolVar(&o.yes, "yes", false, "do not ask for confirmation")
	fs.IntVar(&o.keep, "keep", 8, "number of database versions to keep")
	fs.StringVar(&o.version, "version", "", "database version to restore (PlexDB_*.zip)")
	fs.StringVar(&o.day, "day", "7", "weekly backup day (1=Mon ... 7=Sun)")
	fs.StringVar(&o.at, "time", "04:00", "weekly backup time (24h)")
	fs.Parse(os.Args[2:])
	if err := run(cmd, o); err != nil {
		fmt.Println("\nERROR:", err)
		os.Exit(1)
	}
}
