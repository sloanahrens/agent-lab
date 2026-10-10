package anthropic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

const okBody = `{"id":"m1","type":"message","role":"assistant","model":"deepseek-v4-flash",
 "content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn",
 "usage":{"input_tokens":12,"output_tokens":4}}`

func TestCompleteMapsRequestAndUsage(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("x-api-key"), r.URL.Path
		w.Header().Set("content-type", "application/json")
		w.Write([]byte(okBody))
	}))
	defer srv.Close()
	p := NewWithKey(srv.URL, "sk-test")
	resp, err := p.Complete(context.Background(), llm.Request{
		Tag: "eval", Model: "deepseek-v4-flash", System: "S", MaxTokens: 50,
		Messages: []llm.Message{{Role: "user", Text: "hi"}, {Role: "assistant", Text: "yo"}, {Role: "user", Text: "again"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "hello" || resp.InTokens != 12 || resp.OutTokens != 4 || resp.Model != "deepseek-v4-flash" {
		t.Fatalf("resp = %+v", resp)
	}
	if gotAuth != "sk-test" || gotPath != "/v1/messages" {
		t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
	}
}

func TestHTTPStatusesBecomeTransportErrors(t *testing.T) {
	for status, retryable := range map[int]bool{429: true, 500: true, 400: false, 401: false} {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(status)
			w.Write([]byte(`{"type":"error","error":{"type":"x","message":"m"}}`))
		}))
		_, err := NewWithKey(srv.URL, "k").Complete(context.Background(), llm.Request{Model: "m", MaxTokens: 5, Messages: []llm.Message{{Role: "user", Text: "x"}}})
		srv.Close()
		var te *llm.TransportError
		if !errors.As(err, &te) || te.Status != status || te.Retryable() != retryable {
			t.Errorf("status %d: err = %v", status, err)
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("status %d: %d requests, want 1 (SDK retries must be off)", status, n)
		}
	}
}

func TestUnknownRoleFailsClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server reached for an unknown role")
	}))
	defer srv.Close()
	if _, err := NewWithKey(srv.URL, "k").Complete(context.Background(), llm.Request{
		Model: "m", MaxTokens: 5, Messages: []llm.Message{{Role: "system", Text: "x"}},
	}); err == nil {
		t.Fatal("err = nil for unknown role")
	}
}

func TestNewFailsClosedWithoutKey(t *testing.T) {
	if _, err := New(providerCfgNoKey()); !errors.Is(err, llm.ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
}

func providerCfgNoKey() config.ProviderCfg {
	return config.ProviderCfg{KeyFile: "/nonexistent", KeyVar: "X"}
}
