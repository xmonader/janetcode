// Package mcp is a client for Model Context Protocol servers over stdio.
// It speaks JSON-RPC 2.0 framed as newline-delimited JSON, performs the
// initialize handshake, lists the server's tools and calls them.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion is the MCP revision this client speaks. Servers that only
// know an older revision answer with theirs; the handshake accepts any.
const ProtocolVersion = "2025-06-18"

// ServerConfig describes how to launch a stdio server. It matches the
// "mcpServers" entries Claude Code and others use in .mcp.json.
type ServerConfig struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// Cwd is the directory the server runs in; empty means the project.
	Cwd string `json:"cwd,omitempty"`
	// URL selects a remote server instead of a command: Streamable HTTP,
	// with automatic fallback to the older SSE transport.
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// TokenFile names a file holding a bearer token, read again for every
	// request so a rotated credential stays fresh. It is for http/sse
	// servers, absolute or ~/-relative, may use ${VAR}, replaces an
	// Authorization header and skips OAuth.
	TokenFile string `json:"token_file,omitempty"`
	// Type may say "stdio", "http" or "sse"; it is inferred when empty.
	Type string `json:"type,omitempty"`
	// ClientID and ClientSecret are for remote servers that do not offer
	// dynamic client registration; ClientSecret expands ${ENV_VARS}.
	// Scope narrows what /mcp auth asks for.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Scope        string `json:"scope,omitempty"`
	// AuthServerMetadataURL names the authorization server's metadata
	// document (RFC 8414) for a server that advertises a wrong
	// authorization server, or none: /mcp auth uses it instead of
	// discovery.
	AuthServerMetadataURL string `json:"auth_server_metadata_url,omitempty"`
	// OAuth is the same settings in the shape pi and other agents write
	// in .mcp.json ({"oauth": {"authServerMetadataUrl": ...}}); the
	// fields above win when both are set.
	OAuth *OAuthConfig `json:"oauth,omitempty"`
}

// OAuthConfig is the "oauth" block of a server entry as other agents
// write it.
type OAuthConfig struct {
	AuthServerMetadataURL string `json:"authServerMetadataUrl,omitempty"`
	ClientID              string `json:"clientId,omitempty"`
	ClientSecret          string `json:"clientSecret,omitempty"`
	Scope                 string `json:"scope,omitempty"`
}

// OAuthSettings returns the client id, client secret (${ENV} expanded),
// scope and metadata URL /mcp auth uses for this server, from the
// janetcode fields or else the "oauth" block.
func (c ServerConfig) OAuthSettings() (clientID, clientSecret, scope, metadataURL string) {
	clientID, clientSecret, scope, metadataURL = c.ClientID, c.ClientSecret, c.Scope, c.AuthServerMetadataURL
	if o := c.OAuth; o != nil {
		if clientID == "" {
			clientID = o.ClientID
		}
		if clientSecret == "" {
			clientSecret = o.ClientSecret
		}
		if scope == "" {
			scope = o.Scope
		}
		if metadataURL == "" {
			metadataURL = o.AuthServerMetadataURL
		}
	}
	return clientID, os.ExpandEnv(clientSecret), scope, metadataURL
}

// ToolInfo is one tool the server offers.
type ToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations struct {
		Title           string `json:"title"`
		ReadOnlyHint    *bool  `json:"readOnlyHint"`
		DestructiveHint *bool  `json:"destructiveHint"`
		IdempotentHint  *bool  `json:"idempotentHint"`
	} `json:"annotations"`
}

// Client is a connection to one running server.
type Client struct {
	Name string
	// ServerInfo is what the server reported in the handshake.
	ServerInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	Protocol string
	// Capabilities the server declared: which optional features it has.
	Capabilities struct {
		Resources bool
		Prompts   bool
	}

	tr     transport
	nextID atomic.Int64

	// pendMu guards pending, which maps a request id to the one-shot
	// channel its caller waits on. A nil map means the connection is
	// finished and no new call may register.
	pendMu  sync.Mutex
	pending map[int64]chan rpcReply

	// toolsMu guards tools, which a tools/list_changed notification
	// replaces while the session may be reading them.
	toolsMu sync.Mutex
	tools   []ToolInfo
	prompts []PromptInfo

	// onToolsChanged runs after the server said its tool list changed
	// and the new list has been loaded (Options.OnToolsChanged).
	onToolsChanged func(*Client)
	// onElicit answers elicitation/create; nil means the capability is
	// not advertised.
	onElicit func(ctx context.Context, req ElicitRequest) ElicitResponse

	root  string // reported to roots/list
	debug io.Writer

	closeOnce sync.Once
	done      chan struct{}
	// exitMu guards exitErr, which is why the connection ended. It is
	// written by whichever of the transport, the process reaper and Close
	// gets there first, and read by callers that were waiting; done alone
	// cannot carry it, because Close and the reaper both race to close it.
	exitMu  sync.Mutex
	exitErr error
}

// ErrDisconnected wraps every error that means the call could not be
// completed because the connection to the server went away, rather than
// because the server answered with a failure. Callers branch on it to
// decide whether repeating the call is safe.
var ErrDisconnected = errors.New("mcp: the connection to the server was lost")

// maxFrameBytes bounds one message from a server on either transport. A
// frame larger than this is a server that is broken or hostile, not a
// reply, and reading it would be an unbounded allocation.
const maxFrameBytes = 64 << 20

// rpcReply is what a waiting call receives: either a message from the
// server or the transport-level error that means none will arrive.
type rpcReply struct {
	msg rpcMessage
	err error
}

// transport moves JSON-RPC messages to and from a server. Inbound messages
// are handed to Client.dispatch by the transport itself.
type transport interface {
	send(ctx context.Context, msg rpcMessage) error
	close()
	// hint is diagnostic context for a failed handshake (stderr, last HTTP status).
	hint() string
}

type rpcMessage struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

// Options tune a connection.
type Options struct {
	// Root is the project directory advertised to the server via roots/list.
	Root string
	// Debug receives protocol traces when set.
	Debug io.Writer
	// Version is reported as the client version.
	Version string
	// HandshakeTimeout bounds initialize plus tools/list. Zero means 60s.
	HandshakeTimeout time.Duration
	// Tokens holds OAuth tokens for remote servers (see Authorize).
	Tokens *TokenStore
	// OnToolsChanged runs, on its own goroutine, after the server sent
	// notifications/tools/list_changed and Tools has been reloaded.
	OnToolsChanged func(*Client)
	// OnElicit, when set, answers a server's elicitation/create (form
	// mode) and makes the client advertise the elicitation capability.
	// It runs on its own goroutine and blocks for as long as the user
	// takes, bounded by ctx (ElicitTimeout).
	OnElicit func(ctx context.Context, req ElicitRequest) ElicitResponse
}

// Start launches or connects to the server, completes the handshake and
// lists its tools.
func Start(ctx context.Context, name string, cfg ServerConfig, opts Options) (*Client, error) {
	c := &Client{
		Name:    name,
		pending: map[int64]chan rpcReply{},
		root:    opts.Root,
		debug:   opts.Debug,
		done:    make(chan struct{}),

		onToolsChanged: opts.OnToolsChanged,
		onElicit:       opts.OnElicit,
	}
	var err error
	switch {
	case strings.TrimSpace(cfg.URL) != "":
		c.tr, err = newHTTPTransport(c, cfg, opts.Tokens)
	case strings.TrimSpace(cfg.Command) != "":
		c.tr, err = newStdioTransport(c, cfg, opts.Root)
	default:
		err = errors.New("needs a command or a url")
	}
	if err != nil {
		return nil, fmt.Errorf("mcp %s: %w", name, err)
	}

	timeout := opts.HandshakeTimeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := c.handshake(hctx, opts.Version); err != nil {
		c.Close()
		return nil, fmt.Errorf("mcp %s: %w%s", name, err, c.tr.hint())
	}
	if err := c.loadTools(hctx); err != nil {
		c.Close()
		return nil, fmt.Errorf("mcp %s: list tools: %w%s", name, err, c.tr.hint())
	}
	return c, nil
}

func (c *Client) handshake(ctx context.Context, version string) error {
	if version == "" {
		version = "dev"
	}
	caps := map[string]any{"roots": map[string]any{"listChanged": false}}
	if c.onElicit != nil {
		caps["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	params := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    caps,
		"clientInfo":      map[string]any{"name": "janetcode", "version": version},
	}
	res, err := c.call(ctx, "initialize", params)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Resources *json.RawMessage `json:"resources"`
			Prompts   *json.RawMessage `json:"prompts"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(res, &init); err != nil {
		return fmt.Errorf("initialize: bad result: %w", err)
	}
	c.Protocol = init.ProtocolVersion
	c.ServerInfo = init.ServerInfo
	c.Capabilities.Resources = init.Capabilities.Resources != nil
	c.Capabilities.Prompts = init.Capabilities.Prompts != nil
	if err := c.notify(ctx, "notifications/initialized", map[string]any{}); err != nil {
		return err
	}
	if c.Capabilities.Prompts {
		if err := c.loadPrompts(ctx); err != nil {
			c.logf("prompts/list failed, continuing without prompts: %v", err)
		}
	}
	return nil
}

func (c *Client) loadTools(ctx context.Context) error {
	var (
		all    []ToolInfo
		cursor string
		// seen holds every cursor already asked for: a server that cycles
		// through pages (A, B, A) is stopped, not followed until the
		// handshake times out.
		seen = map[string]bool{}
	)
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		res, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return err
		}
		var page struct {
			Tools      []ToolInfo `json:"tools"`
			NextCursor string     `json:"nextCursor"`
		}
		if err := json.Unmarshal(res, &page); err != nil {
			return fmt.Errorf("bad tools/list result: %w", err)
		}
		all = append(all, page.Tools...)
		if page.NextCursor == "" || seen[page.NextCursor] {
			break
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
	c.toolsMu.Lock()
	c.tools = all
	c.toolsMu.Unlock()
	return nil
}

// PromptInfo is a prompt template the server offers.
type PromptInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Arguments   []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Required    bool   `json:"required"`
	} `json:"arguments"`
}

func (c *Client) loadPrompts(ctx context.Context) error {
	var (
		all    []PromptInfo
		cursor string
		// see loadTools
		seen = map[string]bool{}
	)
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		res, err := c.call(ctx, "prompts/list", params)
		if err != nil {
			return err
		}
		var page struct {
			Prompts    []PromptInfo `json:"prompts"`
			NextCursor string       `json:"nextCursor"`
		}
		if err := json.Unmarshal(res, &page); err != nil {
			return fmt.Errorf("bad prompts/list result: %w", err)
		}
		all = append(all, page.Prompts...)
		if page.NextCursor == "" || seen[page.NextCursor] {
			break
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
	c.prompts = all
	return nil
}

// Prompts lists the server's prompt templates.
func (c *Client) Prompts() []PromptInfo { return append([]PromptInfo(nil), c.prompts...) }

// GetPrompt renders a prompt template with the given arguments and returns
// its messages flattened to text, ready to send as the user's turn.
func (c *Client) GetPrompt(ctx context.Context, name string, args map[string]string) (string, error) {
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	res, err := c.call(ctx, "prompts/get", params)
	if err != nil {
		return "", err
	}
	var out struct {
		Description string `json:"description"`
		Messages    []struct {
			Role    string `json:"role"`
			Content struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Resource *struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"resource"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", fmt.Errorf("bad prompts/get result: %w", err)
	}
	var sb strings.Builder
	for _, m := range out.Messages {
		text := m.Content.Text
		if m.Content.Type == "resource" && m.Content.Resource != nil {
			text = fmt.Sprintf("<resource uri=%q>\n%s\n</resource>", m.Content.Resource.URI, m.Content.Resource.Text)
		}
		if text == "" {
			continue
		}
		if m.Role == "assistant" {
			// A prompt may seed an assistant turn; keep it as context.
			fmt.Fprintf(&sb, "<assistant>\n%s\n</assistant>\n", text)
			continue
		}
		sb.WriteString(text)
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n"), nil
}

// ResourceInfo is one resource or template the server exposes.
type ResourceInfo struct {
	URI         string `json:"uri"`
	URITemplate string `json:"uriTemplate"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

// ListResources returns the server's resources and resource templates.
func (c *Client) ListResources(ctx context.Context) ([]ResourceInfo, error) {
	var all []ResourceInfo
	for _, method := range []string{"resources/list", "resources/templates/list"} {
		cursor := ""
		seen := map[string]bool{} // see loadTools
		for {
			params := map[string]any{}
			if cursor != "" {
				params["cursor"] = cursor
			}
			res, err := c.call(ctx, method, params)
			if err != nil {
				if method == "resources/templates/list" {
					break // optional
				}
				return nil, err
			}
			var page struct {
				Resources  []ResourceInfo `json:"resources"`
				Templates  []ResourceInfo `json:"resourceTemplates"`
				NextCursor string         `json:"nextCursor"`
			}
			if err := json.Unmarshal(res, &page); err != nil {
				return nil, fmt.Errorf("bad %s result: %w", method, err)
			}
			all = append(all, page.Resources...)
			all = append(all, page.Templates...)
			if page.NextCursor == "" || seen[page.NextCursor] {
				break
			}
			seen[page.NextCursor] = true
			cursor = page.NextCursor
		}
	}
	return all, nil
}

// ReadResource fetches a resource's text contents; binary blobs are
// described rather than returned.
func (c *Client) ReadResource(ctx context.Context, uri string) (string, error) {
	res, err := c.call(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return "", err
	}
	var out struct {
		Contents []struct {
			URI      string `json:"uri"`
			MimeType string `json:"mimeType"`
			Text     string `json:"text"`
			Blob     string `json:"blob"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", fmt.Errorf("bad resources/read result: %w", err)
	}
	var sb strings.Builder
	for _, part := range out.Contents {
		if len(out.Contents) > 1 {
			fmt.Fprintf(&sb, "--- %s (%s)\n", part.URI, part.MimeType)
		}
		if part.Text != "" {
			sb.WriteString(part.Text)
		} else if part.Blob != "" {
			fmt.Fprintf(&sb, "[binary %s, %d bytes base64]", part.MimeType, len(part.Blob))
		}
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n"), nil
}

// Tools lists what the server offers, as reported at startup.
func (c *Client) Tools() []ToolInfo {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	return append([]ToolInfo(nil), c.tools...)
}

// reloadTools answers notifications/tools/list_changed: the server's tool
// set is fetched again and the owner told, so a server that grows or
// drops tools mid-session is not called by its old list.
func (c *Client) reloadTools() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		select {
		case <-c.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := c.loadTools(ctx); err != nil {
		c.logf("tools/list after list_changed failed: %v", err)
		return
	}
	if c.onToolsChanged != nil {
		c.onToolsChanged(c)
	}
}

// Image is a base64 image a tool returned, typically a screenshot.
type Image struct {
	MIME string
	Data string
}

// CallResult is what a tool returned: its text content and whether the
// server flagged it as an error. Images are screenshots (and similar)
// that should be attached to the conversation so a vision model can see them.
type CallResult struct {
	Text    string
	Images  []Image
	IsError bool
	// StructuredContent preserves the server's data even when display text
	// is also present. It remains untrusted server output.
	StructuredContent json.RawMessage
}

// CallTool invokes a tool; ctx cancellation abandons the call.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (CallResult, error) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	res, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return CallResult{}, err
	}
	var out struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MIME     string `json:"mimeType"`
			Data     string `json:"data"`
			Resource *struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return CallResult{}, fmt.Errorf("bad tools/call result: %w", err)
	}
	var sb strings.Builder
	var images []Image
	for _, part := range out.Content {
		switch part.Type {
		case "text":
			sb.WriteString(part.Text)
			sb.WriteString("\n")
		case "resource":
			if part.Resource != nil {
				fmt.Fprintf(&sb, "[resource %s]\n%s\n", part.Resource.URI, part.Resource.Text)
			}
		case "image":
			mime := part.MIME
			if mime == "" {
				mime = "image/png"
			}
			if part.Data != "" {
				images = append(images, Image{MIME: mime, Data: part.Data})
				fmt.Fprintf(&sb, "[image %s attached]\n", mime)
			} else {
				fmt.Fprintf(&sb, "[image %s with no data]\n", mime)
			}
		case "audio":
			fmt.Fprintf(&sb, "[audio content omitted: %s]\n", part.MIME)
		default:
			fmt.Fprintf(&sb, "[%s content]\n", part.Type)
		}
	}
	if sb.Len() == 0 && len(out.StructuredContent) > 0 {
		sb.Write(out.StructuredContent)
	}
	return CallResult{Text: strings.TrimRight(sb.String(), "\n"), Images: images, IsError: out.IsError, StructuredContent: out.StructuredContent}, nil
}

// Close stops the server or connection. It is safe to call more than once.
// RemoteHost is the host of a remote (HTTP) server, "" for a local one
// run over stdio.
func (c *Client) RemoteHost() string {
	if t, ok := c.tr.(*httpTransport); ok {
		if u, err := url.Parse(t.url); err == nil {
			return strings.ToLower(u.Hostname())
		}
	}
	return ""
}

func (c *Client) Close() error {
	c.tr.close()
	c.fail(fmt.Errorf("%w: the client closed it", ErrDisconnected))
	return nil
}

// exited is called by a transport when the server process went away.
func (c *Client) exited(err error) {
	c.fail(fmt.Errorf("%w: the server exited: %v", ErrDisconnected, err))
}

// fail ends the connection: it records why (the first reason wins, since
// a server that dies and a Close that follows describe the same event),
// wakes every waiting call with that reason, and closes done.
func (c *Client) fail(err error) {
	c.exitMu.Lock()
	if c.exitErr == nil {
		c.exitErr = err
	}
	reason := c.exitErr
	c.exitMu.Unlock()
	c.failPending(reason)
	c.closeOnce.Do(func() { close(c.done) })
}

// exitError is why the connection ended, for a caller that found it gone.
func (c *Client) exitError() error {
	c.exitMu.Lock()
	defer c.exitMu.Unlock()
	if c.exitErr != nil {
		return c.exitErr
	}
	return ErrDisconnected
}

// Err is why the connection ended, or nil while it is up.
func (c *Client) Err() error {
	select {
	case <-c.done:
		return c.exitError()
	default:
		return nil
	}
}

// Done is closed once the connection is finished — the server process
// exited, its stream broke, or Close was called.
func (c *Client) Done() <-chan struct{} { return c.done }

// --- transport ---

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcReply, 1)
	c.pendMu.Lock()
	if c.pending == nil {
		c.pendMu.Unlock()
		return nil, c.exitError()
	}
	c.pending[id] = ch
	c.pendMu.Unlock()

	raw, err := marshalParams(params)
	if err != nil {
		c.dropPending(id)
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	rawID := json.RawMessage(fmt.Sprint(id))
	if err := c.send(ctx, rpcMessage{JSONRPC: "2.0", ID: &rawID, Method: method, Params: raw}); err != nil {
		c.dropPending(id)
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result()
	case <-ctx.Done():
		c.dropPending(id)
		return nil, ctx.Err()
	case <-c.done:
		c.dropPending(id)
		select {
		case r := <-ch:
			// The reply came before the connection ended, and select
			// picks among ready cases at random.
			return r.result()
		default:
		}
		return nil, c.exitError()
	}
}

// result is what a waiting call returns for r.
func (r rpcReply) result() (json.RawMessage, error) {
	switch {
	case r.err != nil:
		return nil, r.err
	case r.msg.Error != nil:
		return nil, r.msg.Error
	}
	return r.msg.Result, nil
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	raw, err := marshalParams(params)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return c.send(ctx, rpcMessage{JSONRPC: "2.0", Method: method, Params: raw})
}

func (c *Client) send(ctx context.Context, msg rpcMessage) error {
	if c.debug != nil {
		data, _ := json.Marshal(msg)
		c.logf("-> %s", data)
	}
	return c.tr.send(ctx, msg)
}

// dispatchRaw parses one frame from the server and routes it.
func (c *Client) dispatchRaw(line []byte) {
	if len(strings.TrimSpace(string(line))) == 0 {
		return
	}
	c.logf("<- %s", line)
	var msg rpcMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		c.logf("bad frame: %v", err)
		return
	}
	c.dispatch(msg)
}

// dispatch routes a response to its caller, answers a server request, and
// ignores notifications.
func (c *Client) dispatch(msg rpcMessage) {
	switch {
	case msg.Method != "" && msg.ID != nil:
		go c.handleRequest(msg)
	case msg.Method == "notifications/tools/list_changed":
		go c.reloadTools()
	case msg.Method != "":
		// other notifications (progress, log): nothing to do
	case msg.ID != nil:
		var id int64
		if err := json.Unmarshal(*msg.ID, &id); err != nil {
			return
		}
		c.pendMu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.pendMu.Unlock()
		if ch != nil {
			ch <- rpcReply{msg: msg}
		}
	}
}

// fileURI is the file URI for an absolute directory. The path is
// percent-escaped and written with forward slashes: "file://" pasted in
// front of a project path handed a server "file:///home/me/my project"
// — not a URI at all, which a strict server rejects or cuts at the space —
// and on Windows "file://C:\src", whose drive letter parses as a host.
func fileURI(abs string) string {
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// handleRequest answers the few requests a server may send us.
func (c *Client) handleRequest(req rpcMessage) {
	reply := rpcMessage{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "ping":
		reply.Result = json.RawMessage(`{}`)
	case "elicitation/create":
		reply.Result, reply.Error = c.handleElicit(req.Params)
	case "roots/list":
		roots := []map[string]string{}
		if c.root != "" {
			roots = append(roots, map[string]string{"uri": fileURI(c.root), "name": "project"})
		}
		result, err := marshalParams(map[string]any{"roots": roots})
		if err != nil {
			reply.Error = &rpcError{Code: -32603, Message: err.Error()}
			break
		}
		reply.Result = result
	default:
		reply.Error = &rpcError{Code: -32601, Message: "method not supported by janetcode: " + req.Method}
	}
	// The reply is bounded by the connection itself: a server that has
	// gone away must not hold a goroutine for thirty seconds, and a
	// background context would outlive Close.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		select {
		case <-c.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := c.send(ctx, reply); err != nil {
		c.logf("reply to %s failed: %v", req.Method, err)
	}
}

// unanswered fails the call waiting on rawID, if it still is, with err: a
// transport calls it when the only channel that reply could have come
// back on has closed without it.
func (c *Client) unanswered(rawID *json.RawMessage, err error) {
	if rawID == nil {
		return
	}
	var id int64
	if json.Unmarshal(*rawID, &id) != nil {
		return
	}
	c.pendMu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.pendMu.Unlock()
	if ch != nil {
		ch <- rpcReply{err: err}
	}
}

func (c *Client) dropPending(id int64) {
	c.pendMu.Lock()
	delete(c.pending, id)
	c.pendMu.Unlock()
}

func (c *Client) failPending(err error) {
	c.pendMu.Lock()
	defer c.pendMu.Unlock()
	for id, ch := range c.pending {
		ch <- rpcReply{err: err}
		delete(c.pending, id)
	}
	c.pending = nil
}

func (c *Client) logf(format string, args ...any) {
	if c.debug != nil {
		fmt.Fprintf(c.debug, "[mcp %s] "+format+"\n", append([]any{c.Name}, args...)...)
	}
}

// marshalParams encodes v for the wire. v can come from a caller (tool
// arguments), so a value that does not encode is an error, not a panic.
func marshalParams(v any) (json.RawMessage, error) {
	if raw, ok := v.(json.RawMessage); ok {
		return raw, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode params: %w", err)
	}
	return data, nil
}
