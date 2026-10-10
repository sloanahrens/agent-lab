package replay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func req(text string) llm.Request {
	return llm.Request{Tag: "eval", Model: "flash", System: "S", Messages: []llm.Message{{Role: "user", Text: text}}, MaxTokens: 100}
}

func TestKeyStableAndSensitive(t *testing.T) {
	a, b := Key(req("x")), Key(req("x"))
	if a != b || len(a) != 64 {
		t.Fatalf("a=%s b=%s", a, b)
	}
	if Key(req("y")) == a {
		t.Fatal("different message must change key")
	}
	r := req("x")
	r.Model = "pro"
	if Key(r) == a {
		t.Fatal("different model must change key")
	}
	r = req("x")
	r.Tier = "judge" // tier is resolved into Model; the tier name itself must not matter
	if Key(r) != a {
		t.Fatal("tier name must not affect key")
	}
}

func TestDisableThinkingChangesKey(t *testing.T) {
	on, off := req("x"), req("x")
	off.DisableThinking = true
	if Key(on) == Key(off) {
		t.Fatal("thinking on and thinking off must not share a fixture")
	}
}

func TestStopReasonRoundTrips(t *testing.T) {
	dir := t.TempDir()
	inner := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{OutTokens: 16, StopReason: "max_tokens", Model: "flash"}, nil
	}}
	rec, err := NewRecorder(dir, inner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Complete(context.Background(), req("x")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, Key(req("x"))+".json"))
	if err != nil || !strings.Contains(string(b), `"stop_reason": "max_tokens"`) {
		t.Fatalf("fixture = %s, %v", b, err)
	}
	got, err := NewReplayer(dir).Complete(context.Background(), req("x"))
	if err != nil || got.StopReason != "max_tokens" || !got.Truncated() {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestRecordThenReplay(t *testing.T) {
	dir := t.TempDir()
	inner := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{Text: "hello", InTokens: 7, OutTokens: 3, Model: "flash"}, nil
	}}
	rec, err := NewRecorder(dir, inner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Complete(context.Background(), req("x")); err != nil {
		t.Fatal(err)
	}
	got, err := NewReplayer(dir).Complete(context.Background(), req("x"))
	if err != nil || got.Text != "hello" || got.InTokens != 7 || got.OutTokens != 3 || got.Model != "flash" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(inner.Calls()) != 1 {
		t.Fatal("replay must not call the inner provider")
	}
}

func TestUnknownRequestFailsLoudly(t *testing.T) {
	_, err := NewReplayer(t.TempDir()).Complete(context.Background(), req("never recorded"))
	if !errors.Is(err, llm.ErrNoFixture) || !strings.Contains(err.Error(), Key(req("never recorded"))) || !strings.Contains(err.Error(), "never recorded") {
		t.Fatalf("err must name the hash and show the request: %v", err)
	}
}

func TestRecorderNeedsInner(t *testing.T) {
	if _, err := NewRecorder(t.TempDir(), nil); err == nil {
		t.Fatal("want error")
	}
}

func TestFixtureIsReadableJSON(t *testing.T) {
	dir := t.TempDir()
	rec, _ := NewRecorder(dir, &stub.Stub{})
	rec.Complete(context.Background(), req("x"))
	b, err := os.ReadFile(filepath.Join(dir, Key(req("x"))+".json"))
	if err != nil || !strings.Contains(string(b), `"system": "S"`) {
		t.Fatalf("fixture = %s, %v", b, err)
	}
}
