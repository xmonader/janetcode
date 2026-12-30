package tui

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Bubble Tea writes a frame by rewriting every line that changed, whole,
// and the terminal shows it as it arrives. Scrolling three lines rewrote the
// screen, sixteen kilobytes a wheel notch, and a frame caught halfway showed
// the new top over the old bottom. The painter sits between the two: it
// knows what the screen holds, sends only the cells that differ, lets the
// terminal move rows that only moved, and brackets the frame so it appears
// at once (DEC mode 2026; a terminal without it ignores the brackets).

const (
	beginFrame = "\x1b[?2026h"
	endFrame   = "\x1b[?2026l"
	// frameHome starts every frame Bubble Tea writes on the alternate screen.
	frameHome = "\x1b[H"
	// penLimit is the longest style the painter follows. Styles are kept as
	// the sequences that made them, so one that is never reset would grow.
	penLimit = 256
	// gapCells is how many unchanged cells are rewritten rather than jumped:
	// a jump costs about as many bytes.
	gapCells = 6
	// scrollGain is how many rows a scroll must save to be worth it.
	scrollGain = 3
)

// painter is the terminal as Bubble Tea's output. It is an *os.File in all
// but Write, because Bubble Tea looks for the descriptor to size the window
// and set raw mode.
type painter struct {
	*os.File
	paint framePainter
}

func newPainter(f *os.File) *painter { return &painter{File: f} }

func (p *painter) Write(b []byte) (int, error) {
	if out := p.paint.frame(b); len(out) > 0 {
		if _, err := p.File.Write(out); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

type paintCell struct {
	text string // empty in the second column of a wide character
	pen  string // the SGR sequences in force, since the last reset
	link string // the OSC 8 sequence in force
}

var blankCell = paintCell{text: " "}

type paintRow struct {
	raw   string
	cells []paintCell // without the plain blanks at its end
	// known is whether the row is what the screen holds; plain is whether
	// its cells could be told apart. A row that is not both is written whole.
	known, plain bool
}

type framePainter struct {
	rows []paintRow
	buf  bytes.Buffer
	pen  string
	link string
}

// frame turns one of Bubble Tea's writes into what to send. Anything but a
// frame goes through as it is.
func (p *framePainter) frame(b []byte) []byte {
	s := string(b)
	body, ok := strings.CutPrefix(s, frameHome)
	if !ok || !strings.HasSuffix(body, "H") {
		// Clearing, or switching screens, leaves nothing we know.
		if strings.Contains(s, ansi.EraseEntireScreen) || strings.Contains(s, "\x1b[?1049") {
			p.rows = nil
		}
		return b
	}
	// A full repaint starts with a carriage return: after a resize or
	// another program's turn on the screen, what was there is not.
	if rest, full := strings.CutPrefix(body, "\r"); full {
		body, p.rows = rest, nil
	}
	tail := strings.LastIndex(body, "\x1b[")
	body, tailSeq := body[:tail], body[tail:]
	body, below := strings.CutSuffix(body, ansi.EraseScreenBelow)
	lines := strings.Split(body, "\n")
	next := make([]paintRow, len(lines))
	for i, l := range lines {
		if l == "" { // unchanged since the last frame
			if i < len(p.rows) {
				next[i] = p.rows[i]
			}
			continue
		}
		next[i] = parseRow(strings.TrimSuffix(l, "\r"))
	}
	old := make([]paintRow, len(lines))
	copy(old, p.rows)

	p.buf.Reset()
	p.pen, p.link = "", ""
	p.buf.WriteString(beginFrame)
	p.scroll(old, next)
	for y := range next {
		p.row(y, old[y], next[y])
	}
	p.style("", "")
	if below {
		p.buf.WriteString(ansi.EraseScreenBelow)
	}
	p.rows = next
	if p.buf.Len() == len(beginFrame) {
		return nil
	}
	p.buf.WriteString(tailSeq)
	p.buf.WriteString(endFrame)
	return p.buf.Bytes()
}

// parseRow splits a line into cells.
func parseRow(raw string) paintRow {
	r := paintRow{raw: raw, known: true}
	s := strings.TrimSuffix(raw, ansi.EraseLineRight)
	r.cells = make([]paintCell, 0, len(s))
	pen, link := "", ""
	for len(s) > 0 {
		if c := s[0]; c >= 0x20 && c < 0x7f && (len(s) == 1 || s[1] < utf8.RuneSelf) {
			r.cells = append(r.cells, paintCell{s[:1], pen, link})
			s = s[1:]
			continue
		}
		seq, width, n, state := ansi.DecodeSequence(s, ansi.NormalState, nil)
		if n == 0 || state != ansi.NormalState {
			return r
		}
		s = s[n:]
		switch {
		case width > 0:
			// Terminals disagree on how wide joined characters and emoji
			// are, so a jump past one could land in the wrong column.
			c, size := utf8.DecodeRuneInString(seq)
			if size != len(seq) || c >= 0x1f000 {
				return r
			}
			r.cells = append(r.cells, paintCell{seq, pen, link})
			for i := 1; i < width; i++ {
				r.cells = append(r.cells, paintCell{"", pen, link})
			}
		case strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m"):
			switch params := seq[2 : len(seq)-1]; {
			case params == "" || params == "0":
				pen = ""
			case strings.HasPrefix(params, "0;"):
				pen = seq
			default:
				pen += seq
			}
			if len(pen) > penLimit {
				return r
			}
		case strings.HasPrefix(seq, "\x1b]8;"):
			_, target, _ := strings.Cut(seq[len("\x1b]8;"):], ";")
			link = seq
			if strings.TrimRight(target, "\x1b\\\a") == "" {
				link = ""
			}
		default:
			return r
		}
	}
	for n := len(r.cells); n > 0 && r.cells[n-1] == blankCell; n-- {
		r.cells = r.cells[:n-1]
	}
	r.plain = true
	return r
}

func (r paintRow) at(x int) paintCell {
	if x < len(r.cells) {
		return r.cells[x]
	}
	return blankCell
}

// row brings line y from old to next.
func (p *framePainter) row(y int, old, next paintRow) {
	if !next.known || old.known && old.raw == next.raw {
		return
	}
	if !old.known || !old.plain || !next.plain {
		p.style("", "")
		p.move(y, 0)
		p.buf.WriteString(next.raw)
		// Whatever the line left on is not ours to rely on.
		p.buf.WriteString(ansi.ResetStyle)
		if strings.Contains(next.raw, "\x1b]8;") {
			p.buf.WriteString(ansi.ResetHyperlink())
		}
		return
	}
	at := -1 // the column the cursor is in, once it is on this line
	for x := 0; x < len(next.cells); x++ {
		if next.cells[x] == old.at(x) {
			continue
		}
		if at >= 0 && x-at <= gapCells {
			x = at
		}
		for x > 0 && next.cells[x].text == "" {
			x-- // a wide character is written from its first column
		}
		if x != at {
			p.move(y, x)
		}
		c := next.cells[x]
		p.style(c.pen, c.link)
		p.buf.WriteString(c.text)
		for x+1 < len(next.cells) && next.cells[x+1].text == "" {
			x++
		}
		at = x + 1
	}
	if len(old.cells) > len(next.cells) {
		p.style("", "")
		if at != len(next.cells) {
			p.move(y, len(next.cells))
		}
		p.buf.WriteString(ansi.EraseLineRight)
	}
}

func (p *framePainter) move(y, x int) {
	p.buf.WriteString("\x1b[" + strconv.Itoa(y+1) + ";" + strconv.Itoa(x+1) + "H")
}

// style moves the terminal to a pen and a link.
func (p *framePainter) style(pen, link string) {
	if link != p.link {
		if link == "" {
			p.buf.WriteString(ansi.ResetHyperlink())
		} else {
			p.buf.WriteString(link)
		}
		p.link = link
	}
	if pen == p.pen {
		return
	}
	more, extends := strings.CutPrefix(pen, p.pen)
	if !extends {
		p.buf.WriteString(ansi.ResetStyle)
		more = pen
	}
	p.buf.WriteString(more)
	p.pen = pen
}

// scroll looks for rows that only moved up or down, has the terminal move
// them, and leaves old as the screen is afterwards. What it gets wrong costs
// bytes, never a wrong screen: the rows are compared again after it.
func (p *framePainter) scroll(old, next []paintRow) {
	same := func(a, b paintRow) bool { return a.known && b.known && len(a.cells) > 0 && a.raw == b.raw }
	stay := 0
	for y := range next {
		if same(old[y], next[y]) {
			stay++
		}
	}
	if len(next)-stay <= scrollGain {
		return
	}
	best, by, from, to := 0, 0, 0, 0
	for d := -len(next) / 2; d <= len(next)/2; d++ { // next[y] was at old[y+d]
		if d == 0 {
			continue
		}
		moved, first, last := 0, -1, 0
		for y := max(0, -d); y < min(len(next), len(next)-d); y++ {
			if same(old[y+d], next[y]) && !same(old[y], next[y]) {
				if first < 0 {
					first = y
				}
				moved, last = moved+1, y
			}
		}
		// Rows between them that were right where they are get moved too.
		for y := max(first, 0); y <= last && moved > 0; y++ {
			if same(old[y], next[y]) {
				moved--
			}
		}
		if moved > best {
			best, by, from, to = moved, d, first, last
		}
	}
	if best <= scrollGain {
		return
	}
	// The band holds both where the rows were and where they go.
	top, bottom, n, final := from, to+by, by, "S"
	if by < 0 {
		top, bottom, n, final = from+by, to, -by, "T"
	}
	p.buf.WriteString("\x1b[" + strconv.Itoa(top+1) + ";" + strconv.Itoa(bottom+1) + "r")
	p.buf.WriteString("\x1b[" + strconv.Itoa(n) + final + "\x1b[r")
	band := old[top : bottom+1]
	blank := paintRow{known: true, plain: true}
	if by > 0 {
		copy(band, band[n:])
		for i := len(band) - n; i < len(band); i++ {
			band[i] = blank
		}
		return
	}
	copy(band[n:], band)
	for i := range n {
		band[i] = blank
	}
}
