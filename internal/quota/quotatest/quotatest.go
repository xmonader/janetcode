// Package quotatest stands a fake in for every provider host, so tests of
// quota's callers make no real request.
package quotatest

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Transport sends every request to h instead of the host it names; h sees
// that host in r.Host.
func Transport(t testing.TB, h http.HandlerFunc) http.RoundTripper {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	to, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		c := r.Clone(r.Context())
		c.Host = r.URL.Host
		c.URL.Scheme, c.URL.Host = to.Scheme, to.Host
		return srv.Client().Transport.RoundTrip(c)
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
