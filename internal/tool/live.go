package tool

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// Live output is the last few lines of a command that is still running, for
// a person to watch. It is display only: the command's result is built from
// the whole buffer as before, and nothing here is stored or sent to a model.
//
// The buffer is polled rather than hooked: a command that prints without end
// costs the same few looks a second as a quiet one, and its writes are never
// made to wait for a screen.

const (
	// LiveLines is the most lines one update carries.
	LiveLines = 5
	// liveLineBytes bounds one of them.
	liveLineBytes = 400
)

// liveDelay is how long a command runs before anything of it is shown, so a
// quick one does not flash; liveEvery is the time between looks after that.
var (
	liveDelay = 500 * time.Millisecond
	liveEvery = 250 * time.Millisecond
)

type liveKey struct{}

// WithLive returns a context under which a foreground bash command reports
// the end of its output to fn while it runs: cleaned, redacted lines joined
// by newlines. fn is called from one goroutine, and never after Run returns.
func WithLive(ctx context.Context, fn func(tail string)) context.Context {
	return context.WithValue(ctx, liveKey{}, fn)
}

// startLive watches out for ctx's live sink, if it has one. The returned
// function stops the watch and waits for it, so that no update can follow
// the command's result.
func startLive(ctx context.Context, out *swapBuffer) (stop func()) {
	fn, _ := ctx.Value(liveKey{}).(func(string))
	if fn == nil {
		return func() {}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTimer(liveDelay)
		defer t.Stop()
		var seen int64
		sent := ""
		for {
			select {
			case <-quit:
				return
			case <-t.C:
			}
			window, written, keyOpen := out.liveWindow()
			if written != seen {
				seen = written
				if tail := liveTail(window, written > int64(len(window)), keyOpen); tail != "" && tail != sent {
					sent = tail
					fn(tail)
				}
			}
			t.Reset(liveEvery)
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// liveWindow is a copy of the end of the output, how much has been written
// in all, and whether a private key block is open at the end of it.
func (s *swapBuffer) liveWindow() (string, int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.last), s.written, s.keyOpen
}

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY`)
)

// noteKey follows private key blocks through the output as it arrives. A
// block is the one credential that spans lines, so the window the live view
// reads can start inside one, with nothing left in it to say so. n is the
// length of the write just appended to last; the few bytes before it catch
// a marker split between two writes. Called with the lock held.
func (s *swapBuffer) noteKey(n int) {
	region := s.last[max(0, len(s.last)-n-64):]
	if !bytes.Contains(region, []byte("PRIVATE KEY")) {
		return
	}
	begin, end := -1, -1
	if all := keyBegin.FindAllIndex(region, -1); all != nil {
		begin = all[len(all)-1][0]
	}
	if all := keyEnd.FindAllIndex(region, -1); all != nil {
		end = all[len(all)-1][0]
	}
	if begin != end {
		s.keyOpen = begin > end
	}
}

// liveTail turns the end of a command's output into the lines to show.
// Only whole lines are used, because half a credential matches no pattern:
// an unfinished last line waits for its end, and when the window was cut
// from longer output its first line is dropped, along with the one after it,
// whose credential may be named on the line that was cut.
func liveTail(window string, cut, keyOpen bool) string {
	end := strings.LastIndexAny(window, "\r\n")
	if end < 0 {
		return ""
	}
	window = window[:end+1]
	begin, stop := keyBegin.FindStringIndex(window), keyEnd.FindStringIndex(window)
	inKey := stop != nil && (begin == nil || stop[0] < begin[0]) || stop == nil && begin == nil && keyOpen
	if cut {
		i := strings.IndexAny(window, "\r\n")
		window = window[i+1:]
	}
	if inKey {
		// The redaction needs the BEGIN line that is no longer here.
		window = "-----BEGIN PRIVATE KEY-----\n" + window
	}
	window = ansi.Strip(strings.ReplaceAll(window, "\r\n", "\n"))
	window, _ = secret.Redact(window)
	// Carriage returns and backspaces are played out, which can put
	// together what was written apart: redact what is now on the lines.
	window, _ = secret.Redact(textfmt.Display(strings.ToValidUTF8(window, "\uFFFD")))
	lines := strings.Split(strings.TrimRight(window, " \t\r\n"), "\n")
	if cut && !inKey && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > LiveLines {
		lines = lines[len(lines)-LiveLines:]
	}
	for i, l := range lines {
		l = strings.TrimRight(l, " \t\r")
		if len(l) > liveLineBytes {
			n := liveLineBytes
			for n > 0 && !utf8.RuneStart(l[n]) {
				n--
			}
			l = l[:n] + "…"
		}
		lines[i] = l
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}
