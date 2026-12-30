package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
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

	_ "modernc.org/sqlite"
)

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
	files, _ := filepath.Glob(filepath.Join(root, "sessions/*.json"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		var r struct {
			PID       int
			SessionID string `json:"sessionId"`
			Cwd, Name string
			StartedAt int64 `json:"startedAt"`
			UpdatedAt int64 `json:"updatedAt"`
		}
		if json.Unmarshal(b, &r) != nil || r.SessionID == "" {
			continue
		}
		if dir != "" && r.Cwd != dir {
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
	jl, _ := filepath.Glob(filepath.Join(root, "projects", proj, "*.jsonl"))
	for _, f := range jl {
		id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		fi, err := os.Stat(f)
		if seen[id] || err != nil || fi.ModTime().Before(since) {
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
	files, _ := filepath.Glob(filepath.Join(root, "projects/*", id+".jsonl"))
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
		return fallback
	}
	defer fh.Close()
	const tail = 256 << 10
	buf := make([]byte, tail)
	n, _ := fh.ReadAt(buf, max(0, fileSize(fh)-tail))
	var title, prompt string
	for _, l := range strings.Split(string(buf[:n]), "\n") {
		var e struct{ AiTitle, LastPrompt string }
		if strings.HasPrefix(l, `{"type":"ai-title"`) || strings.HasPrefix(l, `{"type":"last-prompt"`) {
			if json.Unmarshal([]byte(l), &e) == nil {
				if e.AiTitle != "" {
					title = e.AiTitle
				}
				if e.LastPrompt != "" {
					prompt = e.LastPrompt
				}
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
	return out
}

func opencodeSessions(p string, since time.Time, dir string) []sess {
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil
	}
	defer db.Close()
	// OpenCode 2.x renamed the table; older installs still use "session".
	tbl := "session"
	var n int
	if db.QueryRow("select count(*) from sqlite_master where type='table' and name='session_v2'").Scan(&n) == nil && n > 0 {
		tbl = "session_v2"
	}
	q, args := "select id, directory, coalesce(title, ''), time_updated from "+tbl+" where parent_id is null and time_archived is null and time_updated > ?", []any{since.UnixMilli()}
	if dir != "" {
		q, args = q+" and directory = ?", append(args, dir)
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []sess
	for rows.Next() {
		var id, dir, title string
		var t int64
		if rows.Scan(&id, &dir, &title, &t) == nil {
			out = append(out, sess{"opencode", id, dir, title, "recent", time.UnixMilli(t)})
		}
	}
	return out
}

func commandcode(home string, since time.Time, dir string) []sess {
	root := filepath.Join(home, ".commandcode/projects")
	projs, _ := os.ReadDir(root)
	var out []sess
	for _, p := range projs {
		if !p.IsDir() {
			continue
		}
		pdir := filepath.Join(root, p.Name())
		cwd := resolveSlug(p.Name())
		files, _ := filepath.Glob(filepath.Join(pdir, "*.checkpoints.jsonl"))
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f), ".checkpoints.jsonl")
			sdir := cwd
			if t := ccTranscriptCwd(pdir, id); t != "" {
				sdir = t
			}
			if dir != "" && sdir != dir {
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
	fh, err := os.Open(filepath.Join(pdir, id+".jsonl"))
	if err != nil {
		return ""
	}
	defer fh.Close()
	var h struct{ Cwd string }
	if json.NewDecoder(fh).Decode(&h) == nil {
		return h.Cwd
	}
	return ""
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
		if fi, err := os.Stat(filepath.Join(pdir, id+ext)); err == nil && fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	}
	return t
}

func ccTitle(pdir, id string) string {
	if b, err := os.ReadFile(filepath.Join(pdir, id+".meta.json")); err == nil {
		var m struct{ Title string }
		if json.Unmarshal(b, &m) == nil && m.Title != "" {
			return m.Title
		}
	}
	fh, err := os.Open(filepath.Join(pdir, id+".checkpoints.jsonl"))
	if err != nil {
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
	files, _ := filepath.Glob(filepath.Join(piRoot(home), "*/*.jsonl"))
	var out []sess
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil || fi.ModTime().Before(since) {
			continue
		}
		id, cwd, name, ok := piInfo(f)
		if !ok || (dir != "" && cwd != dir) {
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
	if *ver {
		fmt.Println("seshr version", version)
		return
	}
	home, _ := os.UserHomeDir()
	since := time.Now().Add(-*win)
	cwd, _ := os.Getwd()
	var dir string
	if *here {
		since, dir = time.Time{}, cwd
	}
	all := append(claude(home, since, dir), opencode(home, since, dir)...)
	all = append(all, commandcode(home, since, dir)...)
	all = append(all, pi(home, since, dir)...)
	all = onlyDir(all, dir)
	sort.Slice(all, func(i, j int) bool { return all[i].When.After(all[j].When) })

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
		fmt.Printf("%2d  %-11s %-7s %-5s %s  %s\n", i+1, s.Tool, s.State, ago(s.When), shortenDir(s.Dir, home), label(s))
	}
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
		if filepath.Clean(s.Dir) == dir {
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
		if r := []rune(s.ID); len(r) > 8 {
			return string(r[:8])
		}
		return s.ID
	}
	n := strings.Join(strings.Fields(s.Name), " ")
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
