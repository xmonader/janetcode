package agent

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

func TestSliceLabelForATailRead(t *testing.T) {
	got := sliceLabel(llm.Block{Name: "read_file", Input: []byte(`{"path":"a.log","offset":-20}`)})
	if got != "a.log (from 20 lines before the end)" {
		t.Errorf("label = %q", got)
	}
}
