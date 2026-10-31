package anthropic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/option"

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

// roundTripperFunc lets a test serve the SDK's request in-process and record
// it, without touching a package-level transport.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestNewWithKeyIgnoresTheEnvironment pins option.WithoutEnvironmentDefaults:
// the SDK would otherwise autoload ANTHROPIC_API_KEY and ANTHROPIC_BASE_URL, a
// key and endpoint path outside internal/llm/config. With an empty base URL the
// request must still go to the SDK's production host carrying the key passed
// in, not the environment's. The client is handed a transport of the test's own,
// so no request can reach another transport and nothing leaves the process.
func TestNewWithKeyIgnoresTheEnvironment(t *testing.T) {
	const productionHost = "api.anthropic.com"
	t.Setenv("ANTHROPIC_BASE_URL", "http://env-decoy.invalid")
	t.Setenv("ANTHROPIC_API_KEY", "sk-from-the-environment")

	var calls int
	var host, apiKey string
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		host, apiKey = req.URL.Host, req.Header.Get("x-api-key")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(okBody)),
			Request:    req,
		}, nil
	})
	p := newWithOptions("", "sk-test", option.WithHTTPClient(&http.Client{Transport: rt}))

	resp, err := p.Complete(context.Background(), llm.Request{
		Model: "claude-sonnet-5-5", MaxTokens: 5,
		Messages: []llm.Message{{Role: "user", Text: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "hello" {
		t.Fatalf("resp = %+v", resp)
	}
	if calls != 1 {
		t.Fatalf("%d requests reached the test transport, want 1", calls)
	}
	if host != productionHost {
		t.Fatalf("request host = %q, want %q (ANTHROPIC_BASE_URL must not reach the client)", host, productionHost)
	}
	if apiKey != "sk-test" {
		t.Fatalf("x-api-key = %q, want sk-test (ANTHROPIC_API_KEY must not reach the client)", apiKey)
	}
}

// TestExtraOptionsTakePrecedence pins the order in newWithOptions: the extra
// options are appended after the provider's own, so an extra WithBaseURL wins
// over the baseURL argument. The request must go to the extra's host. The
// transport is the test's own, so nothing leaves the process.
func TestExtraOptionsTakePrecedence(t *testing.T) {
	var host string
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		host = req.URL.Host
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(okBody)),
			Request:    req,
		}, nil
	})
	p := newWithOptions("http://base.invalid", "sk-test",
		option.WithHTTPClient(&http.Client{Transport: rt}),
		option.WithBaseURL("http://extra.invalid"))

	if _, err := p.Complete(context.Background(), llm.Request{
		Model: "m", MaxTokens: 5, Messages: []llm.Message{{Role: "user", Text: "x"}},
	}); err != nil {
		t.Fatal(err)
	}
	if host != "extra.invalid" {
		t.Fatalf("request host = %q, want extra.invalid (an extra option must win over the baseURL argument)", host)
	}
}

// captureServer runs one request against a stub endpoint and returns the
// request body the provider sent.
func captureServer(t *testing.T, respBody string) (*httptest.Server, *[]byte) {
	t.Helper()
	body := new([]byte)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
		}
		*body = b
		w.Header().Set("content-type", "application/json")
		w.Write([]byte(respBody))
	}))
	return srv, body
}

func TestThinkingDisabledObjectSentOnlyWhenAsked(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  bool
	}{
		{"default", false},
		{"disabled", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, body := captureServer(t, okBody)
			defer srv.Close()
			if _, err := NewWithKey(srv.URL, "k").Complete(context.Background(), llm.Request{
				Model: "m", MaxTokens: 5, DisableThinking: tc.off,
				Messages: []llm.Message{{Role: "user", Text: "x"}},
			}); err != nil {
				t.Fatal(err)
			}
			got := string(*body)
			if tc.off && !strings.Contains(got, `"thinking":{"type":"disabled"}`) {
				t.Errorf("DisableThinking set: body = %s", got)
			}
			if !tc.off && strings.Contains(got, `"thinking"`) {
				t.Errorf("DisableThinking unset: the endpoint default must apply, body = %s", got)
			}
		})
	}
}

func TestThinkingBlocksAreNotText(t *testing.T) {
	const body = `{"id":"m1","type":"message","role":"assistant","model":"m",
	 "content":[{"type":"thinking","thinking":"hmm","signature":"sig"},{"type":"text","text":"answer"}],
	 "stop_reason":"end_turn","usage":{"input_tokens":9,"output_tokens":7}}`
	srv, _ := captureServer(t, body)
	defer srv.Close()
	resp, err := NewWithKey(srv.URL, "k").Complete(context.Background(), llm.Request{
		Model: "m", MaxTokens: 5, Messages: []llm.Message{{Role: "user", Text: "x"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "answer" {
		t.Errorf("text = %q, want only the text block", resp.Text)
	}
	if resp.StopReason != "end_turn" || resp.Truncated() {
		t.Errorf("stop reason = %q", resp.StopReason)
	}
}

func TestThinkingOnlyMaxTokensReplyIsEmptyAndTruncated(t *testing.T) {
	const body = `{"id":"m1","type":"message","role":"assistant","model":"m",
	 "content":[{"type":"thinking","thinking":"hmm","signature":"sig"}],
	 "stop_reason":"max_tokens","usage":{"input_tokens":9,"output_tokens":16}}`
	srv, _ := captureServer(t, body)
	defer srv.Close()
	resp, err := NewWithKey(srv.URL, "k").Complete(context.Background(), llm.Request{
		Model: "m", MaxTokens: 16, Messages: []llm.Message{{Role: "user", Text: "x"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "" {
		t.Errorf("text = %q, want empty", resp.Text)
	}
	if resp.StopReason != "max_tokens" || !resp.Truncated() {
		t.Errorf("stop reason = %q, truncated = %v", resp.StopReason, resp.Truncated())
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

func TestCompleteReportsCacheTokens(t *testing.T) {
	const body = `{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-5-5",
	 "content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn",
	 "usage":{"input_tokens":12,"output_tokens":4,"cache_creation_input_tokens":700,"cache_read_input_tokens":300}}`
	srv, _ := captureServer(t, body)
	defer srv.Close()
	resp, err := NewWithKey(srv.URL, "sk-test").Complete(context.Background(), llm.Request{
		Tag: "eval", Model: "claude-sonnet-5-5", MaxTokens: 50,
		Messages: []llm.Message{{Role: "user", Text: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.InTokens != 12 || resp.CacheWriteTokens != 700 || resp.CacheReadTokens != 300 {
		t.Fatalf("resp = %+v, want in 12, cache write 700, cache read 300", resp)
	}
}
