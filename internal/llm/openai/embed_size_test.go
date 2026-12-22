package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Memory embeds every entry it has no vector for in one request. The
// reply was cut at the 1 MiB meant for error bodies, about 60 vectors of
// 1536 numbers, so a larger memory never got its embeddings and searched
// by words alone, trying again and failing each time.
func TestEmbedReadsAReplyLargerThanAnErrorBody(t *testing.T) {
	const n, dim = 100, 1536
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		type vector struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		}
		data := make([]vector, n)
		for i := range data {
			v := make([]float64, dim)
			for j := range v {
				v[j] = -0.012345678
			}
			data[i] = vector{i, v}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	vecs, err := p.Embed(context.Background(), "e", make([]string, n))
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != n || len(vecs[n-1]) != dim {
		t.Fatalf("got %d vectors", len(vecs))
	}
}

// The reply is still bounded, and one past the bound says so rather than
// reading as broken JSON.
func TestEmbedRefusesAnEndlessReply(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat(" ", 1<<20)
		for {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
	})
	if _, err := p.Embed(context.Background(), "e", []string{"x"}); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v, want the size named", err)
	}
}
