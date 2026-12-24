package tool

import (
	"os"
	"testing"
	"time"
)

// A process caught between two states has no wait channel for a moment.
// That is no reason to end its input: a program slow to start lost the
// prompt it was about to print. One that stays unreadable still gets EOF.
func TestOneUnreadableSampleDoesNotEndTheInput(t *testing.T) {
	for _, c := range []struct {
		name   string
		states []inputState // the last one repeats
		closed bool
	}{
		{"a moment", []inputState{{opaque: true}, {}, {opaque: true}, {opaque: true}, {}}, false},
		{"for good", []inputState{{opaque: true}}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			pipe := &inputPipe{w: w}
			n, stop, done := 0, make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				watchStdin(func() inputState {
					st := c.states[min(n, len(c.states)-1)]
					n++
					return st
				}, pipe, &swapBuffer{max: 100}, true, false, make(chan string, 1), stop)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				close(stop)
				<-done
			}
			pipe.mu.Lock()
			closed := pipe.closed
			pipe.mu.Unlock()
			if closed != c.closed {
				t.Errorf("input closed = %v after %d samples, want %v", closed, n, c.closed)
			}
		})
	}
}
