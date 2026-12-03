# agent-lab provider wrapper: design

Bead: claude-cl7.12 (map epic claude-cl7). Date: 2026-10-10.
Status: built. As of the commit that makes this change, the code implements this design; the code is the authority where the two differ.

## 1. Purpose and scope

Every LLM call made by agent-lab code goes through one small Go library, the
wrapper. It gives callers one method, and enforces the program's money,
approval and testing rules in one place:

- tiers: `cheap` (DeepSeek flash, the default), `standard` (Claude Sonnet, no
  approval; no Claude provider is built yet, so a standard call fails closed),
  and `judge` (DeepSeek V4-Pro, the only tier that requires approval: the tag
  must be on the approved list);
- a $50 per month cap on capability-tagged DeepSeek calls;
- the API key is read only on the host, from the DeepSeek key file in the town's config directory, and
  fails closed; polecats and the gate never get it;
- the offline gate can run the whole stack against recorded fixtures with no
  network.

**Terminology.** "provider" means a model API backend only. "backend" stays
om's CLI-agent argv spawner (`internal/backend`). The wrapper does not replace
om's backend; they are different layers (plain model call versus a CLI agent
with tools and a working directory).

**Out of scope** (separate specs later; the wrapper only leaves the tag,
ledger and hook points they will use): router, debate, memory, OTel tracing,
a shared extraction module with om, a gateway daemon. The eval harness is no
longer out of scope; it exists under `internal/eval`.

## 2. Approach

Chosen: **layered decorators in one library**. The base provider makes the SDK
call; each concern wraps it as a layer; callers see only `Complete`. Layers
are tested alone with the stub, and the offline gate swaps only the base for
replay.

Rejected: a single client struct with inline logic (hard to test and slice
into beads, record/replay becomes conditionals everywhere); a local gateway
daemon (strongest key isolation, but a long-running service and a new failure
mode that the first wave does not need). The decorator stack can later sit
behind a socket without changing the interface; revisit when two or more
processes need real-time cap enforcement.

The shape follows hm's `internal/provider` package: small interfaces,
backends registered by config name, a stub provider.

## 3. Packages and types

Go, under `agent-lab/internal/llm`:

| Package | Does | Depends on |
|---|---|---|
| `llm` | `Provider`, `Request`, `Response`, `Price`, `Registry` | nothing |
| `llm/anthropic` | base provider on anthropic-sdk-go, covers DeepSeek and Claude through config | `llm`, SDK |
| `llm/stub` | canned responses for unit tests | `llm` |
| `llm/replay` | record/replay keyed by request hash | `llm` |
| `llm/layers` | `Tiered`, `Approved`, `Capped`, `Retrying` | `llm`, `ledger` |
| `llm/ledger` | append-only spend file, lock, month sum, price table | stdlib |
| `llm/structured` | `Complete[T]` with validate and repair retries | `llm` |
| `llm/config` | tiers, tags, prices, approvals, key path | `llm` |
| `llm/stack` | `stack.New`: the fixed layer order | all of the above |
| `internal/eval` (`corpus`, `evalcfg`, `execx`, `mutate`, `omrun`, `results`, `runner`, `score`), outside `llm` | om-review eval: selects landings, runs `om` through `execx`, seeds mutants, scores arms; makes no model call and reads no key | stdlib and its own subpackages; no `llm` import |

```go
type Provider interface {
    Complete(ctx context.Context, req Request) (Response, error)
}

type Request struct {
    Tag       string    // registered capability tag; unknown fails the call
    Tier      string    // "cheap" | "standard" | "judge"; empty means the default
    System    string
    Messages  []Message // role + text
    MaxTokens int

    // DisableThinking turns the model's thinking off for this call; the zero value leaves it on.
    DisableThinking bool

    // Stamped by Tiered; overwritten if a caller sets them.
    Provider, Model string
    NeedsApproval   bool
}

type Response struct {
    Text      string
    InTokens  int
    OutTokens int
    CostUSD   float64 // computed from the config price table
    Model     string  // the model the tier resolved to
    Attempts  int     // 1 for Complete; the sum across tries for structured.Complete
}
```

`stack.New(cfg, bases)` (package `llm/stack`, so `llm` stays dependency-free)
builds the stack in a fixed order, outermost first: `Retrying` -> `Tiered` ->
`Approved` -> `Capped` -> base. `bases` maps provider config names to
Providers: the SDK provider in production, `replay` in the gate. Callers never
assemble layers.

Boundaries: only `llm/anthropic` imports the SDK; only `llm/config` reads the
key file. That is the overseer's short list of risky paths, together with the
cap logic in `layers`/`ledger` and the approval list in config.

Both DeepSeek (Anthropic-compatible endpoint, base URL and key override) and
Claude use `anthropic-sdk-go`: the same provider with different config.

## 4. Layers

1. **Retrying** (transport). Retries rate limits (429) and 5xx a few times
   with exponential backoff and jitter; each attempt has a hard per-call
   timeout and the context deadline wins. Never retries `ErrCapExceeded`,
   `ErrNotApproved`, `ErrUnknownTag` or 4xx. Each retry passes back through
   the layers below, so each attempt is cap-checked again. Only billed
   attempts count toward spend.
2. **Tiered.** Rejects a tag not registered in config. Maps the tier (default
   flash) to provider, model and approval requirement and stamps the resolved
   model onto the request. Stateless, no I/O.
3. **Approved.** If the resolved tier needs approval, the tag (the role) must
   be on the config's approved list; otherwise `ErrNotApproved` with no
   upstream call. Tiers without `requires_approval` (`cheap`, `standard`) pass
   through. Changes to the list are overseer-reviewed.
4. **Capped.** Before the call, under the ledger lock: sum the month; estimate
   worst-case cost (input tokens plus `MaxTokens` at the output price); if it
   would exceed the cap return `ErrCapExceeded`; otherwise append a reserve
   line while still holding the lock. After the call append a settle line
   with the actual tokens and cost. An unbilled failure settles at $0. A
   crash leaves a reserve counted at worst case (fails safe).
5. **Base** (`anthropic` or `replay`).

Reserve/settle exists so that several processes cannot each pass a
check-then-append and together overshoot the cap by their in-flight worst
cases. The cap is a hard money limit.

## 5. Ledger, prices, reconciliation

- File: `<state-dir>/ledger/YYYY-MM.jsonl`, one file per UTC month, on the
  host, never in a polecat worktree.
- Lines are newline-delimited JSON, each written with a single `write` on an
  `O_APPEND` file:

  ```json
  {"v":1,"id":"c_8f3a","kind":"reserve","ts":"2026-10-10T14:03:11Z","tag":"om-judge","model":"deepseek-v4-flash","usd":0.0041}
  {"v":1,"id":"c_8f3a","kind":"settle","ts":"2026-10-10T14:03:14Z","in":1820,"out":412,"usd":0.00057}
  ```

  A settle line may add `"unbilled":true` (usd 0).
- A line that does not parse is unknown spend: `Capped` fails closed and
  refuses calls until someone repairs the file.
- A third line kind, `reclaim`, carries the id and `released_usd`, the worst-case
  usd of the reserve it stops counting. `Reserve` appends one for every reserve
  that is still open (no settle, no earlier reclaim) and older than
  `orphan_after_sec`; lines are never edited. A reserve whose timestamp does not
  parse cannot be aged and fails closed. A reclaim for an unknown id is
  corruption.
- Month sum: per id, a settle line counts its actual usd, even when it arrives
  after the reserve was reclaimed. With no settle, the reserve counts at worst
  case until a reclaim line releases it, so an open reserve never silently
  drops out. With `orphan_after_sec` at 0 nothing is reclaimed.
- Locking: `flock` on a sibling `.lock` file, held only for check-plus-reserve
  and for the settle append, never across the network call. If the lock cannot
  be taken within `lock_wait_ms` (3 s), `ErrLedgerBusy`; the call does not
  proceed unrecorded.
- Price table in config, per model: input and output USD per million tokens,
  plus a `priced_at` date. v1 stores one rate per model, the peak rate, which
  overestimates (the safe side); off-peak rates are not modelled. A model
  missing from the table fails the call.
- Cap ($50) is config, read once at startup.
- Reconciliation: host-only `agent-lab ledger reconcile` compares the month's
  ledger total with observed DeepSeek spend from the town's `deepseek-spend.py
  --json` (found under the town tools directory; `--observed-usd` supplies the
  figure instead). That spend is account-wide (all polecats and tools), so the ledger
  is a subset of it. The command prints ledger total, observed total and the
  untagged remainder, and exits nonzero only if the ledger exceeds observed
  spend by more than the tolerance (default 10%), meaning an overcount or a
  wrong price entry. It never edits the ledger. Detecting calls that bypass
  the wrapper stays with the town's `deepseek-attrib.py`.

## 6. Structured output

`llm/structured`:

```go
func Complete[T any](
    ctx context.Context, p llm.Provider, req llm.Request,
    parse func(text string) (T, error), // decode and validate in one step
    opts Options,                       // Schema string, MaxRepairs (default 2), SaveDir
) (T, llm.Response, error)
```

- `parse` is the caller's decode-and-validate (like om's `verdict.Parse` plus
  `Validate`). `opts.Schema` is optional JSON Schema text appended to the
  system prompt as guidance; DeepSeek's endpoint cannot enforce it, so `parse`
  is the real check.
- Loop: call `p.Complete`; strip code fences and extract the single JSON
  object; call `parse`. On failure with repairs remaining, append the bad
  output as an assistant turn and a user turn with the exact validation error
  and "return only the corrected JSON object", then call again. After the last
  attempt return `ErrUnparseable` wrapping the final parse error and the saved
  path.
- Every attempt goes through the full stack, so each is reserved, settled and
  cap-checked under the same capability tag. The returned `Response` sums
  tokens and cost across attempts; the attempt count is exposed.
- Fail closed: never a zero value with nil error, never a best-effort parse.
  Layer errors (cap, approval, tag, exhausted retries) end the loop at once;
  repairs are for parse failures only.
- On `ErrUnparseable`, write the last raw output and parse error to
  `<SaveDir>/unparseable-<ts>-<tag>.txt` (mirrors om's `saveUnparseableOutput`;
  an empty `SaveDir` means `os.TempDir()`, not the repo). Never log prompt or
  response text to stdout.
- The fence-stripping and single-object extraction logic is copied from om
  (about 40 lines) with its own tests, because agent-lab cannot import om's
  `internal` packages. A shared module can be a later bead if both repos need
  to evolve it together.

## 7. Record/replay and testing

- `llm/replay` replaces the SDK base, so the gate still runs the real tier,
  approval, cap, ledger and retry code. The package does not import the SDK,
  so the gate cannot reach a model even by mistake.
- Fixture key: SHA-256 of a canonical encoding of the resolved request (tag,
  resolved model, system text, messages, max tokens; fixed field order,
  whitespace-free JSON). Per-run values (call id, timestamps) are not part of
  the request. Schema text and repair turns are in the messages, so each
  structured-output attempt has its own fixture and repair loops replay
  deterministically.
- Files: `<hash>.json` in the replay directory holds the readable request (for
  review diffs), response text, token counts, recorded model. The caller
  chooses that directory (`replay.NewReplayer(dir)`); this repository checks in
  no recorded fixtures. Cost is recomputed from the price table at replay, so a
  price change does not invalidate fixtures.
- Modes. **replay** (default; the only mode in the gate): unknown hash fails
  with `ErrNoFixture` that prints the hash and the pretty-printed request;
  never falls through to the network. **record** (host only): calls the real
  provider through the real `Capped` layer (counts against the cap and lands in
  the ledger), writes the fixture; refuses to start unless the key file is
  readable.

| Level | Proves | Network |
|---|---|---|
| Unit with `stub` | each layer alone: tier mapping, unknown tag, approval list, cap math, retry classification, ledger parsing, month rollover, lock contention | none |
| Concurrency/table | cap never exceeded under many concurrent callers on one ledger file; a corrupt ledger line fails closed | none |
| Replay | full stack: structured output with 0, 1 and 2 repairs, exhaustion, saved output | none |
| Live smoke (host, after landing) | DeepSeek's compat endpoint end to end; response shape and token counts as expected | yes |

Q2 risk test: one live smoke test sends requests using the Anthropic
parameters we depend on (system prompt, max tokens, stop reason, usage) and
asserts the compat layer honors each. Ignored parameters are documented in the
repo and kept out of `Request` by omission. Runs on the host after landing,
exits 0, files a bead on regression (consistent with the eval split).

Rubric rules for agent-lab's `.om.json` (from the map decisions): (1) unit
tests make no network calls; (2) every LLM call goes through the wrapper.
The overseer reviews the wrapper, cap enforcement and key-reading paths.

## 8. Decisions recorded

- Reserve/settle ledger lines rather than one line per call (Section 4).
- Copy om's extraction logic rather than share a module (Section 6).
- Tier names `cheap`, `standard`, `judge`; default tier is `cheap` (flash);
  config maps tier to provider, model and approval.
- Capability tags are registered names in config; an unknown tag fails.
- Fixtures are recorded only on the host, into a directory the caller names;
  this repository checks in none, and replay needs no network.

## 9. Settled values

The values live in `config/llm.json` and the code; the state directory is
`$AGENT_LAB_STATE_DIR` (default: `.local/state/agent-lab` under the user's home directory) and the config path
is `$AGENT_LAB_CONFIG` (default `config/llm.json`, strict decode).

| Value | Setting | Where |
|---|---|---|
| Monthly cap | $50 (`cap_usd`) | `config/llm.json` |
| Per-call timeout | 120 s (`call_timeout_sec`) | `config/llm.json` |
| Retries | 3 (`max_retries`), backoff from 500 ms to 8 s | `config/llm.json`, `internal/llm/stack` |
| Lock wait | 3 s (`lock_wait_ms`), then `ErrLedgerBusy` | `config/llm.json` |
| Orphan window | 180 s (`orphan_after_sec`) | `config/llm.json` |
| Worst-case input estimate | UTF-8 bytes of system and messages, plus 256 | `internal/llm/layers/capped.go` |
