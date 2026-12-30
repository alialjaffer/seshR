package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.2.0", "0.1.9", true},
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "0.1.0-dev", true},
		{"0.1.0-dev", "0.1.0", false},
		{"0.1.0-dev", "0.1.0-dev", false},
		{"1.0", "0.9.9", true},
		{"v1.2.0", "1.1.9", true},
		{"1.0.0-alpha", "1.0.0-alpha.1", false},
		{"1.0.0-alpha.1", "1.0.0-alpha", true},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", false},
		{"1.0.0-alpha.beta", "1.0.0-beta", false},
		{"1.0.0-beta", "1.0.0", false},
		{"1.0.0", "1.0.0-beta", true},
		{"1.0.0-1", "1.0.0-alpha", false},
		{"1.0.0-alpha", "1.0.0-1", true},
		{"1.0.0-2", "1.0.0-10", false},
		{"1.0.0-10", "1.0.0-2", true},
		{"bad", "0.1.0", false},
		{"0.1.0", "bad", false},
		{"0.1.0-", "0.1.0", false},
		{"", "0.1.0", false},
	} {
		if got := isNewer(c.a, c.b); got != c.want {
			t.Errorf("isNewer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func serveRelease(t *testing.T, asset []byte, sums string) {
	t.Helper()
	tag := "/v1.0.0/"
	mux := http.NewServeMux()
	mux.HandleFunc(tag+"seshr-"+runtime.GOOS+"-"+runtime.GOARCH, func(w http.ResponseWriter, r *http.Request) {
		w.Write(asset)
	})
	mux.HandleFunc(tag+"checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, sums)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	prev := downloadURL
	downloadURL = srv.URL
	t.Cleanup(func() { downloadURL = prev })
}

func sumLine(name string, body []byte) string {
	h := sha256.Sum256(body)
	return hex.EncodeToString(h[:]) + "  " + name + "\n"
}

func TestDownloadAndReplace(t *testing.T) {
	asset := "seshr-" + runtime.GOOS + "-" + runtime.GOARCH
	body := []byte("new binary")
	for _, c := range []struct {
		name, sums string
		wantErr    bool
	}{
		{"matching checksum installs", sumLine(asset, body), false},
		{"checksum mismatch refuses", sumLine(asset, []byte("other")), true},
		{"missing asset line refuses", sumLine("seshr-plan9-mips", body), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			serveRelease(t, body, c.sums)
			dir := t.TempDir()
			exe := filepath.Join(dir, "seshr")
			if err := os.WriteFile(exe, []byte("old binary"), 0o600); err != nil {
				t.Fatal(err)
			}

			err := downloadAndReplace("v1.0.0", exe)
			if (err != nil) != c.wantErr {
				t.Fatalf("downloadAndReplace() error = %v, want error %v", err, c.wantErr)
			}
			got, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Errorf("dir has %d entries, want only the target", len(entries))
			}
			if c.wantErr {
				if string(got) != "old binary" {
					t.Errorf("target = %q after refused install, want it untouched", got)
				}
				return
			}
			fi, err := os.Stat(exe)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(body) || fi.Mode().Perm() != 0o755 {
				t.Errorf("target = %q mode %v, want new binary mode 0755", got, fi.Mode().Perm())
			}
		})
	}
}

func TestHTTPGetResponseLimit(t *testing.T) {
	prev := maxResponseBytes
	maxResponseBytes = 16
	t.Cleanup(func() { maxResponseBytes = prev })

	serve := func(body string) string {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, body)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}

	oversized := serve("0123456789abcdef!")
	if _, err := httpGet(oversized); err == nil {
		t.Errorf("httpGet(%s) succeeded, want error for oversized response", oversized)
	}

	exactBody := "0123456789abcdef"
	exact := serve(exactBody)
	got, err := httpGet(exact)
	if err != nil {
		t.Fatalf("httpGet(%s) failed at exact limit: %v", exact, err)
	}
	if string(got) != exactBody {
		t.Errorf("httpGet body = %q, want %q", got, exactBody)
	}
}
