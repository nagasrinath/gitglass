package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2"
)

func TestParseDiff(t *testing.T) {
	const src = `diff --git a/old name.txt b/new name.txt
similarity index 80%
rename from old name.txt
rename to new name.txt
index 111..222 100644
--- a/old name.txt
+++ b/new name.txt
@@ -3,3 +3,4 @@ header
 keep
-gone
+here
+more
\ No newline at end of file
diff --git a/pic.png b/pic.png
new file mode 100644
index 000..333
Binary files /dev/null and b/pic.png differ
diff --git a/dead.txt b/dead.txt
deleted file mode 100644
index 444..000
--- a/dead.txt
+++ /dev/null
@@ -1 +0,0 @@
-bye
`
	d := parseDiff(src)
	if len(d.Files) != 3 {
		t.Fatalf("got %d files, want 3", len(d.Files))
	}
	if d.Adds != 2 || d.Dels != 2 {
		t.Errorf("totals +%d -%d, want +2 -2", d.Adds, d.Dels)
	}

	f := d.Files[0]
	if f.Status != "renamed" || f.Old != "old name.txt" || f.New != "new name.txt" {
		t.Errorf("rename parsed as %q %q -> %q", f.Status, f.Old, f.New)
	}
	lines := f.Hunks[0].Lines
	if len(lines) != 5 {
		t.Fatalf("got %d lines, want 5", len(lines))
	}
	if l := lines[0]; l.Kind != ' ' || l.Old != 3 || l.New != 3 {
		t.Errorf("context line = %+v", l)
	}
	if l := lines[1]; l.Kind != '-' || l.Old != 4 || l.New != 0 {
		t.Errorf("deleted line = %+v", l)
	}
	if l := lines[3]; l.Kind != '+' || l.New != 5 || l.Text != "more" {
		t.Errorf("added line = %+v", l)
	}

	if f := d.Files[1]; !f.Binary || f.Status != "added" || f.Name() != "pic.png" {
		t.Errorf("binary file = %+v", f)
	}
	if f := d.Files[2]; f.Status != "deleted" || f.New != "" || f.Name() != "dead.txt" {
		t.Errorf("deleted file = %+v", f)
	}
}

func TestDiffGraph(t *testing.T) {
	d := &Diff{Files: []*DiffFile{{Adds: 3, Dels: 1}, {}}}
	d.graph()
	if f := d.Files[0]; f.Plus != "+++" || f.Minus != "−" {
		t.Errorf("small change drawn as %q %q", f.Plus, f.Minus)
	}
	if f := d.Files[1]; f.Plus != "" || f.Minus != "" {
		t.Errorf("unchanged file drawn as %q %q", f.Plus, f.Minus)
	}

	d = &Diff{Files: []*DiffFile{{Adds: 900, Dels: 100}, {Adds: 1}}}
	d.graph()
	big, small := d.Files[0], d.Files[1]
	if n := len([]rune(big.Plus + big.Minus)); n > statWidth+1 {
		t.Errorf("large change drawn %d marks wide, want at most %d", n, statWidth+1)
	}
	if len(big.Plus) <= len([]rune(big.Minus)) {
		t.Errorf("900 additions drawn no longer than 100 deletions: %q %q", big.Plus, big.Minus)
	}
	if small.Plus != "+" {
		t.Errorf("one added line drawn as %q, want one mark", small.Plus)
	}
}

func TestHighlightLines(t *testing.T) {
	tests := [][]string{
		{"package main", "", "func main() { println(\"<&>\") }"},
		{"a", "", ""},        // blank lines at the end
		{""},                 // one empty line
		{"/* open comment"},  // unterminated
		{"x := `raw", "y`"},  // token spanning lines
		{"line\r", "next\r"}, // CRLF
		{"old\rmac"},         // a bare CR is not a line break here
	}
	for _, lines := range tests {
		for _, lexer := range []chroma.Lexer{nil, lexerFor("x.go", 0), lexerFor("x.unknown", 0), lexerFor("x.md", 0)} {
			got := highlightLines(lexer, lines)
			if len(got) != len(lines) {
				t.Fatalf("highlightLines(%q) returned %d lines, want %d", lines, len(got), len(lines))
			}
			for i, h := range got {
				// A lexer may drop the CR of a CRLF line ending; nothing else.
				text := html.UnescapeString(tagRE.ReplaceAllString(string(h), ""))
				if strings.TrimSuffix(text, "\r") != strings.TrimSuffix(lines[i], "\r") {
					t.Errorf("line %d of %q reads %q after highlighting", i, lines, text)
				}
			}
		}
	}
	got := highlightLines(lexerFor("x.go", 0), []string{`s := "<script>"`})
	if s := string(got[0]); strings.Contains(s, "<script>") || !strings.Contains(s, `<span class="`) {
		t.Errorf("unsafe or unhighlighted output: %s", s)
	}
}

var tagRE = regexp.MustCompile(`</?span[^>]*>`)

func TestHighlightDiff(t *testing.T) {
	d := parseDiff(`diff --git a/x.go b/x.go
--- a/x.go
+++ b/x.go
@@ -1,3 +1,3 @@
 package main
-var a = "<old>"
+var a = "<new>"
 
\ No newline at end of file
`)
	highlightDiff(d)
	lines := d.Files[0].Hunks[0].Lines
	for _, l := range lines {
		if text := html.UnescapeString(tagRE.ReplaceAllString(string(l.HTML), "")); text != l.Text {
			t.Errorf("%q line reads %q after highlighting, want %q", l.Kind, text, l.Text)
		}
	}
	if s := string(lines[1].HTML); !strings.Contains(s, "&lt;old&gt;") || !strings.Contains(s, `<span class="`) {
		t.Errorf("removed line = %s", s)
	}
	if s := string(lines[2].HTML); !strings.Contains(s, "&lt;new&gt;") {
		t.Errorf("added line = %s", s)
	}
}

func TestMarkdownHighlightsFences(t *testing.T) {
	out, err := markdown([]byte("```go\nvar x = \"<b>\"\n```\n\n```\nplain <i>\n```\n\n```nosuchlanguage\ny\n```\n"), "/b", "/r", "")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, `<span class="kd">var</span>`) {
		t.Errorf("fenced Go code is not highlighted: %s", s)
	}
	if strings.Contains(s, "<b>") || strings.Contains(s, "<i>") {
		t.Errorf("code block content is not escaped: %s", s)
	}
	if !strings.Contains(s, "<code>plain &lt;i&gt;\n</code>") || !strings.Contains(s, "<code>y\n</code>") {
		t.Errorf("plain code blocks lost their text: %s", s)
	}
}

func TestShellQuote(t *testing.T) {
	tests := []struct{ in, want string }{
		{"main", "main"},
		{"feature/x", "feature/x"},
		{"v1.0:src/main.go", "v1.0:src/main.go"},
		{"a b/c#d.txt", "'a b/c#d.txt'"},
		{"it's", `'it'\''s'`},
		{"$(rm -rf)", "'$(rm -rf)'"},
		{"", "''"},
	}
	for _, tt := range tests {
		if got := shellQuote(tt.in); got != tt.want {
			t.Errorf("shellQuote(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestSplitDiffHeader(t *testing.T) {
	tests := []struct{ in, old, new string }{
		{"a/x.go b/x.go", "x.go", "x.go"},
		{"a/a b/c.txt b/a b/c.txt", "a b/c.txt", "a b/c.txt"},
		{"a/one b/two", "one", "two"},
	}
	for _, tt := range tests {
		if o, n := splitDiffHeader(tt.in); o != tt.old || n != tt.new {
			t.Errorf("splitDiffHeader(%q) = %q, %q; want %q, %q", tt.in, o, n, tt.old, tt.new)
		}
	}
}

func TestURLFor(t *testing.T) {
	tests := []struct {
		parts []string
		want  string
	}{
		{nil, "/"},
		{[]string{"group/repo", "tree", "", "a b/c#d.txt"}, "/group/repo/tree/a%20b/c%23d.txt"},
		{[]string{"repo", "blob", "feature/x", "é?.go"}, "/repo/blob/feature/x/%C3%A9%3F.go"},
	}
	for _, tt := range tests {
		if got := urlFor(tt.parts...); got != tt.want {
			t.Errorf("urlFor(%q) = %q, want %q", tt.parts, got, tt.want)
		}
	}
}

func TestRewriteLink(t *testing.T) {
	tests := []struct{ dir, in, want string }{
		{"", "docs/a.md", "/r/blob/main/docs/a.md"},
		{"", "./a.md#top", "/r/blob/main/a.md#top"},
		{"", "#anchor", "#anchor"},
		{"", "/abs", "/abs"},
		{"", "https://example.com/x", "https://example.com/x"},
		{"", "//example.com/x", "//example.com/x"},
		{"", "mailto:a@example.com", "mailto:a@example.com"},
		// from a document in a subdirectory
		{"docs", "a.md", "/r/blob/main/docs/a.md"},
		{"docs/guide", "../a.md", "/r/blob/main/docs/a.md"},
		{"docs", "../LICENSE", "/r/blob/main/LICENSE"},
		{".", "a.md", "/r/blob/main/a.md"},
		// a link cannot climb out of the repository
		{"", "..", "/r/blob/main"},
		{"docs", "../../../other/blob/main/x", "/r/blob/main/other/blob/main/x"},
	}
	for _, tt := range tests {
		if got := string(rewriteLink([]byte(tt.in), "/r/blob/main", tt.dir)); got != tt.want {
			t.Errorf("rewriteLink(%q) in %q = %q, want %q", tt.in, tt.dir, got, tt.want)
		}
	}
}

func TestMarkdownDropsRawHTML(t *testing.T) {
	out, err := markdown([]byte("hi\n\n<script>alert(1)</script>\n\n[x](javascript:alert(1))\n"), "/b", "/r", "")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(out); strings.Contains(s, "<script") || strings.Contains(s, "javascript:") {
		t.Errorf("unsafe output: %s", s)
	}
}

// newTestServer builds a root holding one repository with a little history.
func newTestServer(t *testing.T) *Server {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "demo")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=t@example.com",
			"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "-b", "main")
	write("README.md", "# Demo\n\nSee [code](src/main.go).\n")
	write("src/main.go", "package main\n\nfunc main() {}\n")
	write("a b/c#d.txt", "odd name\n")
	write("page.html", "<script>alert(1)</script>\n")
	write("empty.txt", "")
	write("pic.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	write("blob.bin", "\x00\x01\x02")
	run("add", "-A")
	run("commit", "-q", "-m", "Initial <commit>")
	run("tag", "v1")
	run("branch", "feature/x")
	write("src/main.go", "package main\n\nfunc main() { println(1) }\n")
	run("add", "-A")
	run("commit", "-q", "-m", "Second commit")

	// A second repository that has no commits yet.
	blank := filepath.Join(root, "blank")
	if err := os.Mkdir(blank, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = blank
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	s := &Server{root: root, title: "test", depth: 3, gitPath: gitPath}
	if s.tmpl, err = loadTemplates(); err != nil {
		t.Fatal(err)
	}
	if s.css, err = buildCSS(); err != nil {
		t.Fatal(err)
	}
	return s
}

func get(s *Server, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

func TestPages(t *testing.T) {
	s := newTestServer(t)
	tests := []struct {
		url  string
		code int
		want string // substring of the body
	}{
		{"/", 200, `href="/demo"`},
		{"/-/style.css", 200, "--accent"},
		{"/demo", 200, `href="/demo/blob/main/src/main.go"`}, // README link rewritten
		{"/demo.git", 200, "Second commit"},
		{"/demo/tree", 200, "README.md"},
		{"/demo/tree/main/src", 200, "main.go"},
		{"/demo/tree/feature/x/src", 200, "main.go"},
		{"/demo/blob/main/src/main.go", 200, "println"},
		{"/demo/blob/v1/src/main.go", 200, `id="L3"`},
		{"/demo/blob/main/a%20b/c%23d.txt", 200, "odd name"},
		{"/demo/raw/main/src/main.go", 200, "package main"},
		{"/demo/log", 200, "Initial &lt;commit&gt;"},
		{"/demo/log", 200, `<span class="key">v1</span>`},
		{"/demo/log", 200, `<span class="key">main</span>`},
		{"/demo/log", 200, `class="rows commits rail"`},
		{"/demo/log?q=second", 200, `class="rows commits"`}, // search results are not joined by a line
		// each page is headed by the git command it shows
		{"/demo", 200, `<code>git clone http://example.com/demo</code>`},
		{"/demo/tree/main", 200, `<code>git ls-tree main</code>`},
		{"/demo/tree/main/src", 200, `<code>git ls-tree main src/</code>`},
		{"/demo/blob/main/src/main.go", 200, `<code>git show main:src/main.go</code>`},
		{"/demo/blob/main/a%20b/c%23d.txt", 200, `<code>git show &#39;main:a b/c#d.txt&#39;</code>`},
		{"/demo/blame/main/src/main.go", 200, `<code>git blame main -- src/main.go</code>`},
		{"/demo/log/feature/x/src", 200, `<code>git log feature/x -- src</code>`},
		{"/demo/log?q=second", 200, `<code>git log -i -F --grep=second main</code>`},
		{"/demo/commit/v1", 200, `<code>git show `},
		{"/demo/refs", 200, `<code>git branch</code>`},
		{"/demo/log/main/src/main.go", 200, "Second commit"},
		{"/demo/commit/main", 200, `<span class="nb">println</span>`}, // diff is highlighted
		{"/demo/commit/main", 200, `<tr class="add">`},
		{"/demo/refs", 200, "feature/x"},
		{"/demo/blame/main/src/main.go", 200, "println"},
		{"/demo/blame/main/src/main.go", 200, `<tr id="L3"`},
		{"/demo/blob/main/README.md", 200, `<h1 id="demo">Demo</h1>`},            // Markdown is rendered
		{"/demo/blob/main/README.md", 200, `href="/demo/blob/main/src/main.go"`}, // with links into the repository
		{"/demo/blob/main/README.md?plain=1", 200, `<tr id="L1">`},
		{"/demo/blob/main/src/main.go", 200, `href="/demo/blob/feature/x/src/main.go"`}, // ref menu keeps the path
		{"/demo/log/main/src/main.go", 200, `href="/demo/log/v1/src/main.go"`},
		{"/demo", 200, `href="/demo/archive/main.zip"`},
		{"/demo", 200, `href="/demo/atom"`},
		{"/demo/refs", 200, `href="/demo/archive/v1.zip"`},
		{"/demo/blob/main/empty.txt", 200, "This file is empty"},
		{"/demo/blob/main/pic.svg", 200, `<img src="/demo/raw/main/pic.svg"`},
		{"/demo/blob/main/blob.bin", 200, "Binary file. "},
		{"/demo/blame/main/empty.txt", 200, "Normal view"},
		// crawlers: a robots file, and nofollow on the links that cost the most
		{"/robots.txt", 200, "Disallow: /*/blame/"},
		{"/demo/blob/main/src/main.go", 200, `href="/demo/blame/main/src/main.go" rel="nofollow"`},
		{"/demo/blob/main/src/main.go", 200, `href="/demo/raw/main/src/main.go" rel="nofollow"`},
		{"/demo/commit/main", 200, `.patch" rel="nofollow"`},
		{"/demo", 200, `href="/demo/archive/main.tar.gz" rel="nofollow"`},
		// "." and ".." are never part of a served path
		{"/demo/objects/../../etc/passwd", 404, ""},
		{"/demo/./tree/main", 404, ""},
		{"/../demo", 404, ""},
		// a repository without commits says so wherever a tab would lead
		{"/blank", 200, "This repository has no commits yet"},
		{"/blank/tree", 200, "This repository has no commits yet"},
		{"/blank/log", 200, "This repository has no commits yet"},
		{"/blank/refs", 200, "No branches"},
		{"/blank/atom", 404, ""},
		{"/blank/commit/main", 404, ""},
		{"/-/icon.svg", 200, "<svg"},
		{"/", 200, `<link rel="icon" href="/-/icon.svg?v=`},
		{"/favicon.ico", 200, "<svg"},
		{"/demo/blame/main/src", 404, ""},
		{"/demo/log?q=second", 200, "Second commit"},
		{"/demo/log?q=zzzz", 200, "No commits mention"},
		{"/demo/commit/main.patch", 200, "Subject: [PATCH] Second commit"},
		{"/demo/commit/v1.patch", 200, "Subject: [PATCH] Initial"},
		{"/demo/atom", 200, "<title>Second commit</title>"},
		{"/demo/commit/v1", 200, `href="#f0"`},
		{"/demo/archive/v1.tar.gz", 200, ""},
		{"/demo/archive/v1.rar", 404, ""},
		{"/nope", 404, ""},
		{"/demo/nope", 404, ""},
		{"/demo/tree/nope", 404, ""},
		{"/demo/blob/main/nope.txt", 404, ""},
		{"/demo/commit/--help", 404, ""},
		{"/demo/commit/-p", 404, ""},
	}
	for _, tt := range tests {
		w := get(s, tt.url)
		if w.Code != tt.code {
			t.Errorf("GET %s = %d, want %d", tt.url, w.Code, tt.code)
			continue
		}
		if tt.want != "" && !strings.Contains(w.Body.String(), tt.want) {
			t.Errorf("GET %s: body does not contain %q", tt.url, tt.want)
		}
	}
}

func TestEmptyRepositoryHidesDeadTabs(t *testing.T) {
	s := newTestServer(t)
	body := get(s, "/blank").Body.String()
	for _, tab := range []string{">Tree</a>", ">Log</a>"} {
		if strings.Contains(body, tab) {
			t.Errorf("empty repository still offers the %s tab", tab)
		}
	}
	if !strings.Contains(get(s, "/demo").Body.String(), ">Tree</a>") {
		t.Error("a repository with commits lost its Tree tab")
	}
}

func TestHashAddressedPagesRevalidate(t *testing.T) {
	s := newTestServer(t)
	s.now = func() time.Time { return time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC) }
	out, err := exec.Command("git", "-C", filepath.Join(s.root, "demo"), "rev-parse", "main").Output()
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSpace(string(out))

	for _, url := range []string{"/demo/commit/" + hash, "/demo/tree/" + hash + "/src", "/demo/blob/" + hash + "/src/main.go"} {
		first := get(s, url)
		etag := first.Header().Get("ETag")
		if first.Code != 200 || etag == "" || first.Header().Get("Cache-Control") != "max-age=600" {
			t.Fatalf("GET %s = %d, ETag %q, Cache-Control %q", url, first.Code, etag, first.Header().Get("Cache-Control"))
		}
		again := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("If-None-Match", etag)
		s.ServeHTTP(again, req)
		if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("revalidating %s = %d with %d bytes, want 304 and no body", url, again.Code, again.Body.Len())
		}
	}

	// The relative dates on the page go stale, so the validator moves on.
	early := get(s, "/demo/commit/"+hash).Header().Get("ETag")
	s.now = func() time.Time { return time.Date(2026, 12, 1, 11, 30, 0, 0, time.UTC) }
	if late := get(s, "/demo/commit/"+hash).Header().Get("ETag"); late == early {
		t.Error("ETag did not change after an hour")
	}

	// A branch moves, so pages named by one are never marked cacheable.
	if w := get(s, "/demo/commit/main"); w.Header().Get("ETag") != "" || w.Header().Get("Cache-Control") != "" {
		t.Errorf("page addressed by branch has ETag %q, Cache-Control %q", w.Header().Get("ETag"), w.Header().Get("Cache-Control"))
	}
	// Nor is an error.
	missing := get(s, "/demo/commit/"+strings.Repeat("0", 40))
	if missing.Code != 404 || missing.Header().Get("ETag") != "" || missing.Header().Get("Cache-Control") != "" {
		t.Errorf("missing commit = %d, ETag %q, Cache-Control %q", missing.Code, missing.Header().Get("ETag"), missing.Header().Get("Cache-Control"))
	}
}

func TestBusyServerSaysSo(t *testing.T) {
	s := newTestServer(t)
	s.limit(1)
	s.wait = 10 * time.Millisecond

	s.pages <- struct{}{} // one page request is in flight
	w := get(s, "/demo/tree/main")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Errorf("page at the limit = %d, Retry-After %q; want 503 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
	if w := get(s, "/"); w.Code != 200 {
		t.Errorf("repository list at the limit = %d, want 200", w.Code)
	}
	if w := get(s, "/demo/raw/main/src/main.go"); w.Code != 200 {
		t.Errorf("download while pages are at the limit = %d, want 200: downloads have their own slots", w.Code)
	}

	s.transfers <- struct{}{} // and one download
	if w := get(s, "/demo/archive/v1.tar.gz"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("download at the limit = %d, want 503", w.Code)
	}
	if w := get(s, "/demo/info/refs?service=git-upload-pack"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("clone at the limit = %d, want 503", w.Code)
	}

	<-s.pages
	<-s.transfers
	if w := get(s, "/demo/tree/main"); w.Code != 200 {
		t.Errorf("page after the limit cleared = %d, want 200", w.Code)
	}
	if len(s.pages) != 0 || len(s.transfers) != 0 {
		t.Errorf("slots still held after requests finished: %d pages, %d transfers", len(s.pages), len(s.transfers))
	}
}

func TestParseGitVersion(t *testing.T) {
	tests := []struct {
		in           string
		major, minor int
		ok           bool
	}{
		{"git version 2.43.0\n", 2, 43, true},
		{"git version 2.39.5 (Apple Git-154)\n", 2, 39, true},
		{"git version 2.30.0.windows.1\n", 2, 30, true},
		{"git version 3.0\n", 3, 0, true},
		{"git version next\n", 0, 0, false},
		{"", 0, 0, false},
	}
	for _, tt := range tests {
		major, minor, ok := parseGitVersion(tt.in)
		if major != tt.major || minor != tt.minor || ok != tt.ok {
			t.Errorf("parseGitVersion(%q) = %d, %d, %v; want %d, %d, %v", tt.in, major, minor, ok, tt.major, tt.minor, tt.ok)
		}
	}
}

func TestVersionPrefersLinkTimeValue(t *testing.T) {
	defer func(old string) { buildVersion = old }(buildVersion)
	buildVersion = "v9.9.9"
	if got := version(); got != "v9.9.9" {
		t.Errorf("version() = %q, want the link-time value", got)
	}
}

func TestParseBlameIgnoresStrayLines(t *testing.T) {
	// A content line before any commit header is not something git prints.
	if got := parseBlame("\tstray\n"); len(got) != 0 {
		t.Errorf("parseBlame kept %d lines from malformed input", len(got))
	}
}

// same reports whether highlighted markup still reads as the text it came
// from. Two things may differ: a lexer may drop the CR of a CRLF line ending,
// and bytes that cannot appear in a page (NUL, invalid UTF-8) are shown as
// the replacement character.
func same(markup, text string) bool {
	shown := func(s string) string {
		s = strings.ReplaceAll(string([]rune(s)), "\x00", "\uFFFD")
		return strings.TrimSuffix(s, "\r")
	}
	return shown(html.UnescapeString(tagRE.ReplaceAllString(markup, ""))) == shown(text)
}

func FuzzParseDiff(f *testing.F) {
	f.Add("diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@\n package main\n-var a = 1\n+var a = 2\n")
	f.Add("diff --git a/old name b/new name\nrename from old name\nrename to new name\n")
	f.Add("diff --git a/p.png b/p.png\nnew file mode 100644\nBinary files /dev/null and b/p.png differ\n")
	f.Add("@@ -1 +1 @@\n+orphan hunk\n")
	f.Fuzz(func(t *testing.T, src string) {
		d := parseDiff(src)
		adds, dels := 0, 0
		for _, file := range d.Files {
			adds += file.Adds
			dels += file.Dels
			if n := len([]rune(file.Plus + file.Minus)); n > statWidth+1 {
				t.Fatalf("diffstat graph is %d marks wide", n)
			}
		}
		if adds != d.Adds || dels != d.Dels {
			t.Fatalf("totals +%d -%d do not match the files' +%d -%d", d.Adds, d.Dels, adds, dels)
		}
		highlightDiff(d)
		for _, file := range d.Files {
			for _, h := range file.Hunks {
				for _, l := range h.Lines {
					if !same(string(l.HTML), l.Text) {
						t.Fatalf("line %q reads differently after highlighting: %s", l.Text, l.HTML)
					}
				}
			}
		}
	})
}

func FuzzParseBlame(f *testing.F) {
	f.Add("0123456789abcdef0123456789abcdef01234567 1 1 2\nauthor A\nauthor-time 1700000000\nsummary S\n\tfirst\n0123456789abcdef0123456789abcdef01234567 2 2\n\tsecond\n")
	f.Add("\tstray\n")
	f.Add("author nobody\n")
	f.Fuzz(func(t *testing.T, src string) {
		for _, l := range parseBlame(src) {
			if l.Hash == "" {
				t.Fatalf("line %q is attributed to no commit", l.Text)
			}
		}
	})
}

func FuzzSplitDiffHeader(f *testing.F) {
	f.Add("a/x.go b/x.go")
	f.Add("a/a b/c.txt b/a b/c.txt")
	f.Add("")
	f.Fuzz(func(t *testing.T, rest string) {
		splitDiffHeader(rest)
	})
}

func FuzzRewriteLink(f *testing.F) {
	f.Add("docs/a.md")
	f.Add("#top")
	f.Add("//example.com/x")
	f.Add("javascript:alert(1)")
	f.Add("../../..")
	f.Fuzz(func(t *testing.T, dest string) {
		for _, dir := range []string{"", "docs", "a/b"} {
			got := string(rewriteLink([]byte(dest), "/r/blob/main", dir))
			if got != dest && got != "/r/blob/main" && !strings.HasPrefix(got, "/r/blob/main/") && !strings.HasPrefix(got, "/r/blob/main?") && !strings.HasPrefix(got, "/r/blob/main#") {
				t.Fatalf("rewriteLink(%q) in %q = %q, which points outside the repository", dest, dir, got)
			}
		}
	})
}

func FuzzHighlightLines(f *testing.F) {
	f.Add("x.go", "package main\n\nfunc main() {}")
	f.Add("x.md", "# title\n\n```go\nvar x\n```")
	f.Add("x.html", "<script>alert(1)</script>\r\n")
	f.Fuzz(func(t *testing.T, name, src string) {
		lines := splitLines(src)
		got := highlightLines(lexerFor(name, len(src)), lines)
		if len(got) != len(lines) {
			t.Fatalf("%d lines in, %d out", len(lines), len(got))
		}
		for i, h := range got {
			if !same(string(h), lines[i]) {
				t.Fatalf("line %q reads differently after highlighting: %s", lines[i], h)
			}
		}
	})
}

func TestRawIsNeverServedAsHTML(t *testing.T) {
	s := newTestServer(t)
	w := get(s, "/demo/raw/main/page.html")
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", ct)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("Content-Security-Policy = %q, want sandbox", csp)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff")
	}
}

func TestReadOnly(t *testing.T) {
	s := newTestServer(t)
	for _, url := range []string{"/demo/info/refs?service=git-receive-pack", "/demo/git-receive-pack"} {
		if w := get(s, url); w.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", url, w.Code)
		}
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/demo/tree/main", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST to a page = %d, want 405", w.Code)
	}
}

func TestClone(t *testing.T) {
	s := newTestServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "clone")
	cmd := exec.Command("git", "clone", "-q", srv.URL+"/demo", dst)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clone failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dst, "src", "main.go")); err != nil {
		t.Error("cloned repository is missing src/main.go")
	}
}
