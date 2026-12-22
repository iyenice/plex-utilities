package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

// ---------- safety guards ----------

const (
	lockFile       = "backup.lock"
	incompleteFlag = "BACKUP-INCOMPLETE.txt"
	lockMaxAge     = 72 * time.Hour // when the writer cannot be looked up (another computer); the scheduled task's time limit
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
	for _, n := range []string{"DriveMap.json", "backup-history.log", manifestFile, incompleteFlag} {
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
		// Windows gives a dead program's number to a new one, so a program that
		// started after the lock was written did not write it.
		var made time.Time
		if _, at, ok := strings.Cut(string(b), "started "); ok {
			made, _ = time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(at), time.Local)
		}
		start, alive := processStartFn(pid)
		dead := pid <= 0 || !alive || !made.IsZero() && start.After(made.Add(5*time.Second))
		// a process on another computer (shared backup folder) cannot be looked up here
		_, owner, _ := strings.Cut(string(b), "computer ")
		owner, _, _ = strings.Cut(owner, ",")
		elsewhere := owner != "" && !strings.EqualFold(owner, host)
		if fi, e := os.Stat(p); e == nil && (!elsewhere && dead || (elsewhere || made.IsZero()) && time.Since(fi.ModTime()) > lockMaxAge) {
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
