// gitglass is a small read-only web frontend for git repositories.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// buildVersion is set at link time by release builds:
//
//	go build -ldflags "-X main.buildVersion=v1.2.3"
var buildVersion string

// version reports the release this binary was built from. Builds that do not
// set buildVersion fall back to what the Go toolchain recorded.
func version() string {
	if buildVersion != "" {
		return buildVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// minGit is the oldest git that understands "rev-parse --end-of-options",
// which every lookup of a user-supplied revision relies on.
var minGit = [2]int{2, 30}

// checkGit reports an error unless the installed git is recent enough.
func checkGit(gitPath string) error {
	out, err := exec.Command(gitPath, "version").Output()
	if err != nil {
		return fmt.Errorf("cannot run git: %w", err)
	}
	major, minor, ok := parseGitVersion(string(out))
	if !ok {
		return nil // an unusual build; let it try
	}
	if major < minGit[0] || major == minGit[0] && minor < minGit[1] {
		return fmt.Errorf("gitglass needs git %d.%d or newer, found %d.%d", minGit[0], minGit[1], major, minor)
	}
	return nil
}

// parseGitVersion reads the major and minor numbers out of "git version 2.43.0".
func parseGitVersion(s string) (major, minor int, ok bool) {
	f := strings.Fields(s)
	if len(f) < 3 {
		return 0, 0, false
	}
	parts := strings.SplitN(f[2], ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	title := flag.String("title", "gitglass", "site title")
	depth := flag.Int("depth", 3, "how many directory levels to search for repositories")
	maxGit := flag.Int("max-git", 4*runtime.NumCPU(), "requests that may run git at once; downloads and clones get half; 0 for no limit")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: gitglass [flags] [path]\n\n"+
			"Serves the git repositories found under path (default: current directory).\n"+
			"If path is itself a repository, only that repository is served.\n\n")
		flag.PrintDefaults()
	}
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("gitglass", version())
		return
	}

	root := "."
	if flag.NArg() > 0 {
		root = flag.Arg(0)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		log.Fatal(err)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		log.Fatalf("%s is not a directory", root)
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		log.Fatal("git not found in PATH")
	}
	if err := checkGit(gitPath); err != nil {
		log.Fatal(err)
	}

	s := &Server{root: root, title: *title, depth: *depth, gitPath: gitPath}
	s.limit(*maxGit)
	if gitDir(root) != "" {
		s.single = filepath.Base(root)
		s.root = filepath.Dir(root)
	}
	if s.tmpl, err = loadTemplates(); err != nil {
		log.Fatal(err)
	}
	if s.css, err = buildCSS(); err != nil {
		log.Fatal(err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	log.Printf("serving %s on http://%s", root, *addr)
	log.Fatal(srv.ListenAndServe())
}
