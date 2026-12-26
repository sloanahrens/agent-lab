# agent-lab design

Bead: claude-cl7.12 (map epic claude-cl7). Date: 2026-10-10. Revised 2026-12-24.
Status: built. As of the commit that makes this change, the code implements this design; the code is the authority where the two differ.

## 1. Purpose and scope

This repository makes no model call of its own. The model-call library and
its spend ledger that used to live here had no writer or caller and were
deleted. What remains:

| Package | Does | Depends on |
|---|---|---|
| `internal/eval` (`corpus`, `evalcfg`, `execx`, `mutate`, `omrun`, `results`, `runner`, `score`) | om-review eval: selects landings, runs `om` through `execx`, seeds mutants, scores arms; makes no model call and reads no key | stdlib, its own subpackages and `go.yaml.in/yaml/v4` (`corpus`) |

`agent-lab eval om-review corpus|run|report|jobcheck` is the operator surface.

## 2. Eval configuration

The arms, baseline, thresholds, timeouts and corpus selection live in
`config/eval.json`, decoded strictly. A run records each arm's model, backend
command, harness commit and om version in `run.json` beside its results; a
hand-entered `costs.json` in a results date directory gives cost per review.
