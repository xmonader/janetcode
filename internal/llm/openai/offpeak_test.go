package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/offpeak"
)

type toServer struct{ u *url.URL }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = s.u.Scheme, s.u.Host
	return http.DefaultTransport.RoundTrip(r)
}

// A call is billed at the rate of the moment its reply finished: one sent in
// the last peak minute and answered after it is off-peak, and only when it
// went to DeepSeek's own host.
func TestAReplyIsMarkedWithTheRateItFinishedAt(t *testing.T) {
	old := offpeak.Now
	t.Cleanup(func() { offpeak.Now = old })
	for _, c := range []struct {
		base      string
		sent, end time.Time
		off       int
	}{
		{"https://api.deepseek.com/v1", time.Date(2026, 12, 24, 9, 59, 0, 0, time.UTC), time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), 100},
		{"https://api.deepseek.com/v1", time.Date(2026, 12, 24, 0, 59, 0, 0, time.UTC), time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC), 0},
		{"https://broker.example/v1", time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC), time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC), 0},
	} {
		now := c.sent
		offpeak.Now = func() time.Time { return now }
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			now = c.end
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":5}}`+"\n\ndata: [DONE]\n\n")
		}))
		u, _ := url.Parse(srv.URL)
		p, err := New(Config{BaseURL: c.base, APIKeys: []string{"k"}, Name: "deepseek", HTTPClient: &http.Client{Transport: toServer{u}}})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := p.Stream(context.Background(), llm.Request{Model: "deepseek-flash", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.Usage.OffPeak.Input != c.off {
			t.Errorf("%s finished %s: off-peak input %d, want %d", c.base, c.end.Format("15:04"), resp.Usage.OffPeak.Input, c.off)
		}
	}
}
