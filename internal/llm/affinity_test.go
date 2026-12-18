package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSessionAffinityHeaderFollowsContextSession(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("X-Session-Affinity"))
	}))
	t.Cleanup(srv.Close)
	c := WithSessionAffinity(nil, "x-session-affinity")
	do := func(ctx context.Context) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	do(WithSessionID(context.Background(), "sess-a"))
	do(WithSessionID(context.Background(), "sess-a"))
	do(WithSessionID(context.Background(), "sess-b"))
	do(context.Background())
	want := []string{"sess-a", "sess-a", "sess-b", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("headers = %q, want %q", got, want)
		}
	}
}

func TestSessionAffinityOffByDefault(t *testing.T) {
	hc := &http.Client{}
	if WithSessionAffinity(hc, "  ") != hc {
		t.Fatal("an empty header must leave the client alone")
	}
	if !ValidHeaderName("x-session-affinity") || ValidHeaderName("bad name") || ValidHeaderName("") {
		t.Fatal("ValidHeaderName")
	}
}
