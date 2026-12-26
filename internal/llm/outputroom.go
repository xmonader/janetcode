package llm

import (
	"regexp"
	"strconv"
	"strings"
)

// OutputOverflow is a refusal of a request whose input fits the model's
// window but whose input plus output limit does not, with the numbers the
// server gave. Such a request needs a smaller max_tokens, not a shorter
// history.
type OutputOverflow struct {
	Window int
	Input  int
	Output int // the output limit that was refused
}

// The messages that state all three numbers exactly. A message that only
// bounds the input ("your prompt contains at least N input tokens", vLLM)
// or estimates it ("you requested about N", OpenRouter) matches none of
// them: the room worked out from it could be wrong.
var outputOverflows = []struct {
	re    *regexp.Regexp
	parse func(n []int) OutputOverflow
}{
	// Anthropic.
	{regexp.MustCompile(`input length and max_tokens exceed context limit: (\d+) \+ (\d+) > (\d+)`),
		func(n []int) OutputOverflow { return OutputOverflow{Input: n[0], Output: n[1], Window: n[2]} }},
	// OpenAI, older vLLM and most compatible servers. The part in
	// brackets may split the input ("in the messages, 90 in the
	// functions"), so it is taken as the total less the completion.
	{regexp.MustCompile(`maximum context length is (\d+) tokens\. however, you requested (\d+) tokens \([^()]*?\b(\d+) (?:in|for) the completion\)`),
		func(n []int) OutputOverflow { return OutputOverflow{Window: n[0], Input: n[1] - n[2], Output: n[2]} }},
	// vLLM.
	{regexp.MustCompile(`max_tokens or max_completion_tokens is too large: (\d+)\. this model's maximum context length is (\d+) tokens and your request has (\d+) input tokens`),
		func(n []int) OutputOverflow { return OutputOverflow{Output: n[0], Window: n[1], Input: n[2]} }},
	// Hugging Face TGI.
	{regexp.MustCompile(`inputs tokens \+ max_new_tokens must be <= (\d+)\. given: (\d+) inputs tokens and (\d+) max_new_tokens`),
		func(n []int) OutputOverflow { return OutputOverflow{Window: n[0], Input: n[1], Output: n[2]} }},
}

var unquote = strings.NewReplacer("`", "", "'max_tokens'", "max_tokens", "'max_completion_tokens'", "max_completion_tokens")

// ParseOutputOverflow reads msg, a provider's refusal, as an output limit
// that does not fit beside an input that does.
func ParseOutputOverflow(msg string) (OutputOverflow, bool) {
	msg = unquote.Replace(strings.ToLower(strings.Join(strings.Fields(msg), " ")))
	for _, p := range outputOverflows {
		m := p.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		n := make([]int, len(m)-1)
		for i := range n {
			v, err := strconv.Atoi(m[i+1])
			if err != nil {
				return OutputOverflow{}, false
			}
			n[i] = v
		}
		o := p.parse(n)
		// An input that fills the window by itself is the other overflow.
		if o.Input <= 0 || o.Input >= o.Window || o.Output <= 0 || o.Input+o.Output <= o.Window {
			return OutputOverflow{}, false
		}
		return o, true
	}
	return OutputOverflow{}, false
}
