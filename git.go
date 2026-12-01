package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

var errNotFound = errors.New("not found")

// maxOutput caps how much of a git command's output is buffered in memory.
const maxOutput = 32 << 20

type Repo struct {
	Name    string // URL name, relative to the root, without ".git"
	Path    string // on-disk path relative to the root
	Dir     string // absolute git directory
	Desc    string
	Updated time.Time
}

func (r *Repo) Group() string {
	if i := strings.LastIndex(r.Name, "/"); i >= 0 {
		return r.Name[:i]
	}
	return ""
}

func (r *Repo) Base() string {
	return r.Name[strings.LastIndex(r.Name, "/")+1:]
}

type Commit struct {
	Hash      string
	Parents   []string
	Author    string
	Email     string
	When      time.Time
	Committer string
	Committed time.Time
	Subject   string
	Body      string
}

type Ref struct {
	Name    string
	Hash    string // commit the ref points at (tags are peeled)
	IsTag   bool
	When    time.Time
	Subject string
}

type Entry struct {
	Mode string
	Type string // blob, tree, commit (submodule)
	Hash string
	Size int64
	Name string
}

func (e Entry) IsDir() bool       { return e.Type == "tree" }
func (e Entry) IsSubmodule() bool { return e.Type == "commit" }
func (e Entry) IsLink() bool      { return e.Mode == "120000" }
func (e Entry) IsExec() bool      { return e.Mode == "100755" }

func (r *Repo) command(ctx context.Context, args ...string) *exec.Cmd {
	full := append([]string{
		"--git-dir=" + r.Dir,
		"--no-pager",
		"--no-optional-locks",
		"--literal-pathspecs",
		"-c", "core.quotePath=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd
}

// limited runs git and returns at most max bytes of output, reporting
// whether the output was cut short.
func (r *Repo) limited(ctx context.Context, max int64, args ...string) ([]byte, bool, error) {
	cmd := r.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, rerr := io.ReadAll(io.LimitReader(out, max+1))
	truncated := int64(len(data)) > max
	if truncated {
		data = data[:max]
		cmd.Process.Kill()
		cmd.Wait()
		return data, true, nil
	}
	if err := cmd.Wait(); err != nil {
		return nil, false, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return data, false, rerr
}

func (r *Repo) git(ctx context.Context, args ...string) ([]byte, error) {
	out, truncated, err := r.limited(ctx, maxOutput, args...)
	if err == nil && truncated {
		err = fmt.Errorf("git %s: output too large", args[0])
	}
	return out, err
}

// stream starts git and hands back its stdout. The caller must call the
// returned function once it is done reading.
func (r *Repo) stream(ctx context.Context, args ...string) (*bufio.Reader, func() error, error) {
	cmd := r.command(ctx, args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return bufio.NewReaderSize(out, 32<<10), cmd.Wait, nil
}

// Resolve turns a revision into a commit hash.
func (r *Repo) Resolve(ctx context.Context, rev string) (string, error) {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", errNotFound
	}
	out, err := r.git(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", errNotFound
	}
	return strings.TrimSpace(string(out)), nil
}

// Head returns the short name of the default branch, or "" for a repository
// without commits.
func (r *Repo) Head(ctx context.Context) string {
	if out, err := r.git(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		name := strings.TrimSpace(string(out))
		if _, err := r.Resolve(ctx, "refs/heads/"+name); err == nil {
			return name
		}
	}
	refs, _ := r.Refs(ctx)
	for _, ref := range refs {
		if !ref.IsTag {
			return ref.Name
		}
	}
	if _, err := r.Resolve(ctx, "HEAD"); err == nil {
		return "HEAD"
	}
	return ""
}

// Refs lists branches and tags, newest first.
func (r *Repo) Refs(ctx context.Context) ([]Ref, error) {
	out, err := r.git(ctx, "for-each-ref", "--sort=-creatordate",
		"--format=%(refname)%00%(objectname)%00%(*objectname)%00%(creatordate:unix)%00%(contents:subject)",
		"refs/heads", "refs/tags")
	if err != nil {
		return nil, err
	}
	var refs []Ref
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		f := strings.Split(line, "\x00")
		if len(f) < 5 {
			continue
		}
		ref := Ref{Hash: f[1], Subject: f[4]}
		if f[2] != "" {
			ref.Hash = f[2]
		}
		if name, ok := strings.CutPrefix(f[0], "refs/tags/"); ok {
			ref.Name, ref.IsTag = name, true
		} else {
			ref.Name = strings.TrimPrefix(f[0], "refs/heads/")
		}
		if n, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			ref.When = time.Unix(n, 0)
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

const logFormat = "--format=%H%x00%P%x00%an%x00%ae%x00%at%x00%cn%x00%ct%x00%s%x00%b%x1e"

// Log returns up to n commits reachable from rev, optionally limited to a path.
// A non-empty grep keeps only commits whose message contains it.
func (r *Repo) Log(ctx context.Context, rev, path, grep string, skip, n int) ([]Commit, error) {
	args := []string{"log", logFormat, "--skip=" + strconv.Itoa(skip), "-n", strconv.Itoa(n)}
	if grep != "" {
		args = append(args, "--grep="+grep, "--fixed-strings", "--regexp-ignore-case")
	}
	args = append(args, "--end-of-options", rev, "--")
	if path != "" {
		args = append(args, path)
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, rec := range strings.Split(string(out), "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x00")
		if len(f) < 9 {
			continue
		}
		c := Commit{Hash: f[0], Parents: strings.Fields(f[1]), Author: f[2], Email: f[3],
			Committer: f[5], Subject: f[7], Body: strings.TrimSpace(f[8])}
		if n, err := strconv.ParseInt(f[4], 10, 64); err == nil {
			c.When = time.Unix(n, 0)
		}
		if n, err := strconv.ParseInt(f[6], 10, 64); err == nil {
			c.Committed = time.Unix(n, 0)
		}
		commits = append(commits, c)
	}
	return commits, nil
}

func object(hash, path string) string {
	if path == "" {
		return hash + "^{tree}"
	}
	return hash + ":" + path
}

// Type reports whether the path at a commit is a "tree" or a "blob".
func (r *Repo) Type(ctx context.Context, hash, path string) (string, error) {
	out, err := r.git(ctx, "cat-file", "-t", object(hash, path))
	if err != nil {
		return "", errNotFound
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *Repo) Size(ctx context.Context, hash, path string) (int64, error) {
	out, err := r.git(ctx, "cat-file", "-s", object(hash, path))
	if err != nil {
		return 0, errNotFound
	}
	return strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
}

func (r *Repo) Blob(ctx context.Context, hash, path string) ([]byte, error) {
	return r.git(ctx, "cat-file", "blob", object(hash, path))
}

// Tree lists a directory, directories first.
func (r *Repo) Tree(ctx context.Context, hash, path string) ([]Entry, error) {
	out, err := r.git(ctx, "ls-tree", "-z", "-l", object(hash, path))
	if err != nil {
		return nil, errNotFound
	}
	var entries []Entry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) < 4 {
			continue
		}
		e := Entry{Mode: f[0], Type: f[1], Hash: f[2], Name: name}
		e.Size, _ = strconv.ParseInt(f[3], 10, 64)
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].IsDir() && !entries[j].IsDir()
	})
	return entries, nil
}

// --- blame ---

type BlameLine struct {
	Hash    string
	Author  string
	Summary string
	When    time.Time
	First   bool // first line of a run attributed to one commit
	N       int
	Text    string
}

// Blame attributes each line of a file to the commit that last changed it.
func (r *Repo) Blame(ctx context.Context, hash, path string) ([]BlameLine, error) {
	out, err := r.git(ctx, "blame", "--porcelain", "--no-textconv", hash, "--", path)
	if err != nil {
		return nil, err
	}
	return parseBlame(string(out)), nil
}

func parseBlame(s string) []BlameLine {
	type meta struct {
		author, summary string
		when            time.Time
	}
	metas := map[string]*meta{}
	var lines []BlameLine
	var cur string
	var n int
	var first bool
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if text, ok := strings.CutPrefix(line, "\t"); ok {
			m := metas[cur]
			if m == nil {
				continue // a line before any commit header: not git's output
			}
			lines = append(lines, BlameLine{Hash: cur, Author: m.author, Summary: m.summary,
				When: m.when, First: first, N: n, Text: text})
			continue
		}
		key, val, _ := strings.Cut(line, " ")
		if len(key) >= 40 && strings.Trim(key, "0123456789abcdef") == "" {
			f := strings.Fields(val)
			cur, first = key, len(f) == 3
			if len(f) >= 2 {
				n, _ = strconv.Atoi(f[1])
			}
			if metas[cur] == nil {
				metas[cur] = &meta{}
			}
			continue
		}
		m := metas[cur]
		if m == nil {
			continue
		}
		switch key {
		case "author":
			m.author = val
		case "summary":
			m.summary = val
		case "author-time":
			if t, err := strconv.ParseInt(val, 10, 64); err == nil {
				m.when = time.Unix(t, 0)
			}
		}
	}
	return lines
}

// --- diffs ---

type Diff struct {
	Files     []*DiffFile
	Adds      int
	Dels      int
	Truncated bool
}

type DiffFile struct {
	Old, New string
	Status   string // added, deleted, renamed, modified
	Binary   bool
	Adds     int
	Dels     int
	Hunks    []*Hunk

	// Plus and Minus draw the file's share of the change the way
	// "git diff --stat" does: +++++-----
	Plus, Minus string
}

func (f *DiffFile) Name() string {
	if f.New != "" {
		return f.New
	}
	return f.Old
}

// Changes is the number of lines added or removed.
func (f *DiffFile) Changes() int { return f.Adds + f.Dels }

type Hunk struct {
	Header string
	Lines  []DiffLine
}

type DiffLine struct {
	Kind     byte // ' ', '+', '-', or '\\'
	Old, New int
	Text     string
	HTML     template.HTML // Text with syntax colouring, set by highlightDiff
}

func (l DiffLine) Class() string {
	switch l.Kind {
	case '+':
		return "add"
	case '-':
		return "del"
	case '\\':
		return "meta"
	}
	return "ctx"
}

const maxDiff = 1 << 20

// Diff returns the changes a commit introduced relative to its first parent.
func (r *Repo) Diff(ctx context.Context, hash string) (*Diff, error) {
	out, truncated, err := r.limited(ctx, maxDiff, "show", "--format=", "--patch", "--first-parent",
		"-M", "--no-ext-diff", "--no-textconv", "--no-color", "--end-of-options", hash)
	if err != nil {
		return nil, err
	}
	if truncated {
		// Drop the partial last line.
		if i := bytes.LastIndexByte(out, '\n'); i >= 0 {
			out = out[:i]
		}
	}
	d := parseDiff(string(out))
	d.Truncated = truncated
	return d, nil
}

func parseDiff(s string) *Diff {
	d := &Diff{}
	var file *DiffFile
	var hunk *Hunk
	var oldN, newN int
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if hunk != nil && line != "" && strings.IndexByte(" +-\\", line[0]) >= 0 {
			dl := DiffLine{Kind: line[0], Text: line[1:]}
			switch line[0] {
			case ' ':
				dl.Old, dl.New = oldN, newN
				oldN++
				newN++
			case '+':
				dl.New = newN
				newN++
				file.Adds++
			case '-':
				dl.Old = oldN
				oldN++
				file.Dels++
			case '\\':
				dl.Text = strings.TrimSpace(line[1:])
			}
			hunk.Lines = append(hunk.Lines, dl)
			continue
		}
		hunk = nil
		if rest, ok := strings.CutPrefix(line, "diff --git "); ok {
			file = &DiffFile{Status: "modified"}
			file.Old, file.New = splitDiffHeader(rest)
			d.Files = append(d.Files, file)
			continue
		}
		if file == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "@@"):
			hunk = &Hunk{Header: line}
			oldN, newN = parseHunkHeader(line)
			file.Hunks = append(file.Hunks, hunk)
		case strings.HasPrefix(line, "new file mode"):
			file.Status = "added"
		case strings.HasPrefix(line, "deleted file mode"):
			file.Status = "deleted"
		case strings.HasPrefix(line, "rename from "):
			file.Status = "renamed"
			file.Old = strings.TrimPrefix(line, "rename from ")
		case strings.HasPrefix(line, "rename to "):
			file.New = strings.TrimPrefix(line, "rename to ")
		case strings.HasPrefix(line, "--- "):
			file.Old = diffPath(line[4:], "a/")
		case strings.HasPrefix(line, "+++ "):
			file.New = diffPath(line[4:], "b/")
		case strings.HasPrefix(line, "Binary files "), strings.HasPrefix(line, "GIT binary patch"):
			file.Binary = true
		}
	}
	for _, f := range d.Files {
		switch f.Status {
		case "added":
			f.Old = ""
		case "deleted":
			f.New = ""
		}
		d.Adds += f.Adds
		d.Dels += f.Dels
	}
	d.graph()
	return d
}

// statWidth is the longest diffstat graph, in characters.
const statWidth = 24

// graph draws each file's diffstat: one mark per changed line, scaled down
// once the busiest file would not fit in statWidth.
func (d *Diff) graph() {
	most := 0
	for _, f := range d.Files {
		most = max(most, f.Changes())
	}
	scale := func(n int) int {
		if n == 0 || most <= statWidth {
			return n
		}
		return 1 + n*(statWidth-1)/most
	}
	for _, f := range d.Files {
		f.Plus = strings.Repeat("+", scale(f.Adds))
		f.Minus = strings.Repeat("−", scale(f.Dels))
	}
}

// splitDiffHeader splits "a/x b/y". When the file was not renamed both
// halves are identical, which lets names containing spaces split cleanly.
func splitDiffHeader(rest string) (string, string) {
	if n := len(rest); n >= 5 && n%2 == 1 {
		half := (n - 1) / 2
		a, b := rest[:half], rest[half+1:]
		if rest[half] == ' ' && strings.HasPrefix(a, "a/") && strings.HasPrefix(b, "b/") && a[2:] == b[2:] {
			return a[2:], b[2:]
		}
	}
	if a, b, ok := strings.Cut(rest, " b/"); ok {
		return strings.TrimPrefix(a, "a/"), b
	}
	return rest, rest
}

func diffPath(s, prefix string) string {
	s = strings.TrimRight(s, "\t")
	if s == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(s, prefix)
}

// parseHunkHeader reads the starting line numbers out of "@@ -a,b +c,d @@".
func parseHunkHeader(line string) (int, int) {
	var oldN, newN int
	for _, f := range strings.Fields(line) {
		if len(f) < 2 {
			continue
		}
		num, _, _ := strings.Cut(f[1:], ",")
		n, err := strconv.Atoi(num)
		if err != nil {
			continue
		}
		switch f[0] {
		case '-':
			oldN = n
		case '+':
			newN = n
		}
	}
	return oldN, newN
}

// --- discovery ---

// gitDir returns the git directory for p, or "" if p is not a repository.
func gitDir(p string) string {
	if isGitDir(filepath.Join(p, ".git")) {
		return filepath.Join(p, ".git")
	}
	if isGitDir(p) {
		return p
	}
	return ""
}

func isGitDir(p string) bool {
	if st, err := os.Stat(filepath.Join(p, "HEAD")); err != nil || st.IsDir() {
		return false
	}
	for _, sub := range []string{"objects", "refs"} {
		if st, err := os.Stat(filepath.Join(p, sub)); err != nil || !st.IsDir() {
			return false
		}
	}
	return true
}

func newRepo(rel, dir string) *Repo {
	r := &Repo{Path: filepath.ToSlash(rel), Dir: dir}
	r.Name = strings.TrimSuffix(r.Path, ".git")
	if b, err := os.ReadFile(filepath.Join(dir, "description")); err == nil {
		desc := strings.TrimSpace(string(b))
		if !strings.HasPrefix(desc, "Unnamed repository") {
			r.Desc = desc
		}
	}
	return r
}

// discover finds repositories below root, up to depth levels deep.
func discover(root string, depth int) []*Repo {
	var repos []*Repo
	var walk func(dir, rel string, depth int)
	walk = func(dir, rel string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err != nil || !st.IsDir() {
				continue
			}
			sub := filepath.Join(rel, name)
			if gd := gitDir(p); gd != "" {
				repos = append(repos, newRepo(sub, gd))
			} else if depth > 1 {
				walk(p, sub, depth-1)
			}
		}
	}
	walk(root, "", depth)
	return repos
}

func (r *Repo) loadUpdated(ctx context.Context) {
	out, err := r.git(ctx, "for-each-ref", "--sort=-committerdate", "--count=1",
		"--format=%(committerdate:unix)", "refs/heads")
	if err != nil {
		return
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil {
		r.Updated = time.Unix(n, 0)
	}
}
