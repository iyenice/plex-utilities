package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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
	// the backup's own settings say where its data folder goes
	cur, known := plexDataDir(), false
	if custom := regFileValue(regFile, "LocalAppDataPath"); !strings.HasPrefix(custom, "hex") {
		cur, known = dataDirIn(custom), true
	}
	if to, err := os.Readlink(cur); err == nil { // a link or junction
		fmt.Printf("WARNING: the Plex folder %s is a link to %s. A restore makes a normal folder there, so the library (%.1f GB) goes to that disk instead. The link and its files are kept.\n", cur, to, gb(need-1<<30))
		if o.strict {
			return fmt.Errorf("the Plex folder is a link to %s, but a restore would put the library in %s itself. Make sure that disk has room, then tick \"restore anyway\"", to, cur)
		}
		if !o.yes && !confirm("Continue?") {
			return errors.New("cancelled")
		}
	}
	enough := func(target string) error { // the folder is made anew in its parent, also when a link is there now
		dir := filepath.Dir(target)
		for !exists(dir) && filepath.Dir(dir) != dir {
			dir = filepath.Dir(dir)
		}
		if free, ok := freeSpaceFn(dir); ok && free < need {
			return fmt.Errorf("not enough free space for the restored Plex folder: %.1f GB free, about %.1f GB needed (the current folder is kept)", gb(free), gb(need))
		}
		return nil
	}
	if known {
		if err := enough(cur); err != nil {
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
	if on, _ := runningPlexFn(); on { // it wrote into files that were still being put back
		if err := stopPlex(); err != nil {
			return fmt.Errorf("Plex was started during the restore and does not close (%v). Close it, then choose Undo restore", err)
		}
		return undo(errors.New("Plex was started during the restore, so the restored files can't be trusted. Leave Plex closed and restore again"))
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
