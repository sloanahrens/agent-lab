package replay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// keyed is the canonical request: fixed field order, resolved model, no
// per-run values and not the tier name (the tier is already resolved into Model).
type keyed struct {
	Tag             string        `json:"tag"`
	Model           string        `json:"model"`
	System          string        `json:"system"`
	Messages        []llm.Message `json:"messages"`
	MaxTokens       int           `json:"max_tokens"`
	DisableThinking bool          `json:"disable_thinking"`
}

func canonical(req llm.Request) keyed {
	msgs := req.Messages
	if msgs == nil {
		msgs = []llm.Message{}
	}
	return keyed{req.Tag, req.Model, req.System, msgs, req.MaxTokens, req.DisableThinking}
}

// Key is the hex SHA-256 of the canonical request JSON.
func Key(req llm.Request) string {
	b, _ := json.Marshal(canonical(req))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type fixture struct {
	Request    keyed  `json:"request"`
	Text       string `json:"text"`
	InTokens   int    `json:"in_tokens"`
	OutTokens  int    `json:"out_tokens"`
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
}

func path(dir string, req llm.Request) string { return filepath.Join(dir, Key(req)+".json") }

// Replayer serves recorded responses. It never touches the network and does
// not import the SDK.
type Replayer struct{ dir string }

func NewReplayer(dir string) *Replayer { return &Replayer{dir: dir} }

func (r *Replayer) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	b, err := os.ReadFile(path(r.dir, req))
	if errors.Is(err, os.ErrNotExist) {
		pretty, _ := json.MarshalIndent(canonical(req), "", "  ")
		return llm.Response{}, fmt.Errorf("%w: key %s\nrequest:\n%s", llm.ErrNoFixture, Key(req), pretty)
	}
	if err != nil {
		return llm.Response{}, err
	}
	var f fixture
	if err := json.Unmarshal(b, &f); err != nil {
		return llm.Response{}, fmt.Errorf("fixture %s: %w", path(r.dir, req), err)
	}
	return llm.Response{
		Text: f.Text, InTokens: f.InTokens, OutTokens: f.OutTokens,
		Model: f.Model, StopReason: f.StopReason,
	}, nil
}

// Recorder calls a real provider and writes the fixture. Host only: it is
// built around a provider that needs the API key.
type Recorder struct {
	dir   string
	inner llm.Provider
}

func NewRecorder(dir string, inner llm.Provider) (*Recorder, error) {
	if inner == nil {
		return nil, errors.New("replay: recorder needs an inner provider")
	}
	return &Recorder{dir: dir, inner: inner}, nil
}

func (r *Recorder) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	resp, err := r.inner.Complete(ctx, req)
	if err != nil {
		return llm.Response{}, err
	}
	b, err := json.MarshalIndent(fixture{
		Request: canonical(req), Text: resp.Text, InTokens: resp.InTokens,
		OutTokens: resp.OutTokens, Model: resp.Model, StopReason: resp.StopReason,
	}, "", "  ")
	if err != nil {
		return llm.Response{}, err
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return llm.Response{}, err
	}
	if err := os.WriteFile(path(r.dir, req), append(b, '\n'), 0o644); err != nil {
		return llm.Response{}, err
	}
	return resp, nil
}
