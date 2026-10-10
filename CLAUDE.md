# CLAUDE.md: agent-lab rig

Go library for agentic capabilities around Gas Town. Read `docs/design.md` (the approved design) and `docs/plan.md` (the task plan with exact code, tests and shared interfaces) before changing anything. Your bead's Goal, Constraints, Out of scope, Gate and Acceptance sections are the contract; the matching task in `docs/plan.md` has the tests to write first.

## Hard rules

- **You never have a model API key, and you never need one.** Do not read `~/.config/gt/deepseek.env` or any env file with keys, and do not call a model API. Every test is offline: use `internal/llm/stub`, injected fakes, `httptest` servers or recorded fixtures.
- **Every LLM call goes through the wrapper** (`stack.New`). Never import `anthropic-sdk-go` outside `internal/llm/anthropic`, and never read a secret outside `internal/llm/config`.
- Fail closed: unknown tag, unknown model, unreadable key, corrupt ledger line, missing fixture and unparseable model output return errors. Never a zero value with a nil error.
- The cap, approval list and key-reading paths are overseer-reviewed: `internal/llm/ledger`, `internal/llm/layers/capped.go`, `internal/llm/layers/approved.go`, `internal/llm/config`, `internal/llm/anthropic`, and the approvals and prices in `config/llm.json`. Keep changes to them minimal and exactly what the bead asks.
- Never add a secret, key or token to the repo, a fixture or a log line. Do not hardcode `/Users/sloan`.
- Live tests (`-tags live`) are for the host only and never part of the gate.

## Vocabulary

"provider" means a model API backend (`llm.Provider`). "backend" means om's CLI-agent spawner, a different layer that this repo does not replace.

## Module and layout

- Module path `github.com/sloanahrens/agent-lab`; packages under `internal/llm/...` and `cmd/agent-lab`, as laid out in `docs/plan.md` "File structure". Use the exact type and function names from the plan's `Interfaces` blocks.

## Gate

`make gate` (vet, gofmt check, then `go test ./... -count=1`) must pass with no network. The landing gate runs the same command. Write the failing test first, as the plan shows.
