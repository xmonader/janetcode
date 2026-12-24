package anthropic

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

// DeepSeek's Anthropic-format endpoint bills by the same clock.
func TestDeepSeeksAnthropicEndpointIsMarkedOffPeak(t *testing.T) {
	old := offpeak.Now
	offpeak.Now = func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { offpeak.Now = old })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range [][2]string{
			{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","content":[],"model":"deepseek-v4-pro","usage":{"input_tokens":100,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`},
			{"message_stop", `{"type":"message_stop"}`},
		} {
			io.WriteString(w, "event: "+e[0]+"\ndata: "+e[1]+"\n\n")
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p, err := New(Config{BaseURL: "https://api.deepseek.com/anthropic", APIKeys: []string{"k"}, HTTPClient: &http.Client{Transport: toServer{u}}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Stream(context.Background(), llm.Request{Model: "deepseek-v4-pro", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := (llm.OffPeakTokens{Input: 100, Output: 5}); resp.Usage.OffPeak != want {
		t.Errorf("off-peak = %+v, want %+v", resp.Usage.OffPeak, want)
	}
}
