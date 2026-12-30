package tui

import (
	"fmt"
	"io"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// glass is as much of a terminal as the painter and Bubble Tea use, with the
// style of every cell.
type glass struct {
	w, h, x, y  int
	top, bottom int
	pen, link   string
	cells       [][]paintCell
	unknown     []string
}

func newGlass(w, h int) *glass {
	g := &glass{w: w, h: h, bottom: h - 1}
	for range h {
		g.cells = append(g.cells, g.blankRow())
	}
	return g
}

func (g *glass) blankRow() []paintCell { return slices.Repeat([]paintCell{blankCell}, g.w) }

func (g *glass) shift(n int) { // up for n > 0
	band := g.cells[g.top : g.bottom+1]
	for ; n > 0; n-- {
		copy(band, band[1:])
		band[len(band)-1] = g.blankRow()
	}
	for ; n < 0; n++ {
		copy(band[1:], band)
		band[0] = g.blankRow()
	}
}

func (g *glass) feed(s string) {
	for len(s) > 0 {
		p := ansi.NewParser()
		seq, width, n, _ := ansi.DecodeSequence(s, ansi.NormalState, p)
		s = s[n:]
		arg := func(i, def int) int { v, _ := p.Param(i, def); return max(v, min(def, 1)) }
		switch {
		case width > 0:
			if g.x+width > g.w {
				g.unknown = append(g.unknown, "text past the edge: "+seq)
				return
			}
			g.cells[g.y][g.x] = paintCell{seq, g.pen, g.link}
			for i := 1; i < width; i++ {
				g.cells[g.y][g.x+i] = paintCell{"", g.pen, g.link}
			}
			g.x += width
		case seq == "\r":
			g.x = 0
		case seq == "\n":
			g.y = min(g.y+1, g.h-1)
		case strings.HasPrefix(seq, "\x1b]8;"):
			g.link = seq
			if strings.Trim(seq, "\x1b\\\a") == "]8;;" {
				g.link = ""
			}
		case strings.HasPrefix(seq, "\x1b[?"), strings.HasPrefix(seq, "\x1b]"):
		case strings.HasPrefix(seq, "\x1b["):
			switch seq[len(seq)-1] {
			case 'm':
				if a := seq[2 : len(seq)-1]; a == "" || a == "0" {
					g.pen = ""
				} else {
					g.pen += seq
				}
			case 'H':
				g.y, g.x = min(arg(0, 1), g.h)-1, min(arg(1, 1), g.w)-1
			case 'K':
				for x := g.x; x < g.w; x++ {
					g.cells[g.y][x] = paintCell{" ", g.pen, ""}
				}
			case 'J':
				if seq == ansi.EraseEntireScreen {
					*g = *newGlass(g.w, g.h)
					continue
				}
				for y := g.y; y < g.h; y++ {
					for x := range g.cells[y] {
						if y > g.y || x >= g.x {
							g.cells[y][x] = blankCell
						}
					}
				}
			case 'r':
				g.top, g.bottom = arg(0, 1)-1, g.h-1
				if len(p.Params()) > 1 {
					g.bottom = arg(1, 1) - 1
				}
				g.x, g.y = 0, 0
			case 'S':
				g.shift(arg(0, 1))
			case 'T':
				g.shift(-arg(0, 1))
			default:
				g.unknown = append(g.unknown, fmt.Sprintf("%q", seq))
			}
		default:
			g.unknown = append(g.unknown, fmt.Sprintf("%q", seq))
		}
	}
}

func (g *glass) differs(o *glass) string {
	for y := range g.cells {
		for x := range g.cells[y] {
			if a, b := g.cells[y][x], o.cells[y][x]; a != b {
				return fmt.Sprintf("row %d column %d: Bubble Tea draws %q, the painter %q", y, x, a, b)
			}
		}
	}
	return ""
}

// twoScreens gives Bubble Tea's writes to one terminal as they are and to
// another through the painter, and compares after every one.
type twoScreens struct {
	t             *testing.T
	plain, paint  *glass
	painter       framePainter
	frames        int
	before, after int
}

func (s *twoScreens) Write(b []byte) (int, error) {
	out := s.painter.frame(b)
	s.plain.feed(string(b))
	s.paint.feed(string(out))
	s.frames++
	s.before += len(b)
	s.after += len(out)
	if d := s.plain.differs(s.paint); d != "" {
		s.t.Errorf("after write %d: %s\nwrote %q", s.frames, d, out)
	}
	if u := append(s.plain.unknown, s.paint.unknown...); len(u) > 0 {
		s.t.Errorf("sequences the test terminal does not know: %q", u)
	}
	return len(b), nil
}

type nextFrame struct{ clear bool }

type frames struct{ view string }

func (f frames) Init() tea.Cmd { return nil }
func (f frames) View() string  { return f.view }
func (f frames) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case string:
		f.view = msg
	case nextFrame:
		if msg.clear {
			return f, tea.ClearScreen
		}
	}
	return f, nil
}

// TestThePainterDrawsWhatBubbleTeaDoes plays a session's worth of frames —
// scrolling, typing, dialogs over the text, wide characters, links, emoji,
// lines to the last column, a shrinking view, a cleared screen — through the
// real renderer, and wants the same screen from the painter every time.
func TestThePainterDrawsWhatBubbleTeaDoes(t *testing.T) {
	const w, h = 40, 14
	r := rand.New(rand.NewSource(1))
	words := []string{"parse", "日本語", "\x1b[1mbold\x1b[0m", "\x1b[38;2;1;2;3mtint\x1b[0m", "\x1b[41m  \x1b[0m", "é", "👩‍💻", "⚠️", "x",
		"\x1b]8;;https://a.b\x1b\\link\x1b]8;;\x1b\\", "\x1b[1m\x1b[4mtwo\x1b[m", "—", "\x1b[0;7minv\x1b[0m", "   "}
	line := func() string {
		var sb strings.Builder
		for n := r.Intn(12); n > 0; n-- {
			sb.WriteString(words[r.Intn(len(words))])
			if r.Intn(3) > 0 {
				sb.WriteByte(' ')
			}
		}
		if r.Intn(6) == 0 {
			sb.WriteString(strings.Repeat("─", w))
		}
		return ansi.Truncate(sb.String(), w, "") + ansi.ResetStyle
	}
	text := make([]string, 200)
	for i := range text {
		text[i] = line()
	}
	s := &twoScreens{t: t, plain: newGlass(w, h), paint: newGlass(w, h)}
	p := tea.NewProgram(frames{}, tea.WithAltScreen(), tea.WithInput(nil), tea.WithOutput(s), tea.WithFPS(120), tea.WithoutSignalHandler())
	go func() {
		defer p.Quit()
		p.Send(tea.WindowSizeMsg{Width: w, Height: h})
		at := 50
		wait := func() { p.Send(nextFrame{}) }
		for range 220 {
			rows := h
			switch r.Intn(8) {
			case 0, 1, 2:
				at = min(max(at+r.Intn(9)-4, 0), len(text)-h)
			case 3:
				text[at+r.Intn(h)] = line()
			case 4:
				rows = h - r.Intn(4)
			case 5:
				p.Send(nextFrame{clear: r.Intn(3) == 0})
			}
			view := slices.Clone(text[at : at+rows])
			view[0] = "header" + ansi.ResetStyle
			view[rows-1] = fmt.Sprintf("status %d", r.Intn(1000))
			if r.Intn(5) == 0 {
				view[4], view[5] = "      ╭──────╮", "      │ box  │"
			}
			p.Send(strings.Join(view, "\n"))
			wait()
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if s.frames < 100 {
		t.Fatalf("only %d frames were drawn", s.frames)
	}
}

// TestScrollingSendsOnlyWhatIsNew holds the point of the painter: one wheel
// notch of a full screen costs the lines that came into view.
func TestScrollingSendsOnlyWhatIsNew(t *testing.T) {
	var p framePainter
	frame := func(top int) []byte {
		var sb strings.Builder
		sb.WriteString(frameHome)
		for y := range 40 {
			fmt.Fprintf(&sb, "\x1b[38;2;200;200;200mline %d of a long conversation, and some more of it\x1b[0m\x1b[K", top+y)
			if y < 39 {
				sb.WriteString("\r\n")
			}
		}
		sb.WriteString(ansi.CursorPosition(0, 40))
		return []byte(sb.String())
	}
	first := len(p.frame(frame(100)))
	out := string(p.frame(frame(103)))
	if len(out)*8 > first {
		t.Errorf("scrolling three lines wrote %d bytes; the whole screen is %d", len(out), first)
	}
	if !strings.HasPrefix(out, beginFrame) || !strings.HasSuffix(out, endFrame) {
		t.Errorf("a frame must be drawn at once: %q", out)
	}
	if again := p.frame(frame(103)); len(again) != 0 {
		t.Errorf("the same frame wrote %q", again)
	}
}

// TestAWheelBurstIsNotTyped sends more mouse reports than one read holds.
func TestAWheelBurstIsNotTyped(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	const report = "\x1b[<65;40;15M"
	go func() {
		io.WriteString(w, strings.Repeat(report, 100))
		io.WriteString(w, "\x1b[<65;4") // cut by the sender
		io.WriteString(w, "0;15Mé\x1b")
		w.Close()
	}()
	in := &ttyInput{File: r}
	var all strings.Builder
	for {
		b := make([]byte, 256)
		n, err := in.Read(b)
		all.Write(b[:n])
		if cutMouse.Match(b[:n]) {
			t.Fatalf("a read ends inside a mouse report: %q", b[:n])
		}
		if err != nil {
			break
		}
	}
	if want := strings.Repeat(report, 101) + "é\x1b"; all.String() != want {
		t.Errorf("read %q", all.String())
	}
}
