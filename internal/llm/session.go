package llm

import (
	"context"
	"net/http"
	"strings"
)

type sessionIDKey struct{}

// WithSessionID gives model gateways a stable conversation identifier.
func WithSessionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionIDKey{}, id)
}

func SessionID(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKey{}).(string)
	return id
}

// affinityTransport copies the request context's session id into one
// configured header, so a gateway that pins a session to a backend by a
// header of its own sends every request of a session to the same place and
// the provider's prompt cache for it can hit.
type affinityTransport struct {
	base   http.RoundTripper
	header string
}

func (t *affinityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	id := SessionID(req.Context())
	if id == "" || req.Header.Get(t.header) != "" {
		return base.RoundTrip(req)
	}
	r := req.Clone(req.Context())
	r.Header.Set(t.header, id)
	return base.RoundTrip(r)
}

// WithSessionAffinity returns c with its transport wrapped so every request
// carries the session id (see WithSessionID) in the named header. An empty
// header returns c unchanged; a request without a session id (a model
// listing) carries no header. The id is the agent's session id: it survives
// a resume and differs for a fork and for a subagent, which has a session of
// its own.
func WithSessionAffinity(c *http.Client, header string) *http.Client {
	header = strings.TrimSpace(header)
	if header == "" {
		return c
	}
	if c == nil {
		c = &http.Client{}
	}
	clone := *c
	clone.Transport = &affinityTransport{base: c.Transport, header: header}
	return &clone
}

// ValidHeaderName reports whether s is a legal HTTP header field name (an
// RFC 7230 token).
func ValidHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
		if !ok {
			return false
		}
	}
	return true
}
