package stub

import (
	"context"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

func TestStubRecordsCallsAndDefaultsReply(t *testing.T) {
	s := &Stub{}
	resp, err := s.Complete(context.Background(), llm.Request{Tag: "t", Model: "m"})
	if err != nil || resp.Text != "stub" || resp.Model != "m" || resp.InTokens == 0 {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
	if got := s.Calls(); len(got) != 1 || got[0].Tag != "t" {
		t.Fatalf("calls = %+v", got)
	}
}
