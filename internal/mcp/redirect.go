package mcp

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// sameOriginRedirects returns a copy of c that refuses to follow a
// redirect off the origin of the request it answers. A call carries the
// configured headers, the stored token and the tool's arguments, and a
// token request carries the refresh token and the client secret. Go's own
// policy keeps all but Authorization and Cookie when the host changes,
// keeps those too when only the port does, and resends the body on a 307
// or 308.
func sameOriginRedirects(c *http.Client) *http.Client {
	clone := *c
	inner := c.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if from := via[0].URL; !redirectStays(from, req.URL) {
			return fmt.Errorf("refusing a redirect from %s to %s: the request carries this server's credentials", urlOrigin(from), urlOrigin(req.URL))
		}
		if inner != nil {
			return inner(req, via)
		}
		return nil
	}
	return &clone
}

// redirectStays reports whether a redirect keeps to the origin it started
// from. Going from http to https on the default ports is allowed; the
// other way round would put the credentials on the wire in clear text.
func redirectStays(from, to *url.URL) bool {
	if urlOrigin(from) == urlOrigin(to) {
		return true
	}
	upgraded := *from
	upgraded.Scheme = "https"
	return from.Scheme == "http" && from.Port() == "" && urlOrigin(&upgraded) == urlOrigin(to)
}
