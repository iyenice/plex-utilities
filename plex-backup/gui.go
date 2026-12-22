package main

// Windowed mode: the exe serves its own page on 127.0.0.1 and opens it as an
// app window. No extra files and nothing to install.

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed ui.html
var uiHTML []byte

// ---------- settings (kept next to the exe, so the tool stays portable) ----------

type Settings struct {
	Dest  string `json:"dest"`
	Logs  bool   `json:"logs"`
	Cache bool   `json:"cache"`
	Keep  int    `json:"keep"`
	Day   string `json:"day"`
	Time  string `json:"time"`
}

func settingsPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "PlexBackup.json"
	}
	return filepath.Join(filepath.Dir(exe), "PlexBackup.json")
}

func normalize(s Settings) Settings {
	s.Dest = driveRoot(strings.Trim(strings.TrimSpace(s.Dest), `"`))
	if s.Dest == "" {
		s.Dest = defaultDest()
	}
	if s.Keep < 1 || s.Keep > 520 {
		s.Keep = 8
	}
	if _, ok := dayCodes[strings.ToLower(s.Day)]; !ok {
		s.Day = "7"
	}
	if t, err := parseTime(s.Time); err == nil {
		s.Time = t
	} else {
		s.Time = "04:00"
	}
	return s
}

func loadSettings(path string) Settings {
	var s Settings
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &s)
	}
	return normalize(s)
}

func saveSettings(path string, s Settings) error {
	return writeJSONFile(path, normalize(s))
}

func (s Settings) options() options {
	return options{dest: s.Dest, logs: s.Logs, cache: s.Cache, keep: s.Keep, day: s.Day, at: s.Time}
}

// ---------- history and schedule, for the dashboard ----------

type HistoryRow struct {
	Time     string `json:"time"`
	OK       bool   `json:"ok"`
	Verified bool   `json:"verified"`
	Msg      string `json:"msg"`
}

// parseHistory returns the newest rows first.
func parseHistory(text string, max int) []HistoryRow {
	rows := []HistoryRow{}
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0 && len(rows) < max; i-- {
		l := lines[i]
		if len(l) < 21 || l[19:21] != "  " {
			continue
		}
		if _, err := time.Parse("2006-01-02 15:04:05", l[:19]); err != nil {
			continue
		}
		msg := l[21:]
		ok := msg == "OK" || strings.HasPrefix(msg, "OK ")
		rows = append(rows, HistoryRow{Time: l[:16], OK: ok, Verified: msg == "OK verified",
			Msg: strings.TrimPrefix(strings.TrimPrefix(msg, "ERROR: "), "OK ")})
	}
	return rows
}

type Schedule struct {
	Day      string `json:"day"`      // Sunday
	Time     string `json:"time"`     // 04:00
	Next     string `json:"next"`     // 2026-12-13 04:00
	OtherExe string `json:"otherExe"` // set when the task runs a different PlexBackup.exe
	Outdated bool   `json:"outdated"` // the task was made with other settings than the current ones
}

// goodDaysAgo is the age in days of the last successful backup; -1 if there is none.
func goodDaysAgo(history string) int {
	for _, h := range parseHistory(history, 1<<30) {
		if t, err := time.ParseInLocation("2006-01-02 15:04", h.Time, time.Local); h.OK && err == nil {
			return max(0, int(nowFn().Sub(t).Hours()/24))
		}
	}
	return -1
}

// parseTask reads the day, time and program out of "schtasks /Query /XML" output.
func parseTask(out string) (day, at, exe, args string, ok bool) {
	if i := strings.Index(out, "<Task"); i >= 0 {
		out = out[i:]
	} else {
		return "", "", "", "", false
	}
	var t struct {
		Triggers struct {
			CalendarTrigger struct {
				StartBoundary  string
				ScheduleByWeek struct {
					DaysOfWeek struct {
						Days []struct{ XMLName xml.Name } `xml:",any"`
					}
				}
			}
		}
		Actions struct {
			Exec struct{ Command, Arguments string }
		}
	}
	if err := xml.Unmarshal([]byte(out), &t); err != nil {
		return "", "", "", "", false
	}
	ct := t.Triggers.CalendarTrigger
	exe, args = strings.Trim(t.Actions.Exec.Command, `"`), strings.TrimSpace(t.Actions.Exec.Arguments)
	if len(ct.ScheduleByWeek.DaysOfWeek.Days) == 0 || len(ct.StartBoundary) < 16 {
		return "", "", exe, args, false
	}
	return ct.ScheduleByWeek.DaysOfWeek.Days[0].XMLName.Local, ct.StartBoundary[11:16], exe, args, true
}

func nextRun(day, at string, now time.Time) string {
	hm, err := time.Parse("15:04", at)
	if err != nil {
		return ""
	}
	for i := 0; i <= 7; i++ {
		d := now.AddDate(0, 0, i)
		c := time.Date(d.Year(), d.Month(), d.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
		if c.Weekday().String() == day && c.After(now) {
			return c.Format("2006-01-02 15:04")
		}
	}
	return ""
}

func currentSchedule(o options) *Schedule {
	out, err := command("schtasks", "/Query", "/TN", taskName, "/XML").Output()
	if err != nil {
		return nil
	}
	o.dest = cleanDest(o.dest) // as the task was made
	day, at, exe, args, ok := parseTask(string(out))
	s := &Schedule{Day: "scheduled"}
	if ok {
		s = &Schedule{Day: day, Time: at, Next: nextRun(day, at, time.Now())}
		code := dayCodes[strings.ToLower(strings.TrimSpace(o.day))]
		slow := strings.Contains(string(out), "<StartWhenAvailable>true") && !strings.Contains(string(out), normalPriority) // made by an older version
		s.Outdated = args != taskArgs(o) || day != dayNames[code] || at != o.at || slow
	}
	if self, err := os.Executable(); err == nil && exe != "" && !strings.EqualFold(filepath.Clean(exe), filepath.Clean(self)) {
		s.OtherExe = exe
	}
	return s
}

// ---------- folder picker ----------

type BrowseEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type BrowseResult struct {
	Path      string        `json:"path"`      // "" = the list of drives
	Parent    string        `json:"parent"`    // "" = go back to the list of drives
	IsRoot    bool          `json:"isRoot"`    // nothing above this level
	HasBackup bool          `json:"hasBackup"` // this folder already holds a Plex Backup
	Dirs      []BrowseEntry `json:"dirs"`
	Error     string        `json:"error,omitempty"`
}

// browse lists the subfolders of path (names only). An empty path lists the
// drives on Windows.
func browse(path string) BrowseResult {
	res := BrowseResult{Dirs: []BrowseEntry{}}
	if path == "" {
		if runtime.GOOS != "windows" {
			path = "/"
		} else {
			res.IsRoot = true
			for _, d := range listDrivesFn() {
				label := d.Letter
				if d.Label != "" {
					label += "  " + d.Label
				} else if d.UNC != "" {
					label += "  " + d.UNC
				}
				res.Dirs = append(res.Dirs, BrowseEntry{Name: label, Path: d.Letter + `\`})
			}
			return res
		}
	}
	path = filepath.Clean(driveRoot(path))
	res.Path = path
	if parent := filepath.Dir(path); parent != path {
		res.Parent = parent
	} else if runtime.GOOS != "windows" {
		res.IsRoot = true
	}
	res.HasBackup = isBackupFolder(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		res.Error = "cannot open this folder"
		return res
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "$") || strings.EqualFold(n, "System Volume Information") {
			continue
		}
		res.Dirs = append(res.Dirs, BrowseEntry{Name: n, Path: filepath.Join(path, n)})
		if len(res.Dirs) >= 500 {
			break
		}
	}
	sort.Slice(res.Dirs, func(i, j int) bool { return strings.ToLower(res.Dirs[i].Name) < strings.ToLower(res.Dirs[j].Name) })
	return res
}

// ---------- the one running job ----------

type jobState struct {
	mu      sync.Mutex
	running bool
	done    bool
	action  string
	err     string
	lines   []string
}

func (j *jobState) add(line string) {
	j.mu.Lock()
	if j.running {
		j.lines = append(j.lines, line)
	}
	j.mu.Unlock()
}

type guiServer struct {
	token    string
	host     string // "127.0.0.1:port"; requests for any other Host are refused
	setPath  string
	job      jobState
	lastPing atomic.Int64
	quitAt   atomic.Int64
	runFn    func(cmd string, o options) error // replaced in tests
	schedFn  func(options) *Schedule
}

func newGUIServer(setPath string) *guiServer {
	b := make([]byte, 16)
	rand.Read(b)
	g := &guiServer{token: hex.EncodeToString(b), setPath: setPath, runFn: run, schedFn: currentSchedule}
	g.lastPing.Store(time.Now().Unix())
	return g
}

var guiActions = map[string]bool{"backup": true, "check": true, "fix": true, "restore": true, "undo-restore": true,
	"selftest": true, "schedule": true, "unschedule": true}

func (g *guiServer) start(action string, o options) bool {
	g.job.mu.Lock()
	if g.job.running {
		g.job.mu.Unlock()
		return false
	}
	g.job.running, g.job.done, g.job.action, g.job.err, g.job.lines = true, false, action, "", nil
	g.job.mu.Unlock()
	go func() {
		err := g.runFn(action, o)
		time.Sleep(150 * time.Millisecond) // let the last output lines arrive
		g.job.mu.Lock()
		if err != nil {
			g.job.err = err.Error()
		}
		g.job.running, g.job.done = false, true
		g.job.mu.Unlock()
	}()
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (g *guiServer) handler() http.Handler {
	mux := http.NewServeMux()
	// Every request must carry the random token: other programs and web pages
	// on this computer cannot drive the tool.
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			t := r.Header.Get("X-Token")
			if t == "" {
				t = r.URL.Query().Get("t")
			}
			// the Host check stops DNS-rebinding pages; the token stops everything else
			if subtle.ConstantTimeCompare([]byte(t), []byte(g.token)) != 1 || (g.host != "" && r.Host != g.host) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")
			h(w, r)
		}
	}
	post := func(h http.HandlerFunc) http.HandlerFunc {
		return auth(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "POST only", http.StatusMethodNotAllowed)
				return
			}
			h(w, r)
		})
	}

	mux.HandleFunc("/", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(uiHTML)
	}))

	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	mux.HandleFunc("/api/status", auth(func(w http.ResponseWriter, r *http.Request) {
		s := loadSettings(g.setPath)
		root := filepath.VolumeName(s.Dest) // the backup drive or share itself
		gone := root != "" && !existsFn(root+`\`)
		var hist []byte
		versions := []string{}
		hasBackup, incomplete, unfinished := false, false, false
		if !gone { // every look at a share that is offline takes Windows many seconds
			hist, _ = os.ReadFile(filepath.Join(s.Dest, "backup-history.log"))
			for _, v := range listVersions(s.Dest) {
				versions = append(versions, filepath.Base(v))
			}
			slices.Reverse(versions) // newest first
			hasBackup = backupHasDatabase(filepath.Join(s.Dest, "Data"))
			incomplete = exists(filepath.Join(s.Dest, incompleteFlag))
			unfinished = unfinishedRestore(s.Dest)
		}
		running, exe := runningPlexFn()
		if exe == "" {
			exe = findPlexFile("", "Plex Media Server.exe")
		}
		g.job.mu.Lock()
		jr, ja := g.job.running, g.job.action
		g.job.mu.Unlock()
		writeJSON(w, 200, map[string]any{
			"version":     appVersion,
			"settings":    s,
			"history":     parseHistory(string(hist), 8),
			"versions":    versions,
			"schedule":    g.schedFn(s.options()),
			"plexRunning": running,
			"plexVersion": plexVersionFn(exe),
			"plexFound":   exe != "",
			"hasBackup":   hasBackup,
			"incomplete":  incomplete,
			"unfinished":  unfinished,
			"driveGone":   gone,
			"goodDaysAgo": goodDaysAgo(string(hist)),
			"jobRunning":  jr,
			"jobAction":   ja,
		})
	}))

	mux.HandleFunc("/api/settings", post(func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&s); err != nil {
			writeJSON(w, 400, map[string]string{"error": "invalid settings"})
			return
		}
		if err := saveSettings(g.setPath, s); err != nil {
			writeJSON(w, 500, map[string]string{"error": "could not save settings: " + err.Error()})
			return
		}
		writeJSON(w, 200, normalize(s))
	}))

	mux.HandleFunc("/api/browse", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, browse(r.URL.Query().Get("path")))
	}))

	mux.HandleFunc("/api/run", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Action  string `json:"action"`
			Version string `json:"version"`
			Force   bool   `json:"force"`
			Confirm bool   `json:"confirm"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || !guiActions[req.Action] {
			writeJSON(w, 400, map[string]string{"error": "unknown action"})
			return
		}
		o := loadSettings(g.setPath).options()
		if req.Action == "restore" {
			// the window asked for confirmation; drive or version problems still
			// stop the restore unless the user ticked "restore anyway"
			o.yes, o.strict = true, !req.Force
			if req.Version != "" {
				o.version = filepath.Base(req.Version)
			}
		}
		if req.Action == "undo-restore" {
			o.yes = true // the window asked
		}
		if req.Action == "fix" {
			if !req.Confirm { // drive letters change only after the window asked
				writeJSON(w, 400, map[string]string{"error": "changing drive letters needs confirmation"})
				return
			}
			o.yes = true
		}
		if !g.start(req.Action, o) {
			writeJSON(w, 409, map[string]string{"error": "another task is still running"})
			return
		}
		writeJSON(w, 200, map[string]bool{"started": true})
	}))

	mux.HandleFunc("/api/job", auth(func(w http.ResponseWriter, r *http.Request) {
		from, _ := strconv.Atoi(r.URL.Query().Get("from"))
		g.job.mu.Lock()
		defer g.job.mu.Unlock()
		if from < 0 || from > len(g.job.lines) {
			from = 0
		}
		writeJSON(w, 200, map[string]any{
			"running": g.job.running, "done": g.job.done, "action": g.job.action,
			"error": g.job.err, "lines": append([]string{}, g.job.lines[from:]...), "next": len(g.job.lines),
		})
	}))

	mux.HandleFunc("/api/ping", post(func(w http.ResponseWriter, r *http.Request) {
		g.lastPing.Store(time.Now().Unix())
		g.quitAt.Store(0)
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("/api/quit", post(func(w http.ResponseWriter, r *http.Request) {
		// the window is closing (or reloading: a ping within 3 s cancels this)
		g.quitAt.Store(time.Now().Unix() + 3)
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	return mux
}

// shouldExit: the window said goodbye, or has been silent for 90 s (hidden
// windows are throttled to one timer a minute), and no task is running.
func (g *guiServer) shouldExit(now int64) bool {
	g.job.mu.Lock()
	running := g.job.running
	g.job.mu.Unlock()
	if running {
		return false
	}
	if q := g.quitAt.Load(); q != 0 && now >= q {
		return true
	}
	return now-g.lastPing.Load() > 90
}

func runGUI() {
	guiMode = true
	g := newGUIServer(settingsPath())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		alertFn("Plex Backup", "Could not start: "+err.Error())
		return
	}
	g.host = ln.Addr().String()
	url := fmt.Sprintf("http://%s/?t=%s", g.host, g.token)
	if self, err := os.Executable(); err == nil {
		probe := filepath.Join(filepath.Dir(self), ".plexbackup-write-test")
		if err := os.WriteFile(probe, nil, 0644); err != nil {
			alertFn("Plex Backup", "Plex Backup keeps its settings next to PlexBackup.exe, but it cannot write to "+filepath.Dir(self)+". Move PlexBackup.exe to a folder you can write to.")
			return
		}
		os.Remove(probe)
	}

	// everything the engine prints goes to the window's log panel
	orig := os.Stdout
	if r, w, err := os.Pipe(); err == nil {
		os.Stdout, os.Stderr, robocopyOut = w, w, w
		go func() {
			sc := bufio.NewScanner(r)
			sc.Buffer(make([]byte, 64*1024), 1<<20)
			for sc.Scan() {
				g.job.add(strings.TrimRight(sc.Text(), "\r"))
			}
			io.Copy(io.Discard, r) // an over-long line must never block the writers
		}()
	}
	if os.Getenv("PLEXBACKUP_NO_WINDOW") != "" {
		fmt.Fprintln(orig, url) // for testing: print the address instead of opening a window
	} else {
		detachConsole()
		if err := openWindow(url); err != nil {
			alertFn("Plex Backup", "Could not open the window: "+err.Error())
			return
		}
	}
	go func() {
		for range time.Tick(time.Second) {
			if g.shouldExit(time.Now().Unix()) {
				os.Exit(0)
			}
		}
	}()
	http.Serve(ln, g.handler())
}
