package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitIn runs git in dir with no user or system configuration.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Every protocol version git still speaks must clone, and fetch what was
// committed afterwards, which takes a negotiation over what the client has.
func TestCloneAndFetchEachProtocol(t *testing.T) {
	s := newTestServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	work := filepath.Join(s.root, "demo")
	for _, v := range []string{"0", "1", "2"} {
		t.Run("v"+v, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "clone")
			gitIn(t, s.root, "-c", "protocol.version="+v, "clone", "-q", srv.URL+"/demo", dst)
			if _, err := os.Stat(filepath.Join(dst, "src", "main.go")); err != nil {
				t.Fatal("clone is missing src/main.go")
			}
			if err := os.WriteFile(filepath.Join(work, "v"+v+".txt"), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, work, "add", "-A")
			gitIn(t, work, "commit", "-q", "-m", "Protocol "+v)
			gitIn(t, dst, "-c", "protocol.version="+v, "pull", "-q", "--ff-only")
			if got, want := gitIn(t, dst, "rev-parse", "HEAD"), gitIn(t, work, "rev-parse", "HEAD"); got != want {
				t.Errorf("after fetch HEAD = %s, want %s", got, want)
			}
		})
	}
}

func TestAdvertisement(t *testing.T) {
	s := newTestServer(t)
	w := get(s, "/demo/info/refs?service=git-upload-pack")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d\n%s", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/x-git-upload-pack-advertisement" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
	if !strings.HasPrefix(w.Body.String(), "001e# service=git-upload-pack\n0000") {
		t.Errorf("v0 advertisement does not name the service first: %q", w.Body.String()[:40])
	}

	req := httptest.NewRequest(http.MethodGet, "/demo/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Git-Protocol", "version=2")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if !strings.HasPrefix(w.Body.String(), "000eversion 2\n") {
		t.Errorf("v2 advertisement = %q, want it to start with the version", w.Body.String())
	}
}

// git compresses larger requests; a v2 ls-refs request stands in for one.
func TestUploadPackInflatesRequests(t *testing.T) {
	s := newTestServer(t)
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	zw.Write([]byte("0014command=ls-refs\n0000"))
	zw.Close()
	req := httptest.NewRequest(http.MethodPost, "/demo/git-upload-pack", &body)
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Git-Protocol", "version=2")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d\n%s", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/x-git-upload-pack-result" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !strings.Contains(w.Body.String(), " refs/heads/main\n") {
		t.Errorf("ls-refs did not list main:\n%s", w.Body)
	}
}

func TestUploadPackRefusesBadRequests(t *testing.T) {
	s := newTestServer(t)
	notGzip := strings.Repeat("x", 100)
	cases := []struct {
		name, method, ctype, encoding, body string
		want                                int
	}{
		{"wrong method", http.MethodGet, "application/x-git-upload-pack-request", "", "", http.StatusMethodNotAllowed},
		{"wrong content type", http.MethodPost, "text/plain", "", "0000", http.StatusUnsupportedMediaType},
		{"unknown encoding", http.MethodPost, "application/x-git-upload-pack-request", "br", "0000", http.StatusUnsupportedMediaType},
		{"broken gzip", http.MethodPost, "application/x-git-upload-pack-request", "gzip", notGzip, http.StatusBadRequest},
		{"too large", http.MethodPost, "application/x-git-upload-pack-request", "", strings.Repeat("0", maxRequest+1), http.StatusRequestEntityTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, "/demo/git-upload-pack", strings.NewReader(c.body))
			req.Header.Set("Content-Type", c.ctype)
			if c.encoding != "" {
				req.Header.Set("Content-Encoding", c.encoding)
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, req)
			if w.Code != c.want {
				t.Errorf("status = %d, want %d", w.Code, c.want)
			}
		})
	}
}

// A request that inflates past the limit is refused even if it arrived
// small.
func TestUploadPackLimitsInflatedSize(t *testing.T) {
	s := newTestServer(t)
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	zw.Write(bytes.Repeat([]byte("0"), maxRequest+1))
	zw.Close()
	req := httptest.NewRequest(http.MethodPost, "/demo/git-upload-pack", &body)
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	req.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", w.Code)
	}
}

// git's dumb protocol reads files straight out of the repository. It is
// not spoken, so none of those paths lead anywhere.
func TestNoDumbProtocol(t *testing.T) {
	s := newTestServer(t)
	for url, want := range map[string]int{
		"/demo/info/refs":          http.StatusForbidden,
		"/demo/HEAD":               http.StatusNotFound,
		"/demo/objects/info/packs": http.StatusNotFound,
		"/demo/config":             http.StatusNotFound,
	} {
		if w := get(s, url); w.Code != want {
			t.Errorf("GET %s = %d, want %d", url, w.Code, want)
		}
	}
}

func TestGitProtocolHeader(t *testing.T) {
	for in, want := range map[string]string{
		"version=2":              "version=2",
		"version=1:foo=bar":      "version=1:foo=bar",
		"":                       "",
		"version=2\nX=1":         "",
		"version=2 ":             "",
		strings.Repeat("a", 257): "",
	} {
		if got := gitProtocol(in); got != want {
			t.Errorf("gitProtocol(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]bool{
		"version=2":         true,
		"foo=bar:version=2": true,
		"version=1":         false,
		"version=22":        false,
		"":                  false,
	} {
		if got := isV2(in); got != want {
			t.Errorf("isV2(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPktLine(t *testing.T) {
	if got := pktLine("# service=git-upload-pack\n"); got != "001e# service=git-upload-pack\n" {
		t.Errorf("pktLine = %q", got)
	}
}
