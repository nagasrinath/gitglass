package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	scanInterval = 20 * time.Second
	pageSize     = 50
	maxBlob      = 2 << 20 // largest file rendered inline

	// How long a request may keep git running.
	pageTimeout     = 20 * time.Second
	streamTimeout   = 5 * time.Minute  // raw files and patches
	transferTimeout = 30 * time.Minute // archives and clones

	// busyWait is how long a request waits for a free slot before it is
	// told the server is busy.
	busyWait = 3 * time.Second
)

// robots keeps crawlers out of the pages that cost the most to make and
// multiply without end: every line's blame, every file as a download,
// every query string.
const robots = `User-agent: *
Allow: /-/style.css
Allow: /-/icon.svg
Disallow: /*/blame/
Disallow: /*/raw/
Disallow: /*/archive/
Disallow: /*.patch$
Disallow: /*?
`

type Server struct {
	root    string
	single  string // when set, the only repository served
	title   string
	depth   int
	gitPath string
	tmpl    map[string]*template.Template
	css     []byte

	// Slots for requests that run git. A nil channel means no limit.
	// Transfers (raw files, archives, patches, clones) can run for minutes
	// on a slow connection, so they draw from a pool of their own and
	// cannot keep pages from loading.
	pages     chan struct{}
	transfers chan struct{}
	wait      time.Duration    // overrides busyWait when set
	now       func() time.Time // overrides time.Now when set

	mu      sync.Mutex
	repos   []*Repo
	byName  map[string]*Repo
	scanned time.Time
}

// repositories returns the current repository list, rescanning the root
// when the cached list is stale.
func (s *Server) repositories() ([]*Repo, map[string]*Repo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.scanned) < scanInterval && s.repos != nil {
		return s.repos, s.byName
	}
	var repos []*Repo
	if s.single != "" {
		repos = []*Repo{newRepo(s.single, gitDir(filepath.Join(s.root, s.single)))}
	} else {
		repos = discover(s.root, s.depth)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, r := range repos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r.loadUpdated(ctx)
		}()
	}
	wg.Wait()
	sort.Slice(repos, func(i, j int) bool {
		return strings.ToLower(repos[i].Name) < strings.ToLower(repos[j].Name)
	})
	byName := make(map[string]*Repo, len(repos))
	for _, r := range repos {
		if _, dup := byName[r.Name]; !dup {
			byName[r.Name] = r
		}
	}
	s.repos, s.byName, s.scanned = repos, byName, time.Now()
	return repos, byName
}

// lookup finds the repository named by the longest prefix of the URL path
// and returns the remainder.
func (s *Server) lookup(urlPath string) (*Repo, string) {
	_, byName := s.repositories()
	segs := strings.Split(strings.Trim(urlPath, "/"), "/")
	for i := len(segs); i > 0; i-- {
		name := strings.Join(segs[:i], "/")
		r, ok := byName[name]
		if !ok {
			r, ok = byName[strings.TrimSuffix(name, ".git")]
		}
		if ok {
			return r, strings.Join(segs[i:], "/")
		}
	}
	return nil, ""
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func notFound(what string) error {
	return &httpError{http.StatusNotFound, what + " not found"}
}

// errEmpty is returned when a page needs a commit and the repository has none.
var errEmpty = errors.New("repository has no commits")

// limit sets how many requests may run git at once; n <= 0 lifts the limit.
func (s *Server) limit(n int) {
	if n <= 0 {
		s.pages, s.transfers = nil, nil
		return
	}
	s.pages = make(chan struct{}, n)
	s.transfers = make(chan struct{}, max(1, n/2))
}

// admit reserves a slot for a request that runs git, waiting a moment when
// the server is at its limit. The caller must call release when it is done.
func (s *Server) admit(ctx context.Context, transfer bool) (release func(), ok bool) {
	slots := s.pages
	if transfer {
		slots = s.transfers
	}
	if slots == nil {
		return func() {}, true
	}
	wait := s.wait
	if wait == 0 {
		wait = busyWait
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	case <-t.C:
	case <-ctx.Done():
	}
	return nil, false
}

// etagFor returns a validator for pages addressed by a full commit hash.
// What they show cannot change, but the relative dates and the branch menu
// around it do, so the validator also turns over every hour and whenever
// the binary does.
func (s *Server) etagFor(r *http.Request, action, arg string) string {
	switch action {
	case "tree", "blob", "blame", "commit":
	default:
		return ""
	}
	if first, _, _ := strings.Cut(arg, "/"); !isFullHash(first) {
		return ""
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	sum := sha256.Sum256([]byte(version() + "\x00" + string(s.css) + "\x00" +
		r.URL.RequestURI() + "\x00" + now().UTC().Format("2006010215")))
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/-/style.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Write(s.css)
		return
	case "/-/icon.svg", "/favicon.ico":
		icon, _ := assets.ReadFile("static/icon.svg")
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Write(icon)
		return
	case "/robots.txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		io.WriteString(w, robots)
		return
	case "/":
		s.page(w, r, s.index)
		return
	}
	// "." and ".." never name anything served here, and must not reach
	// git's HTTP backend as part of a path.
	for _, seg := range strings.Split(r.URL.Path, "/") {
		if seg == "." || seg == ".." {
			s.fail(w, nil, notFound("page"))
			return
		}
	}
	repo, rest := s.lookup(r.URL.Path)
	if repo == nil {
		s.fail(w, nil, notFound("repository"))
		return
	}
	action, arg, _ := strings.Cut(rest, "/")
	cloning := false
	switch action {
	case "info", "git-upload-pack", "HEAD", "objects":
		cloning = true
	case "git-receive-pack":
		http.Error(w, "this server is read-only", http.StatusForbidden)
		return
	}
	handlers := map[string]func(http.ResponseWriter, *http.Request, *Repo, string) error{
		"":        s.summary,
		"tree":    s.tree,
		"blob":    s.tree,
		"raw":     s.raw,
		"blame":   s.blame,
		"log":     s.log,
		"commit":  s.commit,
		"refs":    s.refs,
		"atom":    s.atom,
		"archive": s.archive,
	}
	h := handlers[action]
	if !cloning {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if h == nil {
			s.fail(w, repo, notFound("page"))
			return
		}
		if etag := s.etagFor(r, action, arg); etag != "" {
			if strings.Contains(r.Header.Get("If-None-Match"), etag) {
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "max-age=600")
		}
	}

	transfer := cloning || action == "raw" || action == "archive" ||
		action == "commit" && strings.HasSuffix(arg, ".patch")
	release, ok := s.admit(r.Context(), transfer)
	if !ok {
		if r.Context().Err() == nil {
			w.Header().Set("Retry-After", "5")
			s.fail(w, repo, &httpError{http.StatusServiceUnavailable, "the server is busy, try again shortly"})
		}
		return
	}
	defer release()

	if cloning {
		s.clone(w, r, repo, rest)
		return
	}
	err := h(w, r, repo, arg)
	if errors.Is(err, errEmpty) && (action == "tree" || action == "blob" || action == "log") {
		// Nothing to browse yet: say so instead of calling it missing.
		err = s.summary(w, r, repo, "")
	}
	if err != nil {
		s.fail(w, repo, err)
	}
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, h func(http.ResponseWriter, *http.Request) error) {
	if err := h(w, r); err != nil {
		s.fail(w, nil, err)
	}
}

// fail renders an error page. repo, when known, keeps the repository
// navigation on screen so the reader has somewhere to go.
func (s *Server) fail(w http.ResponseWriter, repo *Repo, err error) {
	code, msg := http.StatusInternalServerError, "something went wrong"
	var he *httpError
	switch {
	case errors.As(err, &he):
		code, msg = he.code, he.msg
	case errors.Is(err, errNotFound), errors.Is(err, errEmpty):
		code, msg = http.StatusNotFound, "not found"
	case errors.Is(err, context.Canceled):
		return
	default:
		log.Printf("error: %v", err)
	}
	data := map[string]any{"Title": msg, "Code": code, "Message": msg}
	if repo != nil {
		data["Repo"] = repo
	}
	// An error must not be cached as if it were the page.
	w.Header().Del("ETag")
	w.Header().Del("Cache-Control")
	s.render(w, code, "error", data)
}

func (s *Server) render(w http.ResponseWriter, code int, name string, data map[string]any) {
	data["Site"] = s.title
	for _, key := range []string{"Title", "Ref", "Tab"} {
		if _, ok := data[key]; !ok {
			data[key] = ""
		}
	}
	if data["Title"] == "" {
		data["Title"] = s.title
	}
	data["CSS"] = versioned("/-/style.css", s.css)
	icon, _ := assets.ReadFile("static/icon.svg")
	data["Icon"] = versioned("/-/icon.svg", icon)
	var buf bytes.Buffer
	if err := s.tmpl[name].Execute(&buf, data); err != nil {
		log.Printf("template %s: %v", name, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self' https: data:; base-uri 'none'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	w.WriteHeader(code)
	w.Write(buf.Bytes())
}

// versioned adds a query that changes with the content, so a new build is
// never shown with a cached stylesheet or icon.
func versioned(path string, content []byte) string {
	sum := sha256.Sum256(content)
	return path + "?v=" + hex.EncodeToString(sum[:4])
}

func timeout(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), pageTimeout)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) error {
	repos, _ := s.repositories()
	s.render(w, http.StatusOK, "index", map[string]any{"Repos": repos})
	return nil
}

// target is what a URL such as /repo/tree/<ref>/<path> points at.
type target struct {
	Ref  string // name as written in the URL
	Hash string
	Path string
	refs []Ref // every branch and tag, when they could be listed
}

// resolve splits "<ref>/<path>". Branch and tag names may contain slashes,
// so the longest matching ref name wins; anything else is treated as a
// revision in the first segment.
func (s *Server) resolve(ctx context.Context, repo *Repo, arg string) (target, error) {
	arg = strings.Trim(arg, "/")
	if arg == "" {
		arg = repo.Head(ctx)
		if arg == "" {
			return target{}, errEmpty
		}
	}
	t := target{}
	t.Ref, t.Path, _ = strings.Cut(arg, "/")
	if refs, err := repo.Refs(ctx); err == nil {
		t.refs = refs
		best := ""
		for _, ref := range refs {
			if len(ref.Name) > len(best) && (arg == ref.Name || strings.HasPrefix(arg, ref.Name+"/")) {
				best = ref.Name
			}
		}
		if best != "" {
			t.Ref = best
			t.Path = strings.TrimPrefix(strings.TrimPrefix(arg, best), "/")
		}
	}
	hash, err := repo.Resolve(ctx, t.Ref)
	if err != nil {
		return t, notFound("revision")
	}
	t.Hash = hash
	return t, nil
}

// refMenu offers the same page at another branch or tag.
type refMenu struct {
	Branches, Tags []refLink
}

type refLink struct {
	Name, URL string
	Current   bool
}

// maxMenuRefs keeps the menu short; the refs page lists everything.
const maxMenuRefs = 30

func newRefMenu(repo *Repo, action string, t target) *refMenu {
	if len(t.refs) == 0 {
		return nil
	}
	m := &refMenu{}
	for _, ref := range t.refs {
		list := &m.Branches
		if ref.IsTag {
			list = &m.Tags
		}
		if len(*list) < maxMenuRefs {
			*list = append(*list, refLink{ref.Name, urlFor(repo.Name, action, ref.Name, t.Path), ref.Name == t.Ref})
		}
	}
	return m
}

type crumb struct {
	Name string
	URL  string
}

func crumbs(repo *Repo, t target) []crumb {
	out := []crumb{{repo.Base(), urlFor(repo.Name, "tree", t.Ref)}}
	if t.Path == "" {
		return out
	}
	segs := strings.Split(t.Path, "/")
	for i, seg := range segs {
		action := "tree"
		if i == len(segs)-1 {
			action = "blob"
		}
		out = append(out, crumb{seg, urlFor(repo.Name, action, t.Ref, strings.Join(segs[:i+1], "/"))})
	}
	return out
}

type readme struct {
	Name string
	HTML template.HTML // rendered markdown
	Text string        // anything else
}

func isReadme(name string) bool {
	switch strings.ToLower(name) {
	case "readme.md", "readme.markdown", "readme", "readme.txt", "readme.rst", "readme.org":
		return true
	}
	return false
}

func (s *Server) readme(ctx context.Context, repo *Repo, t target, entries []Entry) *readme {
	for _, e := range entries {
		if e.Type != "blob" || !isReadme(e.Name) || e.Size > maxBlob {
			continue
		}
		p := path.Join(t.Path, e.Name)
		src, err := repo.Blob(ctx, t.Hash, p)
		if err != nil || !utf8.Valid(src) {
			continue
		}
		rm := &readme{Name: e.Name}
		if isMarkdown(e.Name) {
			html, err := markdown(src,
				urlFor(repo.Name, "blob", t.Ref), urlFor(repo.Name, "raw", t.Ref), t.Path)
			if err == nil {
				rm.HTML = html
				return rm
			}
		}
		rm.Text = string(src)
		return rm
	}
	return nil
}

func cloneURL(r *http.Request, repo *Repo) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + urlFor(repo.Name)
}

func (s *Server) summary(w http.ResponseWriter, r *http.Request, repo *Repo, _ string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	data := map[string]any{"Title": repo.Name, "Repo": repo, "Tab": "summary", "Cmd": "git clone " + cloneURL(r, repo)}
	head := repo.Head(ctx)
	if head == "" {
		data["Empty"] = true
		s.render(w, http.StatusOK, "summary", data)
		return nil
	}
	t, err := s.resolve(ctx, repo, head)
	if err != nil {
		return err
	}
	commits, err := repo.Log(ctx, t.Hash, "", "", 0, 8)
	if err != nil {
		return err
	}
	data["Commits"] = commits
	data["Decor"] = decorations(t.refs)
	var branches, tags int
	for _, ref := range t.refs {
		if ref.IsTag {
			tags++
		} else {
			branches++
		}
	}
	entries, _ := repo.Tree(ctx, t.Hash, "")
	data["Ref"] = t.Ref
	data["Branches"] = branches
	data["Tags"] = tags
	data["Readme"] = s.readme(ctx, repo, t, entries)
	s.render(w, http.StatusOK, "summary", data)
	return nil
}

func (s *Server) tree(w http.ResponseWriter, r *http.Request, repo *Repo, arg string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	t, err := s.resolve(ctx, repo, arg)
	if err != nil {
		return err
	}
	typ, err := repo.Type(ctx, t.Hash, t.Path)
	if err != nil {
		return notFound("path")
	}
	data := map[string]any{
		"Title": path.Join(repo.Name, t.Path), "Repo": repo, "Tab": "tree",
		"Ref": t.Ref, "Hash": t.Hash, "Path": t.Path, "Crumbs": crumbs(repo, t),
	}
	if last, err := repo.Log(ctx, t.Hash, t.Path, "", 0, 1); err == nil && len(last) > 0 {
		data["Last"] = last[0]
	}
	data["History"] = urlFor(repo.Name, "log", t.Ref, t.Path)
	if typ == "blob" {
		data["Switch"] = newRefMenu(repo, "blob", t)
		data["Cmd"] = "git show " + shellQuote(refName(t.Ref)+":"+t.Path)
		return s.blob(ctx, w, repo, t, data, r.URL.Query().Has("plain"))
	}
	data["Switch"] = newRefMenu(repo, "tree", t)
	data["Cmd"] = "git ls-tree " + shellQuote(refName(t.Ref))
	if t.Path != "" {
		data["Cmd"] = data["Cmd"].(string) + " " + shellQuote(t.Path+"/")
	}
	entries, err := repo.Tree(ctx, t.Hash, t.Path)
	if err != nil {
		return notFound("path")
	}
	if t.Path != "" {
		data["Parent"] = urlFor(repo.Name, "tree", t.Ref, path.Dir(t.Path))
	}
	data["Entries"] = entries
	data["Readme"] = s.readme(ctx, repo, t, entries)
	s.render(w, http.StatusOK, "tree", data)
	return nil
}

var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".svg": "image/svg+xml",
}

func isBinary(b []byte) bool {
	if len(b) > 8000 {
		b = b[:8000]
	}
	return bytes.IndexByte(b, 0) >= 0
}

// blob shows one file. Markdown is rendered unless plain asks for its source.
func (s *Server) blob(ctx context.Context, w http.ResponseWriter, repo *Repo, t target, data map[string]any, plain bool) error {
	size, err := repo.Size(ctx, t.Hash, t.Path)
	if err != nil {
		return notFound("file")
	}
	data["Size"] = size
	data["Raw"] = urlFor(repo.Name, "raw", t.Ref, t.Path)
	if t.Ref != t.Hash {
		data["Permalink"] = urlFor(repo.Name, "blob", t.Hash, t.Path)
	}
	data["Blame"] = urlFor(repo.Name, "blame", t.Ref, t.Path)
	_, isImage := imageTypes[strings.ToLower(path.Ext(t.Path))]
	switch {
	case isImage:
		data["Image"] = true
	case size > maxBlob:
		data["Note"] = "This file is too large to display"
	default:
		src, err := repo.Blob(ctx, t.Hash, t.Path)
		if err != nil {
			return err
		}
		if isBinary(src) {
			data["Note"] = "Binary file"
			break
		}
		if len(src) == 0 {
			data["Note"] = "This file is empty"
			break
		}
		code := highlight(path.Base(t.Path), src)
		data["Lines"] = len(code)
		self := urlFor(repo.Name, "blob", t.Ref, t.Path)
		if isMarkdown(t.Path) && !plain && utf8.Valid(src) {
			prose, err := markdown(src,
				urlFor(repo.Name, "blob", t.Ref), urlFor(repo.Name, "raw", t.Ref), path.Dir(t.Path))
			if err == nil {
				data["Prose"] = prose
				data["Source"] = self + "?plain=1"
				break
			}
		}
		if isMarkdown(t.Path) {
			data["Rendered"] = self
		}
		data["Code"] = code
	}
	s.render(w, http.StatusOK, "blob", data)
	return nil
}

func (s *Server) blame(w http.ResponseWriter, r *http.Request, repo *Repo, arg string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	t, err := s.resolve(ctx, repo, arg)
	if err != nil {
		return err
	}
	if typ, err := repo.Type(ctx, t.Hash, t.Path); err != nil || typ != "blob" {
		return notFound("file")
	}
	size, err := repo.Size(ctx, t.Hash, t.Path)
	if err != nil {
		return notFound("file")
	}
	data := map[string]any{
		"Title": path.Join(repo.Name, t.Path) + " blame", "Repo": repo, "Tab": "tree",
		"Ref": t.Ref, "Path": t.Path, "Crumbs": crumbs(repo, t), "Size": size,
		"File": urlFor(repo.Name, "blob", t.Ref, t.Path),
		"Cmd":  "git blame " + shellQuote(refName(t.Ref)) + " -- " + shellQuote(t.Path),
	}
	data["Switch"] = newRefMenu(repo, "blame", t)
	if size > maxBlob {
		data["Note"] = "This file is too large to blame"
	} else if lines, err := repo.Blame(ctx, t.Hash, t.Path); err != nil {
		return err
	} else {
		texts := make([]string, len(lines))
		for i, l := range lines {
			texts[i] = l.Text
		}
		html := highlightLines(lexerFor(path.Base(t.Path), int(size)), texts)
		rows := make([]blameRow, len(lines))
		for i, l := range lines {
			rows[i] = blameRow{l, html[i]}
		}
		data["Lines"] = rows
	}
	s.render(w, http.StatusOK, "blame", data)
	return nil
}

// blameRow is a blamed line with its syntax colouring.
type blameRow struct {
	BlameLine
	HTML template.HTML
}

func (s *Server) raw(w http.ResponseWriter, r *http.Request, repo *Repo, arg string) error {
	ctx, cancel := context.WithTimeout(r.Context(), streamTimeout)
	defer cancel()
	t, err := s.resolve(ctx, repo, arg)
	if err != nil {
		return err
	}
	if typ, err := repo.Type(ctx, t.Hash, t.Path); err != nil || typ != "blob" {
		return notFound("file")
	}
	out, wait, err := repo.stream(ctx, "cat-file", "blob", object(t.Hash, t.Path))
	if err != nil {
		return err
	}
	defer wait()
	ctype, ok := imageTypes[strings.ToLower(path.Ext(t.Path))]
	if !ok {
		head, _ := out.Peek(8000)
		ctype = "text/plain; charset=utf-8"
		if isBinary(head) {
			ctype = "application/octet-stream"
		}
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	if t.Ref == t.Hash {
		// A full commit hash always names the same content.
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	// Repository content is untrusted: never let it run as a document.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	io.Copy(w, out)
	return nil
}

func (s *Server) log(w http.ResponseWriter, r *http.Request, repo *Repo, arg string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	t, err := s.resolve(ctx, repo, arg)
	if err != nil {
		return err
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("p"))
	if page < 1 {
		page = 1
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	commits, err := repo.Log(ctx, t.Hash, t.Path, query, (page-1)*pageSize, pageSize+1)
	if err != nil {
		return err
	}
	base := urlFor(repo.Name, "log", t.Ref, t.Path)
	link := func(p int) string {
		v := url.Values{}
		if query != "" {
			v.Set("q", query)
		}
		if p > 1 {
			v.Set("p", strconv.Itoa(p))
		}
		if len(v) == 0 {
			return base
		}
		return base + "?" + v.Encode()
	}
	cmd := "git log"
	if query != "" {
		cmd += " -i -F --grep=" + shellQuote(query)
	}
	cmd += " " + shellQuote(refName(t.Ref))
	if t.Path != "" {
		cmd += " -- " + shellQuote(t.Path)
	}
	data := map[string]any{
		"Title": repo.Name + " log", "Repo": repo, "Tab": "log",
		"Ref": t.Ref, "Path": t.Path, "Query": query, "Action": base,
		"Switch": newRefMenu(repo, "log", t), "Cmd": cmd,
		// The rail joins commits into a line of history. Search results are
		// not neighbours, so they get no line.
		"Rail": query == "",
	}
	if len(commits) > pageSize {
		commits = commits[:pageSize]
		data["Older"] = link(page + 1)
	}
	if page > 1 {
		data["Newer"] = link(page - 1)
	}
	data["Groups"] = groupByDay(commits)
	data["Decor"] = decorations(t.refs)
	s.render(w, http.StatusOK, "log", data)
	return nil
}

func (s *Server) commit(w http.ResponseWriter, r *http.Request, repo *Repo, arg string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	arg = strings.Trim(arg, "/")
	if rev, ok := strings.CutSuffix(arg, ".patch"); ok {
		return s.patch(w, r, repo, rev)
	}
	hash, err := repo.Resolve(ctx, arg)
	if err != nil {
		return notFound("commit")
	}
	commits, err := repo.Log(ctx, hash, "", "", 0, 1)
	if err != nil || len(commits) == 0 {
		return notFound("commit")
	}
	diff, err := repo.Diff(ctx, hash)
	if err != nil {
		return err
	}
	highlightDiff(diff)
	s.render(w, http.StatusOK, "commit", map[string]any{
		"Title": commits[0].Subject, "Repo": repo, "Tab": "log",
		"Commit": commits[0], "Diff": diff, "Cmd": "git show " + short(hash),
	})
	return nil
}

func (s *Server) refs(w http.ResponseWriter, r *http.Request, repo *Repo, _ string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	refs, err := repo.Refs(ctx)
	if err != nil {
		return err
	}
	var branches, tags []Ref
	for _, ref := range refs {
		if ref.IsTag {
			tags = append(tags, ref)
		} else {
			branches = append(branches, ref)
		}
	}
	s.render(w, http.StatusOK, "refs", map[string]any{
		"Title": repo.Name + " refs", "Repo": repo, "Tab": "refs",
		"Branches": branches, "Tags": tags, "Head": repo.Head(ctx),
	})
	return nil
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		}
		return '-'
	}, s)
}

// archive serves /repo/archive/<ref>.tar.gz and .zip.
func (s *Server) archive(w http.ResponseWriter, r *http.Request, repo *Repo, arg string) error {
	ctx, cancel := context.WithTimeout(r.Context(), transferTimeout)
	defer cancel()
	var format, ctype string
	switch {
	case strings.HasSuffix(arg, ".tar.gz"):
		format, ctype = "tar.gz", "application/gzip"
	case strings.HasSuffix(arg, ".zip"):
		format, ctype = "zip", "application/zip"
	default:
		return notFound("archive")
	}
	rev := strings.TrimSuffix(arg, "."+format)
	hash, err := repo.Resolve(ctx, rev)
	if err != nil {
		return notFound("revision")
	}
	name := safeName(repo.Base() + "-" + rev)
	out, wait, err := repo.stream(ctx, "archive", "--format="+format, "--prefix="+name+"/", hash)
	if err != nil {
		return err
	}
	defer wait()
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+"."+format+`"`)
	io.Copy(w, out)
	return nil
}

// clone hands read-only smart HTTP requests to git-http-backend.
func (s *Server) clone(w http.ResponseWriter, r *http.Request, repo *Repo, rest string) {
	if svc := r.URL.Query().Get("service"); svc != "" && svc != "git-upload-pack" {
		http.Error(w, "this server is read-only", http.StatusForbidden)
		return
	}
	// The CGI handler stops git when it can no longer read the request or
	// write the response, so a deadline on the connection bounds a clone.
	// Recorders used in tests do not support deadlines; that is fine.
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(transferTimeout)
	rc.SetReadDeadline(deadline)
	rc.SetWriteDeadline(deadline)
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + repo.Path + "/" + rest
	h := &cgi.Handler{
		Path: s.gitPath,
		Args: []string{"http-backend"},
		Dir:  s.root,
		Env: []string{
			"GIT_PROJECT_ROOT=" + s.root,
			"GIT_HTTP_EXPORT_ALL=1",
		},
	}
	h.ServeHTTP(w, r2)
}

// commitGroup is a run of commits made on the same day.
type commitGroup struct {
	Day     string
	Commits []Commit
}

func groupByDay(commits []Commit) []commitGroup {
	var groups []commitGroup
	for _, c := range commits {
		day := c.When.Format("2 January 2006")
		if n := len(groups); n == 0 || groups[n-1].Day != day {
			groups = append(groups, commitGroup{Day: day})
		}
		g := &groups[len(groups)-1]
		g.Commits = append(g.Commits, c)
	}
	return groups
}

// decorations maps commit hashes to the branches and tags pointing at them.
func decorations(refs []Ref) map[string][]Ref {
	m := make(map[string][]Ref)
	for _, ref := range refs {
		m[ref.Hash] = append(m[ref.Hash], ref)
	}
	return m
}

// patch serves /repo/commit/<rev>.patch, ready for "git am".
func (s *Server) patch(w http.ResponseWriter, r *http.Request, repo *Repo, rev string) error {
	ctx, cancel := context.WithTimeout(r.Context(), streamTimeout)
	defer cancel()
	hash, err := repo.Resolve(ctx, rev)
	if err != nil {
		return notFound("commit")
	}
	out, wait, err := repo.stream(ctx, "format-patch", "-1", "--stdout", "--no-ext-diff", "--no-textconv", hash)
	if err != nil {
		return err
	}
	defer wait()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	io.Copy(w, out)
	return nil
}

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title   string      `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomEntry struct {
	Title   string   `xml:"title"`
	ID      string   `xml:"id"`
	Updated string   `xml:"updated"`
	Author  string   `xml:"author>name"`
	Link    atomLink `xml:"link"`
	Content string   `xml:"content"`
}

// atom serves a feed of the latest commits on the default branch.
func (s *Server) atom(w http.ResponseWriter, r *http.Request, repo *Repo, _ string) error {
	ctx, cancel := timeout(r)
	defer cancel()
	t, err := s.resolve(ctx, repo, "")
	if err != nil {
		return err
	}
	commits, err := repo.Log(ctx, t.Hash, "", "", 0, 30)
	if err != nil {
		return err
	}
	base := cloneURL(r, repo)
	feed := atomFeed{
		Title: repo.Name,
		ID:    base,
		Links: []atomLink{{Href: base}, {Rel: "self", Href: base + "/atom"}},
	}
	for _, c := range commits {
		link := base + "/commit/" + c.Hash
		content := c.Subject
		if c.Body != "" {
			content += "\n\n" + c.Body
		}
		feed.Entries = append(feed.Entries, atomEntry{
			Title: c.Subject, ID: link, Updated: c.When.UTC().Format(time.RFC3339),
			Author: c.Author, Link: atomLink{Href: link}, Content: content,
		})
	}
	if len(feed.Entries) > 0 {
		feed.Updated = feed.Entries[0].Updated
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	io.WriteString(w, xml.Header)
	return xml.NewEncoder(w).Encode(feed)
}
