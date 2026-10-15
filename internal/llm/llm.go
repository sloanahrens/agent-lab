package llm

import "context"

// Message is one conversation turn. Role is "user" or "assistant".
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Request is one model call. Callers set Tag, Tier (optional), System,
// Messages and MaxTokens. Tier is "cheap" | "standard" | "judge"; empty means
// the config's default tier. Provider, Model and NeedsApproval are stamped by
// the Tiered layer and ignored if a caller sets them.
type Request struct {
	Tag       string    `json:"tag"`
	Tier      string    `json:"tier,omitempty"`
	System    string    `json:"system,omitempty"`
	Messages  []Message `json:"messages"`
	MaxTokens int       `json:"max_tokens"`

	// DisableThinking turns the model's thinking off for this call. The zero
	// value leaves thinking on, which is the model's native default; a caller
	// opts out only when it needs the whole output budget for text.
	DisableThinking bool `json:"disable_thinking,omitempty"`

	Provider      string `json:"-"`
	Model         string `json:"-"`
	NeedsApproval bool   `json:"-"`
}

// Response is the result of one call (or, from structured.Complete, the
// sum of several attempts).
type Response struct {
	Text      string
	InTokens  int
	OutTokens int
	// CacheWriteTokens and CacheReadTokens are input tokens billed at the
	// provider's cache rates. InTokens excludes them.
	CacheWriteTokens int
	CacheReadTokens  int
	CostUSD          float64
	Model            string
	Attempts         int
	// StopReason is why the model stopped, as the API reported it (for
	// example "end_turn" or "max_tokens"). Empty means no reason was
	// reported, which is not the same as a normal stop.
	StopReason string
}

// Truncated reports whether the model ran out of output budget rather than
// finishing its reply.
func (r Response) Truncated() bool { return r.StopReason == "max_tokens" }

// Provider is a model API backend. "backend" in this repo's vocabulary is
// om's CLI-agent spawner, a different layer.
type Provider interface {
	Complete(ctx context.Context, req Request) (Response, error)
}
