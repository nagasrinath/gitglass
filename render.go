package main

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

//go:embed templates/*.html static/style.css static/icon.svg
var assets embed.FS

// formatter only writes the syntax themes' CSS. The markup is ours, so that
// files, blame and diffs can share one table layout.
var formatter = chromahtml.New(chromahtml.WithClasses(true))

// maxHighlight is the largest text that gets syntax highlighting.
const maxHighlight = 512 << 10

// lexerFor picks a lexer from a file name. Text over maxHighlight stays plain.
func lexerFor(name string, size int) chroma.Lexer {
	var lexer chroma.Lexer
	if size <= maxHighlight {
		lexer = lexers.Match(name)
	}
	if lexer == nil {
		lexer = lexers.Fallback
	}
	return chroma.Coalesce(lexer)
}

// tokenClass returns the class the syntax themes use for a token type.
func tokenClass(t chroma.TokenType) string {
	if t == chroma.Whitespace {
		return ""
	}
	for t != 0 {
		if cls, ok := chroma.StandardTypes[t]; ok {
			return cls
		}
		t = t.Parent()
	}
	return ""
}

func escapeLines(lines []string) []template.HTML {
	out := make([]template.HTML, len(lines))
	for i, l := range lines {
		out[i] = template.HTML(template.HTMLEscapeString(l))
	}
	return out
}

// highlightLines renders lines of source as HTML, one fragment per line, in
// the same order. A nil lexer, or one that does not hand back the lines it
// was given, leaves the text plain.
func highlightLines(lexer chroma.Lexer, lines []string) []template.HTML {
	if lexer == nil {
		return escapeLines(lines)
	}
	it, err := lexer.Tokenise(nil, strings.Join(lines, "\n"))
	if err != nil {
		return escapeLines(lines)
	}
	out := make([]template.HTML, 0, len(lines))
	var b strings.Builder
	for _, line := range chroma.SplitTokensIntoLines(it.Tokens()) {
		b.Reset()
		for _, tok := range line {
			text := strings.TrimSuffix(tok.Value, "\n")
			if text == "" {
				continue
			}
			cls := tokenClass(tok.Type)
			if cls != "" {
				b.WriteString(`<span class="` + cls + `">`)
			}
			b.WriteString(template.HTMLEscapeString(text))
			if cls != "" {
				b.WriteString("</span>")
			}
		}
		out = append(out, template.HTML(b.String()))
	}
	// Blank lines at the end produce no tokens.
	for len(out) < len(lines) && lines[len(out)] == "" {
		out = append(out, "")
	}
	if len(out) != len(lines) {
		return escapeLines(lines)
	}
	return out
}

// codeLine is one numbered line of a file.
type codeLine struct {
	N    int
	HTML template.HTML
}

// splitLines cuts text into lines, ignoring one final newline.
func splitLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// highlight renders a file as numbered lines.
func highlight(name string, src []byte) []codeLine {
	if len(src) == 0 {
		return nil
	}
	html := highlightLines(lexerFor(name, len(src)), splitLines(string(src)))
	out := make([]codeLine, len(html))
	for i, h := range html {
		out[i] = codeLine{i + 1, h}
	}
	return out
}

// highlightDiff colours every line of a diff. Each side of a hunk is read on
// its own, so a hunk that starts inside a comment or a string is coloured as
// if it did not.
func highlightDiff(d *Diff) {
	for _, f := range d.Files {
		size := 0
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				size += len(l.Text) + 1
			}
		}
		newLexer := lexerFor(f.Name(), size)
		oldLexer := newLexer
		if f.Old != "" && f.Old != f.Name() {
			oldLexer = lexerFor(f.Old, size)
		}
		for _, h := range f.Hunks {
			var before, after []string
			removes := false
			for _, l := range h.Lines {
				switch l.Kind {
				case ' ':
					before = append(before, l.Text)
					after = append(after, l.Text)
				case '-':
					before = append(before, l.Text)
					removes = true
				case '+':
					after = append(after, l.Text)
				}
			}
			newHTML := highlightLines(newLexer, after)
			var oldHTML []template.HTML
			if removes {
				oldHTML = highlightLines(oldLexer, before)
			}
			var o, n int
			for i := range h.Lines {
				l := &h.Lines[i]
				switch l.Kind {
				case ' ':
					l.HTML = newHTML[n]
					o++
					n++
				case '+':
					l.HTML = newHTML[n]
					n++
				case '-':
					l.HTML = oldHTML[o]
					o++
				default:
					l.HTML = template.HTML(template.HTMLEscapeString(l.Text))
				}
			}
		}
	}
}

// buildCSS joins the syntax themes with the site stylesheet.
func buildCSS() ([]byte, error) {
	var buf bytes.Buffer
	// Each theme is scoped to its scheme so that token colours one theme
	// leaves unset fall back to the page colour, not to the other theme.
	buf.WriteString("@media (prefers-color-scheme: light) {\n")
	if err := formatter.WriteCSS(&buf, styles.Get("github")); err != nil {
		return nil, err
	}
	buf.WriteString("}\n@media (prefers-color-scheme: dark) {\n")
	if err := formatter.WriteCSS(&buf, styles.Get("github-dark")); err != nil {
		return nil, err
	}
	buf.WriteString("}\n")
	site, err := assets.ReadFile("static/style.css")
	if err != nil {
		return nil, err
	}
	buf.Write(site)
	return buf.Bytes(), nil
}

// linkRewriter points relative links in a rendered document back into the
// repository: links go to the file view, images to the raw file. The roots
// are the URLs of the tree at the document's ref; dir is the directory the
// document sits in.
type linkRewriter struct {
	blobRoot, rawRoot, dir string
}

func (t linkRewriter) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Link:
			v.Destination = rewriteLink(v.Destination, t.blobRoot, t.dir)
		case *ast.Image:
			v.Destination = rewriteLink(v.Destination, t.rawRoot, t.dir)
		}
		return ast.WalkContinue, nil
	})
}

// rewriteLink resolves a relative link against dir inside root. A link that
// climbs above the top of the repository lands on the top.
func rewriteLink(dest []byte, root, dir string) []byte {
	s := string(dest)
	if s == "" || s[0] == '#' || s[0] == '/' {
		return dest
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return dest
	}
	u.Path = path.Join(root, path.Join("/", dir, u.Path))
	return []byte(u.String())
}

// fenceRenderer colours fenced code blocks that name a language.
type fenceRenderer struct{}

func (fenceRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, renderFence)
}

func renderFence(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.FencedCodeBlock)
	var src strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		src.Write(seg.Value(source))
	}
	var lexer chroma.Lexer
	if lang := n.Language(source); len(lang) > 0 && src.Len() <= maxHighlight {
		if l := lexers.Get(string(lang)); l != nil {
			lexer = chroma.Coalesce(l)
		}
	}
	w.WriteString(`<pre class="chroma"><code>`)
	if src.Len() > 0 {
		for _, line := range highlightLines(lexer, splitLines(src.String())) {
			w.WriteString(string(line))
			w.WriteByte('\n')
		}
	}
	w.WriteString("</code></pre>\n")
	return ast.WalkSkipChildren, nil
}

func isMarkdown(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// markdown renders a document that lives in dir. Raw HTML in the source is
// dropped.
func markdown(src []byte, blobRoot, rawRoot, dir string) (template.HTML, error) {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithASTTransformers(util.Prioritized(linkRewriter{blobRoot, rawRoot, dir}, 100)),
		),
		goldmark.WithRendererOptions(
			renderer.WithNodeRenderers(util.Prioritized(fenceRenderer{}, 200)),
		),
	)
	var buf bytes.Buffer
	if err := md.Convert(src, &buf); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

// urlFor builds an absolute path from parts, escaping each segment. Empty
// parts are skipped; parts may themselves contain slashes.
func urlFor(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		for _, seg := range strings.Split(p, "/") {
			if seg == "" {
				continue
			}
			b.WriteByte('/')
			b.WriteString(url.PathEscape(seg))
		}
	}
	if b.Len() == 0 {
		return "/"
	}
	return b.String()
}

func plural(n int64, unit string) string {
	if n == 1 {
		return "1 " + unit + " ago"
	}
	return fmt.Sprintf("%d %ss ago", n, unit)
}

func relTime(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int64(d/time.Minute), "minute")
	case d < 24*time.Hour:
		return plural(int64(d/time.Hour), "hour")
	case d < 30*24*time.Hour:
		return plural(int64(d/(24*time.Hour)), "day")
	case d < 365*24*time.Hour:
		return plural(int64(d/(30*24*time.Hour)), "month")
	}
	return plural(int64(d/(365*24*time.Hour)), "year")
}

func age(t time.Time) template.HTML {
	if t.IsZero() {
		return ""
	}
	return template.HTML(fmt.Sprintf(`<time datetime="%s" title="%s">%s</time>`,
		t.UTC().Format(time.RFC3339), t.Format("2006-01-02 15:04 -0700"), relTime(t)))
}

// clock shows the time of day, for lists already grouped by date.
func clock(t time.Time) template.HTML {
	if t.IsZero() {
		return ""
	}
	return template.HTML(fmt.Sprintf(`<time datetime="%s" title="%s">%s</time>`,
		t.UTC().Format(time.RFC3339), t.Format("2006-01-02 15:04 -0700"), t.Format("15:04")))
}

func humanSize(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func short(hash string) string {
	if len(hash) > 8 {
		return hash[:8]
	}
	return hash
}

// shellSafe holds the characters that need no quoting on a command line.
const shellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./@%+=:,-"

// shellQuote writes an argument the way it would be typed in a shell. It is
// only ever shown to the reader, as the git command a page corresponds to.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, shellSafe) == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isFullHash reports whether s is written like a complete commit hash.
func isFullHash(s string) bool {
	return len(s) == 40 && strings.Trim(s, "0123456789abcdef") == ""
}

// refName is how a ref is shown: branch and tag names as they are, a full
// commit hash shortened.
func refName(ref string) string {
	if isFullHash(ref) {
		return short(ref)
	}
	return ref
}

var funcs = template.FuncMap{
	"url":   urlFor,
	"age":   age,
	"size":  humanSize,
	"short": short,
	"ref":   refName,
	"date":  func(t time.Time) string { return t.Format("2 Jan 2006, 15:04 -0700") },
	"clock": clock,
	"num": func(n int) string {
		if n == 0 {
			return ""
		}
		return fmt.Sprint(n)
	},
}

func loadTemplates() (map[string]*template.Template, error) {
	pages := []string{"index", "summary", "tree", "blob", "blame", "log", "commit", "refs", "error"}
	out := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assets,
			"templates/layout.html", "templates/partials.html", "templates/"+p+".html")
		if err != nil {
			return nil, err
		}
		out[p] = t
	}
	return out, nil
}
