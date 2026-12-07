# CLAUDE.md: agent-lab rig

Go library for agentic capabilities around Gas Town. Read `docs/design.md` (the design and the settled values; the code is the authority where they differ) before changing anything. Your bead's Goal, Constraints, Out of scope, Gate and Acceptance sections are the contract.

## Hard rules

- **You never have a model API key, and you never need one.** Do not read `~/.config/gt/deepseek.env` or any env file with keys, and do not call a model API. Every test is offline: use `internal/llm/stub`, injected fakes, `httptest` servers or recorded fixtures.
- **Every LLM call goes through the wrapper** (`stack.New`). Never import `anthropic-sdk-go` outside `internal/llm/anthropic`, and never read a secret outside `internal/llm/config`.
  - One exception: `internal/eval` exec's the installed `om` (a separate reviewer agent that runs its own model) through `execx.Exec`. agent-lab code in `internal/eval` makes no model call, reads no key and imports no SDK, and its tests use `execx.Fake` and never run `om`, `git`, `make` or the network.
- Fail closed: unknown tag, unknown model, unreadable key, corrupt ledger line, missing fixture and unparseable model output return errors. Never a zero value with a nil error.
- The cap, approval list and key-reading paths are overseer-reviewed: `internal/llm/ledger`, `internal/llm/layers/capped.go`, `internal/llm/layers/approved.go`, `internal/llm/config`, `internal/llm/anthropic`, and the approvals and prices in `config/llm.json`. Keep changes to them minimal and exactly what the bead asks.
- Never add a secret, key or token to the repo, a fixture or a log line. Do not hardcode a home directory path.
- Live tests (`-tags live`) are for the host only and never part of the gate.
- The eval's `corpus` and `run` commands are host-only and human-approved (`--yes`). The gate and polecats never run them, and the eval never edits the model table or any town config.

## Vocabulary

"provider" means a model API backend (`llm.Provider`). "backend" means om's CLI-agent spawner, a different layer that this repo does not replace.

## Module and layout

- Module path `github.com/sloanahrens/agent-lab`; packages under `internal/llm/...` and `cmd/agent-lab`, as `docs/design.md` section 3 lists them.

## Eval harness

`internal/eval/...` and `agent-lab eval om-review corpus|run|report` implement the om-review eval. `config/eval.json` names a `baseline` arm, and each arm declares a `model`; `report` compares every other arm to the baseline in one table. A run writes `run.json` (each arm's model, backend command, harness commit and om version) beside its results, and `costs.json` in a results date directory is a hand-entered map of arm name to US dollars that the report turns into cost per review. An arm's backend is a host command outside this repo, and the harness reads no key. Results are data, not failures: a live run exits 0 even when reviews error.
`corpus` keeps its per-landing decisions in `<out>.progress.jsonl` beside the manifest (`cmd/agent-lab/eval.go`): a run stopped before the manifest is saved leaves it, a rerun with the same config resumes from it, and a saved manifest removes it.

## Gate

`make gate` (`lint`: vet and a gofmt check, then `hygiene`, then `test`: `go test ./... -count=1`) must pass with no network. The landing gate runs the same command. Write the failing test first.
