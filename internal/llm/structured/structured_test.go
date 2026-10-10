package structured

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

type verdict struct {
	OK bool `json:"ok"`
}

func parseVerdict(text string) (verdict, error) {
	obj, err := ExtractJSONObject(text)
	if err != nil {
		return verdict{}, err
	}
	var v verdict
	dec := json.NewDecoder(strings.NewReader(obj))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return verdict{}, err
	}
	return v, nil
}

func scripted(texts ...string) *stub.Stub {
	i := 0
	return &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		t := texts[min(i, len(texts)-1)]
		i++
		return llm.Response{Text: t, InTokens: 10, OutTokens: 5, CostUSD: 0.01}, nil
	}}
}

func TestFirstAttemptOK(t *testing.T) {
	s := scripted(`{"ok":true}`)
	v, resp, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{})
	if err != nil || !v.OK || resp.Attempts != 1 {
		t.Fatalf("v=%+v resp=%+v err=%v", v, resp, err)
	}
}

func TestRepairFeedsErrorBackAndSumsCost(t *testing.T) {
	s := scripted(`{"ok":"yes"}`, `{"ok":true}`)
	v, resp, err := Complete(context.Background(), s, llm.Request{Tag: "eval", System: "S"}, parseVerdict, Options{Schema: `{"type":"object"}`})
	if err != nil || !v.OK {
		t.Fatalf("v=%+v err=%v", v, err)
	}
	if resp.Attempts != 2 || resp.InTokens != 20 || resp.OutTokens != 10 || resp.CostUSD != 0.02 {
		t.Fatalf("totals wrong: %+v", resp)
	}
	calls := s.Calls()
	if !strings.Contains(calls[0].System, `{"type":"object"}`) {
		t.Fatalf("schema not in system prompt: %q", calls[0].System)
	}
	// The caller passed no messages, so the repair call carries exactly the two
	// turns the loop appends: the bad output as assistant, then the validation
	// error as user (design section 6; plan Task 8 note "repair calls append
	// exactly two turns after the caller's messages"). The plan's test block
	// asserted three messages at indices 1 and 2, which no implementation in
	// the plan or design produces.
	msgs := calls[1].Messages
	if len(msgs) != 2 || msgs[0].Role != "assistant" || msgs[0].Text != `{"ok":"yes"}` || msgs[1].Role != "user" || !strings.Contains(msgs[1].Text, "cannot unmarshal") {
		t.Fatalf("repair turns wrong: %+v", msgs)
	}
	if len(calls[0].Messages) != 0 {
		t.Fatal("first call must not carry repair turns")
	}
}

func TestExhaustionFailsClosedAndSavesOutput(t *testing.T) {
	dir := t.TempDir()
	s := scripted(`not json`)
	_, resp, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{SaveDir: dir})
	if !errors.Is(err, llm.ErrUnparseable) {
		t.Fatalf("err = %v", err)
	}
	if resp.Attempts != 3 { // 1 + 2 repairs
		t.Fatalf("attempts = %d", resp.Attempts)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "unparseable-*-eval.txt"))
	if len(files) != 1 {
		t.Fatalf("saved files = %v", files)
	}
	if b, _ := os.ReadFile(files[0]); !strings.Contains(string(b), "not json") {
		t.Fatalf("saved content = %q", b)
	}
}

func TestLayerErrorsEndLoopImmediately(t *testing.T) {
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{}, fmt.Errorf("x: %w", llm.ErrCapExceeded)
	}}
	_, _, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{})
	if !errors.Is(err, llm.ErrCapExceeded) || len(s.Calls()) != 1 {
		t.Fatalf("err=%v calls=%d", err, len(s.Calls()))
	}
}

func TestNoRepairsOption(t *testing.T) {
	s := scripted(`bad`)
	_, _, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{MaxRepairs: -1})
	if !errors.Is(err, llm.ErrUnparseable) || len(s.Calls()) != 1 {
		t.Fatalf("err=%v calls=%d", err, len(s.Calls()))
	}
}

// truncatedStub replies once with a max_tokens stop and no text, counting
// calls. Repairs or retries would call it again, which the tests assert
// against.
func truncated(text string) *stub.Stub {
	return &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{Text: text, InTokens: 10, OutTokens: 500, CostUSD: 0.02, StopReason: "max_tokens"}, nil
	}}
}

func TestTruncatedEmptyReplyFailsWithoutRepair(t *testing.T) {
	for _, text := range []string{"", " \n\t "} {
		s := truncated(text)
		_, resp, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{})
		if !errors.Is(err, llm.ErrTruncated) {
			t.Fatalf("text %q: err = %v, want ErrTruncated", text, err)
		}
		// Repairing a cut-off reply would pay again for the same truncation.
		if len(s.Calls()) != 1 {
			t.Fatalf("text %q: calls = %d, want exactly 1", text, len(s.Calls()))
		}
		if resp.Attempts != 1 || resp.InTokens != 10 || resp.OutTokens != 500 || resp.CostUSD != 0.02 {
			t.Fatalf("text %q: totals = %+v", text, resp)
		}
		if !strings.Contains(err.Error(), "attempt 1") || !strings.Contains(err.Error(), "out 500") {
			t.Fatalf("text %q: error must carry the attempt count and totals: %v", text, err)
		}
	}
}

func TestTruncatedWithTextStillParses(t *testing.T) {
	// A cut-off reply that happens to hold a complete object is still usable.
	s := truncated(`{"ok":true}`)
	v, resp, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{})
	if err != nil || !v.OK || resp.Attempts != 1 {
		t.Fatalf("v=%+v resp=%+v err=%v", v, resp, err)
	}
}

func TestTruncatedWithTextStillRepairs(t *testing.T) {
	// Truncated text that does not parse is an ordinary failure: parse runs
	// and the repair loop applies.
	i := 0
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		i++
		if i == 1 {
			return llm.Response{Text: `{"ok":`, StopReason: "max_tokens"}, nil
		}
		return llm.Response{Text: `{"ok":true}`, StopReason: "end_turn"}, nil
	}}
	v, resp, err := Complete(context.Background(), s, llm.Request{Tag: "eval"}, parseVerdict, Options{})
	if err != nil || !v.OK || resp.Attempts != 2 || len(s.Calls()) != 2 {
		t.Fatalf("v=%+v resp=%+v calls=%d err=%v", v, resp, len(s.Calls()), err)
	}
}
