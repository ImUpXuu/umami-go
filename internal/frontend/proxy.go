// Package frontend serves the Next.js standalone build behind the Go API.
//
// The upstream umami image runs Next and the API as one process; the Go build
// keeps the API in Go and hosts the same Next standalone output in front of it:
//
//   - every /api/* request is answered by Go's own router (no proxying);
//   - /script.js and /recorder.js are served by Go so their CORS and cache
//     headers match next.config's `trackerHeaders`;
//   - everything else is reverse-proxied to the Next process, which still holds
//     the SSR pages and the unchanged Next routes for compat paths.
//
// BASE_PATH puts the whole app under a sub-path: the proxy strips it before
// forwarding, and Next is started with the same BASE_PATH so it emits matching
// asset URLs.
package frontend

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Tracker names served by Go rather than by Next.
const (
	ScriptPath   = "/script.js"
	RecorderPath = "/recorder.js"
)

// Server proxies non-API requests to Next.
type Server struct {
	proxy    *httputil.ReverseProxy
	root     string // standalone directory whose public/ holds the tracker scripts
	basePath string
}

// New builds a proxy to upstream. root is the standalone directory whose
// public/ folder holds script.js and recorder.js (empty disables the shortcut).
func New(upstream, root, basePath string) (*Server, error) {
	target, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = func(resp *http.Response) error {
		resp.Header.Del("Connection")
		// Go's headersMiddleware already merged the global header set for every
		// request, so the copy Next produced (it applies the same
		// next.config headers) would arrive twice. The reference emits each
		// once; drop the upstream duplicates and let Go's values stand.
		resp.Header.Del("Content-Security-Policy")
		resp.Header.Del("X-DNS-Prefetch-Control")
		resp.Header.Del("Strict-Transport-Security")
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("frontend unavailable\n"))
	}
	return &Server{proxy: proxy, root: root, basePath: strings.TrimRight(basePath, "/")}, nil
}

// IsAPIPath reports whether the request belongs to Go's API router.
func IsAPIPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, "/api/")
}

// ServeHTTP proxies one request. The caller has already routed /api/* to Go.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.basePath != "" {
		switch {
		case r.URL.Path == s.basePath:
			r.URL.Path = "/"
		case strings.HasPrefix(r.URL.Path, s.basePath+"/"):
			r.URL.Path = strings.TrimPrefix(r.URL.Path, s.basePath)
		}
	}
	if s.serveTracker(w, r) {
		return
	}
	s.proxy.ServeHTTP(w, r)
}

// serveTracker serves /script.js and /recorder.js from public/ with the header
// set next.config applies in production.
func (s *Server) serveTracker(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	var name string
	switch r.URL.Path {
	case ScriptPath:
		name = "script.js"
	case RecorderPath:
		name = "recorder.js"
	default:
		return false
	}
	if s.root == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(s.root, "public", name))
	if err != nil {
		return false
	}
	h := w.Header()
	h.Set("Content-Type", "application/javascript; charset=utf-8")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "public, max-age=86400, must-revalidate")
	_, _ = w.Write(data)
	return true
}
