// Package webui serves the session in a browser: the same agent as the TUI,
// streamed over SSE, with permission prompts answered from the page.
package webui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/cron"
	"github.com/xmonader/janetcode/internal/feature"
	"github.com/xmonader/janetcode/internal/flavor"
	"github.com/xmonader/janetcode/internal/inspect"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/memory"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/present"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/quota"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/sessionproto"
	"github.com/xmonader/janetcode/internal/skill"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/trust"
	"github.com/xmonader/janetcode/internal/weburl"
)

// Options configures the browser UI.
type Options struct {
	Agent *agent.Agent
	// Skills says which skills this session has attached and what they
	// cost, for /skills to price them.
	Skills   *skill.Injector
	Session  *session.Session
	Provider string
	Cwd      string
	Version  string
	// Addr is the listen address. Empty means 127.0.0.1:8787.
	Addr string
	// ControlTTL is how long a controlling client may go unheard from
	// before another may take over (default sessionproto.DefaultTTL).
	ControlTTL time.Duration
	// Token is required from every request (see auth.go). Run makes one
	// when it is empty.
	Token string
	// Opened reports the URL once the listener is bound (tests, logs).
	Opened func(url string)

	Inspect   *inspect.Registry
	Memory    *memory.Store
	Jobs      *tool.Jobs
	Features  *feature.Catalog
	ConfigDir string
	// CD is the session's working directory and everything rooted at it;
	// /cd moves them together. Nil disables /cd.
	CD *agent.CD
	// Workspace is the shared host file tools use; /ssh and /docker retarget it.
	Workspace *tool.Workspace

	// Typed collects hosts the user names in their own messages so
	// fetch_url may reach them; @path attachments are expanded with it.
	Typed      *weburl.Set
	Config     *config.Config
	ConfigPath string
	// Quota asks providers what is left of a plan or balance, for /usage.
	// Nil asks nothing.
	Quota *quota.Client
	// Models switches the session onto another model's provider.
	Models func(string) (llm.Provider, string, error)
	// BuildProvider constructs the client for a configured provider by
	// name, so the model switcher can ask each provider what it serves.
	// Nil leaves the switcher with the config's static lists.
	BuildProvider func(name string) (llm.Provider, error)
	// Build constructs the client a whole configuration selects, for
	// /connect to try a provider before switching to it. Nil disables
	// /connect.
	Build func(*config.Config) (llm.Provider, error)
	// MCP describes the MCP servers, for /mcp.
	MCP *MCPOptions
	// Doctor is the same checkup janetcode --doctor prints. It makes a
	// live model call, so it takes the server's context and stops when
	// the server does.
	Doctor func(context.Context, io.Writer) error
	// TrustGate decides how far the project's own capability files are
	// let in (/trust). Nil leaves everything as before the levels.
	TrustGate *trust.Gate
	// Transcribe turns a recording the page made into text (the voice
	// button). Nil hides the button.
	Transcribe func(ctx context.Context, audioPath string) (string, error)
	// Dispatch starts a new background session for prompt in the working
	// directory and returns its id: the dashboard's dispatch box. Nil
	// hides the box.
	Dispatch func(ctx context.Context, prompt string) (string, error)
	// Live starts further sessions in child processes (live.go). Nil
	// offers none.
	Live *LiveOptions
	// Child is set when this process is one of those children
	// (livechild.go). Its token and address are not the user's to choose.
	Child *Child
}

const defaultAddr = "127.0.0.1:8787"

// ListenAddr fills in a missing host so --web 8787 and --web :8787 both
// bind loopback. An explicit host is honoured as given.
func ListenAddr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return defaultAddr
	}
	if !strings.Contains(s, ":") {
		return "127.0.0.1:" + s
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return s
	}
	if host == "" {
		return "127.0.0.1:" + port
	}
	return s
}

// Loopback reports whether addr binds only the local machine.
func Loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// portTaken reports whether err says that the port is in use. Windows has
// its own number for it, WSAEADDRINUSE, which syscall.EADDRINUSE is not.
func portTaken(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10048))
}

// Run listens on opts.Addr and serves until ctx ends. When the asked-for
// port is already taken — a second --web on the same box — it serves on a
// random port instead of refusing to start, and says so next to the URL.
func Run(ctx context.Context, opts Options) error {
	if c := opts.Child; c != nil {
		var cancel context.CancelFunc
		ctx, cancel = c.context(ctx)
		defer cancel()
		opts.Addr, opts.Token, opts.Opened = "127.0.0.1:0", c.token, c.ready
	}
	addr := ListenAddr(opts.Addr)
	ln, err := net.Listen("tcp", addr)
	if err != nil && portTaken(err) {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr == nil {
			ln, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
			if err == nil {
				fmt.Fprintf(os.Stderr, "janetcode: %s is busy; serving on %s instead\n", addr, displayAddr(ln.Addr()))
			}
		}
	}
	if err != nil {
		return err
	}
	url := "http://" + displayAddr(ln.Addr())
	if opts.Token == "" {
		if opts.Token, err = newToken(); err != nil {
			ln.Close()
			return fmt.Errorf("web: making an access token: %w", err)
		}
	}
	url += "/?token=" + opts.Token
	if opts.Opened != nil {
		opts.Opened(url)
	} else {
		backend := opts.Provider + "/" + opts.Agent.Settings().Model
		if opts.Agent.Settings().Provider == nil {
			backend = "not connected: open the page to pick a provider"
		}
		fmt.Fprintf(os.Stderr, "janetcode %s serving %s (%s in %s)\n", opts.Version, url, backend, opts.Cwd)
		if !Loopback(ln.Addr().String()) {
			fmt.Fprintln(os.Stderr, "bound off loopback: the page asks for the token in this link, and without TLS in front the token crosses the network in the clear")
		}
	}
	// The guard decides from Addr whether to insist on a loopback Host.
	// It gets the address actually bound, not the one typed: ":8787" or
	// a bare port binds loopback, and read as typed it has no host, so
	// the guard took it for every interface and let a rebound DNS name in.
	opts.Addr = ln.Addr().String()
	s := newServer(ctx, opts)
	if opts.Agent != nil {
		opts.Agent.NotifyLink = s.notifyLink
	}
	s.askTrust()
	if opts.MCP != nil && opts.MCP.Manager != nil {
		opts.MCP.Manager.SetNotify(s.notice)
	}
	hs := &http.Server{Handler: s.handler()}
	served := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-served:
			// Serve returned on its own; nothing to shut down, and
			// waiting on ctx here would park this goroutine for the rest
			// of the process.
			return
		}
		shctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := hs.Shutdown(shctx); err != nil {
			// An open /events stream never goes idle, so Shutdown waits
			// out its whole grace period and then leaves those
			// connections — and the handler goroutine behind each one —
			// running. Close hangs up on them.
			_ = hs.Close()
		}
	}()
	err = hs.Serve(ln)
	close(served)
	s.closeLive()
	if opts.Child != nil {
		s.waitIdle(3 * time.Second)
	}
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func displayAddr(a net.Addr) string {
	ta, ok := a.(*net.TCPAddr)
	if !ok {
		return a.String()
	}
	if ta.IP == nil || ta.IP.IsUnspecified() {
		return fmt.Sprintf("127.0.0.1:%d", ta.Port)
	}
	return ta.String()
}

type server struct {
	opts Options
	// connectMeta is what the last /connect listing said about each
	// model, saved with the one picked. Guarded by mu.
	connectMeta map[string]llm.ModelInfo
	// indexHTML is the page with the server's build stamped into the
	// __janetUIBuild placeholder, so the page can tell when it is
	// running JavaScript from an older binary (the server restarted).
	indexHTML []byte
	// life ends when Run's context does. Every turn, background command
	// and subagent this server starts derives its context from it, so
	// shutting the server down stops them rather than leaving them
	// running against a server nobody can reach.
	life context.Context
	// tickets are the one-time logins notification links carry.
	tickets *tickets

	mu  sync.Mutex
	seq int
	// run names this server's event numbering in the ids /events writes.
	run     string
	log     []envelope
	subs    map[chan envelope]struct{}
	entries []*entry
	nextID  int
	running bool
	// turns and ended are what unread.go says of this session.
	turns   int
	ended   string
	phase   string
	phaseAt time.Time // when a streaming phase was last sent, for throttling
	// phaseSince is when phase last changed, so a wait it names ("in 3s")
	// can count down instead of sitting still.
	phaseSince time.Time
	started    time.Time
	// pausedBefore is the agent's paused time when this work began.
	pausedBefore time.Duration
	cancel       context.CancelFunc
	queued       []queuedItem
	// byHand are the owner's typed prompts not yet sent (guarded by mu):
	// only a turn made of one may use the approver model.
	byHand   map[string]string
	queueSeq int
	// drafts are the unsent diff comments as the status shows them; diffMu
	// serializes the web's changes to the agent's own list.
	drafts  []draftView
	diffMu  sync.Mutex
	pending *permReq
	// approveSlot holds one token while a permission prompt is up, so
	// concurrent approvals queue instead of replacing one another.
	approveSlot chan struct{}
	asking      *askReq
	secreting   *secretReq    // the open secret request, if any
	secretSlot  chan struct{} // one secret card at a time
	askSlot     chan struct{} // the same, for the ask tool's questions
	status      string
	verbose     bool
	// openedAt is when this server came up, which is what /perf reports
	// the in-turn time as a share of: the rest of it is the user
	// reading and typing, and that is not the harness being slow.
	openedAt time.Time
	// The model switcher's live listing: what the providers served last,
	// when they served it, and whether a sweep is running.
	modelsMu       sync.Mutex
	modelsAt       time.Time
	modelsCache    []modelGroup
	modelsFetching bool
	// lastAssistant is the entry the current turn's answer streams into,
	// stamped with the turn's bill when the turn finishes.
	lastAssistant string

	// dirMu guards dir, the directory this session is rooted at. It is
	// separate from mu because the hello payload reads it while mu is
	// held.
	dirMu sync.RWMutex
	dir   string

	// sessMu guards opts.Session, the one option /new, /load and /fork
	// replace while other requests are reading it. Everything reads it
	// through sess().
	sessMu sync.RWMutex

	// provMu guards opts.Provider, which /connect and /model rename while
	// every open page is reading it. Everything reads it through
	// provider().
	provMu sync.RWMutex

	// cfgMu guards *opts.Config: /connect replaces it and /model, /config
	// and /cua set fields of it from one request while others (the
	// connect form, the model menu) read it. The maps in it are replaced,
	// never written in place, so a copy taken under the lock stays whole.
	cfgMu sync.RWMutex

	// mcpMu guards opts.MCP.Project and ProjectHash, which /mcp add and
	// remove record from runBusy's goroutine while a plain /mcp, which
	// runs outside it, lists them.
	mcpMu sync.Mutex

	// live is the children this server runs.
	live liveSet

	// switchMu is held for writing while the server moves to another
	// session and for reading by anything that must act on the session it
	// checked is still current (reportTask). beforeTaskReport is a test
	// seam between that check's lock and the check.
	switchMu         sync.RWMutex
	beforeTaskReport func()

	// taskMu guards taskCtx, the context of the current session's
	// background subagents (cmd_agents.go).
	taskMu   sync.Mutex
	taskCtx  context.Context
	taskStop context.CancelFunc

	// ctl is which client controls the session (control.go).
	ctl *sessionproto.Table

	// limit is the wait for a used-up plan window (limitresume.go).
	limit limitState

	// guest is the guest link and the messages guests left (guest.go).
	guest guestShare
	// base is the scheme and host the owner last reached the server by,
	// the front of a guest link.
	base atomic.Pointer[string]
}

// sess is the session this server is logging to, or nil.
func (s *server) sess() *session.Session {
	s.sessMu.RLock()
	defer s.sessMu.RUnlock()
	return s.opts.Session
}

// setSession points the server at another session (/new, /load, /fork).
func (s *server) setSession(v *session.Session) {
	s.switchMu.Lock()
	defer s.switchMu.Unlock()
	s.sessMu.Lock()
	s.opts.Session = v
	s.sessMu.Unlock()
	// A wait for a limit belongs to the session being left.
	s.cancelLimit()
	// Its subagents end with the session they were started in.
	s.endTasks()
	// A control lease is for one session: every client's old lease is
	// stale once the server moves to another.
	s.ctl.Reset()
	// A guest link follows one session: leaving it ends the link.
	s.guestSessionChanged(v)
	s.forgetEnded()
}

// provider is the name of the provider the session talks to.
func (s *server) provider() string {
	s.provMu.RLock()
	defer s.provMu.RUnlock()
	return s.opts.Provider
}

// setProvider records a switch of provider (/connect, /model).
func (s *server) setProvider(name string) {
	s.provMu.Lock()
	s.opts.Provider = name
	s.provMu.Unlock()
}

// cwd is the directory this session is rooted at.
func (s *server) cwd() string {
	s.dirMu.RLock()
	defer s.dirMu.RUnlock()
	return s.dir
}

// setCwd records where /cd moved the session.
func (s *server) setCwd(dir string) {
	s.dirMu.Lock()
	defer s.dirMu.Unlock()
	s.dir = dir
}

type envelope struct {
	Seq int `json:"seq"`
	// first is the seq the event's entry was first logged under, which is
	// its place in the thread (see logLocked). 0 outside the log.
	first     int
	Type      string           `json:"type"`
	Entry     *entry           `json:"entry,omitempty"`
	Status    *statusPayload   `json:"status,omitempty"`
	Perm      *permPayload     `json:"permission,omitempty"`
	Hello     *helloPayload    `json:"hello,omitempty"`
	Notice    string           `json:"notice,omitempty"`
	Error     string           `json:"error,omitempty"`
	Questions []agent.Question `json:"questions,omitempty"`
	// QuestionID names the batch in Questions; an answer must carry it.
	QuestionID string `json:"question_id,omitempty"`
	// Secret is an open secret request (see secretPayload); absent clears it.
	Secret *secretPayload `json:"secret,omitempty"`
	// Compose is a draft for the composer: /commit and /pr put the
	// command that commits or pushes there for the user to edit and send.
	Compose string `json:"compose,omitempty"`
	// Guest is the state of guest-link sharing, sent to the owner's page
	// only: the guest stream never carries it.
	Guest *guestPayload `json:"guest,omitempty"`
	// Live is the latest output of a running command (see emitLive).
	Live *liveOutput `json:"live,omitempty"`
	// Control is who controls the session, as this stream's client sees
	// it: on hello, and again whenever it changes (see control.go).
	Control *sessionproto.Snapshot `json:"control,omitempty"`
}

type helloPayload struct {
	Cwd string `json:"cwd"`
	// CwdShort is Cwd with the home directory written as ~, for display.
	CwdShort string `json:"cwd_short"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Session  string `json:"session"`
	Title    string `json:"title"`
	Version  string `json:"version"`
	Yolo     bool   `json:"yolo"`
	Away     bool   `json:"away"`
	Auto     bool   `json:"auto"`
	Edits    bool   `json:"edits"`
	Plan     bool   `json:"plan"`
	ReadOnly bool   `json:"readonly"`
	Mode     string `json:"mode"`
	// Connected is false on a first run with no key: the page opens the
	// connect form.
	Connected bool `json:"connected"`
}

type statusPayload struct {
	Running bool   `json:"running"`
	Phase   string `json:"phase"`
	Elapsed string `json:"elapsed,omitempty"`
	// Pausable says /pause would hold the running turn; Pause is "pending"
	// or "paused" once asked (pause.go).
	Pausable bool   `json:"pausable,omitempty"`
	Pause    string `json:"pause,omitempty"`
	CtxPct   int    `json:"ctx_pct"`
	Queued   int    `json:"queued"`
	// Retryable says /retry can carry on the last turn: the error card's
	// Retry button asks for that, and offers it after a reload too.
	Retryable bool `json:"retryable,omitempty"`
	// Queue is what waits, in order; a guest's status carries none of it.
	Queue []queueView `json:"queue,omitempty"`
	// Drafts are the diff comments not yet sent.
	Drafts   []draftView `json:"drafts,omitempty"`
	Yolo     bool        `json:"yolo"`
	Away     bool        `json:"away"`
	Auto     bool        `json:"auto"`
	Edits    bool        `json:"edits"`
	Plan     bool        `json:"plan"`
	ReadOnly bool        `json:"readonly"`
	DryRun   bool        `json:"dry_run"`
	Mode     string      `json:"mode"`
	// Effort is the reasoning tier the session asks for, empty when it
	// is the provider's own default — the chip beside the mode.
	Effort  string `json:"effort,omitempty"`
	Verbose bool   `json:"verbose"`
	Status  string `json:"status,omitempty"`
	Cost    string `json:"cost,omitempty"`
	// Turns counts the turns that ended here: the page showing them says
	// how far it got (unread.go).
	Turns int `json:"turns,omitempty"`
	// FileMode is the file admission mode ("workspace" or "explicit"), and
	// Admitted and Attached the paths on its two lists: the files chip.
	FileMode string   `json:"file_mode,omitempty"`
	Admitted []string `json:"admitted,omitempty"`
	Attached []string `json:"attached,omitempty"`
}

type permPayload struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Preview string `json:"preview,omitempty"`
	Warning string `json:"warning,omitempty"`
	// Warnings is Warning split into its separate causes, plus the ones
	// the page's server adds (a path outside the workspace); Source is
	// what made the call ask (see agent.ToolCall.Source).
	Warnings []string `json:"warnings,omitempty"`
	Source   string   `json:"source,omitempty"`
	// Explain is "Asked because …; to stop: …" (agent.ToolCall.Explain).
	Explain    string `json:"explain,omitempty"`
	Rule       string `json:"rule,omitempty"`
	Expandable bool   `json:"expandable,omitempty"`
	// Rungs is the ladder of rules the "remember this rule" button may
	// save, narrowest first, and RuleIndex the one it starts on — the
	// same choice the terminal offers with its arrow keys (see
	// perm.SuggestLadder). One rung means there is nothing to choose.
	Rungs     []permRung `json:"rungs,omitempty"`
	RuleIndex int        `json:"ruleIndex,omitempty"`
	// Learned is the ledger's note that this call's shape has been
	// approved several times with no refusal (see agent.ToolCall), shown
	// next to Rule so the "remember this rule" button explains itself.
	Learned string `json:"learned,omitempty"`
	// Impact is the reach of an edit_file or write_file call to an
	// existing file — the symbols it redefines, their references, their
	// tests, and the checks that will run (see package impact) — carried
	// verbatim from agent.ToolCall.Impact. "" for every other call and for
	// a new file.
	Impact string `json:"impact,omitempty"`
}

// permRung is one choosable rule on a prompt's ladder, with the ledger's
// note about that exact rule.
type permRung struct {
	Rule    string `json:"rule"`
	Learned string `json:"learned,omitempty"`
}

func newServer(life context.Context, opts Options) *server {
	s := &server{
		opts:     opts,
		life:     life,
		tickets:  newTickets(),
		run:      rand.Text(),
		dir:      opts.Cwd,
		subs:     map[chan envelope]struct{}{},
		openedAt: time.Now(),
		ctl:      sessionproto.NewTable(controlTTL(opts), nil),

		approveSlot: make(chan struct{}, 1),
		askSlot:     make(chan struct{}, 1),
		secretSlot:  make(chan struct{}, 1),
	}
	// Stamp the binary's build into the page. The value lands inside a
	// JS string literal, so quote it like one — a version containing a
	// quote or newline must not break out.
	if raw, err := staticFS.ReadFile("static/index.html"); err == nil {
		s.indexHTML = bytes.Replace(raw,
			[]byte(`window.__janetUIBuild = "__JANET_UI_BUILD__";`),
			[]byte("window.__janetUIBuild = "+strconv.Quote(opts.Version)+";"),
			1)
	} else {
		s.indexHTML = []byte("(missing embedded index.html)")
	}
	// A server pointed at a session with history starts with that
	// history on the thread — the way /resume rebuilds it — instead of a
	// blank transcript until something new happens.
	if opts.Session != nil {
		if msgs := session.FoldSurface(opts.Session.Events()); len(msgs) > 0 {
			s.replayHistory(msgs)
		}
	}
	s.noteInterrupted()
	if opts.Agent != nil {
		opts.Agent.Approver = s
		opts.Agent.Asker = s
		opts.Agent.LiveOutput = true
		opts.Agent.TaskTool().SetTeamNotice(s.notice)
		if opts.Agent.Cron != nil {
			opts.Agent.Cron.SetOnNotice(s.notice)
			opts.Agent.Cron.OnFire = func(id, prompt string) {
				s.cronFire(id, prompt)
			}
		}
	}
	return s
}

func (s *server) cronFire(id, prompt string) {
	if s.opts.Agent.Cron.Isolated(id) {
		s.fireIsolated(id, prompt)
		return
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if running {
		s.notice("loop " + id + " skipped · a turn is running")
		return
	}
	s.notice("loop " + id)
	s.startHarnessTurn(prompt + cron.Rules)
}

func (s *server) handler() http.Handler {
	return s.guard(s.control(s.routes()))
}

// routes is every path the server answers, before guard.
func (s *server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	file := http.FileServer(http.FS(static))
	mux.Handle("/static/", http.StripPrefix("/static/", cacheOff(file)))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.indexHTML)
	})
	mux.HandleFunc("/events", s.events)
	mux.HandleFunc("/api/control", s.controlAPI)
	mux.HandleFunc("/api/state", s.state)
	mux.HandleFunc("/api/prompt", s.prompt)
	mux.HandleFunc("/api/steer", s.steer)
	mux.HandleFunc("/api/queue", s.queueAPI)
	mux.HandleFunc("/api/diffcomment", s.diffCommentAPI)
	mux.HandleFunc("/api/cancel", s.doCancel)
	mux.HandleFunc("/api/permission", s.permission)
	mux.HandleFunc("/api/question", s.questionAPI)
	mux.HandleFunc("/api/secret", s.secretAPI)
	mux.HandleFunc("/api/command", s.command)
	mux.HandleFunc("/api/commands", s.commandsAPI)
	mux.HandleFunc("/api/models", s.modelsAPI)
	mux.HandleFunc("/api/connect", s.connectAPI)
	mux.HandleFunc("/api/inspect", s.inspectAPI)
	mux.HandleFunc("/api/sessions", s.sessionsAPI)
	mux.HandleFunc("/api/dashboard", s.dashboardAPI)
	mux.HandleFunc("/api/dashboard/", s.dashboardOp)
	mux.HandleFunc("/api/session/", s.sessionOp)
	mux.HandleFunc("/api/workspace/check", s.workspaceCheck)
	mux.HandleFunc("/api/workspace/apply", s.workspaceApply)
	mux.HandleFunc("/api/panel", s.panelAPI)
	mux.HandleFunc("/api/workspace", s.workspaceAPI)
	mux.HandleFunc("/api/agent", s.agentAPI)
	mux.HandleFunc("/api/job", s.jobAPI)
	mux.HandleFunc("/api/ptc", s.ptcAPI)
	mux.HandleFunc("/api/trajectory", s.trajectoryAPI)
	mux.HandleFunc("/api/trajectory/timeline", s.trajectoryTimelineAPI)
	mux.HandleFunc("/api/trajectory/raw", s.trajectoryRawAPI)
	mux.HandleFunc(termPath, s.termAPI)
	mux.HandleFunc("/api/change", s.changeAPI)
	mux.HandleFunc("/api/download", s.downloadAPI)
	mux.HandleFunc("/api/new", s.newChat)
	mux.HandleFunc("/api/load", s.loadSession)
	mux.HandleFunc("/api/upload", s.upload)
	mux.HandleFunc("/api/voice", s.voiceAPI)
	mux.HandleFunc("/api/ui", s.uiAPI)
	mux.HandleFunc("/api/complete", s.completeAPI)
	mux.HandleFunc("/api/suggest", s.suggestAPI)
	mux.HandleFunc("/api/mermaid", s.mermaidAPI)
	mux.HandleFunc("/page/", s.pageAPI)
	mux.HandleFunc("/api/guest", s.guestAPI)
	mux.HandleFunc("/api/live", s.liveAPI)
	mux.HandleFunc("/api/live/self", s.liveSelfAPI)
	mux.HandleFunc("/api/live/seen", s.liveSeenAPI)
	mux.HandleFunc("/s/", s.liveProxy)
	return mux
}

func (s *server) hello() helloPayload {
	h := helloPayload{
		Cwd:      s.cwd(),
		CwdShort: perm.ShortenHome(s.cwd()),
		Provider: s.provider(),
		Version:  s.opts.Version,
	}
	if s.opts.Agent != nil {
		modes := s.opts.Agent.Settings()
		h.Model = modes.Model
		h.Yolo = modes.AutoApprove
		h.Away = s.opts.Agent.Away()
		h.Auto = modes.AutoMode
		h.Edits = modes.AutoEdits
		h.Plan = modes.PlanMode
		h.ReadOnly = modes.ReadOnly
		h.Mode = sessionMode(s.opts.Agent)
		h.Connected = modes.Provider != nil
		if !h.Connected {
			// The config's default names a model nothing will answer
			// for; the header says "not connected" instead.
			h.Provider, h.Model = "", ""
		}
	}
	if s.sess() != nil {
		h.Session = s.sess().Meta.ID
		h.Title = session.CleanTitle(s.sess().Title())
	}
	return h
}

func (s *server) snapshot() (helloPayload, []entry, *permPayload, []agent.Question, statusPayload) {
	s.mu.Lock()
	// Copies, not the pointers: /api/state used to serialise entries the
	// agent's goroutine was still writing to.
	ents := make([]entry, 0, len(s.entries))
	for _, e := range s.entries {
		ents = append(ents, *e)
	}
	var p *permPayload
	if s.pending != nil {
		pp := s.permOf(s.pending.call)
		p = &pp
	}
	var qs []agent.Question
	if s.asking != nil {
		// Copied for the same reason as the entries: AskTimedOut changes
		// them under the lock while this is serialised outside it.
		qs = append([]agent.Question(nil), s.asking.questions...)
	}
	f := s.stateLocked()
	s.mu.Unlock()
	return s.hello(), ents, p, qs, s.statusOf(f)
}

func (s *server) state(w http.ResponseWriter, r *http.Request) {
	hello, ents, p, _, st := s.snapshot()
	secretNow := s.secretPending()
	// Read together, so the id is the one of the questions beside it.
	questionID, qs := s.openQuestions()
	writeJSON(w, map[string]any{
		"hello":       hello,
		"entries":     ents,
		"permission":  p,
		"questions":   qs,
		"question_id": questionID,
		"secret":      secretNow,
		"status":      st,
		"guest":       s.guestPayload(),
		"control":     s.controlView(clientID(r)),
	})
}

func (s *server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "stream unsupported", http.StatusInternalServerError)
		return
	}
	client := clientID(r)
	// An observer follows the session and can change nothing; a stream
	// without a role belongs to a client that may take control.
	if r.URL.Query().Get("role") == "observer" {
		defer s.ctl.Watch(client)()
	}
	// since lets a client that kept what it had seen skip the replay of it.
	var since int
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			http.Error(w, "bad since", http.StatusBadRequest)
			return
		}
		since = n
	}
	// An EventSource that reconnects names the last event it got. Its URL
	// still says what it said at first, so the later of the two counts.
	since = max(since, s.lastEventID(r))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	ch := make(chan envelope, 64)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	replay := s.replayLocked(since)
	h := s.hello()
	busy, queued := s.running, len(s.queued)
	s.mu.Unlock()
	ctl := s.ctl.View(client, busy, queued)
	hello := envelope{Type: "hello", Hello: &h, Control: &ctl}

	writeSSE(w, hello)
	fl.Flush()
	for _, e := range replay {
		s.writeEvent(w, e)
	}
	fl.Flush()

	ctx := r.Context()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	defer func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.life.Done():
			// The server is going away: say so, so a client does not
			// mistake the hang-up for a network blip and retry into it.
			writeSSE(w, envelope{Type: "bye", Notice: "the server is shutting down"})
			fl.Flush()
			return
		case e, ok := <-ch:
			if !ok {
				return // fell behind; the browser reconnects and replays
			}
			s.writeEvent(w, e)
			fl.Flush()
		case <-tick.C:
			// An open stream is the controller's heartbeat.
			s.ctl.Touch(client)
			st := s.statusNow()
			writeSSE(w, envelope{Type: "status", Status: &st})
			if now := s.controlView(client); !now.Same(ctl) {
				ctl = now
				writeSSE(w, envelope{Type: "control", Control: &now})
			}
			fl.Flush()
		}
	}
}

// completeAPI lists @path completions for the composer, the same source
// the TUI's tab completion uses.
func (s *server) completeAPI(w http.ResponseWriter, r *http.Request) {
	cwd, q := s.cwd(), r.URL.Query().Get("q")
	paths := prompt.CompletePath(cwd, q)
	// The first search of a tree waits briefly for its file list: the
	// page asks once per keystroke and would not ask again.
	if ready := prompt.Indexing(cwd); ready != nil && q != "" {
		select {
		case <-ready:
			paths = prompt.CompletePath(cwd, q)
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}
	writeJSON(w, paths)
}

func ptr[T any](v T) *T { return &v }

// cacheOff forces revalidation of the embedded assets. The embed FS has no
// modtimes, so without this browsers heuristically cache app.js/app.css and
// keep showing a stale UI after an upgrade.
func cacheOff(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

func (s *server) emit(e envelope) {
	s.mu.Lock()
	s.seq++
	e.Seq = s.seq
	// "connect" is a request to open the connect form now, not session
	// state: kept in the log it was replayed to every page that loaded or
	// reconnected afterwards, and the form popped open again long after
	// the provider was connected.
	// "compose" likewise: a replayed draft would overwrite what the user
	// has typed since.
	if e.Type != "connect" && e.Type != "compose" {
		s.logLocked(e)
	}
	for ch := range s.subs {
		select {
		case ch <- e:
		default:
			// This page is not keeping up. Dropping the event on the
			// floor left it quietly out of step with the session for as
			// long as it stayed open; ending its stream instead makes the
			// browser reconnect, and a new stream replays the log.
			delete(s.subs, ch)
			close(ch)
		}
	}
	s.mu.Unlock()
}

// logLocked keeps e for the pages that connect later. An entry is sent
// whole each time it changes, once per streamed delta, so its newest event
// takes the place of the one before: with all of them kept, a 70 KB answer
// was a replay of over 100 MB, which a page could not take in before the
// live events behind it overflowed its queue and it was dropped to start
// again. Called with mu held.
func (s *server) logLocked(e envelope) {
	e.first = e.Seq
	if e.Type == "reset" {
		// The page empties its thread on it. An entry that got in between
		// the thread being cleared and this event must not take its later
		// states to a place before it.
		s.log = slices.DeleteFunc(s.log, func(old envelope) bool { return old.Entry != nil })
	}
	if e.Entry != nil {
		// Nearly always the last few: the open entry is what changes.
		for i := len(s.log) - 1; i >= 0; i-- {
			if old := s.log[i]; old.Entry != nil && old.Entry.ID == e.Entry.ID {
				e.first = old.first
				s.log[i] = e
				return
			}
		}
	}
	s.log = append(s.log, e)
	if len(s.log) > maxLog {
		s.trimLocked()
	}
}

// maxLog is how many events are kept, and keptLog how many are left when
// there are more.
const maxLog, keptLog = 2000, 1500

// trimLocked drops the events that are oldest by when they happened. Their
// place in the log does not say: a tool that ran long finishes in the place
// it started in, and a page that was away when it did would never hear of
// it. Called with mu held.
func (s *server) trimLocked() {
	seqs := make([]int, len(s.log))
	for i, e := range s.log {
		seqs[i] = e.Seq
	}
	slices.Sort(seqs)
	oldest := seqs[len(seqs)-keptLog]
	kept := make([]envelope, 0, maxLog+1)
	for _, e := range s.log {
		if e.Seq >= oldest {
			kept = append(kept, e)
		}
	}
	s.log = kept
}

// replayLocked is what a client that has every event up to since is
// missing. Entries come in the order of the thread, which is the order a
// page appends them in. An event goes out under its place's seq, or under
// its own when the client already has the place, so the numbers only rise
// and a client cut off partway resumes from the last one without a gap; it
// may get an entry's newest state twice, which changes nothing. Called
// with mu held.
func (s *server) replayLocked(since int) []envelope {
	var out []envelope
	for _, e := range s.log {
		if e.Seq <= since {
			continue
		}
		if e.first > since {
			e.Seq = e.first
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b envelope) int { return a.Seq - b.Seq })
	return out
}

// lastEventID is the seq in the request's Last-Event-ID, 0 when it has
// none or one from another run of the server: the numbers start again with
// the process, and a page that outlived it has seen none of these events.
func (s *server) lastEventID(r *http.Request) int {
	run, seq, _ := strings.Cut(r.Header.Get("Last-Event-ID"), ".")
	n, err := strconv.Atoi(seq)
	if run != s.run || err != nil || n < 0 {
		return 0
	}
	return n
}

// writeEvent sends a session event with the id a reconnecting EventSource
// gives back (see lastEventID).
func (s *server) writeEvent(w http.ResponseWriter, e envelope) {
	if e.Seq > 0 {
		fmt.Fprintf(w, "id: %s.%d\n", s.run, e.Seq)
	}
	writeSSE(w, e)
}

func (s *server) prompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Text    string             `json:"text"`
		Secrets agent.SecretChoice `json:"secrets"`
		// Plain says the text is a prompt whatever it starts with: the
		// page sets it when a paste put the "/" or "!" there.
		Plain bool `json:"plain"`
		// Typed is what the composer held, pastes as placeholders; nil when
		// it is all of Text.
		Typed *string `json:"typed"`
	}
	if !readMessage(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		http.Error(w, "empty", http.StatusBadRequest)
		return
	}
	shell := !body.Plain && strings.HasPrefix(text, "!")
	line, safe, ok := s.secretsDecided(w, text, body.Secrets, true, shell)
	if !ok {
		return
	}
	typed := line
	if body.Typed != nil {
		typed = *body.Typed
	}
	submit := s.submitAs
	if body.Plain {
		submit = s.submitTyped
	}
	if err := submit(line, typed); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]string{"ok": "1", "text": safe})
}

func (s *server) submit(text string) error { return s.submitAs(text, text) }

// submitAs is submit with the part of text the user typed (submitTyped).
func (s *server) submitAs(text, typed string) error {
	if strings.HasPrefix(text, "/") {
		return s.runCommand(text)
	}
	if strings.HasPrefix(text, "!") {
		s.runShell(strings.TrimSpace(text[1:]))
		return nil
	}
	return s.submitTyped(text, typed)
}

// submitTyped sends a prompt the user typed or pasted. typed is the part they
// typed, which is what the approver model is told they asked for.
func (s *server) submitTyped(text, typed string) error {
	s.mu.Lock()
	if s.byHand == nil {
		s.byHand = map[string]string{}
	}
	s.byHand[text] = typed
	s.mu.Unlock()
	return s.queueOrStart(text, true)
}

// readMessage decodes a message the page sends, and says so when it is too
// big rather than cutting it and calling what is left bad JSON.
func readMessage(w http.ResponseWriter, r *http.Request, body any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(body)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		http.Error(w, "not sent: the message is over 1 MiB", http.StatusRequestEntityTooLarge)
	case err != nil:
		http.Error(w, "bad json", http.StatusBadRequest)
	}
	return err == nil
}

// submitPlain sends text to the model as a prompt, whatever it starts
// with: no slash command or shell line is looked for. It queues behind a
// running turn.
func (s *server) submitPlain(text string) error { return s.queueOrStart(text, false) }

// queueOrStart is submitPlain; own says the composer sent it.
func (s *server) queueOrStart(text string, own bool) error {
	if strings.HasPrefix(text, settingMark) {
		return fmt.Errorf("a prompt cannot start with a NUL byte")
	}
	if !s.connected() {
		// Nothing to send it to yet. The prompt stays in the composer
		// (the page keeps it on an error) and the connect form opens.
		s.emit(envelope{Type: "connect"})
		return fmt.Errorf("not connected to a provider yet")
	}
	s.mu.Lock()
	if s.running {
		s.enqueueLocked(text)
		s.queued[len(s.queued)-1].own = own
		n := len(s.queued)
		s.mu.Unlock()
		s.emit(envelope{Type: "notice", Notice: fmt.Sprintf("queued %d · sends when this turn ends", n)})
		s.emitStatus()
		return nil
	}
	s.mu.Unlock()
	s.startTurn(text)
	return nil
}

// begin marks the session busy and returns the context the work runs on.
// ok is false when something is already running: a turn, a shell command
// and /compact each own the agent's history while they run, so only one
// of them may. esc cancels the context; end releases it.
func (s *server) begin(phase string) (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return nil, false
	}
	return s.beginLocked(phase), true
}

func (s *server) beginLocked(phase string) context.Context {
	s.running = true
	s.setPhaseLocked(phase)
	s.started, s.pausedBefore = time.Now(), s.pausedTotal()
	ctx, cancel := context.WithCancel(s.life)
	s.cancel = cancel
	return ctx
}

// end marks the work finished and hands back the next queued prompt —
// taken under the lock, so one arriving in the same moment is not lost —
// and how long the work took. A failed turn drops the queue: what was
// queued was queued behind work that did not happen.
//
// When there is a next prompt the session never goes idle: its turn is
// begun under the same lock, and nextCtx is its context for runTurn. It
// used to be marked idle and the next turn started afterwards; a prompt
// sent in between saw an idle session and started ahead of it, and the
// queued prompt's own begin then failed and it was dropped without a word.
func (s *server) end(failed bool) (next string, nextCtx context.Context, elapsed time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	elapsed = s.idleLocked()
	switch {
	case failed:
		s.queued = nil
	case len(s.queued) > 0:
		next, s.queued = s.queued[0].text, s.queued[1:]
		nextCtx = s.beginLocked("thinking")
	}
	return next, nextCtx, elapsed
}

// idle marks the session idle and leaves the queue alone, for work that
// starts a turn of its own afterwards (a recipe's handover).
func (s *server) idle() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleLocked()
}

func (s *server) idleLocked() time.Duration {
	s.running = false
	s.setPhaseLocked("")
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	return s.worked(s.started, s.pausedBefore)
}

// startHarnessTurn starts a turn the harness sent on its own — a goal
// round, a /loop firing — which nobody need be watching: a question in it
// waits only the unattended time (agent.MarkUnattendedTurn).
func (s *server) startHarnessTurn(text string) {
	if s.opts.Agent != nil {
		s.opts.Agent.MarkUnattendedTurn()
	}
	s.startTurn(text)
}

func (s *server) startTurn(text string) {
	ctx, ok := s.begin("thinking")
	if !ok {
		// Something started between the caller finding the session idle
		// and here: a prompt sent in the moment a turn ended, while the
		// next queued one was on its way in. Returning dropped this one
		// without a word; it waits at the head of the queue instead.
		s.mu.Lock()
		s.queued = append([]queuedItem{s.newQueuedLocked(text)}, s.queued...)
		s.mu.Unlock()
		s.emitStatus()
		return
	}
	s.runTurn(ctx, text)
}

// runTurn sends text on a turn already begun with ctx.
func (s *server) runTurn(ctx context.Context, text string) { s.sendTurn(ctx, text, true) }

// runFileTurn is runTurn for a message made from file text: its @words
// attach nothing and its hosts are not hosts the user named.
func (s *server) runFileTurn(ctx context.Context, text string) { s.sendTurn(ctx, text, false) }

func (s *server) sendTurn(ctx context.Context, text string, typed bool) {
	// A new prompt, typed or the harness's own, ends a wait for a limit.
	s.cancelLimit()
	s.statusSet("")

	// Before the message goes: the browser sends no keystrokes to notice
	// an expired cache by.
	s.cacheNotice()
	s.add(entry{Kind: "user", Text: text})
	s.add(entry{Kind: "thinking"})
	s.emitStatus()
	if typed && s.opts.Typed != nil {
		s.opts.Typed.Note(text)
	}
	blocks := []llm.Block{{Type: llm.BlockText, Text: text}}
	var expanded string
	var atts []prompt.Attachment
	if typed {
		expanded, atts = prompt.ExpandMentions(s.cwd(), text)
	}
	agent.NoteMentions(s.opts.Workspace, s.sess(), prompt.Paths(atts))
	if len(atts) > 0 {
		names := make([]string, len(atts))
		for i, a := range atts {
			names[i] = a.Path
		}
		s.add(entry{Kind: "notice", Text: "attached " + strings.Join(names, " · ")})
		blocks = append([]llm.Block{{Type: llm.BlockText, Text: expanded}}, prompt.ImageBlocks(atts)...)
	}
	ag := s.opts.Agent
	s.mu.Lock()
	asked, byHand := s.byHand[text]
	delete(s.byHand, text)
	s.mu.Unlock()
	if byHand && typed && ag != nil {
		ag.PersonTyped(asked)
	}
	go func() {
		err := ag.RunBlocks(ctx, blocks, s.apply)
		s.finish(err)
	}()
}

func (s *server) finish(err error) {
	// A turn that failed never sent EvTurnDone, so rows it had open —
	// the thinking placeholder, half an answer — stayed live above the
	// error card. Close them whatever the outcome.
	s.closeOpen()
	if err == nil {
		// Before the session is idle: this rewrites its file, and an idle
		// session may be resumed, forked or left at any moment.
		s.titleFromFirstPrompt()
	}
	next, nextCtx, elapsed := s.end(err != nil)
	next, nextCtx = s.applyQueuedSettings(next, nextCtx)
	s.touchRuns()
	switch {
	case err == nil:
		s.cancelLimit()
		s.statusSet("done in " + textfmt.Duration(elapsed))
	case errors.Is(err, context.Canceled):
		// Stop cancels the request mid-flight, and the HTTP client hands
		// back a *url.Error wrapping context.Canceled; comparing with ==
		// missed it and pressing Stop drew a red "Post ...: context
		// canceled" card with a Retry button. Stopping is not a failure.
		s.cancelLimit()
		s.notice("stopped after " + textfmt.Duration(elapsed))
		s.statusSet("stopped")
	default:
		x := llm.Explain(err, providerDisplayName(s.provider()), webRemedies)
		card := errorCard{Explanation: x}
		if strings.Contains(x.Next, webRemedies.Key) {
			// The fix is in the connect form: a button opens it,
			// where the terminal would name /connect.
			card.Fix = "connect"
		}
		s.add(entry{Kind: "error", Text: x.String(), Data: card, Error: true})
		// The card right above says what failed; the status line only
		// says the turn is over, rather than repeating the headline.
		s.statusSet("turn failed")
		s.offerLimitResume(err)
	}
	s.emitStatus()
	if next != "" {
		s.runTurn(nextCtx, next)
		return
	}
	// An active goal keeps the session going after the turn, the way
	// /goal works in the TUI, until the model marks it complete or
	// blocked (or the round cap ends it).
	if err == nil && s.opts.Agent != nil {
		if cont := s.opts.Agent.GoalContinuation(s.life); cont != "" {
			s.notice("◉ goal round: " + cont)
			s.startHarnessTurn(cont)
			return
		}
	}
	s.turnEnded(err)
}

// setPhaseLocked sets what the turn is doing, noting when it changed.
// Called with mu held.
func (s *server) setPhaseLocked(phase string) {
	if phase != s.phase {
		s.phaseSince = time.Now()
	}
	s.phase = phase
}

// webRemedies are the page's words for the fixes a provider failure calls
// for. The key or URL is fixed in the connect form, which the error card
// opens with a button (errorCard.Fix).
var webRemedies = llm.Remedies{
	Key:   "in the connection settings",
	Model: "with the model picker",
}

// errorCard is a provider failure as the page draws it: the explanation,
// and which button, if any, fixes it.
type errorCard struct {
	llm.Explanation
	Fix string `json:"fix,omitempty"`
}

// providerDisplayName is the name a person knows a provider by
// ("OpenRouter"), for a configured name that matches a preset.
func providerDisplayName(name string) string {
	if p, ok := config.FindPreset(name); ok && p.Label != "" {
		label, _, _ := strings.Cut(p.Label, " (")
		return label
	}
	return name
}

// titleFromFirstPrompt names an untitled session after its first prompt
// once a turn has finished, as headless mode does. Without it the rail
// named the live session by its id. No model call: it is free, instant,
// and cannot fail in a way the user sees.
func (s *server) titleFromFirstPrompt() {
	sess := s.sess()
	if sess == nil || s.opts.Agent == nil || sess.Label() != sess.Meta.ID {
		return
	}
	t := session.AutoTitle(s.opts.Agent.MessagesSnapshot())
	if t == "" {
		return
	}
	if err := sess.SetTitle(t); err != nil {
		s.errf("could not save the title: %v", err)
		return
	}
	s.emit(envelope{Type: "hello", Hello: ptr(s.hello())})
}

func (s *server) steer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Text    string             `json:"text"`
		Secrets agent.SecretChoice `json:"secrets"`
	}
	if !readMessage(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		http.Error(w, "empty", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if !running {
		http.Error(w, "nothing is running", http.StatusConflict)
		return
	}
	// Steering text is never a shell line, so what is chosen is what is sent.
	line, safe, ok := s.secretsDecided(w, text, body.Secrets, false, false)
	if !ok {
		return
	}
	s.opts.Agent.Steer(line)
	s.emit(envelope{Type: "notice", Notice: "steering: " + textfmt.OneLine(safe)})
	writeJSON(w, map[string]string{"ok": "1", "text": safe})
}

func (s *server) command(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Text    string             `json:"text"`
		Secrets agent.SecretChoice `json:"secrets"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	cmd := strings.TrimSpace(body.Text)
	line, safe, ok := s.secretsDecided(w, cmd, body.Secrets, true, strings.HasPrefix(cmd, "!"))
	if !ok {
		return
	}
	if err := s.runCommand(line); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]string{"ok": "1", "text": safe})
}

func (s *server) runShell(cmdline string) {
	// "!!command" as in the terminal: shown here, never sent.
	cmdline, private := strings.CutPrefix(cmdline, "!")
	cmdline = strings.TrimSpace(cmdline)
	if strings.HasPrefix(cmdline, "-i ") {
		s.add(entry{Kind: "error", Text: "!-i hands a command the terminal, which only the terminal interface can do", Error: true})
		return
	}
	if cmdline == "" {
		s.add(entry{Kind: "error", Text: "usage: !<command>", Error: true})
		return
	}
	ctx, ok := s.begin("running your command")
	if !ok {
		s.add(entry{Kind: "error", Text: "wait for the current turn to finish before running a command", Error: true})
		return
	}
	input, _ := json.Marshal(map[string]string{"command": cmdline})
	id := "shell-"
	if private {
		id = present.PrivateShellPrefix
	}
	call := agent.ToolCall{ID: fmt.Sprintf("%s%d", id, time.Now().UnixNano()), Name: "shell", Input: input}
	s.apply(agent.Event{Kind: agent.EvToolRun, Call: &call})
	s.emitStatus()
	cwd := s.cwd()
	ctx = tool.WithLive(ctx, func(tail string) {
		s.apply(agent.Event{Kind: agent.EvToolOutput, Call: &call, Text: tail})
	})
	go func() {
		start := time.Now()
		out, err := tool.Bash{Root: cwd}.Run(ctx, input)
		isErr := err != nil
		if isErr {
			out = "Error: " + err.Error()
		}
		if out == "" {
			out = "(no output)"
		}
		out, hidden := present.ShellOutput(call.ID, out)
		s.apply(agent.Event{Kind: agent.EvToolResult, Call: &call, Output: out, IsError: isErr, Duration: time.Since(start)})
		if hidden != "" {
			s.notice(hidden)
		}
		if !private {
			s.opts.Agent.AddContext("I ran `" + cmdline + "`:\n" + out)
		}
		s.finish(nil)
	}()
}

// sessionState is what the status line takes from the server itself. It
// is copied out under mu so the rest of the status — which asks the agent
// for its settings, its usage and an estimate over the whole history — is
// computed without holding the lock the turn needs. Every open page asks
// for this twice a second.
type sessionState struct {
	turns      int
	running    bool
	phase      string
	phaseSince time.Time
	queued     int
	queue      []queuedItem
	drafts     []draftView
	status     string
	verbose    bool
	started    time.Time
	// pausedBefore is server.pausedBefore.
	pausedBefore time.Duration
}

func (s *server) stateLocked() sessionState {
	return sessionState{
		running: s.running, phase: s.phase, phaseSince: s.phaseSince, queued: len(s.queued),
		queue:  slices.Clone(s.queued),
		drafts: s.drafts,
		status: s.status, verbose: s.verbose, started: s.started, pausedBefore: s.pausedBefore,
		turns: s.turns,
	}
}

func (s *server) statusNow() statusPayload {
	s.mu.Lock()
	f := s.stateLocked()
	s.mu.Unlock()
	return s.statusOf(f)
}

func (s *server) statusOf(f sessionState) statusPayload {
	phase := f.phase
	if prefix, wait, ok := textfmt.SplitCountdown(phase); ok {
		phase = textfmt.Countdown(prefix, f.phaseSince.Add(wait), time.Now())
	}
	st := statusPayload{
		Running: f.running,
		Phase:   flavor.ForPhase(phase, time.Now(), f.started),
		Queued:  f.queued,
		Queue:   s.queueViews(f.queue),
		Drafts:  f.drafts,
		Status:  f.status,
		Verbose: f.verbose,
		Turns:   f.turns,
	}
	if s.opts.Agent != nil {
		modes := s.opts.Agent.Settings()
		st.Yolo = modes.AutoApprove
		st.Away = s.opts.Agent.Away()
		st.Retryable = !f.running && s.opts.Agent.Retryable() == nil
		st.Auto = modes.AutoMode
		st.Edits = modes.AutoEdits
		st.Plan = modes.PlanMode
		st.ReadOnly = modes.ReadOnly
		st.DryRun = s.opts.Agent.DryRunOn()
		st.Mode = sessionMode(s.opts.Agent)
		st.Effort = modes.Effort
		if label, ok := s.opts.Agent.CostLabel(); ok {
			st.Cost = label
		}
		est := s.opts.Agent.TokenEstimate()
		if !f.running {
			est = s.opts.Agent.EstimateTokens()
		}
		if lim := s.opts.Agent.CompactThreshold(); lim > 0 {
			st.CtxPct = est * 100 / lim
			if st.CtxPct > 100 {
				st.CtxPct = 100
			}
		}
	}
	if f.running && !f.started.IsZero() {
		st.Elapsed = textfmt.Duration(s.worked(f.started, f.pausedBefore))
	}
	s.paintPause(&st)
	if ws := s.opts.Workspace; ws != nil {
		pol := ws.Admission()
		st.FileMode = string(pol.Mode())
		st.Admitted, st.Attached = pol.Lines()
	}
	return st
}

func (s *server) emitStatus() {
	st := s.statusNow()
	s.emit(envelope{Type: "status", Status: &st})
}

func (s *server) statusSet(v string) {
	s.mu.Lock()
	s.status = v
	s.mu.Unlock()
}

func writeSSE(w http.ResponseWriter, e envelope) {
	b, _ := json.Marshal(e)
	fmt.Fprintf(w, "data: %s\n\n", b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
