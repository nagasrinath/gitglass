package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// maxRequest bounds a fetch negotiation request, before and after
// decompression. It matches the default of git's own http.maxRequestBuffer.
const maxRequest = 10 << 20

// smartHTTP serves clones and fetches over git's smart HTTP protocol by
// running git upload-pack, as git-http-backend would. rest is "info/refs"
// or "git-upload-pack". Pushing, and git's old "dumb" protocol, are refused
// before this is reached.
func (s *Server) smartHTTP(w http.ResponseWriter, r *http.Request, repo *Repo, rest string) {
	// The deadlines bound how long a slow client can hold the connection;
	// the context in uploadPack bounds git. Recorders used in tests do not
	// support deadlines; that is fine.
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(transferTimeout)
	rc.SetReadDeadline(deadline)
	rc.SetWriteDeadline(deadline)

	proto := gitProtocol(r.Header.Get("Git-Protocol"))
	if rest == "info/refs" {
		switch svc := r.URL.Query().Get("service"); {
		case svc == "git-receive-pack":
			http.Error(w, "this server is read-only", http.StatusForbidden)
		case svc != "git-upload-pack":
			http.Error(w, "this server only speaks git's smart HTTP protocol", http.StatusForbidden)
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		default:
			// Protocol v2 announces itself; older versions expect the
			// service named first.
			preface := ""
			if !isV2(proto) {
				preface = pktLine("# service=git-upload-pack\n") + "0000"
			}
			s.uploadPack(w, r, repo, proto, nil, "application/x-git-upload-pack-advertisement", preface, "--advertise-refs")
		}
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Content-Type") != "application/x-git-upload-pack-request" {
		http.Error(w, "unsupported content type", http.StatusUnsupportedMediaType)
		return
	}
	body, err := readRequest(w, r)
	if err != nil {
		var he *httpError
		if errors.As(err, &he) {
			http.Error(w, he.msg, he.code)
		}
		return
	}
	s.uploadPack(w, r, repo, proto, bytes.NewReader(body), "application/x-git-upload-pack-result", "")
}

// readRequest reads a whole request body, inflating it if git compressed
// it. git-http-backend also reads the request in full before git
// upload-pack starts, so git never has to write while the client is still
// sending.
func readRequest(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var body io.Reader = http.MaxBytesReader(w, r.Body, maxRequest)
	switch r.Header.Get("Content-Encoding") {
	case "":
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, requestError(err)
		}
		defer zr.Close()
		body = zr
	default:
		return nil, &httpError{http.StatusUnsupportedMediaType, "unsupported content encoding"}
	}
	data, err := io.ReadAll(io.LimitReader(body, maxRequest+1))
	if err != nil {
		return nil, requestError(err)
	}
	if len(data) > maxRequest {
		return nil, &httpError{http.StatusRequestEntityTooLarge, "request too large"}
	}
	return data, nil
}

func requestError(err error) error {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return &httpError{http.StatusRequestEntityTooLarge, "request too large"}
	case errors.Is(err, context.Canceled), errors.Is(err, os.ErrDeadlineExceeded):
		return err // the client is gone; there is no one to answer
	}
	return &httpError{http.StatusBadRequest, "malformed request"}
}

// uploadPack runs git upload-pack in stateless mode and streams what it
// writes as the response, after preface.
func (s *Server) uploadPack(w http.ResponseWriter, r *http.Request, repo *Repo, proto string, stdin io.Reader, ctype, preface string, args ...string) {
	ctx, cancel := context.WithTimeout(r.Context(), transferTimeout)
	defer cancel()
	full := append([]string{"upload-pack", "--strict", "--stateless-rpc"}, args...)
	cmd := exec.CommandContext(ctx, s.gitPath, append(full, repo.Dir)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if proto != "" {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL="+proto)
	}
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out := &gitResponse{w: w, rc: http.NewResponseController(w), ctype: ctype, preface: preface}
	cmd.Stdout = out
	err := cmd.Run()
	if err == nil || r.Context().Err() != nil {
		return
	}
	log.Printf("error: git upload-pack %s: %v: %s", repo.Name, err, strings.TrimSpace(stderr.String()))
	if !out.started {
		http.Error(w, "something went wrong", http.StatusInternalServerError)
	}
}

// gitResponse writes git's output to the client. Headers go out with the
// first write, so a git that fails before writing anything can still be
// answered with an error status.
type gitResponse struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	ctype   string
	preface string
	started bool
}

func (g *gitResponse) Write(p []byte) (int, error) {
	if !g.started {
		g.started = true
		h := g.w.Header()
		// The same headers git-http-backend sends: nothing between here
		// and the client may keep a stale list of refs.
		h.Set("Content-Type", g.ctype)
		h.Set("Expires", "Fri, 01 Jan 1980 00:00:00 GMT")
		h.Set("Pragma", "no-cache")
		h.Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
		if _, err := io.WriteString(g.w, g.preface); err != nil {
			return 0, err
		}
	}
	n, err := g.w.Write(p)
	if err == nil {
		g.rc.Flush() // progress reaches the client as it happens
	}
	return n, err
}

// gitProtocol returns the Git-Protocol request header, which git hands to
// upload-pack as GIT_PROTOCOL, or "" when it is not plausibly one.
func gitProtocol(h string) string {
	if len(h) > 256 {
		return ""
	}
	for _, c := range h {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("=:._-", c)) {
			return ""
		}
	}
	return h
}

// isV2 reports whether a Git-Protocol value asks for protocol version 2,
// reading it the way git does: colon-separated items, any of them
// "version=2".
func isV2(proto string) bool {
	return slices.Contains(strings.Split(proto, ":"), "version=2")
}

// pktLine frames s as a git pkt-line: four hex digits of length, then s.
func pktLine(s string) string {
	const hex = "0123456789abcdef"
	n := len(s) + 4
	return string([]byte{hex[n>>12&15], hex[n>>8&15], hex[n>>4&15], hex[n&15]}) + s
}
