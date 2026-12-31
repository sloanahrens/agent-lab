# agent-lab architecture

agent-lab is a Go module that ships the `agent-lab` binary, for agentic capabilities around Gas Town. Its
current feature is the om-review eval: it measures how well a candidate model
arm, run through the `om` reviewer, catches seeded defects in landed Go
changes, compared with a baseline arm.

This repository makes no model call of its own. It never imports a model SDK and never reads a key. The harness runs `git`, `go env`, `om` and the configured verify command as host commands through `execx`. It never runs an arm's backend itself: it passes each element of the arm's `backend` to `om` as a `--backend` flag, and `om` runs that command. `om` is a separate reviewer agent, and the model call happens there.

## 1. Parts

- `cmd/agent-lab`: the binary. `agent-lab eval om-review corpus|run|report|jobcheck` is the operator surface.
- `internal/eval/corpus`: selects landings, seeds and verifies mutants, and writes the frozen manifest.
- `internal/eval/evalcfg`: loads `config/eval.json`, decoding it strictly.
- `internal/eval/execx`: runs external commands behind an interface, so tests never run a real process.
- `internal/eval/mutate`: seeds single, deterministic defects into Go source by byte-level span replacement.
- `internal/eval/omrun`: runs one `om review` and turns its outcome into a result.
- `internal/eval/results`: the per-case record of one review and its layout on disk.
- `internal/eval/runner`: the run stage; for each case it materializes a checkout and stores one result per arm.
- `internal/eval/score`: per-arm recall and false-reject rates, the decision, and the rendered table.
- `internal/hygiene`: the tracked-file scan that fails the build when the operator's name, or a shape that identifies a person, reaches a tracked file.

## 2. Flow

The landing ledger (JSONL) and the repo's history feed the eval:

1. `corpus` reads the ledger and the repo, selects seeded landings and unmodified
   landings, mutates the seeded ones with one operator each, and verifies every
   mutant with the configured verify command in a scratch worktree. It writes
   the manifest.
2. `run` reads the manifest. For each case it materializes one checkout, then
   runs one `om review` per arm on it and writes one result per (case, arm).
3. `report` reads the results for a date and compares every arm with the
   baseline. It prints a table and writes `summary.md` in the date directory.

Mutation operators: `invert-cond`, `drop-err-check`, `off-by-one` and
`drop-assert`. `config/eval.json` skips `invert-cond`.

The decision in `internal/eval/score/decide.go`, checked in this order:

- A candidate whose timeout rate exceeds `max_timeout_rate` is `stay`.
- An arm whose non-timeout errors plus missing cases exceed `max_timeout_rate` of its cases is `inconclusive`.
- No false-reject data on either arm, or no mutation kind both arms scored, is `inconclusive`.
- A macro recall gap above `stay_recall_gap`, or a false-reject gap above `stay_false_reject_gap`, is `stay`.
- A recall gap within `recall_margin` and a false-reject gap within `false_reject_margin` is `recommend`.
- Anything else is `inconclusive`.

Results are data, not failures: a run whose reviews error still exits 0.

## 3. State

- `config/eval.json`: the arms (name, model, backend command), the baseline arm, the decision bar, parallelism, the `om` settings, the verify command and its timeout, and the corpus selection (sizes, per-operator cap, skipped operators, earliest landing time, seed).
- `eval/corpus/om-review/manifest.json`: the frozen corpus. `corpus` writes it and `run` reads it by default.
- `eval/corpus/om-review/manifest.json.progress.jsonl`: the decisions a corpus build has made so far, kept beside the manifest. A rerun with the same config resumes from it; a saved manifest removes it.
- `eval/results/om-review/<date>/`: one directory per run date. `run.json` records each arm's model, backend command, harness commit and `om` version. Each arm has a subdirectory with one result file per case. `costs.json` is a hand-entered map of arm name to US dollars, which `report` turns into cost per review. `summary.md` is written by `report`.

An arm's backend is a host command outside this repository. The harness reads no key.

## 4. Where it runs

- `corpus` runs as a cluster Job. `deploy/corpus/base.yaml` creates the `al-corpus` namespace, an egress policy, the `work` claim and a loader pod. Before the Job starts, the operator copies the inputs (the built binary, the run config, a clone of the repo and the ledger) into the claim through the loader pod, then deletes it. `deploy/corpus/job.yaml` then runs the Job, which writes `/work/out/manifest.json`.
- `run` runs on the host.
- `corpus` and `run` both refuse without `--yes`: they print their plan and exit 2. By the repository's rule (`CLAUDE.md`), the gate and polecats never run either command; `make gate` does not invoke them, and nothing else in the code enforces it.
- `jobcheck` checks a Kubernetes Job manifest. It refuses a manifest with no container, a container without an image, an image that is not a registry digest, an `imagePullPolicy` other than `IfNotPresent` or `Always` (an absent one is accepted), and any YAML anchor, alias or merge key.

## 5. Build, test, release

- `make gate` runs `lint` (`go vet` and a gofmt check), then `hygiene`, then `test` (`go test ./... -count=1`), then `race` (`go test -race -count=1 ./internal/eval/runner`, the concurrent eval runner). It needs no network.
- The Forgejo workflow `.forgejo/workflows/gate.yml` runs `make gate` on pushes to `land/**`, the candidate branch the landing worker pushes.
- The post-land workflow `.forgejo/workflows/post-land.yml` runs `make gate` on `main` after each landing.
- Nothing is deployed or released from this repository. `make install` only runs `go install ./...`.
