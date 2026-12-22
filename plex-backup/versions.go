package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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
	f.Sync() // on the disk before older versions are removed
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
