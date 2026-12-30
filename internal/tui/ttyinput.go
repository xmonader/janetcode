package tui

import (
	"os"
	"regexp"
)

// ttyInput is the keyboard, read so that no escape sequence is cut in two.
// Bubble Tea reads 256 bytes at a time and takes the end of a read for the
// end of an event: a fast wheel or trackpad fills that, and the half of a
// mouse report left over was typed into the prompt as "[<65;40;15M".
type ttyInput struct {
	*os.File
	held []byte
}

var (
	// cutMouse is a mouse report without its end. No key sends its start,
	// so it is always worth waiting for the rest.
	cutMouse = regexp.MustCompile(`\x1b\[<[0-9;]*$`)
	// cutSequence is any unfinished sequence, one lone escape included. Only
	// a full read is held back for it: otherwise it may be the esc key.
	cutSequence = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*|O)?$`)
)

func (t *ttyInput) Read(p []byte) (int, error) {
	n := copy(p, t.held)
	t.held = t.held[n:]
	if n == len(p) {
		return n, nil
	}
	m, err := t.File.Read(p[n:])
	n += m
	if err != nil {
		return n, err
	}
	at := cutMouse.FindIndex(p[:n])
	if at == nil && n == len(p) {
		at = cutSequence.FindIndex(p[:n])
	}
	if at != nil {
		t.held = append([]byte(nil), p[at[0]:n]...)
		n = at[0]
	}
	return n, nil
}
