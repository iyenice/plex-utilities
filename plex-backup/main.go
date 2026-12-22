// Plex Backup - portable backup / migration tool for Plex Media Server on Windows.
// Single exe, no installation. Uses only tools that ship with Windows (reg.exe,
// robocopy.exe, schtasks.exe) and Plex's own "Plex SQLite.exe".
package main

import (
	"bufio"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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
	processStartFn           = processStart
	keepAwakeFn              = keepAwake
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
			return errors.New("Plex did not close, so its database was not copied. If Plex runs as a Windows service, stop the service and try again")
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

// cleanDest gives a folder one spelling: absolute, no slash at the end.
func cleanDest(p string) string {
	p = filepath.Clean(driveRoot(p))
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p
}

func run(cmd string, o options) error {
	o.dest = cleanDest(o.dest)
	if cmd == "backup" || cmd == "restore" || cmd == "undo-restore" {
		defer keepAwakeFn()()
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
