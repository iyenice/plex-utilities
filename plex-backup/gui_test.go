package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func guiSetup(t *testing.T) (*guiServer, *httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	dest := filepath.Join(dir, "PlexBackup")
	os.MkdirAll(filepath.Join(dest, "Versions"), 0755)
	g := newGUIServer(filepath.Join(dir, "PlexBackup.json"))
	g.schedFn = func(options) *Schedule { return &Schedule{Day: "Sunday", Time: "04:00", Next: "2026-12-13 04:00"} }
	saveSettings(g.setPath, Settings{Dest: dest})
	srv := httptest.NewServer(g.handler())
	t.Cleanup(srv.Close)
	return g, srv, dest
}

func call(t *testing.T, srv *httptest.Server, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, srv.URL+path, &buf)
	if token != "" {
		req.Header.Set("X-Token", token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestGUIRequiresToken(t *testing.T) {
	g, srv, _ := guiSetup(t)
	for _, p := range []string{"/", "/api/status", "/api/job"} {
		if code, _ := call(t, srv, "", "GET", p, nil); code != 403 {
			t.Fatalf("%s without token: %d", p, code)
		}
		if code, _ := call(t, srv, "wrong", "GET", p, nil); code != 403 {
			t.Fatalf("%s with wrong token: %d", p, code)
		}
	}
	if code, _ := call(t, srv, "", "POST", "/api/run", map[string]string{"action": "backup"}); code != 403 {
		t.Fatalf("run without token: %d", code)
	}
	if code, _ := call(t, srv, g.token, "GET", "/api/run", nil); code != 405 {
		t.Fatalf("GET on a POST endpoint: %d", code)
	}
	res, err := http.Get(srv.URL + "/?t=" + g.token)
	if err != nil || res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("page: %v %v", err, res)
	}
}

func TestGUIStatus(t *testing.T) {
	g, srv, dest := guiSetup(t)
	os.WriteFile(filepath.Join(dest, "backup-history.log"),
		[]byte("2026-11-29 04:03:10  OK\r\n2026-12-06 04:02:55  ERROR: not enough free space\r\ngarbage line\r\n"), 0644)
	os.WriteFile(filepath.Join(dest, "Versions", "PlexDB_2026-11-29_040000.zip"), nil, 0644)
	os.WriteFile(filepath.Join(dest, "Versions", "PlexDB_2026-12-06_040000.zip"), nil, 0644)
	os.WriteFile(filepath.Join(dest, "Versions", "CORRUPT_PlexDB_2026-12-01_040000.zip"), nil, 0644)
	code, s := call(t, srv, g.token, "GET", "/api/status", nil)
	if code != 200 || s["version"] != appVersion {
		t.Fatalf("%d %v", code, s)
	}
	h := s["history"].([]any)
	first := h[0].(map[string]any)
	if len(h) != 2 || first["ok"] != false || first["msg"] != "not enough free space" || first["time"] != "2026-12-06 04:02" {
		t.Fatalf("history: %v", h)
	}
	v := s["versions"].([]any)
	if len(v) != 2 || v[0] != "PlexDB_2026-12-06_040000.zip" {
		t.Fatalf("versions: %v", v)
	}
	if s["schedule"].(map[string]any)["next"] != "2026-12-13 04:00" || s["hasBackup"] != false {
		t.Fatalf("%v", s)
	}
}

func TestGUISettings(t *testing.T) {
	g, srv, _ := guiSetup(t)
	code, s := call(t, srv, g.token, "POST", "/api/settings", Settings{Dest: ` "E:\Backups\Plex" `, Keep: -3, Logs: true, Day: "9", Time: "bad"})
	if code != 200 || s["dest"] != `E:\Backups\Plex` || s["keep"].(float64) != 8 || s["day"] != "7" || s["time"] != "04:00" || s["logs"] != true {
		t.Fatalf("%d %v", code, s)
	}
	got := loadSettings(g.setPath)
	if got.Dest != `E:\Backups\Plex` || !got.Logs || got.Keep != 8 {
		t.Fatalf("%+v", got)
	}
	o := got.options()
	if o.dest != got.Dest || !o.logs || o.keep != 8 || o.day != "7" || o.at != "04:00" {
		t.Fatalf("%+v", o)
	}
	if def := loadSettings(filepath.Join(t.TempDir(), "none.json")); def.Dest == "" || def.Keep != 8 {
		t.Fatalf("defaults: %+v", def)
	}
}

func TestGUIJobLifecycle(t *testing.T) {
	g, srv, dest := guiSetup(t)
	release := make(chan struct{})
	var seen options
	g.runFn = func(cmd string, o options) error {
		seen = o
		g.job.add("line one")
		g.job.add("line two")
		<-release
		if cmd == "restore" {
			return errors.New("drive problems found")
		}
		return nil
	}
	if code, _ := call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "format-c"}); code != 400 {
		t.Fatalf("unknown action accepted: %d", code)
	}
	if code, _ := call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "backup"}); code != 200 {
		t.Fatalf("start: %d", code)
	}
	if code, _ := call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "restore"}); code != 409 {
		t.Fatalf("second job must be refused: %d", code)
	}
	time.Sleep(50 * time.Millisecond)
	_, j := call(t, srv, g.token, "GET", "/api/job?from=0", nil)
	if j["running"] != true || len(j["lines"].([]any)) != 2 || j["next"].(float64) != 2 {
		t.Fatalf("%v", j)
	}
	if g.shouldExit(time.Now().Unix() + 10000) {
		t.Fatal("must not exit while a job runs")
	}
	close(release)
	waitDone := func() map[string]any {
		for i := 0; i < 100; i++ {
			if _, j := call(t, srv, g.token, "GET", "/api/job?from=2", nil); j["done"] == true {
				return j
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("job never finished")
		return nil
	}
	if j := waitDone(); j["error"] != "" || len(j["lines"].([]any)) != 0 || seen.dest != dest {
		t.Fatalf("%v %+v", j, seen)
	}

	// restore: confirmed by the window, strict unless "restore anyway"; version is reduced to a file name
	release = make(chan struct{})
	close(release)
	call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "restore", "version": `..\..\evil\PlexDB_x.zip`})
	if j := waitDone(); j["error"] != "drive problems found" || !seen.yes || !seen.strict || strings.ContainsAny(seen.version, `/\`) && filepath.Base(seen.version) != seen.version {
		t.Fatalf("%v %+v", j, seen)
	}
	call(t, srv, g.token, "POST", "/api/run", map[string]any{"action": "restore", "force": true})
	waitDone()
	if seen.strict || !seen.yes || seen.version != "" {
		t.Fatalf("%+v", seen)
	}
}

func TestGUIExitRules(t *testing.T) {
	g, srv, _ := guiSetup(t)
	now := time.Now().Unix()
	if g.shouldExit(now) || g.shouldExit(now+60) {
		t.Fatal("must stay alive while pings are recent")
	}
	if !g.shouldExit(now + 120) {
		t.Fatal("must exit after long silence")
	}
	call(t, srv, g.token, "POST", "/api/quit", map[string]any{})
	if g.shouldExit(now+1) || !g.shouldExit(now+5) {
		t.Fatal("quit must take effect after the grace period")
	}
	call(t, srv, g.token, "POST", "/api/ping", map[string]any{}) // page reloaded
	if g.shouldExit(time.Now().Unix() + 5) {
		t.Fatal("a ping must cancel the pending quit")
	}
}

func TestStrictRestoreStopsOnDriveProblems(t *testing.T) {
	dest := t.TempDir()
	os.MkdirAll(dbDirOf(filepath.Join(dest, "Data")), 0755)
	os.WriteFile(filepath.Join(dbDirOf(filepath.Join(dest, "Data")), libDB), []byte("db"), 0644)
	os.MkdirAll(filepath.Join(dest, "Registry"), 0755)
	os.WriteFile(filepath.Join(dest, "Registry", "PlexMediaServer_2026-12-01_040000.reg"),
		[]byte("Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\Plex, Inc.\\Plex Media Server]\r\n\"A\"=\"b\"\r\n"), 0644)
	m := base()
	js, _ := json.Marshal(m)
	os.WriteFile(filepath.Join(dest, "DriveMap.json"), js, 0644)
	listDrivesFn = func() []Drive { return []Drive{dC} } // media drives missing
	existsFn = func(string) bool { return false }
	t.Cleanup(func() { listDrivesFn, existsFn = listDrives, exists })
	err := run("restore", options{dest: dest, yes: true, strict: true})
	if err == nil || !strings.Contains(err.Error(), "drive problems") {
		t.Fatalf("%v", err)
	}
}

func TestScheduleParsing(t *testing.T) {
	x := buildTaskXML(`C:\Tools\PlexBackup.exe`, "backup", "Sunday", "04:00", time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC))
	day, at, _, _, ok := parseTask(x)
	if !ok || day != "Sunday" || at != "04:00" {
		t.Fatalf("%s %s %v", day, at, ok)
	}
	if _, _, _, _, ok := parseTask("ERROR: The system cannot find the file specified."); ok {
		t.Fatal("garbage accepted")
	}
	wed := time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC) // a Wednesday
	for _, c := range []struct{ day, at, want string }{
		{"Sunday", "04:00", "2026-12-13 04:00"},
		{"Wednesday", "18:30", "2026-12-09 18:30"}, // later today
		{"Wednesday", "04:00", "2026-12-16 04:00"}, // already passed today
		{"Thursday", "00:00", "2026-12-10 00:00"},
	} {
		if got := nextRun(c.day, c.at, wed); got != c.want {
			t.Errorf("%s %s -> %s, want %s", c.day, c.at, got, c.want)
		}
	}
	if nextRun("Sunday", "bad", wed) != "" || nextRun("Noday", "04:00", wed) != "" {
		t.Fatal("invalid input must give no date")
	}
}

func TestParseHistoryLimit(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&b, "2026-11-%02d 04:00:00  OK\r\n", i)
	}
	rows := parseHistory(b.String(), 8)
	if len(rows) != 8 || rows[0].Time != "2026-11-12 04:00" || !rows[0].OK {
		t.Fatalf("%+v", rows)
	}
	if len(parseHistory("", 8)) != 0 {
		t.Fatal("empty log must give no rows")
	}
}

func TestBrowse(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"Movies", "backups", ".hidden", "$RECYCLE.BIN", "System Volume Information"} {
		os.MkdirAll(filepath.Join(root, d), 0755)
	}
	os.WriteFile(filepath.Join(root, "file.txt"), nil, 0644)
	os.MkdirAll(filepath.Join(root, "backups", "Versions"), 0755)
	os.WriteFile(filepath.Join(root, "backups", "DriveMap.json"), nil, 0644)
	r := browse(root)
	if len(r.Dirs) != 2 || r.Dirs[0].Name != "backups" || r.Dirs[1].Name != "Movies" || r.Parent != filepath.Dir(root) || r.HasBackup || r.Error != "" {
		t.Fatalf("%+v", r)
	}
	if b := browse(r.Dirs[0].Path + string(filepath.Separator)); !b.HasBackup || b.Path != filepath.Join(root, "backups") {
		t.Fatalf("%+v", b)
	}
	if m := browse(filepath.Join(root, "nope")); m.Error == "" || m.Dirs == nil {
		t.Fatalf("%+v", m)
	}
	g, srv, _ := guiSetup(t)
	if code, _ := call(t, srv, "", "GET", "/api/browse?path="+root, nil); code != 403 {
		t.Fatalf("browse without token: %d", code)
	}
	code, j := call(t, srv, g.token, "GET", "/api/browse?path="+root, nil)
	if code != 200 || len(j["dirs"].([]any)) != 2 {
		t.Fatalf("%d %v", code, j)
	}
}
