package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

var debugEnabled bool

func logDebug(format string, args ...any) {
	if debugEnabled {
		fmt.Fprintf(os.Stderr, "seshr: "+format+"\n", args...)
	}
}

type sess struct {
	Tool, ID, Dir, Name, State string
	When                       time.Time
}

func (s sess) cmd() []string {
	switch s.Tool {
	case "claude":
		return []string{"claude", "--resume", s.ID}
	case "commandcode":
		return []string{"commandcode", "-r", s.ID}
	case "pi":
		return []string{"pi", "--session", s.ID}
	}
	return []string{"opencode", "-s", s.ID}
}

// resolvePath expands a leading "~" against home and resolves a relative path
// from the current directory, as the tools do with their own settings.
func resolvePath(home, p string) string {
	switch {
	case p == "":
		return ""
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case filepath.IsAbs(p):
		return p
	}
	cwd, _ := os.Getwd()
	return filepath.Join(cwd, p)
}

// pathFromEnv returns the named environment variable as a path, or "" if unset.
func pathFromEnv(home, name string) string {
	return resolvePath(home, os.Getenv(name))
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// claudeDir returns Claude Code's data directory: CLAUDE_CONFIG_DIR if set,
// else ~/.claude.
func claudeDir(home string) string {
	if d := pathFromEnv(home, "CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home, ".claude")
}

func claude(home string, since time.Time, dir string) []sess {
	var out []sess
	seen := map[string]bool{}
	root := claudeDir(home)
	files, err := filepath.Glob(filepath.Join(root, "sessions/*.json"))
	if err != nil {
		logDebug("claude registry glob %s: %v", root, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			logDebug("claude registry read %s: %v", f, err)
			continue
		}
		var r struct {
			PID       int
			SessionID string `json:"sessionId"`
			Cwd, Name string
			StartedAt int64 `json:"startedAt"`
			UpdatedAt int64 `json:"updatedAt"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			logDebug("claude registry unmarshal %s: %v", f, err)
			continue
		}
		if r.SessionID == "" {
			continue
		}
		if dir != "" && !sameDir(r.Cwd, dir) {
			continue
		}
		st := "crashed"
		if alive(r.PID, time.UnixMilli(r.StartedAt)) {
			st = "open"
		}
		t := r.UpdatedAt
		if t == 0 {
			t = r.StartedAt
		}
		seen[r.SessionID] = true
		out = append(out, sess{"claude", r.SessionID, r.Cwd, titleOf(root, r.SessionID, r.Name), st, time.UnixMilli(t)})
	}
	// Fallback in case Claude Code prunes stale registry files: recent transcripts.
	proj := "*"
	if dir != "" {
		proj = projDir(dir)
	}
	jl, err := filepath.Glob(filepath.Join(root, "projects", proj, "*.jsonl"))
	if err != nil {
		logDebug("claude transcript glob %s: %v", root, err)
	}
	for _, f := range jl {
		id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if seen[id] {
			continue
		}
		fi, err := os.Stat(f)
		if err != nil {
			logDebug("claude transcript stat %s: %v", f, err)
			continue
		}
		if fi.ModTime().Before(since) {
			continue
		}
		if cwd := transcriptCwd(f); cwd != "" {
			out = append(out, sess{"claude", id, cwd, titleIn(f, ""), "recent", fi.ModTime()})
		}
	}
	return out
}

// titleOf returns the AI title, else the last prompt, else fallback. Both are
// rewritten as the session grows, so the file tail is enough.
func titleOf(root, id, fallback string) string {
	files, err := filepath.Glob(filepath.Join(root, "projects/*", id+".jsonl"))
	if err != nil {
		logDebug("title glob %s: %v", id, err)
	}
	if len(files) == 0 {
		return fallback
	}
	return titleIn(files[0], fallback)
}

// projDir maps a directory to its Claude project folder name. Only "/" is
// confirmed; other punctuation is assumed to become "-" too.
func projDir(dir string) string {
	return strings.Map(func(r rune) rune {
		if r < 128 && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return r
		}
		return '-'
	}, dir)
}

func titleIn(path, fallback string) string {
	fh, err := os.Open(path)
	if err != nil {
		logDebug("title open %s: %v", path, err)
		return fallback
	}
	defer fh.Close()
	const tail = 256 << 10
	buf := make([]byte, tail)
	n, err := fh.ReadAt(buf, max(0, fileSize(fh)-tail))
	if err != nil && err != io.EOF {
		logDebug("title read %s: %v", path, err)
	}
	var title, prompt string
	for _, l := range strings.Split(string(buf[:n]), "\n") {
		var e struct{ AiTitle, LastPrompt string }
		if strings.HasPrefix(l, `{"type":"ai-title"`) || strings.HasPrefix(l, `{"type":"last-prompt"`) {
			if err := json.Unmarshal([]byte(l), &e); err != nil {
				logDebug("title unmarshal %s: %v", path, err)
				continue
			}
			if e.AiTitle != "" {
				title = e.AiTitle
			}
			if e.LastPrompt != "" {
				prompt = e.LastPrompt
			}
		}
	}
	switch {
	case title != "":
		return title
	case prompt != "":
		return prompt
	}
	return fallback
}

func fileSize(f *os.File) int64 {
	fi, err := f.Stat()
	if err != nil {
		return 0
	}
	return fi.Size()
}

func transcriptCwd(f string) string {
	fh, err := os.Open(f)
	if err != nil {
		logDebug("transcript open %s: %v", f, err)
		return ""
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for i := 0; i < 50 && sc.Scan(); i++ {
		var l struct{ Cwd string }
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Cwd != "" {
			return l.Cwd
		}
	}
	if err := sc.Err(); err != nil {
		logDebug("transcript scan %s: %v", f, err)
	}
	return ""
}

// opencodeData returns OpenCode's data directory: $XDG_DATA_HOME/opencode,
// else the platform default.
func opencodeData(home string) string {
	if d := pathFromEnv(home, "XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "opencode")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library/Application Support/opencode")
	}
	return filepath.Join(home, ".local/share/opencode")
}

// opencodeDataDirs lists the data directories to search, the current layout
// first and older ones after it.
func opencodeDataDirs(home string) []string {
	var out []string
	for _, d := range []string{
		opencodeData(home),
		filepath.Join(home, ".local/share/opencode"),
		filepath.Join(home, ".opencode"),
	} {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// opencodeDBs lists the databases to read: OPENCODE_DB when set, else
// opencode.db in every data directory that has one.
func opencodeDBs(home string) []string {
	if db := os.Getenv("OPENCODE_DB"); db != "" && db != ":memory:" {
		switch {
		case filepath.IsAbs(db), db == "~", strings.HasPrefix(db, "~/"):
			return []string{resolvePath(home, db)}
		}
		// A relative value names a file inside the data directory.
		return []string{filepath.Join(opencodeData(home), db)}
	}
	var out []string
	for _, d := range opencodeDataDirs(home) {
		if p := filepath.Join(d, "opencode.db"); fileExists(p) {
			out = append(out, p)
		}
	}
	return out
}

func opencode(home string, since time.Time, dir string) []sess {
	var out []sess
	for _, p := range opencodeDBs(home) {
		out = append(out, opencodeSessions(p, since, dir)...)
	}
	return dedupSessions(out)
}

func dedupSessions(all []sess) []sess {
	seen := map[string]bool{}
	var out []sess
	for _, s := range all {
		k := s.Tool + "\x00" + s.ID
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	return out
}

func opencodeSessions(p string, since time.Time, dir string) []sess {
	if _, err := os.Stat(p); err != nil {
		logDebug("opencode stat %s: %v", p, err)
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		logDebug("opencode open %s: %v", p, err)
		return nil
	}
	defer db.Close()
	// OpenCode 2.x renamed the table; older installs still use "session".
	tbl := "session"
	var n int
	if err := db.QueryRow("select count(*) from sqlite_master where type='table' and name='session_v2'").Scan(&n); err != nil {
		logDebug("opencode table check %s: %v", p, err)
	} else if n > 0 {
		tbl = "session_v2"
	}
	q, args := "select id, directory, coalesce(title, ''), time_updated from "+tbl+" where parent_id is null and time_archived is null and time_updated >= ?", []any{since.UnixMilli()}
	rows, err := db.Query(q, args...)
	if err != nil {
		logDebug("opencode query %s: %v", p, err)
		return nil
	}
	defer rows.Close()
	var out []sess
	for rows.Next() {
		var id, sdir, title string
		var t int64
		if err := rows.Scan(&id, &sdir, &title, &t); err != nil {
			logDebug("opencode scan %s: %v", p, err)
			continue
		}
		if dir != "" && !sameDir(sdir, dir) {
			continue
		}
		out = append(out, sess{"opencode", id, sdir, title, "recent", time.UnixMilli(t)})
	}
	if err := rows.Err(); err != nil {
		logDebug("opencode rows %s: %v", p, err)
	}
	return out
}

func commandcode(home string, since time.Time, dir string) []sess {
	root := filepath.Join(home, ".commandcode/projects")
	projs, err := os.ReadDir(root)
	if err != nil {
		logDebug("commandcode readdir %s: %v", root, err)
	}
	var out []sess
	for _, p := range projs {
		if !p.IsDir() {
			continue
		}
		pdir := filepath.Join(root, p.Name())
		cwd := resolveSlug(p.Name())
		files, err := filepath.Glob(filepath.Join(pdir, "*.checkpoints.jsonl"))
		if err != nil {
			logDebug("commandcode glob %s: %v", pdir, err)
		}
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f), ".checkpoints.jsonl")
			sdir := cwd
			if t := ccTranscriptCwd(pdir, id); t != "" {
				sdir = t
			}
			if dir != "" && !sameDir(sdir, dir) {
				continue
			}
			when := ccWhen(pdir, id)
			if when.Before(since) {
				continue
			}
			out = append(out, sess{"commandcode", id, sdir, ccTitle(pdir, id), "recent", when})
		}
	}
	return out
}

// ccTranscriptCwd returns the directory recorded in the transcript. Print-mode
// sessions have no transcript, so they rely on the project folder name.
func ccTranscriptCwd(pdir, id string) string {
	path := filepath.Join(pdir, id+".jsonl")
	fh, err := os.Open(path)
	if err != nil {
		logDebug("commandcode transcript open %s: %v", path, err)
		return ""
	}
	defer fh.Close()
	var h struct{ Cwd string }
	if err := json.NewDecoder(fh).Decode(&h); err != nil {
		logDebug("commandcode transcript decode %s: %v", path, err)
		return ""
	}
	return h.Cwd
}

// resolveSlug maps a project folder name back to a directory. Command Code
// replaces "/" with "-", which collides with real dashes, so it walks the
// filesystem and returns the first directory the name can spell. Entries are
// matched case-insensitively because macOS filesystems usually are.
func resolveSlug(slug string) string {
	parts := strings.Split(slug, "-")
	var walk func(i int, prefix string) string
	walk = func(i int, prefix string) string {
		if i == len(parts) {
			return prefix
		}
		seg := parts[i]
		for j := i + 1; j <= len(parts); j++ {
			if j > i+1 {
				seg += "-" + parts[j-1]
			}
			if p := matchDir(prefix, seg); p != "" {
				if r := walk(j, p); r != "" {
					return r
				}
			}
		}
		return ""
	}
	if p := walk(0, string(filepath.Separator)); p != "" {
		return p
	}
	return string(filepath.Separator) + strings.Join(parts, string(filepath.Separator))
}

func matchDir(parent, name string) string {
	ents, err := os.ReadDir(parent)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if e.IsDir() && strings.EqualFold(e.Name(), name) {
			return filepath.Join(parent, e.Name())
		}
	}
	return ""
}

func ccWhen(pdir, id string) time.Time {
	var t time.Time
	for _, ext := range []string{".jsonl", ".checkpoints.jsonl", ".meta.json"} {
		p := filepath.Join(pdir, id+ext)
		fi, err := os.Stat(p)
		if err != nil {
			logDebug("commandcode stat %s: %v", p, err)
			continue
		}
		if fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	}
	return t
}

func ccTitle(pdir, id string) string {
	meta := filepath.Join(pdir, id+".meta.json")
	b, err := os.ReadFile(meta)
	if err != nil {
		logDebug("commandcode meta read %s: %v", meta, err)
	} else {
		var m struct{ Title string }
		if err := json.Unmarshal(b, &m); err != nil {
			logDebug("commandcode meta unmarshal %s: %v", meta, err)
		} else if m.Title != "" {
			return m.Title
		}
	}
	cp := filepath.Join(pdir, id+".checkpoints.jsonl")
	fh, err := os.Open(cp)
	if err != nil {
		logDebug("commandcode checkpoints open %s: %v", cp, err)
		return ""
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var e struct{ Prompt string }
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Prompt != "" {
			return e.Prompt
		}
	}
	if err := sc.Err(); err != nil {
		logDebug("commandcode checkpoints scan %s: %v", cp, err)
	}
	return ""
}

const piChunk = 256 << 10

type piEntry struct {
	Type    string
	ID      string
	Cwd     string
	Name    string
	Message struct {
		Role    string
		Content json.RawMessage
	}
}

// piRoot returns Pi's session root: PI_CODING_AGENT_SESSION_DIR, else the
// sessionDir setting, else sessions inside the agent directory, which
// PI_CODING_AGENT_DIR can move.
func piRoot(home string) string {
	agent := filepath.Join(home, ".pi/agent")
	if d := pathFromEnv(home, "PI_CODING_AGENT_DIR"); d != "" {
		agent = d
	}
	if d := pathFromEnv(home, "PI_CODING_AGENT_SESSION_DIR"); d != "" {
		return d
	}
	if d := resolvePath(home, piSessionDir(agent)); d != "" {
		return d
	}
	return filepath.Join(agent, "sessions")
}

// piSessionDir returns the sessionDir setting from Pi's global settings. Pi
// also reads it per project, which seshr cannot know before it scans.
func piSessionDir(agent string) string {
	b, err := os.ReadFile(filepath.Join(agent, "settings.json"))
	if err != nil {
		return ""
	}
	var s struct {
		SessionDir string `json:"sessionDir"`
	}
	if json.Unmarshal(b, &s) != nil {
		return ""
	}
	return s.SessionDir
}

// pi reads Pi sessions. The folder name encodes the working directory
// lossily, so the header line supplies both the ID and the directory.
func pi(home string, since time.Time, dir string) []sess {
	files, err := filepath.Glob(filepath.Join(piRoot(home), "*/*.jsonl"))
	if err != nil {
		logDebug("pi glob %s: %v", piRoot(home), err)
	}
	var out []sess
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil {
			logDebug("pi stat %s: %v", f, err)
			continue
		}
		if fi.ModTime().Before(since) {
			continue
		}
		id, cwd, name, ok := piInfo(f)
		if !ok {
			logDebug("pi skipped unreadable session %s", f)
			continue
		}
		if dir != "" && !sameDir(cwd, dir) {
			continue
		}
		out = append(out, sess{"pi", id, cwd, name, "recent", fi.ModTime()})
	}
	return out
}

// piInfo reads a session's header, its latest name, and its first user prompt.
// A name is rewritten as the session grows, so the tail carries it; the header
// and the first prompt sit at the start.
func piInfo(path string) (id, cwd, name string, ok bool) {
	fh, err := os.Open(path)
	if err != nil {
		logDebug("pi open %s: %v", path, err)
		return "", "", "", false
	}
	defer fh.Close()
	size := fileSize(fh)
	offs := []int64{0}
	if size > piChunk {
		offs = append(offs, size-piChunk)
	}
	var first string
	for _, off := range offs {
		buf := make([]byte, min(piChunk, size-off))
		n, _ := fh.ReadAt(buf, off)
		for _, line := range strings.Split(string(buf[:n]), "\n") {
			var e piEntry
			if json.Unmarshal([]byte(line), &e) != nil {
				continue
			}
			switch e.Type {
			case "session":
				id, cwd = e.ID, e.Cwd
			case "session_info":
				name = strings.TrimSpace(e.Name)
			case "message":
				if first == "" && e.Message.Role == "user" {
					first = piText(e.Message.Content)
				}
			}
		}
	}
	if id == "" || cwd == "" {
		return "", "", "", false
	}
	if name == "" {
		name = first
	}
	return id, cwd, name, true
}

// piText joins the text of a user message, whose content is a string or a list
// of typed blocks that also carries images.
func piText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct{ Type, Text string }
	json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, " ")
}

func main() {
	win := flag.Duration("since", 24*time.Hour, "include recent (non-registry) sessions newer than this")
	here := flag.Bool("here", false, "all sessions (any age) started in the current directory")
	ver := flag.Bool("version", false, "print the version and exit")
	debug := flag.Bool("debug", false, "log skipped sessions and read errors to stderr")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: seshr [-since 24h] [--here]   list sessions\n       seshr [--here] N     resume session N in its directory\n       seshr upgrade [-y]   upgrade to the latest release")
	}
	if len(os.Args) > 1 && os.Args[1] == "upgrade" {
		if err := upgrade(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	flag.Parse()
	debugEnabled = *debug
	if *ver {
		fmt.Println("seshr version", version)
		return
	}
	if err := checkNArg(flag.NArg()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	home, _ := os.UserHomeDir()
	windowStart := time.Now().Add(-*win)
	since := windowStart
	cwd, _ := os.Getwd()
	var dir string
	if *here {
		since, dir = time.Time{}, cwd
	}
	all := append(claude(home, since, dir), opencode(home, since, dir)...)
	all = append(all, commandcode(home, since, dir)...)
	all = append(all, pi(home, since, dir)...)
	all = onlyDir(all, dir)
	if *here {
		all = applyHereState(all, windowStart)
	}
	sortSessions(all)

	if flag.NArg() == 1 {
		n, err := strconv.Atoi(flag.Arg(0))
		if err != nil || n < 1 || n > len(all) {
			fmt.Fprintln(os.Stderr, "no such session number")
			os.Exit(1)
		}
		s := all[n-1]
		if err := os.Chdir(s.Dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		c := s.cmd()
		p, err := exec.LookPath(c[0])
		if err == nil {
			err = syscall.Exec(p, c, os.Environ())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	for i, s := range all {
		fmt.Printf("%2d  %-11s %-7s %-5s %s  %s\n", i+1, s.Tool, s.State, ago(s.When), stripControl(shortenDir(s.Dir, home)), label(s))
	}
}

func checkNArg(n int) error {
	if n > 1 {
		return errors.New("too many arguments")
	}
	return nil
}

// sortSessions orders newest first, breaking ties deterministically.
func sortSessions(all []sess) {
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if !a.When.Equal(b.When) {
			return a.When.After(b.When)
		}
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Dir < b.Dir
	})
}

// applyHereState marks recent sessions older than the configured window as old.
func applyHereState(all []sess, windowStart time.Time) []sess {
	for i := range all {
		if all[i].State == "recent" && all[i].When.Before(windowStart) {
			all[i].State = "old"
		}
	}
	return all
}

// sameDir reports whether two paths name the same directory, following
// symlinks when possible.
func sameDir(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return a == b
}

// stripControl removes control runes from text shown in the terminal.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// onlyDir keeps sessions started in dir, preserving order. An empty dir
// returns all unchanged. Filtering happens before numbering, so the
// printed numbers and the resume indices always agree.
func onlyDir(all []sess, dir string) []sess {
	if dir == "" {
		return all
	}
	var out []sess
	for _, s := range all {
		if sameDir(s.Dir, dir) {
			out = append(out, s)
		}
	}
	return out
}

// shortenDir replaces a leading home prefix with "~". Only a prefix on a
// path boundary counts: "/Users/alice" is not inside home "/Users/al".
func shortenDir(dir, home string) string {
	if home != "" {
		if dir == home {
			return "~"
		}
		if strings.HasPrefix(dir, home+string(filepath.Separator)) {
			return "~" + dir[len(home):]
		}
	}
	return dir
}

func label(s sess) string {
	if s.Name == "" {
		id := stripControl(s.ID)
		if r := []rune(id); len(r) > 8 {
			return string(r[:8])
		}
		return id
	}
	n := stripControl(strings.Join(strings.Fields(s.Name), " "))
	if r := []rune(n); len(r) > 70 {
		return string(r[:69]) + "…"
	}
	return n
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
