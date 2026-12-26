package webui

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// guard keeps other web pages out of the API. The server runs commands,
// so a request it did not get from its own page is refused:
//
//   - Cross-site requests. A page on any site the user has open can POST
//     to 127.0.0.1 — a text/plain body needs no CORS preflight — and
//     "!cmd" to /api/prompt ran a shell command. Browsers say where a
//     request came from (Sec-Fetch-Site, or Origin); anything but the
//     page's own origin is refused. A request with neither header is
//     not from a browser page (curl, a script the user runs) and passes.
//   - DNS rebinding. A hostile name that re-resolves to 127.0.0.1 makes
//     the attacker's page same-origin with the server, so the origin
//     check alone passes it. When the server listens on loopback only,
//     the Host must be a loopback name, which a rebound name is not, or
//     the one name JANETCODE_WEB_URL gives (tailscale serve, a proxy).
//
// The page itself (/, /static/) stays reachable from a link: opening it
// is not an action, and it can only act through the API, which is
// guarded.
func (s *server) guard(next http.Handler) http.Handler {
	loopback := loopbackAddr(s.opts.Addr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopback && !hostAllowed(r.Host) {
			http.Error(w, "forbidden: this server answers only to localhost", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/guest/") {
			// A guest link is its own credential, checked by its own
			// handler, which answers a short fixed list of routes. It is
			// decided before the owner-token check and never falls
			// through to the owner's routes.
			s.guestHandler(w, r)
			return
		}
		if guardsCrossSite(r) && crossSite(r) {
			http.Error(w, "forbidden: cross-site request", http.StatusForbidden)
			return
		}
		frameHeaders(w, r)
		if s.requireToken(w, r) {
			return
		}
		s.noteBase(r)
		next.ServeHTTP(w, r)
	})
}

// guardsCrossSite is whether r is an action or a read of the session, which
// no other page may make. Under /s/<n>/ that is everything but opening the
// page itself, from the upgrade of a websocket to a file a child serves.
func guardsCrossSite(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/s/") {
		_, rest, ok := splitLive(r.URL.Path)
		opening := ok && (rest == "" || rest == "/") && r.Method == http.MethodGet && r.Header.Get("Upgrade") == ""
		return !opening
	}
	return strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/events"
}

// noteBase remembers the scheme and host the owner reached the server by,
// which is where a guest link they make should point.
func (s *server) noteBase(r *http.Request) {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	b := scheme + "://" + r.Host
	if cur := s.base.Load(); cur == nil || *cur != b {
		s.base.Store(&b)
	}
}

// ownerBase is the front of a guest link: the address the owner last used.
func (s *server) ownerBase() string {
	if b := s.base.Load(); b != nil {
		return *b
	}
	return "http://" + s.opts.Addr
}

// frameHeaders says who may frame a response. The editor embed
// (editors/vscode) frames the page from a VS Code webview, with a
// SameSite=None cookie, so without this any site could frame it too and
// click through for the user. The only embedder is that webview: its
// document is on vscode-webview:, and frame-ancestors checks every
// ancestor, so the workbench around it (vscode-file: in the desktop app)
// is listed too. A VS Code served over http(s) (code-server, vscode.dev)
// is not allowed. Only loopback names may be framed at all, since that is
// where the embed cookie is issued; X-Frame-Options has no way to name
// the webview scheme, so it is sent only where nothing may frame.
func frameHeaders(w http.ResponseWriter, r *http.Request) {
	if loopbackHost(r.Host) {
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' vscode-webview: vscode-file:")
		return
	}
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
}

// crossSite reports whether a browser sent r from a page that is not
// this server's own.
func crossSite(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "":
	default: // same-site (another port on localhost counts), cross-site
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return true // "null" from a sandboxed frame or a file:// page
	}
	return !strings.EqualFold(u.Host, r.Host)
}

// loopbackAddr reports whether a listen address binds only loopback.
func loopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return isLoopbackName(host)
}

// loopbackHost reports whether a request's Host names this machine.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return isLoopbackName(strings.Trim(host, "[]"))
}

func isLoopbackName(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
