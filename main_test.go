package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSameDirSymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if !sameDir(real, link) {
		t.Errorf("sameDir(%q, %q) = false, want true", real, link)
	}
	if err := os.Mkdir(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !sameDir(filepath.Join(real, "sub"), filepath.Join(link, "sub")) {
		t.Error("sameDir did not match through a symlink")
	}
}

func TestSameDirMissingPaths(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "missing", "dir")
	b := filepath.Join(base, "missing", ".", "dir") + string(filepath.Separator)
	if !sameDir(a, b) {
		t.Errorf("sameDir(%q, %q) = false, want true", a, b)
	}
	if sameDir(a, filepath.Join(base, "other")) {
		t.Error("sameDir matched different missing paths")
	}
}

func TestOnlyDirSymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	all := []sess{
		{Tool: "pi", ID: "a", Dir: real},
		{Tool: "pi", ID: "b", Dir: t.TempDir()},
	}
	got := onlyDir(all, link)
	if len(got) != 1 || got[0].ID != "a" {
		t.Errorf("onlyDir() = %+v, want only session a", got)
	}
}

func TestStripControl(t *testing.T) {
	if got, want := stripControl("a\x1b[31mb\nc\r\t"), "a[31mbc"; got != want {
		t.Errorf("stripControl() = %q, want %q", got, want)
	}
}

func TestLabelStripsControl(t *testing.T) {
	if got, want := label(sess{Name: "hello\x1b[31m world\nnext"}), "hello[31m world next"; got != want {
		t.Errorf("label() = %q, want %q", got, want)
	}
	if got, want := label(sess{ID: "ab\x1bcd\nef"}), "abcdef"; got != want {
		t.Errorf("label() fallback = %q, want %q", got, want)
	}
}

func TestDisplayedDirStripsControl(t *testing.T) {
	home := "/Users/al"
	if got, want := stripControl(shortenDir("/Users/al/\x1bproj\n", home)), "~/proj"; got != want {
		t.Errorf("displayed dir = %q, want %q", got, want)
	}
}

func writeOpencodeDB(t *testing.T, path, id, dir, title string, updated time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`create table session_v2 (id text, directory text, title text, time_updated integer, parent_id text, time_archived integer)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into session_v2 values (?, ?, ?, ?, null, null)`, id, dir, title, updated.UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

func TestOpencodeDedupsAcrossDBs(t *testing.T) {
	home := t.TempDir()
	share := t.TempDir()
	t.Setenv("XDG_DATA_HOME", share)
	t.Setenv("OPENCODE_DB", "")
	when := time.Now()
	writeOpencodeDB(t, filepath.Join(share, "opencode", "opencode.db"), "ses_dup", "/work/app", "first", when)
	writeOpencodeDB(t, filepath.Join(home, ".local/share/opencode", "opencode.db"), "ses_dup", "/work/app", "second", when)

	got := opencode(home, when.Add(-time.Hour), "")
	if len(got) != 1 {
		t.Fatalf("opencode() = %d sessions, want 1", len(got))
	}
	if got[0].Name != "first" {
		t.Errorf("opencode()[0].Name = %q, want first", got[0].Name)
	}
}

func TestOpencodeCutoffInclusive(t *testing.T) {
	home := t.TempDir()
	share := t.TempDir()
	t.Setenv("XDG_DATA_HOME", share)
	t.Setenv("OPENCODE_DB", "")
	when := time.UnixMilli(1700000000000)
	writeOpencodeDB(t, filepath.Join(share, "opencode", "opencode.db"), "ses_cut", "/work/app", "cut", when)

	got := opencode(home, when, "")
	if len(got) != 1 || got[0].ID != "ses_cut" {
		t.Errorf("opencode() at exact cutoff = %+v, want ses_cut", got)
	}
}

func TestApplyHereState(t *testing.T) {
	windowStart := time.Unix(1000, 0)
	all := []sess{
		{ID: "open-old", State: "open", When: windowStart.Add(-time.Hour)},
		{ID: "crashed-old", State: "crashed", When: windowStart.Add(-time.Hour)},
		{ID: "recent-old", State: "recent", When: windowStart.Add(-time.Hour)},
		{ID: "recent-edge", State: "recent", When: windowStart},
		{ID: "recent-new", State: "recent", When: windowStart.Add(time.Hour)},
	}
	got := applyHereState(all, windowStart)
	want := map[string]string{
		"open-old":    "open",
		"crashed-old": "crashed",
		"recent-old":  "old",
		"recent-edge": "recent",
		"recent-new":  "recent",
	}
	for _, s := range got {
		if s.State != want[s.ID] {
			t.Errorf("%s state = %q, want %q", s.ID, s.State, want[s.ID])
		}
	}
}

func TestSortSessionsDeterministic(t *testing.T) {
	when := time.Unix(1000, 0)
	older := when.Add(-time.Hour)
	all := []sess{
		{Tool: "pi", ID: "b", Dir: "/d", When: when},
		{Tool: "pi", ID: "a", Dir: "/d", When: when},
		{Tool: "claude", ID: "z", Dir: "/b", When: when},
		{Tool: "claude", ID: "z", Dir: "/a", When: when},
		{Tool: "opencode", ID: "x", Dir: "/d", When: older},
		{Tool: "claude", ID: "x", Dir: "/a", When: when},
	}
	sortSessions(all)
	want := []string{
		"claude/x/a",
		"claude/z/a",
		"claude/z/b",
		"pi/a/d",
		"pi/b/d",
		"opencode/x/d",
	}
	for i, w := range want {
		s := all[i]
		if got := s.Tool + "/" + s.ID + s.Dir; got != w {
			t.Errorf("all[%d] = %s, want %s", i, got, w)
		}
	}
}

func TestCheckNArg(t *testing.T) {
	if err := checkNArg(0); err != nil {
		t.Errorf("checkNArg(0) = %v, want nil", err)
	}
	if err := checkNArg(1); err != nil {
		t.Errorf("checkNArg(1) = %v, want nil", err)
	}
	if err := checkNArg(2); err == nil {
		t.Error("checkNArg(2) = nil, want an error")
	}
}
