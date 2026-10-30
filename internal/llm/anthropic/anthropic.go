// Package anthropic is the SDK-backed base provider. It is the only package
// in agent-lab that imports anthropic-sdk-go, and it resolves its key through
// config.ReadKey rather than the SDK's environment autoload. The same code
// serves DeepSeek (Anthropic-compatible endpoint via base URL) and Claude.
package anthropic

import (
	"context"
	"errors"
	"fmt"

	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

type provider struct{ client sdk.Client }

// New builds a provider from config, reading the key via config.ReadKey. Any
// key failure wraps llm.ErrNoKey, so a provider with no key source fails closed.
func New(p config.ProviderCfg) (llm.Provider, error) {
	key, err := config.ReadKey(p)
	if err != nil {
		return nil, err
	}
	return NewWithKey(p.BaseURL, key), nil
}

// NewWithKey builds a provider with an explicit base URL and key. An empty
// base URL leaves the SDK's production default in place.
func NewWithKey(baseURL, key string) llm.Provider {
	return newWithOptions(baseURL, key)
}

// newWithOptions is the body of NewWithKey with room for extra request
// options, appended after the provider's own so they take precedence. It
// exists as a seam: a test can hand the client its own HTTP client instead of
// swapping a package-level variable, and no request leaves the process.
func newWithOptions(baseURL, key string, extra ...option.RequestOption) llm.Provider {
	opts := []option.RequestOption{
		option.WithAPIKey(key),
		// The SDK would otherwise autoload ANTHROPIC_API_KEY/ANTHROPIC_BASE_URL
		// from the environment, a key path outside internal/llm/config.
		option.WithoutEnvironmentDefaults(),
		// One attempt per call: Retrying owns retries, so the SDK must not
		// hide them from the ledger or the cap.
		option.WithMaxRetries(0),
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	opts = append(opts, extra...)
	return &provider{client: sdk.NewClient(opts...)}
}

func (p *provider) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	params := sdk.MessageNewParams{
		Model:     sdk.Model(req.Model),
		MaxTokens: int64(req.MaxTokens),
	}
	if req.System != "" {
		params.System = []sdk.TextBlockParam{{Text: req.System}}
	}
	if req.DisableThinking {
		// Send the disabled config explicitly. Leaving the field unset leaves
		// the endpoint's own default in place, which for this model is
		// thinking on.
		disabled := sdk.NewThinkingConfigDisabledParam()
		params.Thinking = sdk.ThinkingConfigParamUnion{OfDisabled: &disabled}
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "user":
			params.Messages = append(params.Messages, sdk.NewUserMessage(sdk.NewTextBlock(m.Text)))
		case "assistant":
			params.Messages = append(params.Messages, sdk.NewAssistantMessage(sdk.NewTextBlock(m.Text)))
		default:
			return llm.Response{}, fmt.Errorf("llm: unknown message role %q", m.Role)
		}
	}
	msg, err := p.client.Messages.New(ctx, params)
	if err != nil {
		var apiErr *sdk.Error
		if errors.As(err, &apiErr) {
			return llm.Response{}, &llm.TransportError{Status: apiErr.StatusCode, Err: err}
		}
		return llm.Response{}, &llm.TransportError{Status: 0, Err: err}
	}
	// Only text blocks are the reply: a thinking block is the model's
	// scratchpad and must never reach the caller as output.
	var text string
	for _, b := range msg.Content {
		if b.Type == "text" {
			text += b.Text
		}
	}
	return llm.Response{
		Text:      text,
		InTokens:  int(msg.Usage.InputTokens),
		OutTokens: int(msg.Usage.OutputTokens),
		// The API reports cache tokens separately from InputTokens; leaving
		// them out would leave them unbilled in the ledger.
		CacheWriteTokens: int(msg.Usage.CacheCreationInputTokens),
		CacheReadTokens:  int(msg.Usage.CacheReadInputTokens),
		Model:            req.Model,
		StopReason:       string(msg.StopReason),
	}, nil
}
