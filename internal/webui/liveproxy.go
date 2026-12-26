// The proxy that serves a live session's page under /s/<n>/. guard has
// authenticated the owner exactly as for this server's own routes before
// anything here runs, for every method, stream and websocket. Only then is
// the request sent on, with the child's own token and none of the
// client's credentials.
package webui

import (
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// childTransport reaches children: never through a proxy from the
// environment, and with no limit on how long a stream may stay open.
var childTransport = &http.Transport{
	DialContext:        (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	DisableCompression: true,
	IdleConnTimeout:    30 * time.Second,
}

// splitLive splits /s/<n>/rest. n has one spelling; tail is "" when the
// path stops at the number.
func splitLive(p string) (n int, tail string, ok bool) {
	rest, ok := strings.CutPrefix(p, "/s/")
	if !ok {
		return 0, "", false
	}
	num, tail, slash := strings.Cut(rest, "/")
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || strconv.Itoa(n) != num {
		return 0, "", false
	}
	if slash {
		tail = "/" + tail
	}
	return n, tail, true
}

// liveRefused are the paths never sent to a child: guest links and their
// management, which a child does not offer, and the list of live sessions,
// which is this server's.
func liveRefused(p string) bool {
	return p == "/guest" || strings.HasPrefix(p, "/guest/") || p == "/api/guest" ||
		p == "/api/live" || strings.HasPrefix(p, "/api/live/") ||
		slices.Contains(strings.Split(p, "/"), "..")
}

func (s *server) liveProxy(w http.ResponseWriter, r *http.Request) {
	n, path, ok := splitLive(r.URL.Path)
	if !ok || liveRefused(path) {
		http.NotFound(w, r)
		return
	}
	s.live.mu.Lock()
	c := s.live.children[n]
	var proxy *httputil.ReverseProxy
	var why string
	if c != nil {
		proxy, why = c.proxy, c.status.Error
	}
	s.live.mu.Unlock()
	page := path == "/" && r.Method == http.MethodGet
	switch {
	case proxy == nil && (path == "" || page):
		goneLivePage(w, why)
		return
	case proxy == nil:
		http.Error(w, "that live session has stopped", http.StatusBadGateway)
		return
	case path == "":
		to := "/s/" + strconv.Itoa(n) + "/"
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	if page {
		giveClientCookie(w, r)
	}
	// The child answers to its own loopback name, so what it says about
	// framing is not about this server: guard's headers stand, except where
	// ownPolicy says otherwise.
	if ownPolicy(path) {
		w.Header().Del("Content-Security-Policy")
		w.Header().Del("X-Frame-Options")
	}
	proxy.ServeHTTP(w, r)
}

// ownPolicy is whether a child's answer carries a sandbox only it writes: a
// model's page, or a file to download.
func ownPolicy(path string) bool {
	return strings.HasPrefix(path, "/page/") || path == "/api/download"
}

// dropped are the request headers that carry the client's credentials or
// say where the browser is, which is this server and not the child.
var dropped = []string{
	"Cookie", "Authorization", "Proxy-Authorization", "Origin", "Referer",
	"Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Sec-Fetch-User",
}

// childProxy forwards to the child at addr. The target is fixed here:
// nothing in a request chooses where it goes.
func childProxy(n int, addr, token string) *httputil.ReverseProxy {
	prefix := "/s/" + strconv.Itoa(n)
	return &httputil.ReverseProxy{
		Transport:     childTransport,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		Rewrite: func(pr *httputil.ProxyRequest) {
			_, path, _ := splitLive(pr.In.URL.Path)
			q := pr.In.URL.Query()
			// The front's sign-in, never the child's business.
			q.Del("token")
			q.Del("ticket")
			pr.Out.URL = &url.URL{Scheme: "http", Host: addr, Path: path, RawQuery: q.Encode()}
			pr.Out.Host = addr
			for _, h := range dropped {
				pr.Out.Header.Del(h)
			}
			pr.Out.Header.Set("Authorization", "Bearer "+token)
			// Which browser this is, for the child's control lease.
			pr.Out.Header.Set(clientHeader, clientID(pr.In))
		},
		ModifyResponse: func(res *http.Response) error {
			scrubChildResponse(res.Header, prefix, res.Request.URL.Path)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "that live session is not answering", http.StatusBadGateway)
		},
	}
}

// scrubChildResponse keeps a child's answer inside its prefix: a cookie or
// a redirect would act on the whole origin, the front session included.
func scrubChildResponse(h http.Header, prefix, path string) {
	for _, k := range []string{"Set-Cookie", "Clear-Site-Data", "Service-Worker-Allowed", "Refresh", "Link", "Strict-Transport-Security"} {
		h.Del(k)
	}
	if !ownPolicy(path) {
		h.Del("Content-Security-Policy")
		h.Del("X-Frame-Options")
	}
	if to := h.Get("Location"); to != "" {
		if strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") && !strings.Contains(to, `\`) && !strings.Contains(to, "..") {
			h.Set("Location", prefix+to)
		} else {
			h.Del("Location")
		}
	}
}

// goneLivePage is what a reload of a stopped session's page shows.
func goneLivePage(w http.ResponseWriter, why string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	note := ""
	if why != "" {
		note = "<pre>" + html.EscapeString(why) + "</pre>"
	}
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>janetcode · session stopped</title>
<style>:root{color-scheme:light dark}body{margin:0;min-height:100vh;display:grid;place-items:center;font:15px/1.5 system-ui,sans-serif}main{width:min(32rem,100vw - 32px)}pre{white-space:pre-wrap;word-break:break-word}</style>
</head><body><main><h1>This live session has stopped</h1>` + note + `<p><a href="/">Back to the main session</a></p></main></body></html>`))
}
