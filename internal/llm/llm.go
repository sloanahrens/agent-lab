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
	CostUSD   float64
	Model     string
	Attempts  int
}

// Provider is a model API backend. "backend" in this repo's vocabulary is
// om's CLI-agent spawner, a different layer.
type Provider interface {
	Complete(ctx context.Context, req Request) (Response, error)
}
