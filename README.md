# agent-lab

Go library and tools for agentic-AI capabilities around Gas Town. The first
component is the provider wrapper (`internal/llm`): every LLM call goes through
it, with tags, tiers, approvals, a monthly spend cap, retries and offline
replay. Design and plan: `docs/design.md`, `docs/plan.md`.

## Part of Gas Town

This repository is one part of Gas Town.

- [the whole system](https://github.com/sloanahrens/gastown/blob/main/docs/overview.md): start here.
- [gastown](https://github.com/sloanahrens/gastown): the orchestrator that runs the work and lands it.
- [organic-mechanic](https://github.com/sloanahrens/organic-mechanic): the reviewer the evaluation harness measures.

## Eval: om-review

The om-review eval runs every configured arm over the same landing cases and
judges each arm against the baseline.

```sh
agent-lab eval om-review corpus --repo <repo> --ledger <jsonl> --yes
agent-lab eval om-review run --repo <repo> --yes
agent-lab eval om-review report
```

`corpus` selects the cases into a manifest, `run` reviews each case with every
arm, and `report` prints the comparison table and writes `summary.md`.

Besides its per-case results, a results date directory holds `run.json` (each
arm's model, backend command, harness commit and om version) and `costs.json`
(a hand-entered map of arm name to US dollars that `report` turns into cost per
review).

`corpus` and `run` are host-only and need `--yes`; without it they print their
plan and exit 2.
