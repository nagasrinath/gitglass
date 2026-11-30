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
	out, err := markdown([]byte("```go\nvar x = \"<b>\"\n```\n\n```\nplain <i>\n```\n\n```nosuchlanguage\ny\n```\n"), "/b", "/r")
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
	tests := []struct{ in, want string }{
		{"docs/a.md", "/r/blob/main/docs/a.md"},
		{"./a.md#top", "/r/blob/main/a.md#top"},
		{"#anchor", "#anchor"},
		{"/abs", "/abs"},
		{"https://example.com/x", "https://example.com/x"},
		{"//example.com/x", "//example.com/x"},
		{"mailto:a@example.com", "mailto:a@example.com"},
	}
	for _, tt := range tests {
		if got := string(rewriteLink([]byte(tt.in), "/r/blob/main")); got != tt.want {
			t.Errorf("rewriteLink(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestMarkdownDropsRawHTML(t *testing.T) {
	out, err := markdown([]byte("hi\n\n<script>alert(1)</script>\n\n[x](javascript:alert(1))\n"), "/b", "/r")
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
