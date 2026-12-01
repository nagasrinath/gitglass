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
	"runtime/debug"
	"time"
)

// version reports the module version recorded at build time.
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	title := flag.String("title", "gitglass", "site title")
	depth := flag.Int("depth", 3, "how many directory levels to search for repositories")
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

	s := &Server{root: root, title: *title, depth: *depth, gitPath: gitPath}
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
	}
	log.Printf("serving %s on http://%s", root, *addr)
	log.Fatal(srv.ListenAndServe())
}
