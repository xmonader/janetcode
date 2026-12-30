//go:build !windows

package main

// The terminal half of journey_test.go: the real binary on a real pty, and
// enough of a terminal to read back what a person would see.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"golang.org/x/term"
)

const (
	journeyCols = 120
	journeyRows = 50
	// journeyPatience bounds every wait. It is long because a loaded CI
	// machine running a -race binary is slow, and a passing run never
	// waits it out.
	journeyPatience = 45 * time.Second
)

// screen is the subset of a terminal that the interface draws with:
// cursor moves, erasing, the alternate screen and the modes it switches
// on. Anything else is read and dropped.
type screen struct {
	main, alt [][]string // a cell holds a grapheme; "" continues a wide one
	inAlt     bool
	x, y      int
	saved     [2]int
	top       int // the band of rows that scrolls
	bottom    int
	modes     map[int]bool // DEC private modes that are set
	pending   []byte       // a sequence cut off by the end of a read
	parser    *ansi.Parser
	reply     io.Writer // where answers to the program's queries go
}

func newScreen(reply io.Writer) *screen {
	s := &screen{modes: map[int]bool{25: true}, parser: ansi.NewParser(), reply: reply, bottom: journeyRows - 1}
	s.main, s.alt = blankCells(), blankCells()
	return s
}

func blankLine() []string { return slices.Repeat([]string{" "}, journeyCols) }

func blankCells() [][]string {
	c := make([][]string, journeyRows)
	for i := range c {
		c[i] = blankLine()
	}
	return c
}

func (s *screen) cells() [][]string {
	if s.inAlt {
		return s.alt
	}
	return s.main
}

func (s *screen) text(cells [][]string) string {
	lines := make([]string, len(cells))
	for i, l := range cells {
		lines[i] = strings.TrimRight(strings.Join(l, ""), " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func (s *screen) feed(b []byte) {
	b = append(s.pending, b...)
	s.pending = nil
	// A character cut off by the end of the read waits for its rest: left
	// in place it would be decoded as part of the one before it.
	var cut []byte
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if c := b[len(b)-i]; utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-i:]) {
				b, cut = b[:len(b)-i], slices.Clone(b[len(b)-i:])
			}
			break
		}
	}
	for len(b) > 0 {
		seq, width, n, state := ansi.DecodeSequence(b, ansi.NormalState, s.parser)
		if state != ansi.NormalState || n == 0 {
			break
		}
		switch {
		case width > 0:
			s.print(string(seq), width)
		case ansi.HasCsiPrefix(seq):
			s.csi()
		case ansi.HasOscPrefix(seq):
			s.osc(string(seq))
		case len(seq) == 2 && seq[0] == ansi.ESC:
			switch seq[1] {
			case '7':
				s.saved = [2]int{s.x, s.y}
			case '8':
				s.x, s.y = s.saved[0], s.saved[1]
			}
		case len(seq) == 1:
			s.control(seq[0])
		}
		b = b[n:]
	}
	s.pending = append(slices.Clone(b), cut...)
}

func (s *screen) print(g string, width int) {
	// The wrap waits for the next character, as a terminal's does, so a
	// line of exactly the width does not scroll.
	if s.x+width > journeyCols {
		s.x = 0
		s.lineFeed()
	}
	line := s.cells()[s.y]
	line[s.x] = g
	for i := 1; i < width; i++ {
		line[s.x+i] = ""
	}
	s.x += width
}

func (s *screen) lineFeed() {
	if s.y < journeyRows-1 {
		s.y++
		return
	}
	c := s.cells()
	copy(c, c[1:])
	c[journeyRows-1] = blankLine()
}

func (s *screen) control(c byte) {
	switch c {
	case '\r':
		s.x = 0
	case '\n':
		s.lineFeed()
	case '\b':
		s.x = max(s.x-1, 0)
	case '\t':
		s.x = min((s.x/8+1)*8, journeyCols-1)
	}
}

func (s *screen) csi() {
	cmd := ansi.Cmd(s.parser.Command())
	arg := func(i, def int) int {
		v, _ := s.parser.Param(i, def)
		return v
	}
	count := max(arg(0, 1), 1)
	switch {
	case cmd.Prefix() == '?' && (cmd.Final() == 'h' || cmd.Final() == 'l'):
		for _, p := range s.parser.Params() {
			s.mode(p.Param(0), cmd.Final() == 'h')
		}
		return
	case cmd.Prefix() != 0 || cmd.Intermediate() != 0:
		return
	}
	switch cmd.Final() {
	case 'H', 'f':
		s.y, s.x = count-1, max(arg(1, 1), 1)-1
	case 'A':
		s.y -= count
	case 'B':
		s.y += count
	case 'C':
		s.x += count
	case 'D':
		s.x -= count
	case 'G':
		s.x = count - 1
	case 'd':
		s.y = count - 1
	case 'J':
		from, to := s.y+1, journeyRows
		switch arg(0, 0) {
		case 0:
			s.erase(s.y, s.x, journeyCols)
		case 1:
			from, to = 0, s.y
			s.erase(s.y, 0, s.x+1)
		default:
			from = 0
		}
		for y := from; y < to; y++ {
			s.erase(y, 0, journeyCols)
		}
	case 'K':
		switch arg(0, 0) {
		case 0:
			s.erase(s.y, s.x, journeyCols)
		case 1:
			s.erase(s.y, 0, s.x+1)
		default:
			s.erase(s.y, 0, journeyCols)
		}
	case 'r':
		s.top, s.bottom = count-1, max(arg(1, journeyRows), 1)-1
		s.x, s.y = 0, 0
	case 'S':
		for range count {
			band := s.cells()[s.top : s.bottom+1]
			copy(band, band[1:])
			band[len(band)-1] = blankLine()
		}
	case 'T':
		for range count {
			band := s.cells()[s.top : s.bottom+1]
			copy(band[1:], band)
			band[0] = blankLine()
		}
	case 'n':
		if arg(0, 0) == 6 {
			fmt.Fprintf(s.reply, "\x1b[%d;%dR", s.y+1, s.x+1)
		}
	case 'c':
		io.WriteString(s.reply, "\x1b[?62c")
	}
	s.x = min(max(s.x, 0), journeyCols)
	s.y = min(max(s.y, 0), journeyRows-1)
}

func (s *screen) erase(y, from, to int) {
	line := s.cells()[y]
	for x := from; x < min(to, journeyCols); x++ {
		line[x] = " "
	}
}

func (s *screen) mode(n int, on bool) {
	s.modes[n] = on
	if n == 1049 {
		if on && !s.inAlt {
			s.alt, s.saved = blankCells(), [2]int{s.x, s.y}
		} else if !on && s.inAlt {
			s.x, s.y = s.saved[0], s.saved[1]
		}
		s.inAlt = on
	}
}

// osc answers the colour queries that hold up startup until they time out.
func (s *screen) osc(seq string) {
	switch {
	case strings.HasPrefix(seq, "\x1b]10;?"):
		io.WriteString(s.reply, "\x1b]10;rgb:ffff/ffff/ffff\x1b\\")
	case strings.HasPrefix(seq, "\x1b]11;?"):
		io.WriteString(s.reply, "\x1b]11;rgb:0000/0000/0000\x1b\\")
	}
}

// journeyHome is one newcomer's machine: an empty home, its XDG
// directories and a small git project.
type journeyHome struct {
	bin, config, project, raceLog string
	env                           []string
}

// newJourneyHome builds the child's environment from nothing, so that no
// provider key or setting of whoever runs the test can reach it. Anything
// bound for another host goes to proxy, which records it.
func newJourneyHome(t *testing.T, bin, proxy string) *journeyHome {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &journeyHome{
		bin:     bin,
		config:  filepath.Join(root, "config", "janetcode", "config.json"),
		project: filepath.Join(root, "project"),
		raceLog: filepath.Join(root, "race"),
	}
	for _, d := range []string{"home", "tmp", "project", "config/janetcode"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + filepath.Join(root, "home"),
		"TMPDIR=" + filepath.Join(root, "tmp"),
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"XDG_DATA_HOME=" + filepath.Join(root, "data"),
		"XDG_STATE_HOME=" + filepath.Join(root, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(root, "cache"),
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"SHELL=/bin/sh",
		"JANETCODE_OFFLINE=1",
		"JANETCODE_RELEASES=" + proxy,
		"HTTP_PROXY=" + proxy,
		"HTTPS_PROXY=" + proxy,
		"GORACE=log_path=" + h.raceLog,
	}
	git := exec.Command("git", "init", "-q")
	git.Dir, git.Env = h.project, h.env
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return h
}

func writeJourneyFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// journeyTerm is one run of janetcode on a pty.
type journeyTerm struct {
	t          *testing.T
	ptmx, tty  *os.File
	cmd        *exec.Cmd
	before     *term.State
	exited     chan struct{}
	drained    chan struct{}
	changed    chan struct{} // holds one token after output arrives
	exitErr    error
	mu         sync.Mutex
	scr        *screen
	everything bytes.Buffer // every byte the terminal was sent
}

func (h *journeyHome) start(t *testing.T, args ...string) *journeyTerm {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skip("no pty:", err)
	}
	p := &journeyTerm{t: t, ptmx: ptmx, tty: tty, scr: newScreen(ptmx),
		exited: make(chan struct{}), drained: make(chan struct{}), changed: make(chan struct{}, 1)}
	t.Cleanup(func() { tty.Close(); ptmx.Close() })
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: journeyRows, Cols: journeyCols}); err != nil {
		t.Fatal(err)
	}
	if p.before, err = term.GetState(int(tty.Fd())); err != nil {
		t.Fatal(err)
	}
	p.cmd = exec.Command(h.bin, args...)
	p.cmd.Dir, p.cmd.Env = h.project, h.env
	p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr = tty, tty, tty
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go p.read()
	go func() {
		p.exitErr = p.cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		p.cmd.Process.Kill()
		<-p.exited
		if t.Failed() {
			t.Logf("screen at the end of janetcode %v:\n%s", args, p.screen())
		}
		logs, _ := filepath.Glob(h.raceLog + ".*")
		for _, l := range logs {
			report, _ := os.ReadFile(l)
			t.Errorf("the race detector fired in janetcode:\n%s", report)
		}
	})
	return p
}

func (p *journeyTerm) read() {
	defer close(p.drained)
	b := make([]byte, 32<<10)
	for {
		n, err := p.ptmx.Read(b)
		if n > 0 {
			p.mu.Lock()
			p.everything.Write(b[:n])
			p.scr.feed(b[:n])
			p.mu.Unlock()
			select {
			case p.changed <- struct{}{}:
			default:
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *journeyTerm) screen() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scr.text(p.scr.cells())
}

// waitFor blocks until the screen shows every one of want.
func (p *journeyTerm) waitFor(want ...string) {
	p.t.Helper()
	p.waitUntil(fmt.Sprintf("%q", want), func(s string) bool {
		return !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(s, w) })
	})
}

func (p *journeyTerm) waitUntil(what string, shown func(screen string) bool) {
	p.t.Helper()
	deadline := time.After(journeyPatience)
	exited := p.exited
	for {
		if shown(p.screen()) {
			return
		}
		select {
		case <-p.changed:
		case <-exited:
			// Its last words may still be in the pty.
			exited = nil
			deadline = time.After(time.Second)
		case <-deadline:
			p.t.Fatalf("the screen never showed %s:\n%s", what, p.screen())
		}
	}
}

// keys types s as it stands.
func (p *journeyTerm) keys(s string) {
	p.t.Helper()
	if _, err := io.WriteString(p.ptmx, s); err != nil {
		p.t.Fatalf("typing %q: %v", s, err)
	}
}

// enter types a line, sees it arrive and presses enter. One more copy than
// before, not just any: an older one may be higher up the screen.
func (p *journeyTerm) enter(line string) {
	p.t.Helper()
	had := strings.Count(p.screen(), line)
	p.keys(line)
	p.waitUntil("the typed "+line, func(s string) bool { return strings.Count(s, line) > had })
	p.keys(keyEnter)
}

// quit sends the keys that end the session and checks the terminal is
// handed back as it was found. It returns what is left on the main screen.
func (p *journeyTerm) quit(keys ...string) string {
	p.t.Helper()
	for i, k := range keys {
		if i > 0 {
			p.waitFor(seeQuitArmed)
		}
		p.keys(k)
	}
	select {
	case <-p.exited:
	case <-time.After(journeyPatience):
		p.t.Fatalf("janetcode did not exit:\n%s", p.screen())
	}
	if p.exitErr != nil {
		p.t.Fatalf("exit: %v\n%s", p.exitErr, p.screen())
	}
	after, err := term.GetState(int(p.tty.Fd()))
	// macOS takes a terminal away from everyone when the program that led
	// it exits, so what it was left like cannot be read there.
	gone := runtime.GOOS == "darwin" && errors.Is(err, syscall.ENOTTY)
	if err != nil && !gone {
		p.t.Fatal(err)
	}
	if !gone && !reflect.DeepEqual(p.before, after) {
		p.t.Errorf("terminal settings differ after exit:\nbefore %+v\nafter  %+v", p.before, after)
	}
	// Closing our end of the terminal lets the reader reach the end of
	// what the program wrote.
	p.tty.Close()
	select {
	case <-p.drained:
	case <-time.After(journeyPatience):
		p.t.Fatal("output never ended after exit")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Alternate screen, mouse, focus and paste reporting off; cursor shown.
	for _, m := range []int{1049, 1002, 1006, 1004, 2004} {
		if p.scr.modes[m] {
			p.t.Errorf("terminal mode %d is still on after exit", m)
		}
	}
	if !p.scr.modes[25] {
		p.t.Error("the cursor is still hidden after exit")
	}
	return p.scr.text(p.scr.main)
}

// mustNotHaveShown fails if secret was ever sent to the terminal.
func (p *journeyTerm) mustNotHaveShown(secret string) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	raw := p.everything.String()
	if strings.Contains(raw, secret) || strings.Contains(ansi.Strip(raw), secret) {
		p.t.Errorf("%q was written to the terminal", secret)
	}
}

// A read from the pty can end anywhere, inside a character too.
func TestJourneyScreenTakesReadsCutAnywhere(t *testing.T) {
	const drawn = "\x1b[H│▸ ─────é日本 ok\x1b[2;1H╰──╯"
	whole := newScreen(io.Discard)
	whole.feed([]byte(drawn))
	want := whole.text(whole.cells())
	for i := range len(drawn) {
		s := newScreen(io.Discard)
		s.feed([]byte(drawn[:i]))
		s.feed([]byte(drawn[i:]))
		if got := s.text(s.cells()); got != want {
			t.Fatalf("cut at byte %d:\n%s\nwant:\n%s", i, got, want)
		}
	}
}
