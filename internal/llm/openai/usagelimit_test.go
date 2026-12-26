package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

// A used-up window reaches the caller with its name and reset time; an
// empty balance stays the plain error.
func TestStreamReportsAUsedUpWindow(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want bool
	}{
		"window":  {`{"error":{"message":"Weekly usage limit reached","resets_in":7200}}`, true},
		"balance": {`{"error":{"message":"insufficient balance, usage limit reached","resets_in":7200}}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, c.body)
		}))
		p, err := New(Config{APIKey: "k", BaseURL: srv.URL, MaxRetries: -1})
		if err != nil {
			t.Fatal(err)
		}
		req := llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
		before := time.Now()
		_, err = p.Stream(context.Background(), req, nil)
		srv.Close()
		l, ok := llm.UsageLimitOf(err)
		if ok != c.want {
			t.Fatalf("%s: UsageLimitOf(%v) = %+v, %v", name, err, l, ok)
		}
		if ok && (l.Window != "weekly" || l.Resets.Sub(before) < 2*time.Hour || l.Resets.Sub(before) > 2*time.Hour+time.Minute) {
			t.Fatalf("%s: %+v", name, l)
		}
	}
}
