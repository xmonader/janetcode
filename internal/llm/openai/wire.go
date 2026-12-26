package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

type wireMessage struct {
	Role string `json:"role"`
	// Content is a string, or []wirePart when the message carries images.
	Content    any            `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	// The assistant's reasoning, sent back in the field the server sent
	// it in (llm.Block.Via). Kimi and DeepSeek want it on the replies
	// that made tool calls; without it the next reply writes code with
	// none of the plan it just reasoned out.
	ReasoningContent string `json:"reasoning_content,omitempty"`
	Reasoning        string `json:"reasoning,omitempty"`
}

// wirePart is one element of a multi-part user message.
type wirePart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url,omitempty"`
	// CacheControl is an Anthropic-style breakpoint. DashScope and OpenRouter
	// honour it; strict local servers must not see it (see applyCacheBreakpoints).
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

type wireCacheControl struct {
	Type string `json:"type"`
}

type wireToolCall struct {
	Index    int    `json:"index,omitempty"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
	// CacheControl on the last tool includes the tool schemas in DashScope's
	// cached prefix (same marker qwen-code sends).
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

type wireRequest struct {
	Model    string        `json:"model"`
	Messages []wireMessage `json:"messages"`
	Tools    []wireTool    `json:"tools,omitempty"`
	// Newer OpenAI models reject max_tokens and want max_completion_tokens;
	// most other servers only know max_tokens. Which one is sent is decided
	// per provider by dialect detection (see Provider.useMaxCompletion).
	MaxTokens           int  `json:"max_tokens,omitempty"`
	MaxCompletionTokens int  `json:"max_completion_tokens,omitempty"`
	Stream              bool `json:"stream"`
	StreamOptions       *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	// Reasoning is OpenRouter's unified effort field, sent only when the
	// base URL is OpenRouter (see openRouterHost).
	Reasoning *wireReasoningEffort `json:"reasoning,omitempty"`
	// Thinking and ReasoningEffort go only to the DeepSeek, GLM and Kimi
	// hosts (see vendor.go): other OpenAI-compatible servers (local
	// runtimes, DashScope, Ollama) may reject the request for an unknown
	// field, and OpenAI's own reasoning_effort ladder is not ours.
	Thinking        *wireThinking       `json:"thinking,omitempty"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
	ResponseFormat  *wireResponseFormat `json:"response_format,omitempty"`
	// PromptCacheKey routes the request to a cache shard. Without a stable
	// key an agent loop's growing prefix can be load-balanced onto a
	// different shard from one turn to the next and re-billed as fresh, so
	// the session id is sent when the server understands the field.
	PromptCacheKey string `json:"prompt_cache_key,omitempty"`
	// ToolStream asks DashScope to stream tool-call arguments as they are
	// written (see dashScopeToolStream).
	ToolStream *bool `json:"tool_stream,omitempty"`
}

// wireThinking is the vendors' "thinking" request object.
type wireThinking struct {
	Type string `json:"type"`
}

// wireReasoningEffort is OpenRouter's "reasoning" request object. Its effort
// accepts every name on llm.EffortTiers (documented values: max, xhigh,
// high, medium, low, minimal, none), so the tier goes through unchanged.
type wireReasoningEffort struct {
	Effort string `json:"effort"`
}

// wireResponseFormat constrains the reply to a JSON shape. Servers that
// do not know the field ignore it; one that rejects the whole request for
// it is handled by retrying without (see noResponseFormat).
type wireResponseFormat struct {
	Type       string          `json:"type"`
	JSONSchema *wireJSONSchema `json:"json_schema,omitempty"`
}

type wireJSONSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict,omitempty"`
}

type wireChunk struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	// Provider is the upstream a gateway says served the call: OpenRouter
	// and the ai02 broker put it on chunks. XAIBroker is the broker's
	// fuller record, on non-streamed replies and sometimes the last chunk.
	// Both feed llm.Provenance.
	Provider  string `json:"provider"`
	XAIBroker *struct {
		Provider      string `json:"provider"`
		ProviderModel string `json:"provider_model"`
		// Cost is what the broker charged; total_cost is the actual
		// price of the response and wins over any estimate.
		Cost struct {
			TotalCost looseFloat `json:"total_cost"`
		} `json:"cost"`
	} `json:"x_aibroker"`
	Choices []struct {
		Delta struct {
			Content          wireContent         `json:"content"`
			ReasoningContent string              `json:"reasoning_content"`
			Reasoning        string              `json:"reasoning"`
			ReasoningDetails []wireReasoningPart `json:"reasoning_details"`
			ToolCalls        []wireDeltaToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage"`
	Error *wireError `json:"error"`
}

// wireDeltaToolCall is one tool-call fragment in a streamed delta.
// wireReasoningPart is one OpenRouter/Z.AI reasoning fragment.
type wireReasoningPart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Summary string `json:"summary"`
}

type wireDeltaToolCall struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireUsage struct {
	PromptTokens        looseInt `json:"prompt_tokens"`
	CompletionTokens    looseInt `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens     looseInt `json:"cached_tokens"`
		CacheWriteTokens looseInt `json:"cache_write_tokens"` // OpenAI, Moonshot, OpenRouter
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens looseInt `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	Cost looseFloat `json:"cost"` // OpenRouter reports the request price
}

// A chunk that fails to decode fails the stream as truncated, and the
// retry gets the same bytes back. The types below accept the shapes
// servers are known to send for a field besides the standard one, so a
// well-formed reply is not lost to a type mismatch.

// wireContent is a delta's content: a string, null, or — Mistral's
// reasoning models — a list of parts, where a "thinking" part carries
// reasoning and the rest carry text.
type wireContent struct {
	Text     string
	Thinking string
}

func (c *wireContent) UnmarshalJSON(b []byte) error {
	*c = wireContent{}
	switch firstNonSpace(b) {
	case 'n':
		return nil
	case '"':
		return json.Unmarshal(b, &c.Text)
	case '[':
		var parts []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking json.RawMessage `json:"thinking"`
		}
		if err := json.Unmarshal(b, &parts); err != nil {
			return err
		}
		for _, p := range parts {
			if p.Type == "thinking" {
				var inner wireContent
				if len(p.Thinking) > 0 && inner.UnmarshalJSON(p.Thinking) == nil {
					c.Thinking += inner.Text + inner.Thinking
				}
				continue
			}
			c.Text += p.Text
		}
		return nil
	}
	return fmt.Errorf("content: unexpected JSON %.40s", b)
}

// looseInt is a token count sent as a number, a numeric string or null.
type looseInt int

func (n *looseInt) UnmarshalJSON(b []byte) error {
	var f looseFloat
	if err := f.UnmarshalJSON(b); err != nil {
		return err
	}
	*n = looseInt(f)
	return nil
}

// looseFloat is a number sent as a number, a numeric string or null.
type looseFloat float64

func (f *looseFloat) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*f = 0
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if strings.TrimSpace(s) == "" {
			*f = 0
			return nil
		}
		b = []byte(strings.TrimSpace(s))
	}
	v, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		return fmt.Errorf("number: %w", err)
	}
	*f = looseFloat(v)
	return nil
}

func firstNonSpace(b []byte) byte {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

type wireError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// streamError is an error frame inside a stream the server opened with
// 200. It used to keep only the message, stamped HTTP 200, so the retry
// policy never retried it and the fallback chain could judge it only by
// its words. The frame says what it is: OpenRouter and several gateways
// put the upstream HTTP status in "code", OpenAI and the rest a type or
// code string. Either becomes the status the server would have sent had
// it failed up front; the type and code stay in Detail for the
// exhausted-account check.
func streamError(e *wireError) *APIError {
	status := 200
	var code string
	switch c := e.Code.(type) {
	case float64:
		if c >= 400 && c < 600 {
			status = int(c)
		}
		code = strconv.Itoa(int(c))
	case string:
		code = c
		if n, err := strconv.Atoi(c); err == nil && n >= 400 && n < 600 {
			status = n
		}
	}
	if status == 200 {
		for _, k := range []string{strings.ToLower(code), strings.ToLower(e.Type)} {
			if s, ok := streamErrorStatus[k]; ok {
				status = s
				break
			}
		}
	}
	detail := e.Message
	for _, k := range []string{e.Type, code} {
		if k != "" && !strings.Contains(detail, k) {
			detail = k + ": " + detail
		}
	}
	return &APIError{Status: status, Message: llm.BoundErrorMessage(e.Message), Detail: llm.SafeErrorDetail(status, detail),
		Limit: llm.ReadUsageLimit(status, nil, detail, time.Now())}
}

// streamErrorStatus maps the error types and codes OpenAI-compatible
// servers send inside a stream to the HTTP status each stands for.
var streamErrorStatus = map[string]int{
	"invalid_request_error":   400,
	"context_length_exceeded": 400,
	"authentication_error":    401,
	"invalid_api_key":         401,
	"billing_error":           402,
	"payment_required":        402,
	"permission_error":        403,
	"not_found_error":         404,
	"model_not_found":         404,
	"rate_limit_exceeded":     429,
	"rate_limit_error":        429,
	"insufficient_quota":      429,
	"server_error":            500,
	"api_error":               500,
	"internal_error":          500,
	"bad_gateway":             502,
	"service_unavailable":     503,
	"timeout":                 504,
	"timeout_error":           504,
	"overloaded":              529,
	"overloaded_error":        529,
}

// APIError is a non-2xx response from the server.
type APIError struct {
	Status  int
	Message string
	// Detail carries the same server text redacted but uncapped, so
	// dialect learning and classification can read past Message's display
	// cap. It is never rendered: Error() and every caller print Message
	// only.
	Detail string
	// RetryAfter is the server's own Retry-After, kept only for the two
	// statuses that mean "come back later" — 429 and 503. On anything
	// else the header is advice about a failure that is not going to
	// clear, and honouring it only adds the wait to the error.
	RetryAfter time.Duration
	// Limit is set when the refusal was a used-up plan window.
	Limit *llm.UsageLimit
}

// UsageLimit implements llm.UsageLimitError.
func (e *APIError) UsageLimit() *llm.UsageLimit { return e.Limit }

func (e *APIError) Error() string {
	return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
}

// ErrorDetail implements llm.DetailedError: the whole server text, for
// the decisions that must read past Message's display cap.
func (e *APIError) ErrorDetail() string {
	if e.Detail != "" {
		return e.Detail
	}
	return e.Message
}

// HTTPStatus and RetryHint implement llm.StatusError, which is how the
// shared retry policy judges an error from this provider.
func (e *APIError) HTTPStatus() int          { return e.Status }
func (e *APIError) RetryHint() time.Duration { return e.RetryAfter }
