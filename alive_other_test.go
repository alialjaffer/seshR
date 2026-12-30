//go:build !darwin

package main

import (
	"os"
	"testing"
	"time"
)

func TestAliveRejectsNonPositivePID(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if alive(pid, time.Now()) {
			t.Errorf("alive(%d) = true, want false", pid)
		}
	}
}

func TestParseProcStartTicks(t *testing.T) {
	tests := []struct {
		name string
		line string
		want int64
		ok   bool
	}{
		{
			name: "normal",
			line: "1234 (bash) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 987654 12345",
			want: 987654,
			ok:   true,
		},
		{
			name: "comm with spaces and parens",
			line: "1234 (weird (name) here) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 987654 12345",
			want: 987654,
			ok:   true,
		},
		{name: "empty", line: "", ok: false},
		{name: "no closing paren", line: "1234 (bash S 1 2 3", ok: false},
		{name: "too few fields", line: "1234 (bash) S 1 2 3", ok: false},
		{name: "non-numeric starttime", line: "1234 (bash) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 abc 12345", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseProcStartTicks(tt.line)
			if ok != tt.ok || got != tt.want {
				t.Errorf("parseProcStartTicks(%q) = (%d, %v), want (%d, %v)", tt.line, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestParseBootTime(t *testing.T) {
	procStat := "cpu  100 0 100 900 0 0 0 0 0 0\n" +
		"intr 12345\n" +
		"btime 1700000000\n" +
		"processes 42\n"
	got, ok := parseBootTime(procStat)
	if !ok || got != 1700000000 {
		t.Errorf("parseBootTime = (%d, %v), want (1700000000, true)", got, ok)
	}

	for _, bad := range []string{
		"",
		"cpu  100 0 100 900\n",
		"btime notanumber\n",
	} {
		if got, ok := parseBootTime(bad); ok {
			t.Errorf("parseBootTime(%q) = (%d, true), want false", bad, got)
		}
	}
}

func TestProcStartTimeLargeTicks(t *testing.T) {
	const btime = int64(1700000000)
	const ticks = int64(1e12)
	got := procStartTime(btime, ticks)
	want := time.Unix(btime+ticks/100, 0)
	if !got.Equal(want) {
		t.Errorf("procStartTime(%d, %d) = %v, want %v", btime, ticks, got, want)
	}
	if got.Unix() != 11700000000 {
		t.Errorf("procStartTime(%d, %d).Unix() = %d, want 11700000000", btime, ticks, got.Unix())
	}
}

func TestAliveSelf(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("/proc unavailable")
	}
	pid := os.Getpid()
	if !alive(pid, time.Now()) {
		t.Errorf("alive(%d, now) = false, want true", pid)
	}
	if alive(pid, time.Now().Add(-time.Hour)) {
		t.Errorf("alive(%d, now-1h) = true, want false", pid)
	}
}
