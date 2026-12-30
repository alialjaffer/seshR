//go:build !darwin

package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// alive reports whether pid is running and started within a minute of started.
// On Linux it compares the /proc start time to reject reused PIDs; if /proc is
// unavailable or unparseable (non-Linux, hidepid) it falls back to kill(0).
func alive(pid int, started time.Time) bool {
	if pid <= 0 {
		return false
	}
	if btime, ok := readBootTime(); ok {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			if os.IsNotExist(err) {
				return false
			}
		} else if ticks, ok := parseProcStartTicks(string(b)); ok {
			d := procStartTime(btime, ticks).Sub(started)
			return d > -time.Minute && d < time.Minute
		}
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// procStartTime converts boot time (Unix seconds) plus clock ticks since boot
// (USER_HZ = 100) to a wall-clock time without overflowing a Duration.
func procStartTime(btime, ticks int64) time.Time {
	const hz = 100
	return time.Unix(btime+ticks/hz, (ticks%hz)*(int64(time.Second)/hz))
}

func readBootTime() (int64, bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, false
	}
	return parseBootTime(string(b))
}

// parseProcStartTicks extracts field 22 (starttime, clock ticks since boot) from
// a /proc/<pid>/stat line. The comm field (field 2) may contain spaces and
// parentheses, so fields after the last ')' are indexed with field 3 (state) at 0.
func parseProcStartTicks(line string) (int64, bool) {
	i := strings.LastIndexByte(line, ')')
	if i < 0 {
		return 0, false
	}
	fields := strings.Fields(line[i+1:])
	const starttimeIndex = 19
	if len(fields) <= starttimeIndex {
		return 0, false
	}
	ticks, err := strconv.ParseInt(fields[starttimeIndex], 10, 64)
	if err != nil {
		return 0, false
	}
	return ticks, true
}

// parseBootTime extracts the "btime <unix seconds>" line from /proc/stat.
func parseBootTime(procStat string) (int64, bool) {
	for _, line := range strings.Split(procStat, "\n") {
		if !strings.HasPrefix(line, "btime ") {
			continue
		}
		btime, err := strconv.ParseInt(strings.TrimSpace(line[len("btime "):]), 10, 64)
		if err != nil {
			return 0, false
		}
		return btime, true
	}
	return 0, false
}
