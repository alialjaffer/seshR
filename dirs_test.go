package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolvePath(t *testing.T) {
	home := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"~", home},
		{"~/sessions", filepath.Join(home, "sessions")},
		{"/abs/dir", "/abs/dir"},
		{"rel/dir", filepath.Join(cwd, "rel/dir")},
	} {
		if got := resolvePath(home, c.in); got != c.want {
			t.Errorf("resolvePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestClaudeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, want := claudeDir(home), filepath.Join(home, ".claude"); got != want {
		t.Errorf("claudeDir() = %q, want %q", got, want)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "~/claude-alt")
	if got, want := claudeDir(home), filepath.Join(home, "claude-alt"); got != want {
		t.Errorf("claudeDir() with override = %q, want %q", got, want)
	}
}

func TestOpencodeDBs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("OPENCODE_DB", "")

	// Without a database file there is nothing to read.
	if got := opencodeDBs(home); len(got) != 0 {
		t.Errorf("opencodeDBs() = %q, want none", got)
	}

	xdg := filepath.Join(t.TempDir(), "share")
	t.Setenv("XDG_DATA_HOME", xdg)
	db := filepath.Join(xdg, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	writePiSession(t, filepath.Dir(db), "opencode.db", "")
	if got := opencodeDBs(home); len(got) != 1 || got[0] != db {
		t.Errorf("opencodeDBs() = %q, want [%q]", got, db)
	}

	// A relative OPENCODE_DB names a file inside the data directory.
	t.Setenv("OPENCODE_DB", "other.db")
	want := filepath.Join(xdg, "opencode", "other.db")
	if got := opencodeDBs(home); len(got) != 1 || got[0] != want {
		t.Errorf("opencodeDBs() with OPENCODE_DB = %q, want [%q]", got, want)
	}

	t.Setenv("OPENCODE_DB", "/tmp/custom.db")
	if got := opencodeDBs(home); len(got) != 1 || got[0] != "/tmp/custom.db" {
		t.Errorf("opencodeDBs() with absolute OPENCODE_DB = %q, want [/tmp/custom.db]", got)
	}
}

func TestPiRoot(t *testing.T) {
	home := t.TempDir()
	agent := filepath.Join(home, ".pi/agent")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	if got, want := piRoot(home), filepath.Join(agent, "sessions"); got != want {
		t.Errorf("piRoot() = %q, want %q", got, want)
	}

	// settings.json moves the sessions, and the env vars outrank it.
	if err := os.MkdirAll(agent, 0o755); err != nil {
		t.Fatal(err)
	}
	settings := `{"sessionDir": "/var/pi-sessions"}`
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := piRoot(home), "/var/pi-sessions"; got != want {
		t.Errorf("piRoot() with sessionDir = %q, want %q", got, want)
	}

	t.Setenv("PI_CODING_AGENT_DIR", "~/pi-agent")
	if got, want := piRoot(home), filepath.Join(home, "pi-agent/sessions"); got != want {
		t.Errorf("piRoot() with agent dir = %q, want %q", got, want)
	}

	// sessionDir is read from the agent directory in use.
	alt := filepath.Join(home, "pi-agent")
	if err := os.MkdirAll(alt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alt, "settings.json"), []byte(`{"sessionDir": "~/alt-sessions"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := piRoot(home), filepath.Join(home, "alt-sessions"); got != want {
		t.Errorf("piRoot() with agent sessionDir = %q, want %q", got, want)
	}

	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "~/pi-sessions")
	if got, want := piRoot(home), filepath.Join(home, "pi-sessions"); got != want {
		t.Errorf("piRoot() with session dir = %q, want %q", got, want)
	}
}

func TestClaudeUsesConfigDir(t *testing.T) {
	home := t.TempDir()
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)

	sessions := filepath.Join(cfg, "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"PID":999999,"sessionId":"sess-abc","cwd":"/work/app","name":"registry title"}`
	writePiSession(t, sessions, "sess-abc.json", body)

	got := claude(home, time.Now().Add(-time.Hour), "")
	if len(got) != 1 {
		t.Fatalf("claude() = %d sessions, want 1", len(got))
	}
	if s := got[0]; s.Tool != "claude" || s.ID != "sess-abc" || s.Dir != "/work/app" || s.Name != "registry title" {
		t.Errorf("claude()[0] = %+v, want id sess-abc in /work/app titled registry title", s)
	}
}

func TestClaudeFiltersByDir(t *testing.T) {
	home := t.TempDir()
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)

	sessions := filepath.Join(cfg, "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	writePiSession(t, sessions, "sess-here.json", `{"PID":999999,"sessionId":"sess-here","cwd":"/work/app","name":"here"}`)
	writePiSession(t, sessions, "sess-elsewhere.json", `{"PID":999999,"sessionId":"sess-elsewhere","cwd":"/work/other","name":"elsewhere"}`)

	got := claude(home, time.Now().Add(-time.Hour), "/work/app")
	if len(got) != 1 || got[0].ID != "sess-here" {
		t.Errorf("claude() with dir = %+v, want only sess-here", got)
	}
	if got := claude(home, time.Now().Add(-time.Hour), ""); len(got) != 2 {
		t.Errorf("claude() without dir = %d sessions, want 2", len(got))
	}
}

func TestOnlyDir(t *testing.T) {
	all := []sess{
		{Tool: "claude", ID: "a", Dir: "/work/other"},
		{Tool: "pi", ID: "b", Dir: "/work/app"},
		{Tool: "opencode", ID: "c", Dir: "/work/app/"},
		{Tool: "claude", ID: "d", Dir: "/work/app2"},
	}
	got := onlyDir(all, "/work/app")
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" {
		t.Errorf("onlyDir() = %+v, want b and c in order", got)
	}
	if got := onlyDir(all, ""); len(got) != len(all) {
		t.Errorf("onlyDir() with empty dir = %d sessions, want %d", len(got), len(all))
	}
}

func TestShortenDir(t *testing.T) {
	for _, c := range []struct{ dir, home, want string }{
		{"/Users/al", "/Users/al", "~"},
		{"/Users/al/proj", "/Users/al", "~/proj"},
		{"/Users/alice", "/Users/al", "/Users/alice"},
		{"/tmp/Users/al/proj", "/Users/al", "/tmp/Users/al/proj"},
		{"/work/app", "", "/work/app"},
		{"/work/app", "/Users/al", "/work/app"},
	} {
		if got := shortenDir(c.dir, c.home); got != c.want {
			t.Errorf("shortenDir(%q, %q) = %q, want %q", c.dir, c.home, got, c.want)
		}
	}
}

func TestLabelShortID(t *testing.T) {
	for _, c := range []struct{ id, want string }{
		{"abc", "abc"},
		{"", ""},
		{"0123456789abcdef", "01234567"},
		{"ééééééééé", "éééééééé"},
	} {
		if got := label(sess{ID: c.id}); got != c.want {
			t.Errorf("label(ID=%q) = %q, want %q", c.id, got, c.want)
		}
	}
}

func TestPiUsesSessionDir(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "pi-sessions")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", root)

	folder := filepath.Join(root, "--work-app--")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	writePiSession(t, folder, "2026-01-02T03-04-05-000Z_01a26b9c.jsonl", piHeader)

	got := pi(home, time.Now().Add(-time.Hour), "")
	if len(got) != 1 {
		t.Fatalf("pi() = %d sessions, want 1", len(got))
	}
	if s := got[0]; s.ID != "01a26b9c-2fc5" || s.Dir != "/work/app" {
		t.Errorf("pi()[0] = %+v, want id 01a26b9c-2fc5 in /work/app", s)
	}
}

func TestOpencodeReadsXDGData(t *testing.T) {
	home := t.TempDir()
	share := t.TempDir()
	t.Setenv("XDG_DATA_HOME", share)
	t.Setenv("OPENCODE_DB", "")

	dir := filepath.Join(share, "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`create table session_v2 (id text, directory text, title text, time_updated integer, parent_id text, time_archived integer)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into session_v2 values ('ses_1', '/work/app', 'Refactor', ?, null, null)`, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}

	got := opencode(home, time.Now().Add(-time.Hour), "")
	if len(got) != 1 {
		t.Fatalf("opencode() = %d sessions, want 1", len(got))
	}
	if s := got[0]; s.Tool != "opencode" || s.ID != "ses_1" || s.Dir != "/work/app" || s.Name != "Refactor" {
		t.Errorf("opencode()[0] = %+v, want id ses_1 in /work/app titled Refactor", s)
	}
}
