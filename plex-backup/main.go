// Plex Backup - portable backup / migration tool for Plex Media Server on Windows.
// Single exe, no installation. Uses only tools that ship with Windows (reg.exe,
// robocopy.exe, schtasks.exe) and Plex's own "Plex SQLite.exe".
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const appVersion = "1.0.0"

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
	plexForeignFn            = plexForeign
	processAliveFn           = processAlive
	regStringFn              = regString
	runningPlexFn            = runningPlex
	startAsUserFn            = startAsUser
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
	return dataDirIn(regStringFn("LocalAppDataPath"))
}

// dataDirIn is the Plex data folder for a LocalAppDataPath setting ("" = default).
func dataDirIn(custom string) string {
	return filepath.Join(cmp.Or(custom, os.Getenv("LOCALAPPDATA")), "Plex Media Server")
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

// stopPlex asks Plex to close, forces it after 10 s, and fails if it is still
// running after that (for example when a Windows service restarts it).
func stopPlex() error {
	fmt.Println("Stopping Plex...")
	waitStopped := func(polls int) bool {
		for i := 0; i < polls; i++ {
			time.Sleep(stopPoll)
			if r, _ := runningPlexFn(); !r {
				return true
			}
		}
		return false
	}
	command("taskkill", "/IM", plexProcNames[0]).Run() // polite close: Plex finishes its writes
	if !waitStopped(10) {
		for _, n := range plexProcNames {
			command("taskkill", "/F", "/IM", n).Run() // fails if not running; harmless
		}
		if !waitStopped(15) {
			return errors.New("Plex did not close, so nothing was copied. If Plex runs as a Windows service, stop the service and try again")
		}
	}
	for _, n := range plexProcNames[1:] { // helpers (transcoder, scanner) that outlived the server
		command("taskkill", "/F", "/IM", n).Run()
	}
	time.Sleep(2 * stopPoll)
	return nil
}

func startPlex(exe string) {
	if exe == "" || !exists(exe) {
		fmt.Println("WARNING: Plex executable not found; start Plex manually.")
		return
	}
	fmt.Println("Starting Plex...")
	if startAsUserFn(exe) { // Plex Backup runs as administrator: Plex must not, or later backups are refused
		for i := 0; i < 20; i++ {
			time.Sleep(stopPoll)
			if on, _ := runningPlexFn(); on {
				return
			}
		}
		fmt.Println("WARNING: Plex could not be started without administrator rights, so it now runs as administrator. Close it and start it normally before the next backup.")
	}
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

// readLibraries returns the library folders. An error means they could not be
// read; an empty list without one means Plex has no libraries yet.
func readLibraries(dataDir, plexExeHint string) ([]Library, error) {
	db := filepath.Join(dbDirOf(dataDir), dbBaseNames[0])
	sqlite := findPlexFile(plexExeHint, "Plex SQLite.exe")
	if sqlite == "" {
		return nil, fmt.Errorf("Plex SQLite.exe was not found")
	}
	if !exists(db) {
		return nil, fmt.Errorf("%s was not found", db)
	}
	q := "SELECT ls.name || char(9) || sl.root_path FROM section_locations sl JOIN library_sections ls ON ls.id = sl.library_section_id;"
	out, err := command(sqlite, "-readonly", db, q).Output()
	if err != nil {
		return nil, fmt.Errorf("Plex SQLite could not read the database: %v", err)
	}
	return parseLibraries(string(out)), nil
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

var verifyZipFn = verifyZip // replaced in tests

// verifyZip reads every entry to the end, which makes archive/zip check each
// CRC, and returns the SHA-256 of the zip file itself.
func verifyZip(path string) (string, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer r.Close()
	found := false
	for _, zf := range r.File {
		found = found || zf.Name == dbBaseNames[0]
		rc, err := zf.Open()
		if err != nil {
			return "", err
		}
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		if err != nil {
			return "", fmt.Errorf("%s: %v", zf.Name, err)
		}
	}
	if !found {
		return "", errors.New("no library database inside")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// newestVersion is the newest regular backup version (not a before-restore
// copy made by an early build), or "".
func newestVersion(dest string) string {
	v := listVersions(dest)
	for i := len(v) - 1; i >= 0; i-- {
		if !strings.Contains(filepath.Base(v[i]), "_before-restore") {
			return v[i]
		}
	}
	return ""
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

// checkDatabases checks every Plex database that exists in dbDir; the worst
// result wins (corrupt > unknown > ok).
func checkDatabases(sqlite, dbDir string) string {
	worst := dbOK
	for _, b := range dbBaseNames {
		p := filepath.Join(dbDir, b)
		if !exists(p) {
			continue
		}
		switch integrityFn(sqlite, p) {
		case dbCorrupt:
			return dbCorrupt
		case dbUnknown:
			worst = dbUnknown
		}
	}
	return worst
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

// versionStep saves a dated version when the database is not corrupt and
// checks that the zip reads back. It never removes older versions; that
// happens only after the whole backup has succeeded. A corrupt database is
// kept under a separate name and stops the backup.
func versionStep(dbDir, verDir, stamp, status string) (zipPath, sum string, err error) {
	if status == dbCorrupt {
		msg := "DATABASE IS CORRUPT: good versions and the mirror were left untouched; backup not updated."
		if zp, err := createDBVersionNamed(dbDir, verDir, "CORRUPT_PlexDB_"+stamp+".zip"); err == nil {
			msg += " Corrupt copy saved as " + zp
		}
		prune(verDir, "CORRUPT_PlexDB_*.zip", 2)
		return "", "", errors.New(msg)
	}
	if status == dbUnknown {
		fmt.Println("WARNING: the database integrity check could not run, so this backup will be marked NOT VERIFIED.")
	} else {
		fmt.Println("Database integrity: confirmed.")
	}
	zp, err := createDBVersion(dbDir, verDir, stamp)
	if err != nil {
		return "", "", fmt.Errorf("could not save database version: %v", err)
	}
	if sum, err = verifyZipFn(zp); err != nil {
		os.Remove(zp)
		return "", "", fmt.Errorf("the new database version did not read back correctly (%v); older versions were kept", err)
	}
	fmt.Println("DB version   :", zp)
	return zp, sum, nil
}

func listVersions(dest string) []string {
	return filesIn(filepath.Join(dest, "Versions"), "PlexDB_*.zip")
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
	dest := o.dest
	if strings.HasSuffix(dest, `\`) { // "E:\": a single backslash would escape the closing quote
		dest += `\`
	}
	c := fmt.Sprintf(`backup -dest "%s" -keep %d -notify`, dest, o.keep)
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

// normalPriority: tasks run at 7 (below normal, slow disk access) unless told
// otherwise, and Plex, started again by the backup, would keep that priority.
const normalPriority = "<Priority>4</Priority>"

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
    ` + normalPriority + `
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
	f, err := os.CreateTemp("", "plexbackup-task-*.xml") // own name: two runs at once must not mix their tasks
	if err != nil {
		return false, err
	}
	f.Close()
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, utf16File(buildTaskXML(exe, args, dayNames[day], at, time.Now())), 0644); err != nil {
		return false, err
	}
	out, err := command("schtasks", "/Create", "/TN", name, "/XML", tmp, "/F").CombinedOutput()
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

// realPath resolves links and junctions where possible, so two spellings of
// the same folder compare equal.
func realPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	// not created yet: resolve the nearest existing parent
	if parent := filepath.Dir(p); parent != p {
		return filepath.Join(realPath(parent), filepath.Base(p))
	}
	return p
}

// overlap reports whether one folder is the other or lies inside it.
func overlap(a, b string) bool {
	a, b = realPath(a), realPath(b)
	return insideOf(a, b) || insideOf(b, a)
}

// isBackupFolder: the folder already holds a Plex Backup (any version).
func isBackupFolder(dest string) bool {
	for _, n := range []string{"DriveMap.json", "backup-history.log", manifestFile} {
		if exists(filepath.Join(dest, n)) {
			return true
		}
	}
	return len(listVersions(dest)) > 0
}

// checkBackupDest refuses folders where mirroring could delete unrelated files.
func checkBackupDest(dest, dataDir string) error {
	if overlap(dest, dataDir) {
		return errors.New("the backup folder and the Plex data folder overlap; choose a backup folder somewhere else")
	}
	if d := filepath.Join(dest, "Data"); !isEmptyDir(d) && !isBackupFolder(dest) {
		return fmt.Errorf("%s already has a \"Data\" folder that Plex Backup did not create. Backing up there would replace its contents, so choose an empty folder or a new one", dest)
	}
	return nil
}

// acquireLock stops two backups or restores from running on the same backup
// folder at once (for example the weekly task and a manual run).
func acquireLock(dest string) (release func(), err error) {
	p := filepath.Join(dest, lockFile)
	host, _ := os.Hostname()
	if b, e := os.ReadFile(p); e == nil {
		var pid int
		fmt.Sscanf(string(b), "pid %d", &pid)
		// a process on another computer (shared backup folder) cannot be looked up here
		_, owner, _ := strings.Cut(string(b), "computer ")
		owner, _, _ = strings.Cut(owner, ",")
		elsewhere := owner != "" && !strings.EqualFold(owner, host)
		if fi, e := os.Stat(p); e == nil && (time.Since(fi.ModTime()) > lockMaxAge || !elsewhere && (pid <= 0 || !processAliveFn(pid))) {
			os.Remove(p) // left behind by a run that was cut off
		}
	}
	f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if e != nil {
		if os.IsExist(e) {
			return nil, errors.New("another backup or restore is already using this backup folder. If none is running, delete " + p + " and try again")
		}
		return nil, fmt.Errorf("cannot write to the backup folder: %v", e)
	}
	fmt.Fprintf(f, "pid %d, computer %s, started %s\r\n", os.Getpid(), host, time.Now().Format("2006-01-02 15:04:05"))
	f.Close()
	return func() { os.Remove(p) }, nil
}

// regLines reads a .reg file as text lines.
func regLines(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := string(b)
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE { // reg.exe writes UTF-16LE
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		text = string(utf16.Decode(u))
	}
	return strings.Split(strings.ReplaceAll(text, "\r", ""), "\n"), nil
}

// serverID returns the identity of the Plex server in a registry export, or "".
func serverID(regFile string) string { return regFileValue(regFile, "ProcessedMachineIdentifier") }

// regFileValue reads a text value from a registry export; "" if it is absent.
func regFileValue(regFile, name string) string {
	lines, _ := regLines(regFile)
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, `"`+name+`"=`); ok {
			return strings.ReplaceAll(strings.Trim(v, `"`), `\\`, `\`)
		}
	}
	return ""
}

// lastServerID returns the server the last finished backup in dest belongs to.
// The manifest names that backup's export; file dates can mislead (a wrong clock).
func lastServerID(dest, except string) string {
	regDir := filepath.Join(dest, "Registry")
	id := ""
	if m := loadManifest(dest); m.Registry != "" {
		id = serverID(filepath.Join(regDir, filepath.Base(m.Registry)))
	}
	if id != "" {
		return id
	}
	for _, r := range filesIn(regDir, "PlexMediaServer_*.reg") {
		if r != except {
			id = cmp.Or(serverID(r), id) // the newest that has one
		}
	}
	return id
}

// linkedDirs lists folders that are links to somewhere else (Metadata moved to
// a bigger disk, for example). Robocopy skips them (/XJ), so they are not in the
// backup. Only the top three levels are looked at: reading all of a large
// library's folders would take minutes, and links are made at the top.
func linkedDirs(root string, excludeTop []string) []string {
	var out []string
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		entries, _ := os.ReadDir(filepath.Join(root, rel))
		for _, e := range entries {
			r := filepath.Join(rel, e.Name())
			skip := false
			for _, x := range excludeTop {
				skip = skip || strings.EqualFold(r, x)
			}
			if skip {
				continue
			}
			if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 { // junctions are "irregular" to Go
				if fi, err := os.Stat(filepath.Join(root, r)); err != nil || fi.IsDir() {
					out = append(out, r)
				}
			} else if e.IsDir() && depth < 3 {
				walk(r, depth+1)
			}
		}
	}
	walk("", 1)
	return out
}

// validateReg accepts only a reg.exe export of the Plex key: every section
// must be that key or below it, and nothing may be deleted. A tampered file
// can therefore not change other parts of the registry.
func validateReg(path string) error {
	lines, err := regLines(path)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.TrimPrefix(lines[0], "\ufeff"), "Windows Registry Editor Version 5.00") {
		return errors.New("not a registry export")
	}
	key := strings.ToLower(`[HKEY_CURRENT_USER\` + regSubKey)
	sections := 0
	for _, l := range lines[1:] {
		if !strings.HasPrefix(l, "[") {
			continue
		}
		low := strings.ToLower(strings.TrimSpace(l))
		if !(low == key+"]" || strings.HasPrefix(low, key+`\`)) || !strings.HasSuffix(low, "]") {
			return fmt.Errorf("it touches a registry key outside Plex: %s", strings.TrimSpace(l))
		}
		sections++
	}
	if sections == 0 {
		return errors.New("it contains no Plex settings")
	}
	return nil
}

// backupHasDatabase: a backup without the library database is incomplete (or
// not a Plex Backup folder at all); restoring from it would wipe Plex.
func backupHasDatabase(dataSrc string) bool {
	return exists(filepath.Join(dbDirOf(dataSrc), dbBaseNames[0]))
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
	restarted := false
	restart := func() {
		if wasRunning && !o.noRestart && !restarted {
			restarted = true
			startPlex(plexExe)
		}
	}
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
		PlexVersion:  plexVersionFn(plexExe),
		Libraries:    libs,
		Drives:       listDrivesFn(),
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
	fmt.Println("Copying files (the first run can take a long time)...")
	flag := filepath.Join(o.dest, incompleteFlag)
	os.WriteFile(flag, []byte("A backup started on "+stamp+" and did not finish.\r\nThe copy in the Data folder may be incomplete. Run a backup again; this file disappears when one completes.\r\n"), 0644)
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
			os.Chtimes(filepath.Join(dbDirOf(dataDst), n), time.Unix(0, 0), time.Unix(0, 0))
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
		matches := 0
		if old.Serial != "" {
			for i := range now {
				if now[i].Serial == old.Serial && now[i].Type == "Local" {
					matches++
					if found == nil {
						found = &now[i]
					}
				}
			}
		}
		if matches > 1 {
			problems++
			fmt.Printf("[X]  %s -> %d drives have this serial number (a cloned drive?). Plex Backup cannot tell them apart; set the letter in Disk Management.\n", desc, matches)
			continue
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
		if strings.EqualFold(found.Letter, sysDrive) || strings.EqualFold(letter, sysDrive) {
			problems++
			fmt.Println("       The Windows system drive is never changed. Set the letter in Disk Management if needed.")
			continue
		}
		if err := changeLetterFn(found.Letter, letter); err != nil {
			problems++
			fmt.Println("       Could not fix:", err)
		} else if d := findDrive(listDrivesFn(), letter); d == nil || d.Serial != old.Serial {
			problems++
			fmt.Printf("       Windows reported success, but %s does not show the expected drive. Check Disk Management.\n", letter)
		} else {
			fmt.Printf("       Fixed: %s -> %s (checked)\n", found.Letter, letter)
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

// freeName returns p, or p-2, p-3... if p is taken.
func freeName(p string) string {
	n := p
	for i := 2; exists(n); i++ {
		n = fmt.Sprintf("%s-%d", p, i)
	}
	return n
}

// regReplace deletes the Plex key and imports file (if any), so the key ends up
// exactly as in the file instead of a merge of old and new values.
func regReplace(file string) error {
	command("reg", "delete", regKeyExe, "/f").Run() // fails if the key is absent; harmless
	if file == "" {
		return nil
	}
	if out, err := command("reg", "import", file).CombinedOutput(); err != nil {
		return fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// restoreJournal is written before a restore changes anything and removed when
// the restore is complete or undone. If it is still there, a restore was cut off.
type restoreJournal struct {
	Started, Computer string
	RegBefore         string // export of the settings before the restore, in Registry; "" = there were none
	Target, Aside     string // Plex data folder and where the previous one was put; "" = not reached yet
	WasRunning        bool
	PlexExe           string
}

const restoreJournalFile = "RESTORE-UNFINISHED.json"

var (
	restoreStepFn = func(step string) {} // tests cut the power here
	errUnfinished = errors.New("a restore from this backup folder was cut off (power cut or crash), so Plex on this computer may be half restored. Undo it first: Undo restore in the window, or PlexBackup.exe undo-restore")
)

func loadJournal(dest string) (j restoreJournal, err error) {
	b, err := os.ReadFile(filepath.Join(dest, restoreJournalFile))
	if err == nil {
		err = json.Unmarshal(b, &j)
	}
	return j, err
}

// unfinishedRestore: a restore on this computer was cut off.
func unfinishedRestore(dest string) bool {
	j, err := loadJournal(dest)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist) && exists(filepath.Join(dest, restoreJournalFile))
	}
	host, _ := os.Hostname()
	return strings.EqualFold(j.Computer, host)
}

// putBack returns Plex to its state before the restore. It can be repeated: if it
// is cut off itself, the next call does what is left.
func putBack(dest string, j restoreJournal) (note string, err error) {
	regBefore := ""
	if j.RegBefore != "" {
		regBefore = filepath.Join(dest, "Registry", j.RegBefore)
	}
	if j.Target != "" && (j.Aside == "" || exists(j.Aside)) { // otherwise the old folder never moved, or is already back
		if exists(j.Target) {
			failed := freeName(j.Target + ".failed-restore-" + j.Started)
			if e := os.Rename(j.Target, failed); e != nil {
				return "", fmt.Errorf("UNDO FAILED: could not move the partly restored folder %s aside (%v). Your previous Plex folder is safe at %s and your previous settings at %s", j.Target, e, j.Aside, regBefore)
			}
			note = ". The partly restored folder was kept at " + failed
		}
		if j.Aside != "" {
			if e := os.Rename(j.Aside, j.Target); e != nil {
				return note, fmt.Errorf("UNDO FAILED: rename %s back to %s by hand (%v); previous settings: %s", j.Aside, j.Target, e, regBefore)
			}
		}
	}
	if e := regReplace(regBefore); e != nil {
		return note, fmt.Errorf("UNDO FAILED for the settings: import %s by hand (%v). The Plex folder is back as it was", regBefore, e)
	}
	if e := os.Remove(filepath.Join(dest, restoreJournalFile)); e != nil && !errors.Is(e, os.ErrNotExist) {
		return note, fmt.Errorf("everything is back, but %s could not be removed (%v); delete it by hand", filepath.Join(dest, restoreJournalFile), e)
	}
	return note, nil
}

// undoRestore finishes what a power cut interrupted: it puts the previous Plex back.
func undoRestore(o options) error {
	release, err := acquireLock(o.dest)
	if err != nil {
		return err
	}
	defer release()
	j, err := loadJournal(o.dest)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("there is no unfinished restore in " + o.dest)
	}
	manual := ". Nothing was changed. Put it back by hand: rename the folder \"Plex Media Server.before-restore-...\" back and import the newest BeforeRestore_ file in " + filepath.Join(o.dest, "Registry")
	if err != nil {
		return fmt.Errorf("%s cannot be read (%v)%s", restoreJournalFile, err, manual)
	}
	if host, _ := os.Hostname(); !strings.EqualFold(j.Computer, host) {
		return fmt.Errorf("the unfinished restore ran on computer %s; undo it there. Nothing was changed", j.Computer)
	}
	// the file lies in the backup folder: only accept what a restore writes
	if j.Target != "" && (!filepath.IsAbs(j.Target) || filepath.Base(j.Target) != "Plex Media Server") ||
		j.Aside != "" && !strings.HasPrefix(j.Aside, j.Target+".before-restore-") || strings.ContainsAny(j.Started, `/\:`) {
		return errors.New(restoreJournalFile + " names folders that are not Plex's" + manual)
	}
	if j.RegBefore != "" {
		if j.RegBefore != filepath.Base(j.RegBefore) || strings.ContainsAny(j.RegBefore, `/\`) {
			return errors.New(restoreJournalFile + " names a file outside the backup folder" + manual)
		}
		if err := validateReg(filepath.Join(o.dest, "Registry", j.RegBefore)); err != nil {
			return fmt.Errorf("the saved settings %s are not usable (%v)%s", j.RegBefore, err, manual)
		}
	}
	if j.Aside != "" && !exists(j.Aside) && !exists(j.Target) {
		return fmt.Errorf("neither %s nor %s can be found. Is that drive attached? Nothing was changed", j.Aside, j.Target)
	}
	if plexForeignFn() {
		return errors.New("Plex is running under another Windows account, as a service, or with administrator rights. Stop that Plex first. Nothing was changed")
	}
	fmt.Println("A restore was cut off. This puts back the Plex library and settings from before it.")
	if !o.yes && !confirm("Continue?") {
		return errors.New("cancelled")
	}
	running, exe := runningPlexFn()
	if running {
		if err := stopPlex(); err != nil {
			return err
		}
	}
	note, err := putBack(o.dest, j)
	if err != nil {
		return err
	}
	fmt.Println("UNDONE. Plex is back as it was before the restore" + note + ".")
	if (running || j.WasRunning) && !o.noRestart {
		startPlex(cmp.Or(exe, j.PlexExe, findPlexFile("", "Plex Media Server.exe")))
	}
	return nil
}

func doRestore(o options) (err error) {
	dataSrc := filepath.Join(o.dest, "Data")
	if !backupHasDatabase(dataSrc) {
		return fmt.Errorf("the backup at %s has no Plex library database: it is incomplete, or this is not a Plex Backup folder. Nothing was changed", o.dest)
	}
	zp := newestVersion(o.dest)
	if o.version != "" {
		zp = o.version
		if !filepath.IsAbs(zp) {
			zp = filepath.Join(o.dest, "Versions", zp)
		}
	}
	if zp != "" && !exists(zp) {
		return fmt.Errorf("database version not found: %s. Nothing was changed", zp)
	}
	if zp == "" {
		fmt.Println("WARNING: the backup has no database version; the database copy in Data is used.")
	} else if _, err := verifyZip(zp); err != nil {
		return fmt.Errorf("database version %s is not usable (%v). Nothing was changed", filepath.Base(zp), err)
	}
	regs := filesIn(filepath.Join(o.dest, "Registry"), "PlexMediaServer_*.reg")
	if len(regs) == 0 {
		return errors.New("the backup has no registry export (Plex settings and server identity). Nothing was changed")
	}
	regFile := regs[len(regs)-1]
	if err := validateReg(regFile); err != nil {
		return fmt.Errorf("%s was refused: %v. Nothing was changed", filepath.Base(regFile), err)
	}
	if plexForeignFn() {
		return errors.New("Plex is running under another Windows account, as a service, or with administrator rights. Run Plex Backup the same way, or stop that Plex first. Nothing was changed")
	}
	if overlap(o.dest, plexDataDir()) {
		return errors.New("the backup folder and the Plex data folder overlap. Nothing was changed")
	}
	release, err := acquireLock(o.dest)
	if err != nil {
		return err
	}
	defer release()
	if unfinishedRestore(o.dest) {
		return errUnfinished
	}

	plexExe := findPlexFile("", "Plex Media Server.exe")
	wasRunning, running := runningPlexFn()
	if running != "" {
		plexExe = running
	}
	if plexExe == "" {
		fmt.Println("WARNING: Plex Media Server does not appear to be installed. Install Plex first.")
	}

	fmt.Println("This REPLACES the Plex settings and library on this computer. The current ones are kept aside so they can be put back.")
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

	if m := loadManifest(o.dest); len(m.NotIncluded) > 0 {
		fmt.Printf("WARNING: these folders were links and are NOT in this backup; put them back yourself: %s\n", strings.Join(m.NotIncluded, ", "))
	}
	if exists(filepath.Join(o.dest, incompleteFlag)) {
		fmt.Println("WARNING: the last backup did not finish, so posters and metadata in Data may be incomplete (the database comes from its own verified version).")
		if o.strict {
			return errors.New("the last backup did not finish: run a backup first, or tick \"restore anyway\"")
		}
		if !o.yes && !confirm("Restore from it anyway?") {
			return errors.New("cancelled (run a backup first)")
		}
	}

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

	need := dirSize(dataSrc, nil) + 1<<30
	enough := func(dir string) error {
		for !exists(dir) && filepath.Dir(dir) != dir {
			dir = filepath.Dir(dir)
		}
		if free, ok := freeSpaceFn(dir); ok && free < need {
			return fmt.Errorf("not enough free space for the restored Plex folder: %.1f GB free, about %.1f GB needed (the current folder is kept)", gb(free), gb(need))
		}
		return nil
	}
	// the backup's own settings say where its data folder goes
	if custom := regFileValue(regFile, "LocalAppDataPath"); !strings.HasPrefix(custom, "hex") {
		if err := enough(dataDirIn(custom)); err != nil {
			return fmt.Errorf("%v. Nothing was changed", err)
		}
	}

	if wasRunning {
		if err := stopPlex(); err != nil {
			return err
		}
	}
	restart := func() {
		if wasRunning && !o.noRestart {
			startPlex(plexExe)
		}
	}
	stamp := nowFn().Format("2006-01-02_150405")

	// Keep everything needed to undo the restore: the current registry key and
	// the whole current data folder (renamed, not copied).
	regBefore := ""
	if regKeyExistsFn() {
		regBefore = filepath.Join(o.dest, "Registry", "BeforeRestore_"+stamp+".reg")
		if out, err := command("reg", "export", regKeyExe, regBefore, "/y").CombinedOutput(); err != nil {
			restart()
			return fmt.Errorf("could not save the current Plex settings (%v %s). Nothing was changed", err, strings.TrimSpace(string(out)))
		}
		flushFile(regBefore)
	}
	// The journal survives a power cut, so "undo-restore" can finish the job.
	host, _ := os.Hostname()
	j := restoreJournal{Started: stamp, Computer: host, WasRunning: wasRunning, PlexExe: plexExe}
	if regBefore != "" {
		j.RegBefore = filepath.Base(regBefore)
	}
	journal := filepath.Join(o.dest, restoreJournalFile)
	if err := writeJSONFile(journal, j); err != nil {
		restart()
		return fmt.Errorf("could not write %s: %v. Nothing was changed", journal, err)
	}
	restoreStepFn("journal")
	undo := func(why error) error {
		note, err := putBack(o.dest, j)
		if err != nil {
			return fmt.Errorf("%v%s. %v", why, note, err)
		}
		restart()
		return fmt.Errorf("%v%s. Everything was put back as it was before the restore", why, note)
	}

	if err := regReplace(regFile); err != nil {
		return undo(fmt.Errorf("registry import failed: %v", err))
	}
	fmt.Println("Registry restored from:", filepath.Base(regFile))
	restoreStepFn("registry")
	target := plexDataDir() // after the import: honours a custom data path
	if vol := filepath.VolumeName(target); vol != "" && !exists(vol+`\`) {
		return undo(fmt.Errorf("the Plex data folder is on %s but that drive does not exist: %s", vol, target))
	}
	if overlap(o.dest, target) {
		return undo(errors.New("the restored Plex data folder would overlap the backup folder"))
	}
	if err := enough(target); err != nil {
		return undo(err)
	}
	aside, next := "", j
	if exists(target) {
		aside = freeName(target + ".before-restore-" + stamp)
	}
	next.Target, next.Aside = target, aside
	if err := writeJSONFile(journal, next); err != nil { // before the folder moves
		return undo(fmt.Errorf("could not write %s: %v", journal, err))
	}
	j = next
	restoreStepFn("target")
	if aside != "" {
		if err := os.Rename(target, aside); err != nil {
			return undo(fmt.Errorf("could not move the current Plex folder aside (%v); is a file in it open?", err))
		}
		fmt.Println("Previous Plex folder kept at:", aside)
	}
	restoreStepFn("aside")
	if err := os.MkdirAll(target, 0755); err != nil {
		return undo(err)
	}
	fmt.Println("Data folder  :", target)
	fmt.Println("Restoring files...")
	if err := robocopy(dataSrc, target, nil, ""); err != nil {
		return undo(fmt.Errorf("copying files failed: %v", err))
	}
	restoreStepFn("files")
	if zp != "" {
		if err := extractDBVersion(zp, dbDirOf(target)); err != nil {
			return undo(fmt.Errorf("could not restore the database version: %v", err))
		}
		fmt.Println("Database from:", filepath.Base(zp))
	}
	sqlite := findPlexFile(plexExe, "Plex SQLite.exe")
	result := checkDatabases(sqlite, dbDirOf(target))
	if result == dbCorrupt {
		return undo(errors.New("the restored database failed its integrity check"))
	}
	if err := os.Remove(journal); err != nil {
		return undo(fmt.Errorf("could not remove %s: %v", journal, err))
	}
	switch result {
	case dbOK:
		fmt.Println("\nRESTORE COMPLETE. The restored database passed its integrity check.")
	default:
		fmt.Println("\nRESTORE COMPLETE. The restored database could not be checked (Plex SQLite not found).")
	}
	if aside != "" {
		fmt.Println("To undo: close Plex, rename", aside, "back to", target, "and import", regBefore)
		fmt.Println("Delete", aside, "once you are happy with the restore.")
	}
	fmt.Println("If the old PC still runs this Plex server, shut it down: two servers with the same identity conflict.")
	restart()
	if !wasRunning {
		fmt.Println("Plex was not running before, so it was not started. Start it when you are ready.")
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

// ---------- main program ----------

func defaultDest() string {
	exe, err := os.Executable()
	if err != nil {
		return "PlexBackup"
	}
	return filepath.Join(filepath.Dir(exe), "PlexBackup")
}

// driveRoot turns "E:", which Windows reads as "the current folder on E:", into "E:\".
func driveRoot(p string) string {
	if len(p) == 2 && p[1] == ':' {
		return p + `\`
	}
	return p
}

func run(cmd string, o options) error {
	o.dest = filepath.Clean(driveRoot(o.dest))
	if abs, err := filepath.Abs(o.dest); err == nil {
		o.dest = abs
	}
	if o.keep < 1 {
		o.keep = 8
	}
	switch cmd {
	case "backup":
		summary, err := doBackup(o)
		if err != nil {
			appendHistory(o.dest, "ERROR: "+err.Error())
			if o.notify {
				alertFn("Plex Backup - backup failed",
					err.Error()+"\n\nTime: "+time.Now().Format("2006-01-02 15:04")+"\nLog: "+filepath.Join(o.dest, "backup-history.log"))
			}
		} else {
			appendHistory(o.dest, "OK "+summary)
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
		if !o.yes {
			n, err := checkDrives(o.dest, false)
			if err != nil || n == 0 {
				return err
			}
			if !confirm("Change the drive letters marked [!] above back to their old letters?") {
				return errors.New("cancelled")
			}
		}
		n, err := checkDrives(o.dest, true)
		if err == nil && n > 0 {
			return errors.New("some drive problems could not be fixed")
		}
		return err
	case "restore":
		return doRestore(o)
	case "undo-restore":
		return undoRestore(o)
	case "selftest":
		return doSelfTest(o)
	}
	return fmt.Errorf("unknown command: %s", cmd)
}

func main() {
	if len(os.Args) < 2 {
		runGUI()
		return
	}
	cmd := strings.ToLower(os.Args[1])
	if cmd == "version" || cmd == "-v" || cmd == "--version" {
		fmt.Println("Plex Backup v" + appVersion)
		return
	}
	if cmd == "-h" || cmd == "--help" || cmd == "/?" || cmd == "help" {
		fmt.Println("Plex Backup v" + appVersion)
		fmt.Println(`Usage:
  PlexBackup.exe                         open the window
  PlexBackup.exe backup     [-dest DIR] [-keep 8] [-logs] [-cache] [-norestart] [-notify]
  PlexBackup.exe schedule   [-dest DIR] [-day 7] [-time 04:00] [-keep 8] [-logs] [-cache]
  PlexBackup.exe unschedule
  PlexBackup.exe check      [-dest DIR]
  PlexBackup.exe fix        [-dest DIR] [-yes]   (administrator)
  PlexBackup.exe restore    [-dest DIR] [-version PlexDB_....zip] [-yes] [-norestart]
  PlexBackup.exe undo-restore [-dest DIR] [-yes]   (after a power cut during a restore)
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
	if cmd == "backup" && o.notify { // started by the scheduled task: no console window
		detachConsole()
		guiMode = true
	}
	if err := run(cmd, o); err != nil {
		fmt.Println("\nERROR:", err)
		os.Exit(1)
	}
}
