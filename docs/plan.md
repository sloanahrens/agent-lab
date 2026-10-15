# agent-lab provider wrapper: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One Go library through which every agent-lab LLM call passes, enforcing tag, tier, approval, the $50 monthly cap, retry and offline replay.

**Architecture:** A `Provider` interface (`Complete`) wrapped by decorator layers (`Retrying` -> `Tiered` -> `Approved` -> `Capped` -> base). The base is the Anthropic-SDK provider in production and a fixture replayer in the gate. A generic `structured.Complete[T]` adds validate-and-repair on top.

**Tech Stack:** Go (same `go` directive as hm's go.mod), `github.com/anthropics/anthropic-sdk-go`, stdlib only otherwise (JSON config, `syscall.Flock`, `testing`).

**Spec:** `docs/specs/2026-10-10-agent-lab-provider-wrapper-design.md` (in `~/.claude`). Read it first; this plan argues from it.

## Global Constraints

- Module path `github.com/sloanahrens/agent-lab`; all code under `internal/llm/...` plus `cmd/agent-lab`.
- Default model: DeepSeek flash. V4-Pro only via the `judge` tier. Claude only via a tier with `requires_approval: true` and a tag on the `approved` list.
- Cap: `$50` per UTC month on capability-tagged calls, enforced by the `Capped` layer with reserve/settle ledger lines.
- The API key is read only by `internal/llm/config` (`ReadKey`) from `~/.config/gt/deepseek.env` (variable `DEEPSEEK_API_KEY`); only `internal/llm/anthropic` imports the SDK. Fail closed when the key is unreadable.
- Unit tests make no network calls. Every LLM call goes through the wrapper.
- Fail closed everywhere: unknown tag, unknown model (no price), corrupt ledger line, missing fixture, unparseable output all return errors, never a zero value with nil error.
- No AI attribution in commits, code or docs. Link each commit to its bead with `bd comments add`.
- Only `llm/anthropic` and `llm/config` may read secrets; a polecat's environment never contains the key.

## Decisions settled in this plan (spec section 9 open items)

| Item | Value |
|---|---|
| Config format | JSON, `config/llm.json` in the repo (tiers, tags, approvals, prices, cap, timeouts). Override path with `AGENT_LAB_CONFIG`. Strict decode (`DisallowUnknownFields`) plus `Validate`. |
| State dir | `$AGENT_LAB_STATE_DIR`, default `~/.local/state/agent-lab`. Ledger at `<state>/ledger/YYYY-MM.jsonl`. |
| Per-call timeout | 120 s |
| Retries | 3 retries (4 attempts), backoff base 500 ms doubling to a max of 8 s, full jitter |
| Lock wait | 3 s, then `ErrLedgerBusy` |
| Orphan window | 180 s (call timeout + 60 s). A reserve open longer than this with no settle counts at worst case until `Reserve` appends a `reclaim` line for it; after that it stops counting. A late settle still counts. |
| Worst-case input estimate | `total UTF-8 bytes of system + messages + 256` tokens, the 256 covering role markers and template overhead (overestimate; every token is at least one byte) |
| Rubric text | In Task 11. |

## Deviations from the spec (apply to the spec in the same commit as this plan)

1. **`New` lives in `llm/stack`, not `llm`.** `llm` depends on nothing, so a constructor that imports `layers` would be an import cycle. `stack.New(cfg, bases)` is the constructor; `llm` keeps `Registry`.
2. **`Request` gains `Provider`, `Model`, `NeedsApproval`** (set by `Tiered`, ignored from callers, excluded from JSON). `Response` gains `Attempts`.
3. **`Price` type lives in `llm`** so `config` and `layers` share it without a cycle.
4. **Off-peak rates are not modelled in v1.** The price table holds one rate per model (the peak rate), which overestimates and so errs on the safe side.
5. **Reconciliation semantics corrected.** `tools/deepseek-spend.py --json` reports account-wide spend (all polecats and tools), not just wrapper calls. So the ledger total is a subset of observed spend. `reconcile` therefore fails only when the ledger total exceeds observed month spend by more than the tolerance (an overcount: wrong price entry). It reports the remainder as untagged spend. Detecting calls that bypass the wrapper stays with `tools/deepseek-attrib.py`.

## File structure

```
agent-lab/
  go.mod
  config/llm.json
  .om.json
  CLAUDE.md                      (rig rules; Task 11)
  cmd/agent-lab/main.go          (ledger reconcile; Task 10)
  internal/llm/
    llm.go  errors.go  price.go  registry.go     Task 1
    stub/stub.go                                  Task 1
    config/config.go  key.go                      Task 2
    ledger/ledger.go                              Task 3
    layers/tiered.go approved.go                  Task 4
    layers/capped.go                              Task 5
    layers/retrying.go                            Task 6
    stack/stack.go                                Task 7
    structured/structured.go extract.go           Task 8
    replay/replay.go                              Task 9
    anthropic/anthropic.go                        Task 10a
    live/live_test.go          (build tag `live`)  Task 10b
```

Bead order: 1 -> 2 -> 3 -> {4, 5, 6} -> 7 -> {8, 9, 10a} -> 10b -> 10c (reconcile) -> 11. Tasks 3 and 5 are the risky paths (cap logic) and go to the overseer.

---

### Task 1: Core types, errors, registry, stub

**Files:**
- Create: `internal/llm/llm.go`, `errors.go`, `price.go`, `registry.go`, `internal/llm/stub/stub.go`
- Test: `internal/llm/llm_test.go`, `internal/llm/stub/stub_test.go`

**Interfaces:**
- Produces:
  - `llm.Provider`, `llm.Request`, `llm.Response`, `llm.Message`, `llm.Price` with `Cost(in, out int) float64`
  - `llm.Registry` (`NewRegistry()`, `Register(name string, p Provider)`, implements `Provider` by dispatching on `req.Provider`)
  - errors: `ErrCapExceeded`, `ErrNotApproved`, `ErrUnknownTag`, `ErrUnknownModel`, `ErrLedgerBusy`, `ErrLedgerCorrupt`, `ErrNoFixture`, `ErrUnparseable`, `ErrNoKey`; `*TransportError{Status int; Err error}` with `Retryable() bool`
  - `stub.Stub{Reply func(llm.Request) (llm.Response, error)}`, records `Calls() []llm.Request`

- [ ] **Step 1: Write the failing tests**

```go
// internal/llm/llm_test.go
package llm

import (
	"context"
	"errors"
	"testing"
)

func TestPriceCost(t *testing.T) {
	p := Price{InPerM: 0.60, OutPerM: 1.20}
	got := p.Cost(1_000_000, 500_000)
	if got < 1.1999 || got > 1.2001 {
		t.Fatalf("cost = %v, want 1.2", got)
	}
}

func TestTransportErrorRetryable(t *testing.T) {
	for status, want := range map[int]bool{0: true, 429: true, 500: true, 503: true, 400: false, 401: false, 404: false} {
		if got := (&TransportError{Status: status, Err: errors.New("x")}).Retryable(); got != want {
			t.Errorf("status %d: Retryable = %v, want %v", status, got, want)
		}
	}
}

type fixed struct{ text string }

func (f fixed) Complete(context.Context, Request) (Response, error) {
	return Response{Text: f.text}, nil
}

func TestRegistryDispatch(t *testing.T) {
	r := NewRegistry()
	r.Register("a", fixed{"from-a"})
	resp, err := r.Complete(context.Background(), Request{Provider: "a"})
	if err != nil || resp.Text != "from-a" {
		t.Fatalf("got %q, %v", resp.Text, err)
	}
	if _, err := r.Complete(context.Background(), Request{Provider: "nope"}); err == nil {
		t.Fatal("unknown provider must fail")
	}
}
```

```go
// internal/llm/stub/stub_test.go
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
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./internal/llm/... 2>&1 | head -20`
Expected: FAIL (packages do not compile; `Price`, `Stub` undefined).

- [ ] **Step 3: Implement**

```go
// internal/llm/llm.go
package llm

import "context"

// Message is one conversation turn. Role is "user" or "assistant".
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Request is one model call. Callers set Tag, Tier (optional), System,
// Messages and MaxTokens. Provider, Model and NeedsApproval are stamped by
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
```

```go
// internal/llm/errors.go
package llm

import (
	"errors"
	"fmt"
)

var (
	ErrCapExceeded   = errors.New("llm: monthly cap exceeded")
	ErrNotApproved   = errors.New("llm: tag not approved for this tier")
	ErrUnknownTag    = errors.New("llm: unknown capability tag")
	ErrUnknownModel  = errors.New("llm: model has no price entry")
	ErrLedgerBusy    = errors.New("llm: ledger lock busy")
	ErrLedgerCorrupt = errors.New("llm: ledger has an unparseable line")
	ErrNoFixture     = errors.New("llm: no recorded fixture for request")
	ErrUnparseable   = errors.New("llm: model output failed validation")
	ErrNoKey         = errors.New("llm: api key unavailable")
)

// TransportError is a failed API call. Status 0 means no HTTP response
// (network error, per-call timeout).
type TransportError struct {
	Status int
	Err    error
}

func (e *TransportError) Error() string { return fmt.Sprintf("llm transport (status %d): %v", e.Status, e.Err) }
func (e *TransportError) Unwrap() error { return e.Err }

// Retryable reports whether the Retrying layer may try again.
func (e *TransportError) Retryable() bool {
	return e.Status == 0 || e.Status == 429 || e.Status >= 500
}
```

```go
// internal/llm/price.go
package llm

// Price is USD per million tokens. v1 stores one rate per model (the peak
// rate), which overestimates and so errs on the safe side.
type Price struct {
	InPerM  float64 `json:"in_per_m"`
	OutPerM float64 `json:"out_per_m"`
}

func (p Price) Cost(in, out int) float64 {
	return (float64(in)*p.InPerM + float64(out)*p.OutPerM) / 1e6
}
```

```go
// internal/llm/registry.go
package llm

import (
	"context"
	"fmt"
	"sync"
)

// Registry maps a config provider name to its Provider and dispatches on
// Request.Provider, the way hm's internal/provider registers by name.
type Registry struct {
	mu sync.RWMutex
	m  map[string]Provider
}

func NewRegistry() *Registry { return &Registry{m: map[string]Provider{}} }

func (r *Registry) Register(name string, p Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[name] = p
}

func (r *Registry) Complete(ctx context.Context, req Request) (Response, error) {
	r.mu.RLock()
	p, ok := r.m[req.Provider]
	r.mu.RUnlock()
	if !ok {
		return Response{}, fmt.Errorf("llm: no provider %q registered", req.Provider)
	}
	return p.Complete(ctx, req)
}
```

```go
// internal/llm/stub/stub.go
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
```

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/llm
git commit -m "llm: core types, errors, registry, stub provider"
```

**Shaped bead:** Goal: core types and stub. Constraints: `llm` imports only stdlib. Out of scope: any layer, config, ledger. Gate: `go test ./...` offline. Size: S. Acceptance: tests above pass; `go vet` clean.

---

### Task 2: Config and key reading

**Files:**
- Create: `config/llm.json`, `internal/llm/config/config.go`, `internal/llm/config/key.go`
- Test: `internal/llm/config/config_test.go`, `key_test.go`

**Interfaces:**
- Consumes: `llm.Price`
- Produces:
  - `config.Config` (fields below), `config.Load(path string) (Config, error)`, `(Config).Validate() error`, `(Config).StateDir() string`, `(Config).Tier(name string) (Tier, error)` (empty name = default), `(Config).TagKnown(tag string) bool`, `(Config).TagApproved(tag string) bool`
  - `config.ReadKey(p ProviderCfg) (string, error)` returns `llm.ErrNoKey` wrapped on any failure

- [ ] **Step 1: Failing tests**

```go
// internal/llm/config/config_test.go
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `{
 "cap_usd": 50, "call_timeout_sec": 120, "max_retries": 3,
 "lock_wait_ms": 3000, "orphan_after_sec": 180,
 "default_tier": "cheap",
 "tags": ["om-judge", "eval"],
 "approved": ["om-judge"],
 "tiers": {
  "cheap":  {"provider": "deepseek", "model": "deepseek-v4-flash"},
  "judge":  {"provider": "deepseek", "model": "deepseek-v4-pro"},
  "strong": {"provider": "claude", "model": "claude-sonnet-5-5", "requires_approval": true}
 },
 "providers": {
  "deepseek": {"base_url": "https://api.deepseek.com/anthropic", "key_file": "~/.config/gt/deepseek.env", "key_var": "DEEPSEEK_API_KEY"},
  "claude": {"base_url": "", "key_file": "", "key_var": ""}
 },
 "prices": {
  "deepseek-v4-flash": {"in_per_m": 0.30, "out_per_m": 1.20},
  "deepseek-v4-pro": {"in_per_m": 1.32, "out_per_m": 3.96},
  "claude-sonnet-5-5": {"in_per_m": 3.0, "out_per_m": 15.0}
 },
 "priced_at": "2026-10-10"
}`

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "llm.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadGood(t *testing.T) {
	c, err := Load(write(t, good))
	if err != nil {
		t.Fatal(err)
	}
	if c.CapUSD != 50 || !c.TagKnown("eval") || c.TagKnown("nope") || !c.TagApproved("om-judge") || c.TagApproved("eval") {
		t.Fatalf("bad config: %+v", c)
	}
	tier, err := c.Tier("")
	if err != nil || tier.Model != "deepseek-v4-flash" {
		t.Fatalf("default tier = %+v, %v", tier, err)
	}
	if _, err := c.Tier("bogus"); err == nil {
		t.Fatal("unknown tier must fail")
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field":      strings.Replace(good, `"cap_usd": 50,`, `"cap_usd": 50, "surprise": 1,`, 1),
		"zero cap":           strings.Replace(good, `"cap_usd": 50`, `"cap_usd": 0`, 1),
		"no price for model": strings.Replace(good, `"deepseek-v4-pro": {"in_per_m": 1.32, "out_per_m": 3.96},`, ``, 1),
		"approved not a tag": strings.Replace(good, `"approved": ["om-judge"]`, `"approved": ["ghost"]`, 1),
		"default tier gone":  strings.Replace(good, `"default_tier": "cheap"`, `"default_tier": "zzz"`, 1),
		"tier bad provider":  strings.Replace(good, `"provider": "claude"`, `"provider": "ghost"`, 1),
	}
	for name, s := range cases {
		if _, err := Load(write(t, s)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestStateDirEnvOverride(t *testing.T) {
	t.Setenv("AGENT_LAB_STATE_DIR", "/x/y")
	if got := (Config{}).StateDir(); got != "/x/y" {
		t.Fatalf("got %q", got)
	}
}
```

```go
// internal/llm/config/key_test.go
package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

func TestReadKey(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "k.env")
	os.WriteFile(f, []byte("# c\nexport OTHER=1\nDEEPSEEK_API_KEY=\"sk-abc\"\n"), 0o600)
	got, err := ReadKey(ProviderCfg{KeyFile: f, KeyVar: "DEEPSEEK_API_KEY"})
	if err != nil || got != "sk-abc" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReadKeyFailsClosed(t *testing.T) {
	for name, p := range map[string]ProviderCfg{
		"missing file": {KeyFile: "/nonexistent/k.env", KeyVar: "X"},
		"no key file":  {},
	} {
		if _, err := ReadKey(p); !errors.Is(err, llm.ErrNoKey) {
			t.Errorf("%s: err = %v, want ErrNoKey", name, err)
		}
	}
	f := filepath.Join(t.TempDir(), "k.env")
	os.WriteFile(f, []byte("OTHER=1\n"), 0o600)
	if _, err := ReadKey(ProviderCfg{KeyFile: f, KeyVar: "DEEPSEEK_API_KEY"}); !errors.Is(err, llm.ErrNoKey) {
		t.Errorf("var absent: err = %v", err)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/config/ 2>&1 | head`
Expected: FAIL (undefined: Load, ReadKey, ...).

- [ ] **Step 3: Implement**

```go
// internal/llm/config/config.go
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

type Tier struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	RequiresApproval bool   `json:"requires_approval"`
}

type ProviderCfg struct {
	BaseURL string `json:"base_url"`
	KeyFile string `json:"key_file"`
	KeyVar  string `json:"key_var"`
}

type Config struct {
	CapUSD         float64              `json:"cap_usd"`
	CallTimeoutSec int                  `json:"call_timeout_sec"`
	MaxRetries     int                  `json:"max_retries"`
	LockWaitMs     int                  `json:"lock_wait_ms"`
	OrphanAfterSec int                  `json:"orphan_after_sec"`
	DefaultTier    string               `json:"default_tier"`
	Tags           []string             `json:"tags"`
	Approved       []string             `json:"approved"`
	Tiers          map[string]Tier      `json:"tiers"`
	Providers      map[string]ProviderCfg `json:"providers"`
	Prices         map[string]llm.Price `json:"prices"`
	PricedAt       string               `json:"priced_at"`
}

// Load strictly decodes and validates a config file.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return c, nil
}

func (c Config) Validate() error {
	if c.CapUSD <= 0 {
		return fmt.Errorf("cap_usd must be > 0")
	}
	if c.CallTimeoutSec <= 0 || c.LockWaitMs <= 0 || c.OrphanAfterSec <= 0 || c.MaxRetries < 0 {
		return fmt.Errorf("call_timeout_sec, lock_wait_ms, orphan_after_sec must be > 0 and max_retries >= 0")
	}
	if _, ok := c.Tiers[c.DefaultTier]; !ok {
		return fmt.Errorf("default_tier %q is not a tier", c.DefaultTier)
	}
	seen := map[string]bool{}
	for _, t := range c.Tags {
		if t == "" || seen[t] {
			return fmt.Errorf("tags must be non-empty and unique (%q)", t)
		}
		seen[t] = true
	}
	for _, a := range c.Approved {
		if !seen[a] {
			return fmt.Errorf("approved tag %q is not a registered tag", a)
		}
	}
	for name, t := range c.Tiers {
		if _, ok := c.Providers[t.Provider]; !ok {
			return fmt.Errorf("tier %q: unknown provider %q", name, t.Provider)
		}
		if _, ok := c.Prices[t.Model]; !ok {
			return fmt.Errorf("tier %q: model %q has no price", name, t.Model)
		}
	}
	return nil
}

// StateDir is $AGENT_LAB_STATE_DIR or ~/.local/state/agent-lab.
func (c Config) StateDir() string {
	if d := os.Getenv("AGENT_LAB_STATE_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "agent-lab")
}

// Tier returns the named tier; the empty name means the default tier.
func (c Config) Tier(name string) (Tier, error) {
	if name == "" {
		name = c.DefaultTier
	}
	t, ok := c.Tiers[name]
	if !ok {
		return Tier{}, fmt.Errorf("unknown tier %q", name)
	}
	return t, nil
}

func (c Config) TagKnown(tag string) bool {
	for _, t := range c.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

func (c Config) TagApproved(tag string) bool {
	for _, t := range c.Approved {
		if t == tag {
			return true
		}
	}
	return false
}
```

```go
// internal/llm/config/key.go
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// ReadKey reads p.KeyVar from the env-style file p.KeyFile. It is the only
// place in agent-lab that reads a secret. Any failure wraps llm.ErrNoKey so
// callers fail closed. The value is never logged or included in an error.
func ReadKey(p ProviderCfg) (string, error) {
	if p.KeyFile == "" || p.KeyVar == "" {
		return "", fmt.Errorf("%w: provider has no key_file/key_var", llm.ErrNoKey)
	}
	path := p.KeyFile
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: no home dir", llm.ErrNoKey)
		}
		path = filepath.Join(home, path[2:])
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: cannot open key file", llm.ErrNoKey)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimPrefix(strings.TrimSpace(sc.Text()), "export ")
		if v, ok := strings.CutPrefix(line, p.KeyVar+"="); ok {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if v == "" {
				break
			}
			return v, nil
		}
	}
	return "", fmt.Errorf("%w: %s not found in key file", llm.ErrNoKey, p.KeyVar)
}
```

`config/llm.json` is the `good` fixture from the test with: `"default_tier": "cheap"`, `"tags": ["eval", "om-judge", "debate", "router", "memory"]`, `"approved": []` (no Claude role is approved yet), and the `claude` provider entry left with empty `base_url`/`key_file`/`key_var` (the Claude provider is not registered in v1; see Task 10a).

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/config/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add config internal/llm/config
git commit -m "llm/config: strict JSON config and fail-closed key reader"
```

**Shaped bead:** Goal: config and key reader. Constraints: only package that reads secrets; error strings never include the key. Out of scope: SDK use. Gate: offline tests. Size: S. Acceptance: tests above pass; `rg DEEPSEEK_API_KEY internal/` shows only `config` and tests. Overseer reviews (key-reading path).

---

### Task 3: Ledger (reserve/settle, month sum, lock)

**Files:**
- Create: `internal/llm/ledger/ledger.go`
- Test: `internal/llm/ledger/ledger_test.go`

**Interfaces:**
- Consumes: `llm.ErrCapExceeded`, `llm.ErrLedgerBusy`, `llm.ErrLedgerCorrupt`
- Produces:
  - `ledger.Open(dir string, lockWait time.Duration) *Ledger` (the `now` clock is a field settable in tests)
  - `(*Ledger).Reserve(tag, model string, worstUSD, capUSD float64) (Reservation, error)`
  - `(*Ledger).Settle(r Reservation, in, out int, usd float64, unbilled bool) error`
  - `(*Ledger).MonthTotal(t time.Time) (Total, error)` where `Total{USD float64; Settled, Open int; OpenUSD float64}`
  - `ledger.Reservation{ID, File string}`

- [ ] **Step 1: Failing tests**

```go
// internal/llm/ledger/ledger_test.go
package ledger

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

func newL(t *testing.T) *Ledger {
	l := Open(t.TempDir(), 2*time.Second)
	l.now = func() time.Time { return time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC) }
	return l
}

func TestReserveSettleSum(t *testing.T) {
	l := newL(t)
	r, err := l.Reserve("eval", "m", 1.00, 50)
	if err != nil {
		t.Fatal(err)
	}
	tot, _ := l.MonthTotal(l.now())
	if tot.USD != 1.00 || tot.Open != 1 {
		t.Fatalf("after reserve: %+v", tot)
	}
	if err := l.Settle(r, 100, 50, 0.25, false); err != nil {
		t.Fatal(err)
	}
	tot, _ = l.MonthTotal(l.now())
	if tot.USD != 0.25 || tot.Open != 0 || tot.Settled != 1 {
		t.Fatalf("after settle: %+v", tot)
	}
}

func TestUnbilledSettleIsZero(t *testing.T) {
	l := newL(t)
	r, _ := l.Reserve("eval", "m", 1, 50)
	l.Settle(r, 0, 0, 0, true)
	if tot, _ := l.MonthTotal(l.now()); tot.USD != 0 {
		t.Fatalf("%+v", tot)
	}
}

func TestCapRefusesWorstCase(t *testing.T) {
	l := newL(t)
	if _, err := l.Reserve("eval", "m", 49.5, 50); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve("eval", "m", 0.6, 50); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v, want ErrCapExceeded", err)
	}
	if _, err := l.Reserve("eval", "m", 0.5, 50); err != nil {
		t.Fatalf("exactly at cap must pass: %v", err)
	}
}

func TestMonthRollover(t *testing.T) {
	l := newL(t)
	l.Reserve("eval", "m", 40, 50)
	l.now = func() time.Time { return time.Date(2026, 11, 1, 0, 0, 1, 0, time.UTC) }
	if _, err := l.Reserve("eval", "m", 40, 50); err != nil {
		t.Fatalf("new month starts at zero: %v", err)
	}
}

func TestCorruptLineFailsClosed(t *testing.T) {
	l := newL(t)
	dir := filepath.Join(l.dir, "ledger")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "2026-10.jsonl"), []byte("{not json\n"), 0o600)
	if _, err := l.Reserve("eval", "m", 0.01, 50); !errors.Is(err, llm.ErrLedgerCorrupt) {
		t.Fatalf("err = %v, want ErrLedgerCorrupt", err)
	}
}

func TestConcurrentReservesNeverExceedCap(t *testing.T) {
	l := newL(t)
	const cap, each, n = 10.0, 1.0, 40
	var granted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.Reserve("eval", "m", each, cap); err == nil {
				granted.Add(1)
			} else if !errors.Is(err, llm.ErrCapExceeded) && !errors.Is(err, llm.ErrLedgerBusy) {
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if g := granted.Load(); g > 10 {
		t.Fatalf("granted %d reserves of $1 under a $10 cap", g)
	}
	tot, _ := l.MonthTotal(l.now())
	if tot.USD > cap {
		t.Fatalf("total %v exceeds cap", tot.USD)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/ledger/ 2>&1 | head`
Expected: FAIL (undefined: Open).

- [ ] **Step 3: Implement**

```go
// internal/llm/ledger/ledger.go
package ledger

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

type line struct {
	V        int     `json:"v"`
	ID       string  `json:"id"`
	Kind     string  `json:"kind"` // "reserve" | "settle"
	TS       string  `json:"ts"`
	Tag      string  `json:"tag,omitempty"`
	Model    string  `json:"model,omitempty"`
	In       int     `json:"in,omitempty"`
	Out      int     `json:"out,omitempty"`
	USD      float64 `json:"usd"`
	Unbilled bool    `json:"unbilled,omitempty"`
}

type Reservation struct{ ID, File string }

type Total struct {
	USD     float64 // settled usd + worst-case usd of still-open reserves
	Settled int
	Open    int
	OpenUSD float64
}

type Ledger struct {
	dir      string
	lockWait time.Duration
	now      func() time.Time
}

func Open(dir string, lockWait time.Duration) *Ledger {
	return &Ledger{dir: dir, lockWait: lockWait, now: time.Now}
}

func (l *Ledger) file(t time.Time) string {
	return filepath.Join(l.dir, "ledger", t.UTC().Format("2006-01")+".jsonl")
}

// lock takes an exclusive flock on a sibling .lock file, polling until
// lockWait elapses, then returns ErrLedgerBusy.
func (l *Ledger) lock(file string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(l.lockWait)
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, llm.ErrLedgerBusy
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (l *Ledger) append(file string, ln line) error {
	b, err := json.Marshal(ln)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n')) // one write call per line
	return err
}

// sum reads file. A missing file is zero spend. Any line that does not parse
// fails closed with ErrLedgerCorrupt.
func sum(file string) (Total, error) {
	f, err := os.Open(file)
	if os.IsNotExist(err) {
		return Total{}, nil
	}
	if err != nil {
		return Total{}, err
	}
	defer f.Close()
	reserve := map[string]float64{}
	settled := map[string]float64{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		var ln line
		if err := json.Unmarshal(sc.Bytes(), &ln); err != nil || ln.ID == "" || (ln.Kind != "reserve" && ln.Kind != "settle") {
			return Total{}, fmt.Errorf("%w: %s line %d", llm.ErrLedgerCorrupt, file, n)
		}
		if ln.Kind == "reserve" {
			reserve[ln.ID] = ln.USD
		} else {
			settled[ln.ID] = ln.USD
		}
	}
	if err := sc.Err(); err != nil {
		return Total{}, err
	}
	var t Total
	for id, usd := range settled {
		t.USD += usd
		t.Settled++
		delete(reserve, id)
	}
	for _, usd := range reserve { // open reserves count at worst case
		t.USD += usd
		t.OpenUSD += usd
		t.Open++
	}
	return t, nil
}

func (l *Ledger) MonthTotal(t time.Time) (Total, error) { return sum(l.file(t)) }

func newID() string {
	var b [8]byte
	rand.Read(b[:])
	return "c_" + hex.EncodeToString(b[:])
}

// Reserve atomically checks the month's total plus worstUSD against capUSD
// and, if it fits, appends a reserve line while still holding the lock.
func (l *Ledger) Reserve(tag, model string, worstUSD, capUSD float64) (Reservation, error) {
	file := l.file(l.now())
	unlock, err := l.lock(file)
	if err != nil {
		return Reservation{}, err
	}
	defer unlock()
	t, err := sum(file)
	if err != nil {
		return Reservation{}, err
	}
	if t.USD+worstUSD > capUSD {
		return Reservation{}, fmt.Errorf("%w: month total %.4f + worst case %.4f > cap %.2f", llm.ErrCapExceeded, t.USD, worstUSD, capUSD)
	}
	r := Reservation{ID: newID(), File: file}
	err = l.append(file, line{V: 1, ID: r.ID, Kind: "reserve", TS: l.now().UTC().Format(time.RFC3339), Tag: tag, Model: model, USD: worstUSD})
	return r, err
}

// Settle records the actual cost for a reservation (usd 0 and unbilled for a
// call that was not billed).
func (l *Ledger) Settle(r Reservation, in, out int, usd float64, unbilled bool) error {
	unlock, err := l.lock(r.File)
	if err != nil {
		return err
	}
	defer unlock()
	return l.append(r.File, line{V: 1, ID: r.ID, Kind: "settle", TS: l.now().UTC().Format(time.RFC3339), In: in, Out: out, USD: usd, Unbilled: unbilled})
}
```

Concurrency note for the implementer: `syscall.Flock` locks are per open-file description, so goroutines in one process that each open the `.lock` file do contend correctly. The concurrent test above relies on this. Do not replace it with an in-process mutex, because separate processes must also be excluded.

- [ ] **Step 4: Run tests with the race detector**

Run: `go test ./internal/llm/ledger/ -race -count=3 -v`
Expected: PASS all, including `TestConcurrentReservesNeverExceedCap`.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/ledger
git commit -m "llm/ledger: append-only monthly ledger with reserve/settle and flock"
```

**Shaped bead:** Goal: spend ledger with a hard cap. Constraints: single `write` per line; lock never held across a network call (the ledger never sees the network); a bad line is a hard error. Out of scope: price lookup, reconcile. Gate: `go test -race`. Size: M. Acceptance: all tests above incl. the concurrent cap test pass under `-race -count=3`. **Overseer-reviewed (cap enforcement).**

---

### Task 4: `Tiered` and `Approved` layers

**Files:**
- Create: `internal/llm/layers/tiered.go`, `approved.go`
- Test: `internal/llm/layers/tiered_test.go`

**Interfaces:**
- Consumes: `config.Config` (`Tier`, `TagKnown`, `TagApproved`), `llm.Provider`
- Produces: `layers.Tiered{Next llm.Provider, Cfg config.Config}`, `layers.Approved{Next llm.Provider, Cfg config.Config}`; both implement `llm.Provider`.

- [ ] **Step 1: Failing tests**

```go
// internal/llm/layers/tiered_test.go
package layers

import (
	"context"
	"errors"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func testCfg() config.Config {
	return config.Config{
		DefaultTier: "cheap",
		Tags:        []string{"eval", "om-judge"},
		Approved:    []string{"om-judge"},
		Tiers: map[string]config.Tier{
			"cheap":  {Provider: "deepseek", Model: "flash"},
			"strong": {Provider: "claude", Model: "sonnet", RequiresApproval: true},
		},
	}
}

func TestTieredUnknownTagFailsWithoutCalling(t *testing.T) {
	s := &stub.Stub{}
	_, err := Tiered{Next: s, Cfg: testCfg()}.Complete(context.Background(), llm.Request{Tag: "ghost"})
	if !errors.Is(err, llm.ErrUnknownTag) || len(s.Calls()) != 0 {
		t.Fatalf("err = %v, calls = %d", err, len(s.Calls()))
	}
}

func TestTieredStampsDefaultAndNamedTier(t *testing.T) {
	s := &stub.Stub{}
	tl := Tiered{Next: s, Cfg: testCfg()}
	tl.Complete(context.Background(), llm.Request{Tag: "eval"})
	tl.Complete(context.Background(), llm.Request{Tag: "eval", Tier: "strong", Model: "caller-set", NeedsApproval: false})
	c := s.Calls()
	if c[0].Model != "flash" || c[0].Provider != "deepseek" || c[0].NeedsApproval {
		t.Fatalf("default: %+v", c[0])
	}
	if c[1].Model != "sonnet" || !c[1].NeedsApproval {
		t.Fatalf("caller-set fields must be overwritten: %+v", c[1])
	}
}

func TestTieredUnknownTierFails(t *testing.T) {
	if _, err := (Tiered{Next: &stub.Stub{}, Cfg: testCfg()}).Complete(context.Background(), llm.Request{Tag: "eval", Tier: "zzz"}); err == nil {
		t.Fatal("want error")
	}
}

func TestApproved(t *testing.T) {
	s := &stub.Stub{}
	a := Approved{Next: s, Cfg: testCfg()}
	if _, err := a.Complete(context.Background(), llm.Request{Tag: "eval", NeedsApproval: true}); !errors.Is(err, llm.ErrNotApproved) {
		t.Fatalf("err = %v", err)
	}
	if _, err := a.Complete(context.Background(), llm.Request{Tag: "om-judge", NeedsApproval: true}); err != nil {
		t.Fatalf("approved tag must pass: %v", err)
	}
	if _, err := a.Complete(context.Background(), llm.Request{Tag: "eval", NeedsApproval: false}); err != nil {
		t.Fatalf("no approval needed must pass: %v", err)
	}
	if len(s.Calls()) != 2 {
		t.Fatalf("refused call must not reach next; calls = %d", len(s.Calls()))
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/layers/ 2>&1 | head`
Expected: FAIL (undefined: Tiered).

- [ ] **Step 3: Implement**

```go
// internal/llm/layers/tiered.go
package layers

import (
	"context"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

// Tiered rejects unregistered tags and stamps the provider, model and
// approval requirement of the requested tier (default when empty). Anything
// a caller put in those fields is overwritten.
type Tiered struct {
	Next llm.Provider
	Cfg  config.Config
}

func (t Tiered) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if !t.Cfg.TagKnown(req.Tag) {
		return llm.Response{}, fmt.Errorf("%w: %q", llm.ErrUnknownTag, req.Tag)
	}
	tier, err := t.Cfg.Tier(req.Tier)
	if err != nil {
		return llm.Response{}, err
	}
	req.Provider, req.Model, req.NeedsApproval = tier.Provider, tier.Model, tier.RequiresApproval
	return t.Next.Complete(ctx, req)
}
```

```go
// internal/llm/layers/approved.go
package layers

import (
	"context"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

// Approved blocks tiers that require approval unless the request's tag (the
// role) is on the config's approved list.
type Approved struct {
	Next llm.Provider
	Cfg  config.Config
}

func (a Approved) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if req.NeedsApproval && !a.Cfg.TagApproved(req.Tag) {
		return llm.Response{}, fmt.Errorf("%w: tag %q on model %q", llm.ErrNotApproved, req.Tag, req.Model)
	}
	return a.Next.Complete(ctx, req)
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/layers/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/layers
git commit -m "llm/layers: Tiered and Approved"
```

**Shaped bead:** Goal: tier resolution and approval gate. Constraints: no I/O, no state; caller-set `Provider`/`Model`/`NeedsApproval` are overwritten. Out of scope: cap, retry. Gate: offline tests. Size: S. Acceptance: tests above pass. **Overseer-reviewed (approval list).**

---

### Task 5: `Capped` layer

**Files:**
- Create: `internal/llm/layers/capped.go`
- Test: `internal/llm/layers/capped_test.go`

**Interfaces:**
- Consumes: `ledger.Ledger` (`Reserve`, `Settle`), `llm.Price`
- Produces: `layers.Capped{Next llm.Provider, L *ledger.Ledger, CapUSD float64, Prices map[string]llm.Price}`; `layers.EstimateInputTokens(req llm.Request) int`

- [ ] **Step 1: Failing tests**

```go
// internal/llm/layers/capped_test.go
package layers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

var prices = map[string]llm.Price{"flash": {InPerM: 1, OutPerM: 2}}

func req() llm.Request {
	return llm.Request{Tag: "eval", Model: "flash", Messages: []llm.Message{{Role: "user", Text: "hello"}}, MaxTokens: 1000}
}

func TestEstimateInputTokensOverestimates(t *testing.T) {
	r := llm.Request{System: "abcdef", Messages: []llm.Message{{Role: "user", Text: "abc"}}}
	if got := EstimateInputTokens(r); got != 265 { // 6 + 3 bytes + 256
		t.Fatalf("got %d", got)
	}
	if got := EstimateInputTokens(llm.Request{Messages: []llm.Message{{Text: "ab"}}}); got != 258 { // 2 bytes + 256
		t.Fatalf("got %d", got)
	}
}

func TestCappedSettlesActualCostAndSetsResponseCost(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(r llm.Request) (llm.Response, error) {
		return llm.Response{Text: "ok", InTokens: 1_000_000, OutTokens: 500_000, Model: r.Model}, nil
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
	resp, err := c.Complete(context.Background(), req())
	if err != nil {
		t.Fatal(err)
	}
	if resp.CostUSD != 2.0 { // 1M*1 + 0.5M*2 per million
		t.Fatalf("cost = %v", resp.CostUSD)
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.USD != 2.0 || tot.Open != 0 {
		t.Fatalf("ledger = %+v", tot)
	}
}

func TestCappedRefusesWithoutCallingNext(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{}
	c := Capped{Next: s, L: l, CapUSD: 0.0001, Prices: prices} // worst case ~ $0.002
	if _, err := c.Complete(context.Background(), req()); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v", err)
	}
	if len(s.Calls()) != 0 {
		t.Fatal("cap refusal must not call the provider")
	}
}

func TestCappedUnknownModelFails(t *testing.T) {
	c := Capped{Next: &stub.Stub{}, L: ledger.Open(t.TempDir(), time.Second), CapUSD: 50, Prices: prices}
	r := req()
	r.Model = "mystery"
	if _, err := c.Complete(context.Background(), r); !errors.Is(err, llm.ErrUnknownModel) {
		t.Fatalf("err = %v", err)
	}
}

func TestCappedFailedCallSettlesUnbilledAndReleasesReserve(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{}, &llm.TransportError{Status: 503, Err: errors.New("down")}
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
	if _, err := c.Complete(context.Background(), req()); err == nil {
		t.Fatal("want error")
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.USD != 0 || tot.Open != 0 || tot.Settled != 1 {
		t.Fatalf("ledger = %+v", tot)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/layers/ -run Capped 2>&1 | head`
Expected: FAIL (undefined: Capped, EstimateInputTokens).

- [ ] **Step 3: Implement**

```go
// internal/llm/layers/capped.go
package layers

import (
	"context"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
)

// Capped enforces the monthly cap. Before the call it reserves the worst-case
// cost (estimated input tokens plus MaxTokens of output); after the call it
// settles the actual cost. A call that returns an error settles as unbilled.
type Capped struct {
	Next   llm.Provider
	L      *ledger.Ledger
	CapUSD float64
	Prices map[string]llm.Price
}

// EstimateInputTokens is a hard upper bound on the input tokens a call will be
// billed for: every token is at least one byte, so the request's total UTF-8
// bytes bound its token count. The 256 covers the role markers and template
// overhead the provider adds, which a short or non-English prompt would
// otherwise push past a bytes/3 estimate. Input cost at this bound is
// negligible against the cap (10 KB of prompt is about $0.003), and output at
// MaxTokens still dominates, so erring this far high costs nothing.
func EstimateInputTokens(req llm.Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		n += len(m.Text)
	}
	return n + 256
}

func (c Capped) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	price, ok := c.Prices[req.Model]
	if !ok {
		return llm.Response{}, fmt.Errorf("%w: %q", llm.ErrUnknownModel, req.Model)
	}
	worst := price.Cost(EstimateInputTokens(req), req.MaxTokens)
	r, err := c.L.Reserve(req.Tag, req.Model, worst, c.CapUSD)
	if err != nil {
		return llm.Response{}, err
	}
	resp, callErr := c.Next.Complete(ctx, req)
	if callErr != nil {
		if serr := c.L.Settle(r, 0, 0, 0, true); serr != nil {
			return llm.Response{}, fmt.Errorf("%w (and settle failed: %v)", callErr, serr)
		}
		return llm.Response{}, callErr
	}
	resp.CostUSD = price.Cost(resp.InTokens, resp.OutTokens)
	if resp.Model == "" {
		resp.Model = req.Model
	}
	if err := c.L.Settle(r, resp.InTokens, resp.OutTokens, resp.CostUSD, false); err != nil {
		return llm.Response{}, fmt.Errorf("llm: call succeeded but settle failed (reserve stays at worst case): %w", err)
	}
	return resp, nil
}
```

Design note for the implementer: if `Settle` fails after a successful call, the reserve stays on the ledger at worst case, which is the safe side, and we return an error so the caller does not use an unrecorded result silently. Do not change this to swallow the error.

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/layers/ -race -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/layers
git commit -m "llm/layers: Capped with worst-case reserve and settle"
```

**Shaped bead:** Goal: cap enforcement in the call path. Constraints: priced by model from config; unknown model fails; a refused call never reaches the provider; settle failure is an error. Out of scope: retry; the ledger internals. Gate: offline, `-race`. Size: M. Acceptance: tests above pass. **Overseer-reviewed (cap enforcement).**

---

### Task 6: `Retrying` layer

**Files:**
- Create: `internal/llm/layers/retrying.go`
- Test: `internal/llm/layers/retrying_test.go`

**Interfaces:**
- Consumes: `llm.TransportError`
- Produces: `layers.Retrying{Next llm.Provider, MaxRetries int, Base, MaxDelay, CallTimeout time.Duration, Sleep func(context.Context, time.Duration) error, Jitter func(time.Duration) time.Duration}`; zero `Sleep`/`Jitter` default to real sleep and full jitter.

- [ ] **Step 1: Failing tests**

```go
// internal/llm/layers/retrying_test.go
package layers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func noSleep(context.Context, time.Duration) error { return nil }
func fullDelay(d time.Duration) time.Duration      { return d }

func flaky(failures int, err error) *stub.Stub {
	n := 0
	return &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		n++
		if n <= failures {
			return llm.Response{}, err
		}
		return llm.Response{Text: "ok"}, nil
	}}
}

func TestRetriesTransientThenSucceeds(t *testing.T) {
	s := flaky(2, &llm.TransportError{Status: 429, Err: errors.New("slow down")})
	r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second, Sleep: noSleep, Jitter: fullDelay}
	resp, err := r.Complete(context.Background(), llm.Request{})
	if err != nil || resp.Text != "ok" || len(s.Calls()) != 3 {
		t.Fatalf("resp=%+v err=%v calls=%d", resp, err, len(s.Calls()))
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	s := flaky(99, &llm.TransportError{Status: 503, Err: errors.New("down")})
	r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second, Sleep: noSleep, Jitter: fullDelay}
	if _, err := r.Complete(context.Background(), llm.Request{}); err == nil {
		t.Fatal("want error")
	}
	if got := len(s.Calls()); got != 4 {
		t.Fatalf("attempts = %d, want 4", got)
	}
}

func TestNeverRetriesRefusalsOr4xx(t *testing.T) {
	for _, e := range []error{
		llm.ErrCapExceeded, llm.ErrNotApproved, llm.ErrUnknownTag, llm.ErrUnknownModel, llm.ErrLedgerBusy,
		&llm.TransportError{Status: 400, Err: errors.New("bad")},
		&llm.TransportError{Status: 401, Err: errors.New("auth")},
	} {
		s := flaky(99, e)
		r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second, Sleep: noSleep, Jitter: fullDelay}
		r.Complete(context.Background(), llm.Request{})
		if got := len(s.Calls()); got != 1 {
			t.Errorf("%v: attempts = %d, want 1", e, got)
		}
	}
}

func TestBackoffDoublesAndCaps(t *testing.T) {
	var slept []time.Duration
	s := flaky(99, &llm.TransportError{Status: 500, Err: errors.New("x")})
	r := Retrying{Next: s, MaxRetries: 4, Base: 500 * time.Millisecond, MaxDelay: 1500 * time.Millisecond, CallTimeout: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }, Jitter: fullDelay}
	r.Complete(context.Background(), llm.Request{})
	want := []time.Duration{500 * time.Millisecond, time.Second, 1500 * time.Millisecond, 1500 * time.Millisecond}
	for i, w := range want {
		if slept[i] != w {
			t.Fatalf("sleeps = %v, want %v", slept, want)
		}
	}
}

func TestPerCallTimeoutIsRetried(t *testing.T) {
	n := 0
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		n++
		if n == 1 {
			time.Sleep(50 * time.Millisecond) // exceeds CallTimeout
			return llm.Response{}, context.DeadlineExceeded
		}
		return llm.Response{Text: "ok"}, nil
	}}
	r := Retrying{Next: ctxAware{s}, MaxRetries: 2, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: 10 * time.Millisecond, Sleep: noSleep, Jitter: fullDelay}
	resp, err := r.Complete(context.Background(), llm.Request{})
	if err != nil || resp.Text != "ok" {
		t.Fatalf("resp=%+v err=%v", resp, err)
	}
}

// ctxAware surfaces an attempt-context deadline as a status-0 transport error,
// as the real base provider does.
type ctxAware struct{ llm.Provider }

func (c ctxAware) Complete(ctx context.Context, r llm.Request) (llm.Response, error) {
	resp, err := c.Provider.Complete(ctx, r)
	if ctx.Err() != nil {
		return llm.Response{}, &llm.TransportError{Status: 0, Err: ctx.Err()}
	}
	return resp, err
}

func TestParentCancellationStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := flaky(99, &llm.TransportError{Status: 503, Err: errors.New("x")})
	r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second}
	if _, err := r.Complete(ctx, llm.Request{}); err == nil {
		t.Fatal("want error")
	}
	if len(s.Calls()) > 1 {
		t.Fatalf("cancelled parent must not keep retrying; calls = %d", len(s.Calls()))
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/layers/ -run 'Retr|Backoff|Gives|Never|PerCall|Parent' 2>&1 | head`
Expected: FAIL (undefined: Retrying).

- [ ] **Step 3: Implement**

```go
// internal/llm/layers/retrying.go
package layers

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// Retrying retries only transient transport failures (see
// llm.TransportError.Retryable). Each attempt runs under its own CallTimeout;
// the parent context always wins. Refusals (cap, approval, tag, model,
// ledger) and 4xx are returned at once. Because Retrying is the outermost
// layer, every retry passes through the cap check again.
type Retrying struct {
	Next        llm.Provider
	MaxRetries  int
	Base        time.Duration
	MaxDelay    time.Duration
	CallTimeout time.Duration
	Sleep       func(context.Context, time.Duration) error // default: real sleep
	Jitter      func(time.Duration) time.Duration          // default: full jitter
}

func (r Retrying) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	sleep, jitter := r.Sleep, r.Jitter
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	if jitter == nil {
		jitter = func(d time.Duration) time.Duration { return time.Duration(rand.Int64N(int64(d) + 1)) }
	}
	delay := r.Base
	var last error
	for attempt := 0; attempt <= r.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		actx, cancel := context.WithTimeout(ctx, r.CallTimeout)
		resp, err := r.Next.Complete(actx, req)
		cancel()
		if err == nil {
			return resp, nil
		}
		last = err
		var te *llm.TransportError
		if !errors.As(err, &te) || !te.Retryable() || ctx.Err() != nil {
			return llm.Response{}, err
		}
		if attempt == r.MaxRetries {
			break
		}
		if err := sleep(ctx, jitter(delay)); err != nil {
			return llm.Response{}, err
		}
		delay *= 2
		if delay > r.MaxDelay {
			delay = r.MaxDelay
		}
	}
	return llm.Response{}, last
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/layers/ -race -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/layers
git commit -m "llm/layers: Retrying with backoff, jitter and per-call timeout"
```

**Shaped bead:** Goal: transient-failure retry. Constraints: never retry refusals or 4xx; sleep and jitter injectable for tests. Out of scope: cap logic. Gate: offline, `-race`. Size: S. Acceptance: tests above pass.

---

### Task 7: `stack.New`

**Files:**
- Create: `internal/llm/stack/stack.go`
- Test: `internal/llm/stack/stack_test.go`

**Interfaces:**
- Consumes: `config.Config`, `ledger.Open`, `layers.*`, `llm.Registry`
- Produces: `stack.New(cfg config.Config, bases map[string]llm.Provider) llm.Provider`. Order: `Retrying -> Tiered -> Approved -> Capped -> registry(bases)`. `bases` maps provider config names to Providers.

- [ ] **Step 1: Failing test**

```go
// internal/llm/stack/stack_test.go
package stack

import (
	"context"
	"errors"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func cfg() config.Config {
	return config.Config{
		CapUSD: 50, CallTimeoutSec: 5, MaxRetries: 1, LockWaitMs: 1000, OrphanAfterSec: 180,
		DefaultTier: "cheap", Tags: []string{"eval", "om-judge"}, Approved: []string{"om-judge"},
		Tiers: map[string]config.Tier{
			"cheap":  {Provider: "deepseek", Model: "flash"},
			"strong": {Provider: "claude", Model: "sonnet", RequiresApproval: true},
		},
		Providers: map[string]config.ProviderCfg{"deepseek": {}, "claude": {}},
		Prices:    map[string]llm.Price{"flash": {InPerM: 1, OutPerM: 2}, "sonnet": {InPerM: 3, OutPerM: 15}},
	}
}

func TestEndToEndLayers(t *testing.T) {
	t.Setenv("AGENT_LAB_STATE_DIR", t.TempDir())
	ds, cl := &stub.Stub{}, &stub.Stub{}
	p := New(cfg(), map[string]llm.Provider{"deepseek": ds, "claude": cl})
	ctx := context.Background()
	r := llm.Request{Tag: "eval", Messages: []llm.Message{{Role: "user", Text: "hi"}}, MaxTokens: 100}

	resp, err := p.Complete(ctx, r)
	if err != nil || resp.Model != "flash" || resp.CostUSD <= 0 || len(ds.Calls()) != 1 {
		t.Fatalf("default path: %+v %v", resp, err)
	}
	r.Tier = "strong"
	if _, err := p.Complete(ctx, r); !errors.Is(err, llm.ErrNotApproved) || len(cl.Calls()) != 0 {
		t.Fatalf("unapproved tag must be refused: %v", err)
	}
	r.Tag = "om-judge"
	if _, err := p.Complete(ctx, r); err != nil || len(cl.Calls()) != 1 {
		t.Fatalf("approved tag: %v", err)
	}
	r.Tag = "ghost"
	if _, err := p.Complete(ctx, r); !errors.Is(err, llm.ErrUnknownTag) {
		t.Fatalf("unknown tag: %v", err)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/stack/ 2>&1 | head`
Expected: FAIL (undefined: New).

- [ ] **Step 3: Implement**

```go
// internal/llm/stack/stack.go
package stack

import (
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/layers"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
)

// New builds the fixed layer order, outermost first:
// Retrying -> Tiered -> Approved -> Capped -> base. bases maps provider
// config names to Providers: SDK providers in production, replay in the gate.
// Callers never assemble layers themselves.
func New(cfg config.Config, bases map[string]llm.Provider) llm.Provider {
	reg := llm.NewRegistry()
	for name, p := range bases {
		reg.Register(name, p)
	}
	var p llm.Provider = reg
	p = layers.Capped{
		Next:   p,
		L:      ledger.Open(cfg.StateDir(), time.Duration(cfg.LockWaitMs)*time.Millisecond),
		CapUSD: cfg.CapUSD,
		Prices: cfg.Prices,
	}
	p = layers.Approved{Next: p, Cfg: cfg}
	p = layers.Tiered{Next: p, Cfg: cfg}
	return layers.Retrying{
		Next:        p,
		MaxRetries:  cfg.MaxRetries,
		Base:        500 * time.Millisecond,
		MaxDelay:    8 * time.Second,
		CallTimeout: time.Duration(cfg.CallTimeoutSec) * time.Second,
	}
}
```

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/... -race`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/stack
git commit -m "llm/stack: fixed-order layer constructor"
```

**Shaped bead:** Goal: single constructor. Constraints: order fixed in one place; callers cannot reorder. Out of scope: SDK, replay. Gate: offline. Size: S. Acceptance: test above passes. Depends on Tasks 3-6.

---

### Task 8: Structured output

**Files:**
- Create: `internal/llm/structured/extract.go`, `structured.go`
- Test: `internal/llm/structured/extract_test.go`, `structured_test.go`

**Interfaces:**
- Consumes: `llm.Provider`
- Produces:
  - `structured.Complete[T any](ctx, p llm.Provider, req llm.Request, parse func(text string) (T, error), opts Options) (T, llm.Response, error)`
  - `structured.Options{Schema string; MaxRepairs int; SaveDir string}`; `MaxRepairs` 0 means the default of 2 (use -1 for no repairs).
  - `structured.ExtractJSONObject(text string) (string, error)`

- [ ] **Step 1: Failing tests**

```go
// internal/llm/structured/extract_test.go
package structured

import "testing"

func TestExtractJSONObject(t *testing.T) {
	ok := map[string]string{
		`{"a":1}`:                          `{"a":1}`,
		"```json\n{\"a\":1}\n```":           `{"a":1}`,
		"Here you go:\n{\"a\":{\"b\":2}}":  `{"a":{"b":2}}`,
		`{"s":"brace } in string"}`:        `{"s":"brace } in string"}`,
		`{"s":"quote \" and }"}`:           `{"s":"quote \" and }"}`,
	}
	for in, want := range ok {
		got, err := ExtractJSONObject(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{``, `no json`, `{"a":1`, `{"a":1} {"b":2}`, `{"a":1} trailing`} {
		if _, err := ExtractJSONObject(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}
```

```go
// internal/llm/structured/structured_test.go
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
	msgs := calls[1].Messages
	// The caller passed no messages, so the repair call carries exactly the two
	// turns the loop appends after them: the bad output as assistant, then the
	// validation error as user.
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
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) { return llm.Response{}, fmt.Errorf("x: %w", llm.ErrCapExceeded) }}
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
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/structured/ 2>&1 | head`
Expected: FAIL (undefined: ExtractJSONObject, Complete).

- [ ] **Step 3: Implement**

```go
// internal/llm/structured/extract.go
package structured

import (
	"errors"
	"strings"
)

// ExtractJSONObject strips code fences, then returns the single top-level
// JSON object in text. Text before the first '{' is ignored; anything other
// than whitespace after the object's closing brace is an error. This mirrors
// om's unfence plus extractSingleJSONObject (copied, not shared, because
// agent-lab cannot import om's internal packages).
func ExtractJSONObject(text string) (string, error) {
	s := strings.TrimSpace(text)
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if j := strings.LastIndex(rest, "```"); j >= 0 {
			rest = rest[:j]
		}
		s = strings.TrimSpace(rest)
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", errors.New("no JSON object found")
	}
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				if strings.TrimSpace(s[i+1:]) != "" {
					return "", errors.New("extra content after JSON object")
				}
				return s[start : i+1], nil
			}
		}
	}
	return "", errors.New("unterminated JSON object")
}
```

```go
// internal/llm/structured/structured.go
package structured

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

type Options struct {
	Schema     string // optional JSON Schema text, appended to the system prompt as guidance only
	MaxRepairs int    // 0 = default 2; -1 = none
	SaveDir    string // where unparseable output is saved; "" = os.TempDir()
}

// Complete calls p, then runs parse on the text. On a parse failure it feeds
// the model's output and the exact validation error back and tries again, up
// to MaxRepairs times. Errors from the provider (cap, approval, tag,
// transport) end the loop at once. Failing closed: it never returns a value
// with a nil error unless parse succeeded.
func Complete[T any](ctx context.Context, p llm.Provider, req llm.Request,
	parse func(text string) (T, error), opts Options) (T, llm.Response, error) {

	var zero T
	repairs := opts.MaxRepairs
	switch {
	case repairs == 0:
		repairs = 2
	case repairs < 0:
		repairs = 0
	}
	if opts.Schema != "" {
		req.System += "\n\nRespond with a single JSON object matching this JSON Schema:\n" + opts.Schema
	}
	base := append([]llm.Message(nil), req.Messages...)
	var total llm.Response
	var lastText string
	var lastErr error
	for attempt := 0; attempt <= repairs; attempt++ {
		resp, err := p.Complete(ctx, req)
		if err != nil {
			return zero, total, err
		}
		total.InTokens += resp.InTokens
		total.OutTokens += resp.OutTokens
		total.CostUSD += resp.CostUSD
		total.Model, total.Text = resp.Model, resp.Text
		total.Attempts++
		v, perr := parse(resp.Text)
		if perr == nil {
			return v, total, nil
		}
		lastText, lastErr = resp.Text, perr
		req.Messages = append(append([]llm.Message(nil), base...),
			llm.Message{Role: "assistant", Text: resp.Text},
			llm.Message{Role: "user", Text: fmt.Sprintf("Your reply failed validation: %v\nReturn only the corrected JSON object.", perr)},
		)
	}
	path := save(opts.SaveDir, req.Tag, lastText, lastErr)
	return zero, total, fmt.Errorf("%w: %v (output saved to %s)", llm.ErrUnparseable, lastErr, path)
}

func save(dir, tag, text string, perr error) string {
	if dir == "" {
		dir = os.TempDir()
	}
	path := filepath.Join(dir, fmt.Sprintf("unparseable-%s-%s.txt", time.Now().UTC().Format("20060102T150405.000000000"), tag))
	body := fmt.Sprintf("parse error: %v\n\n%s\n", perr, text)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return fmt.Sprintf("(could not save: %v)", errors.Unwrap(err))
	}
	return path
}
```

Note: the first attempt's `req.Messages` is the caller's; the repair test asserts `len(calls[0].Messages) == 0` for a request with no messages, and that repair calls append exactly two turns after the caller's messages.

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/structured/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/structured
git commit -m "llm/structured: validate-and-repair completion helper"
```

**Shaped bead:** Goal: structured output with repair. Constraints: all attempts go through the same `Provider` (so each is cap-checked and ledgered); never logs prompt or response text; extraction copied from om with its own tests. Out of scope: schema enforcement (guidance only). Gate: offline. Size: M. Acceptance: tests above pass. Depends on Task 1 only.

---

### Task 9: Replay and record provider

**Files:**
- Create: `internal/llm/replay/replay.go`
- Test: `internal/llm/replay/replay_test.go`
- Create (by tests): `internal/llm/replay/testdata/` is not used; tests use `t.TempDir()`.

**Interfaces:**
- Consumes: `llm.Provider`
- Produces:
  - `replay.Key(req llm.Request) string` (hex SHA-256 of the canonical resolved request)
  - `replay.NewReplayer(dir string) *Replayer` (implements `llm.Provider`; unknown key returns an error wrapping `llm.ErrNoFixture`)
  - `replay.NewRecorder(dir string, inner llm.Provider) (*Recorder, error)` (errors if `inner` is nil; calls inner, writes the fixture, returns the response)
- This package must **not** import `anthropic-sdk-go`, directly or through another package.

- [ ] **Step 1: Failing tests**

```go
// internal/llm/replay/replay_test.go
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
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/llm/replay/ 2>&1 | head`
Expected: FAIL (undefined: Key).

- [ ] **Step 3: Implement**

```go
// internal/llm/replay/replay.go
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
	Tag       string        `json:"tag"`
	Model     string        `json:"model"`
	System    string        `json:"system"`
	Messages  []llm.Message `json:"messages"`
	MaxTokens int           `json:"max_tokens"`
}

func canonical(req llm.Request) keyed {
	msgs := req.Messages
	if msgs == nil {
		msgs = []llm.Message{}
	}
	return keyed{req.Tag, req.Model, req.System, msgs, req.MaxTokens}
}

// Key is the hex SHA-256 of the canonical request JSON.
func Key(req llm.Request) string {
	b, _ := json.Marshal(canonical(req))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type fixture struct {
	Request   keyed  `json:"request"`
	Text      string `json:"text"`
	InTokens  int    `json:"in_tokens"`
	OutTokens int    `json:"out_tokens"`
	Model     string `json:"model"`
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
	return llm.Response{Text: f.Text, InTokens: f.InTokens, OutTokens: f.OutTokens, Model: f.Model}, nil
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
	b, err := json.MarshalIndent(fixture{canonical(req), resp.Text, resp.InTokens, resp.OutTokens, resp.Model}, "", "  ")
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
```

Fixtures are checked in at `testdata/llm/` in the packages that use them; the directory is passed to `NewReplayer` by the caller.

- [ ] **Step 4: Run tests and the import guard**

Run: `go test ./internal/llm/replay/ -v && ! go list -deps ./internal/llm/replay | grep anthropic-sdk-go`
Expected: PASS, and the `go list` pipeline prints nothing.

- [ ] **Step 5: Commit**

```bash
git add internal/llm/replay
git commit -m "llm/replay: fixture replayer and host-only recorder"
```

**Shaped bead:** Goal: offline replay of recorded model calls. Constraints: no SDK import (guard in the gate script); unknown request fails loudly with hash and request; cost is recomputed by `Capped`, not stored. Out of scope: SDK provider. Gate: offline tests plus the `go list` import guard. Size: S. Acceptance: tests above pass. Depends on Task 1.

---

### Task 10a: Anthropic-SDK base provider

**Files:**
- Create: `internal/llm/anthropic/anthropic.go`
- Test: `internal/llm/anthropic/anthropic_test.go` (uses `httptest` to fake the endpoint; no real network)

**Interfaces:**
- Consumes: `config.ProviderCfg`, `config.ReadKey`, `llm.TransportError`
- Produces: `anthropic.New(p config.ProviderCfg) (llm.Provider, error)` (errors wrapping `llm.ErrNoKey` if the key is unreadable); `anthropic.NewWithKey(baseURL, key string) llm.Provider` for tests.

- [ ] **Step 1: Add the dependency and confirm the SDK surface**

```bash
go get github.com/anthropics/anthropic-sdk-go@latest
go doc github.com/anthropics/anthropic-sdk-go MessageNewParams
go doc github.com/anthropics/anthropic-sdk-go Error
go doc github.com/anthropics/anthropic-sdk-go/option WithBaseURL
```

The implementation below is the intended shape. Confirm field and constructor names against the pinned version's `go doc` output and fix any drift before step 3; the tests define the behavior, not the names.

- [ ] **Step 2: Write the failing tests**

```go
// internal/llm/anthropic/anthropic_test.go
package anthropic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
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
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}
}

func TestNewFailsClosedWithoutKey(t *testing.T) {
	if _, err := New(providerCfgNoKey()); !errors.Is(err, llm.ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
}
```

with a small test helper `providerCfgNoKey()` returning `config.ProviderCfg{KeyFile: "/nonexistent", KeyVar: "X"}` (import `config`).

Also: set `option.WithMaxRetries(0)` in the client so the SDK's own retries never hide attempts from the `Retrying` layer and the ledger; the first test additionally asserts exactly one request reached the server for a 500 (add a counter to the status test).

- [ ] **Step 3: Implement**

```go
// internal/llm/anthropic/anthropic.go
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

// New builds a provider from config, reading the key via config.ReadKey. The
// same code serves DeepSeek (Anthropic-compatible endpoint via base URL) and
// Claude (different config).
func New(p config.ProviderCfg) (llm.Provider, error) {
	key, err := config.ReadKey(p)
	if err != nil {
		return nil, err
	}
	return NewWithKey(p.BaseURL, key), nil
}

func NewWithKey(baseURL, key string) llm.Provider {
	opts := []option.RequestOption{option.WithAPIKey(key), option.WithMaxRetries(0)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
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
		Model:     req.Model,
	}, nil
}
```

Only this package and `config` may be named by the overseer's key/SDK path rule. Do not add any other import of the SDK anywhere.

- [ ] **Step 4: Run tests**

Run: `go test ./internal/llm/anthropic/ -v`
Expected: PASS (no real network: httptest only).

- [ ] **Step 5: Commit**

```bash
git add go.mod go.sum internal/llm/anthropic
git commit -m "llm/anthropic: SDK base provider for DeepSeek and Claude endpoints"
```

**Shaped bead:** Goal: real base provider. Constraints: SDK retries off (`WithMaxRetries(0)`); only package importing the SDK; no real network in tests. Out of scope: Claude key location (the `claude` provider is not registered in v1; its `key_file` stays empty so a Claude call fails closed with `ErrNoKey` until a role is approved and a key source is decided). Gate: offline. Size: M. Acceptance: tests above pass; `rg 'anthropic-sdk-go' --glob '*.go'` lists only this package. **Overseer-reviewed (key-reading and SDK path).**

---

### Task 10b: Live smoke test (host only, after landing)

**Files:**
- Create: `internal/llm/live/live_test.go` (build tag `live`)

**Interfaces:**
- Consumes: `config.Load`, `anthropic.New`, `stack.New`
- Produces: a test run by hand or by `post_land_command` on the host: `go test -tags live ./internal/llm/live/ -run Smoke -v`. It exits 0 on skip and files nothing itself; the failure is reported by the caller.

- [ ] **Step 1: Write the test**

```go
//go:build live

package live

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/anthropic"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/stack"
)

func TestSmokeDeepSeekCompat(t *testing.T) {
	cfgPath := os.Getenv("AGENT_LAB_CONFIG")
	if cfgPath == "" {
		cfgPath = "../../../config/llm.json"
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	base, err := anthropic.New(cfg.Providers["deepseek"])
	if err != nil {
		t.Skipf("no key on this machine: %v", err) // never fails the gate; this runs on the host only
	}
	p := stack.New(cfg, map[string]llm.Provider{"deepseek": base})

	// Parameters we depend on: system prompt, max tokens, usage. Each is asserted, not assumed.
	resp, err := p.Complete(context.Background(), llm.Request{
		Tag: "eval", System: "Reply with exactly the word PONG and nothing else.",
		Messages: []llm.Message{{Role: "user", Text: "ping"}}, MaxTokens: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToUpper(resp.Text), "PONG") {
		t.Errorf("system prompt not honored: %q", resp.Text)
	}
	if resp.InTokens <= 0 || resp.OutTokens <= 0 {
		t.Errorf("usage missing: %+v", resp)
	}
	if resp.OutTokens > 16 {
		t.Errorf("max_tokens not honored: out=%d", resp.OutTokens)
	}
	if resp.CostUSD <= 0 {
		t.Errorf("cost not computed: %+v", resp)
	}
}
```

- [ ] **Step 2: Run on the host**

Run: `AGENT_LAB_STATE_DIR=$(mktemp -d) go test -tags live ./internal/llm/live/ -run Smoke -v`
Expected: PASS (or SKIP on a machine without the key). Use a throwaway state dir so the smoke call does not touch the real ledger. If any assertion fails, record which Anthropic parameter DeepSeek's compat layer ignores in `docs/deepseek-compat.md` and keep it out of `Request`.

- [ ] **Step 3: Confirm the flash model id**

The config uses `deepseek-v4-flash` and `deepseek-v4-pro`. If the endpoint rejects the id, fix `config/llm.json` (model id and the matching `prices` key) to the id the endpoint accepts. This is the first real-world check of the config and it blocks Task 11's live wiring.

- [ ] **Step 4: Commit**

```bash
git add internal/llm/live
git commit -m "llm/live: host-only smoke test for the DeepSeek compat endpoint"
```

**Shaped bead:** Goal: early-risk check on DeepSeek's compat layer. Constraints: build tag `live`; never in the gate; skips when no key. Out of scope: automation of bead filing (the town's post-land hook files regression beads). Gate: not in the gate (offline `go test ./...` must still pass without the tag). Size: S. Acceptance: passes on the host or documents the ignored parameters. Depends on 7 and 10a.

---

### Task 10c: `agent-lab ledger reconcile`

**Files:**
- Create: `cmd/agent-lab/main.go`, `cmd/agent-lab/reconcile.go`
- Test: `cmd/agent-lab/reconcile_test.go`

**Interfaces:**
- Consumes: `ledger.MonthTotal`, `config.Load`
- Produces: `agent-lab ledger reconcile [--config PATH] [--observed-usd N]` and a pure function `reconcile(ledgerUSD, observedUSD, tolerance float64) (report string, ok bool)`.

When `--observed-usd` is omitted the command runs `python3 ~/.claude/tools/deepseek-spend.py --json --days 31` and sums `per_day[d].spent` for days in the ledger's month. Observed spend is account-wide (all polecats and tools), so the ledger total is a subset of it. The check fails (exit 1) only when the ledger total exceeds observed by more than the tolerance (default 10%), meaning an overcounted or wrongly priced entry. It prints the ledger total, observed total, untagged remainder and the count of open reserves older than `orphan_after_sec`. It never edits the ledger.

- [ ] **Step 1: Failing test**

```go
// cmd/agent-lab/reconcile_test.go
package main

import (
	"strings"
	"testing"
)

func TestReconcile(t *testing.T) {
	cases := []struct {
		ledger, observed float64
		ok               bool
		contains         string
	}{
		{10, 40, true, "untagged"},  // normal: wrapper is a subset of account spend
		{10, 10, true, ""},          // exact
		{10.9, 10, true, ""},        // within 10% tolerance
		{12, 10, false, "ledger exceeds"}, // overcount
		{0, 0, true, ""},
	}
	for _, c := range cases {
		rep, ok := reconcile(c.ledger, c.observed, 0.10)
		if ok != c.ok || (c.contains != "" && !strings.Contains(rep, c.contains)) {
			t.Errorf("%+v: ok=%v rep=%q", c, ok, rep)
		}
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./cmd/agent-lab/ 2>&1 | head`
Expected: FAIL (undefined: reconcile).

- [ ] **Step 3: Implement**

```go
// cmd/agent-lab/reconcile.go
package main

import "fmt"

// reconcile compares the wrapper ledger's month total with observed
// account-wide DeepSeek spend. The ledger is a subset of observed spend, so
// only an overcount (ledger > observed*(1+tol)) fails.
func reconcile(ledgerUSD, observedUSD, tol float64) (string, bool) {
	rep := fmt.Sprintf("ledger $%.4f   observed (account-wide) $%.4f   untagged $%.4f",
		ledgerUSD, observedUSD, observedUSD-ledgerUSD)
	if ledgerUSD > observedUSD*(1+tol) {
		return rep + "\nFAIL: ledger exceeds observed spend beyond tolerance (check the price table)", false
	}
	return rep, true
}
```

`main.go` parses `ledger reconcile`, loads config, calls `ledger.Open(cfg.StateDir(), ...).MonthTotal(time.Now())`, obtains observed spend (flag or script), prints `reconcile(...)`, and exits 1 on `!ok`, 2 on any error. Keep `main.go` under 80 lines.

- [ ] **Step 4: Run tests**

Run: `go test ./cmd/agent-lab/ -v && go build ./...`
Expected: PASS, build succeeds.

- [ ] **Step 5: Commit**

```bash
git add cmd/agent-lab
git commit -m "agent-lab: ledger reconcile against DeepSeek account spend"
```

**Shaped bead:** Goal: monthly price sanity check. Constraints: host only; never edits the ledger; ledger is a subset of account spend. Out of scope: bypass detection (stays in `tools/deepseek-attrib.py`). Gate: offline (the script call is outside the tested pure function). Size: S. Acceptance: test above passes. Depends on Task 3 and 2.

---

### Task 11: Rig rules (`.om.json`, `CLAUDE.md`) and gate wiring

**Files:**
- Create: `.om.json`, `CLAUDE.md` (agent-lab root)
- Modify: whatever `/onboard-repo` generates for the gate (claude-cl7.13 owns that); this task only supplies the rubric and the rules text.

**Content of `.om.json`** (modelled on hm's; the same threshold, depth and timeout):

```json
{
  "threshold": 0.6,
  "depth": "standard",
  "timeout": 300,
  "rubric": [
    {
      "name": "correctness",
      "weight": 3,
      "guidance": "Logic errors, unhandled edge cases and broken invariants outrank all else. The monthly cap must never be exceeded: a path that calls a model without a reserve, settles without a matching reserve, or swallows a ledger error is a correctness bug."
    },
    {
      "name": "fail-closed",
      "weight": 3,
      "guidance": "Unknown tag, unknown model, unreadable key, corrupt ledger line, missing fixture and unparseable model output must each return an error. Never a zero value with nil error, a default, a best-effort parse, or a silent fallback to another model."
    },
    {
      "name": "secrets-and-approvals",
      "weight": 3,
      "guidance": "Only internal/llm/config reads the API key and only internal/llm/anthropic imports the SDK. The key must never appear in logs, errors, fixtures or test output. The approved-tag list and the Claude tier are changed only deliberately; flag any change to config approvals or to the Approved layer as major."
    },
    {
      "name": "no-network-in-tests",
      "weight": 2,
      "guidance": "Unit tests make no network calls; tests that need a model use the stub or recorded fixtures. Every LLM call in the repo goes through the wrapper (stack.New), never the SDK directly. Live tests carry the `live` build tag and are never part of the gate."
    },
    {
      "name": "contract-stability",
      "weight": 2,
      "guidance": "The Provider interface, Request/Response shapes, the config schema, the ledger line format (v1) and the fixture format are contracts for later specs (router, eval harness, tracing). Flag any change that could break a consumer or invalidate recorded fixtures."
    }
  ]
}
```

**Content of `CLAUDE.md`** (rig rules): the two rubric rules (no network in unit tests; every LLM call through the wrapper), the layer order, the risky-path list (`internal/llm/ledger`, `internal/llm/layers/capped.go`, `internal/llm/layers/approved.go`, `internal/llm/config`, `internal/llm/anthropic`, `config/llm.json` approvals and prices), and the vocabulary note (provider = model API; backend = om's CLI spawner).

- [ ] **Step 1: Write both files with the content above.**
- [ ] **Step 2: Validate** `python3 -c "import json; json.load(open('.om.json'))"` and `gt spec lint` on the generated beads when the rig exists.
- [ ] **Step 3: Declare risky paths** for overseer review in the rig config per `/onboard-repo` (done by claude-cl7.13, not here).
- [ ] **Step 4: Commit**

```bash
git add .om.json CLAUDE.md
git commit -m "agent-lab: om rubric and rig rules for the provider wrapper"
```

**Shaped bead:** Goal: gate rubric and rules. Constraints: rubric rules mirror hm's tests/fail-open entries; risky paths listed. Out of scope: gate wiring (claude-cl7.13). Gate: JSON validity. Size: S. Acceptance: files exist and parse; `onboard-repo` for agent-lab references them.

---

## Bead decomposition and dispatch order

| # | Bead | Size | Depends on | Overseer |
|---|---|---|---|---|
| 1 | Core types, errors, registry, stub | S | rig onboarded (claude-cl7.13) | |
| 2 | Config and key reader | S | 1 | yes (key path) |
| 3 | Ledger | M | 1 | yes (cap) |
| 4 | Tiered + Approved | S | 2 | yes (approvals) |
| 5 | Capped | M | 2, 3 | yes (cap) |
| 6 | Retrying | S | 1 | |
| 7 | stack.New | S | 4, 5, 6 | |
| 8 | Structured output | M | 1 | |
| 9 | Replay and record | S | 1 | |
| 10a | Anthropic base provider | M | 2 | yes (SDK/key) |
| 10b | Live smoke test | S | 7, 10a | |
| 10c | Ledger reconcile | S | 2, 3 | |
| 11 | Rubric and rig rules | S | 1 | |

Tasks 3, 6, 8, 9 can run in parallel after Task 1. Task 11 should land first after onboarding so the rubric reviews everything after it.

## Self-review against the spec

- Spec section 1 (rules): covered by Tasks 2, 4, 5, 7, 10a; key isolation in Tasks 2 and 10a.
- Section 2 (approach): Task 7 fixes the layer order; deviation 1 documents the `stack` package.
- Section 3 (packages and types): Tasks 1-10a map one to one; deviations 2 and 3 documented.
- Section 4 (layers): Tasks 4, 5, 6 including reserve/settle and the unbilled rule.
- Section 5 (ledger and reconcile): Tasks 3 and 10c; deviations 4 and 5 documented.
- Section 6 (structured): Task 8, including saved output and the copied extraction.
- Section 7 (record/replay and tests): Tasks 9, 10b; rubric rules in Task 11; the concurrent cap test in Task 3.
- Section 9 open items: all settled in "Decisions settled in this plan".
