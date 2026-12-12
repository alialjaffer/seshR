package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writePiSession(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const piHeader = `{"type":"session","version":3,"id":"01a26b9c-2fc5","timestamp":"2026-01-02T03:04:05.000Z","cwd":"/work/app"}
`

func TestPiInfo(t *testing.T) {
	for _, c := range []struct {
		name, body, wantName string
	}{
		{
			name: "session name wins",
			body: piHeader + `{"type":"message","id":"a","parentId":null,"message":{"role":"system","content":""}}
{"type":"message","id":"b","parentId":"a","message":{"role":"user","content":[{"type":"text","text":"Fix the parser"}]}}
{"type":"session_info","id":"c","parentId":"b","name":"  Parser work  "}
`,
			wantName: "Parser work",
		},
		{
			name: "first prompt as fallback",
			body: piHeader + `{"type":"message","id":"a","parentId":null,"message":{"role":"system","content":""}}
{"type":"message","id":"b","parentId":"a","message":{"role":"user","content":"Fix the parser"}}
{"type":"message","id":"c","parentId":"b","message":{"role":"user","content":"and the lexer"}}
`,
			wantName: "Fix the parser",
		},
		{
			name: "image blocks are skipped",
			body: piHeader + `{"type":"message","id":"b","parentId":null,"message":{"role":"user","content":[{"type":"image","data":"..."},{"type":"text","text":"Describe this"},{"type":"text","text":"screenshot"}]}}
`,
			wantName: "Describe this screenshot",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writePiSession(t, t.TempDir(), "2026-01-02T03-04-05-000Z_01a26b9c.jsonl", c.body)
			id, cwd, name, ok := piInfo(path)
			if !ok || id != "01a26b9c-2fc5" || cwd != "/work/app" || name != c.wantName {
				t.Errorf("piInfo() = %q, %q, %q, %v; want id %q, cwd /work/app, name %q, true",
					id, cwd, name, ok, "01a26b9c-2fc5", c.wantName)
			}
		})
	}
}

func TestPiList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	folder := filepath.Join(home, ".pi/agent/sessions/--work-app--")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	writePiSession(t, folder, "2026-01-02T03-04-05-000Z_01a26b9c.jsonl", piHeader)

	since := time.Now().Add(-time.Hour)
	if all := pi(home, since, ""); len(all) != 1 {
		t.Fatalf("pi() = %d sessions, want 1", len(all))
	} else if s := all[0]; s.Tool != "pi" || s.Dir != "/work/app" || s.State != "recent" {
		t.Errorf("pi()[0] = %+v, want tool pi, dir /work/app, state recent", s)
	}
	if all := pi(home, since, "/work/app"); len(all) != 1 {
		t.Errorf("pi() with matching dir = %d sessions, want 1", len(all))
	}
	if all := pi(home, since, "/work/other"); len(all) != 0 {
		t.Errorf("pi() with other dir = %d sessions, want 0", len(all))
	}
	if all := pi(home, time.Now().Add(time.Hour), ""); len(all) != 0 {
		t.Errorf("pi() with future since = %d sessions, want 0", len(all))
	}
}

func TestPiCmd(t *testing.T) {
	got := sess{Tool: "pi", ID: "01a26b9c-2fc5"}.cmd()
	want := []string{"pi", "--session", "01a26b9c-2fc5"}
	if len(got) != len(want) {
		t.Fatalf("cmd() = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("cmd() = %q, want %q", got, want)
		}
	}
}
