package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	repo        = "alialjaffer/seshr"
	brewFormula = "alialjaffer/tap/seshr"
)

var (
	version     = "dev"
	releasesAPI = "https://api.github.com/repos/" + repo + "/releases/latest"
	downloadURL = "https://github.com/" + repo + "/releases/download"
	httpClient  = &http.Client{Timeout: 2 * time.Minute}

	maxResponseBytes int64 = 64 << 20
)

func upgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ExitOnError)
	yes := fs.Bool("yes", false, "upgrade without asking for confirmation")
	fs.BoolVar(yes, "y", false, "same as --yes")
	fs.Parse(args)

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	tag, err := latestTag()
	if err != nil {
		return fmt.Errorf("checking latest release: %w", err)
	}
	latest := strings.TrimPrefix(tag, "v")
	if version != "dev" && !isNewer(latest, version) {
		fmt.Printf("seshr %s is up to date.\n", version)
		return nil
	}

	fmt.Printf("New version found! %s -> %s\n", version, latest)
	if !*yes {
		if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			return fmt.Errorf("not a terminal; pass --yes to upgrade without a prompt")
		}
		fmt.Print("Upgrade? [y/N] ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return nil
		}
	}

	if strings.Contains(filepath.ToSlash(exe), "/Cellar/") {
		c := exec.Command("brew", "upgrade", brewFormula)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		return c.Run()
	}
	if err := downloadAndReplace(tag, exe); err != nil {
		return err
	}
	fmt.Printf("Upgraded to %s.\n", latest)
	return nil
}

func latestTag() (string, error) {
	resp, err := httpClient.Get(releasesAPI)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", releasesAPI, resp.Status)
	}
	var r struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || r.TagName == "" {
		return "", fmt.Errorf("unexpected response from %s", releasesAPI)
	}
	return r.TagName, nil
}

// isNewer reports whether version a is newer than b, following semver:
// numeric core parts compare numerically, and a release outranks its
// prereleases (1.0.0 > 1.0.0-rc.1 > 1.0.0-alpha).
func isNewer(a, b string) bool {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	if !okA || !okB {
		return false
	}
	for i := 0; i < len(va.parts) || i < len(vb.parts); i++ {
		var x, y int
		if i < len(va.parts) {
			x = va.parts[i]
		}
		if i < len(vb.parts) {
			y = vb.parts[i]
		}
		if x != y {
			return x > y
		}
	}
	switch {
	case !va.hasPre && !vb.hasPre:
		return false
	case !va.hasPre:
		return true
	case !vb.hasPre:
		return false
	}
	for i := 0; i < len(va.pre) || i < len(vb.pre); i++ {
		if i >= len(va.pre) {
			return false // shorter prerelease is older
		}
		if i >= len(vb.pre) {
			return true
		}
		if c := comparePreID(va.pre[i], vb.pre[i]); c != 0 {
			return c > 0
		}
	}
	return false
}

type semverVersion struct {
	parts  []int
	pre    []string
	hasPre bool
}

func parseVersion(v string) (semverVersion, bool) {
	v = strings.TrimPrefix(v, "v")
	if i := strings.Index(v, "+"); i >= 0 {
		v = v[:i]
	}
	core, pre, hasPre := strings.Cut(v, "-")
	if core == "" || (hasPre && pre == "") {
		return semverVersion{}, false
	}
	var parts []int
	for _, s := range strings.Split(core, ".") {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return semverVersion{}, false
		}
		parts = append(parts, n)
	}
	var preIDs []string
	if hasPre {
		preIDs = strings.Split(pre, ".")
		for _, id := range preIDs {
			if id == "" {
				return semverVersion{}, false
			}
		}
	}
	return semverVersion{parts: parts, pre: preIDs, hasPre: hasPre}, true
}

func comparePreID(a, b string) int {
	an, bn := isNumeric(a), isNumeric(b)
	switch {
	case an && bn:
		// Compare by magnitude without overflow: strip leading zeros,
		// the longer digit string wins, else lexicographic.
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if len(a) != len(b) {
			if len(a) < len(b) {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	case an:
		return -1 // numeric identifiers sort before alphanumeric ones
	case bn:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func downloadAndReplace(tag, exe string) error {
	asset := "seshr-" + runtime.GOOS + "-" + runtime.GOARCH
	body, err := httpGet(downloadURL + "/" + tag + "/" + asset)
	if err != nil {
		return fmt.Errorf("no release binary for %s/%s: %w", runtime.GOOS, runtime.GOARCH, err)
	}
	sums, err := httpGet(downloadURL + "/" + tag + "/checksums.txt")
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == asset {
			want = f[0]
		}
	}
	got := sha256.Sum256(body)
	if want == "" || hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("checksum mismatch for %s; refusing to install", asset)
	}

	tmp, err := os.CreateTemp(filepath.Dir(exe), ".seshr-upgrade-*")
	if err != nil {
		return fmt.Errorf("cannot write next to %s (try sudo): %w", exe, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), exe)
}

func httpGet(url string) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxResponseBytes {
		return nil, fmt.Errorf("GET %s: response exceeds %d bytes", url, maxResponseBytes)
	}
	return body, nil
}
