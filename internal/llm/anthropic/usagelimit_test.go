package anthropic

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

// A used-up window reaches the caller with its name and reset time, read
// from headers and body; a throttle does not.
func TestStreamReportsAUsedUpWindow(t *testing.T) {
	for name, c := range map[string]struct {
		retryAfter, message string
		want                bool
	}{
		"window":   {"14400", "5-hour usage limit reached", true},
		"throttle": {"1", "Number of requests per minute exceeded", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", c.retryAfter)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"`+c.message+`"}}`)
		}))
		p, err := New(Config{APIKey: "k", BaseURL: srv.URL, MaxRetries: -1})
		if err != nil {
			t.Fatal(err)
		}
		before := time.Now()
		_, err = p.Stream(context.Background(), hi(), nil)
		srv.Close()
		l, ok := llm.UsageLimitOf(err)
		if ok != c.want {
			t.Fatalf("%s: UsageLimitOf(%v) = %+v, %v", name, err, l, ok)
		}
		if ok && (l.Window != "5-hour" || l.Resets.Sub(before) < 4*time.Hour || l.Resets.Sub(before) > 4*time.Hour+time.Minute) {
			t.Fatalf("%s: %+v", name, l)
		}
	}
}
