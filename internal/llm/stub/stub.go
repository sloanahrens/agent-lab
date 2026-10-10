package stub

import (
	"context"
	"sync"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// Stub is a canned provider for unit tests. A nil Reply returns "stub" with
// small non-zero token counts.
type Stub struct {
	Reply func(llm.Request) (llm.Response, error)

	mu    sync.Mutex
	calls []llm.Request
}

func (s *Stub) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	s.mu.Unlock()
	if s.Reply != nil {
		return s.Reply(req)
	}
	return llm.Response{Text: "stub", InTokens: 10, OutTokens: 5, Model: req.Model}, nil
}

func (s *Stub) Calls() []llm.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]llm.Request(nil), s.calls...)
}
