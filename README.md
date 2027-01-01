# agent-lab

Go library and tools for agentic-AI capabilities around Gas Town. This repo
makes no model call of its own. It holds the om-review eval harness.
Design: `docs/design.md`.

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
agent-lab eval om-review jobcheck <manifest>...
```

`corpus` selects the cases into a manifest, `run` reviews each case with every
arm, and `report` prints the comparison table and writes `summary.md`.
`jobcheck` refuses a Kubernetes manifest whose container images are not
registry digests or whose pull policy cannot pull (`CheckJobManifest`).

The manifest, `eval/corpus/om-review/manifest.json`, is frozen: every arm is
scored on the same 120 cases, and it is not rebuilt, because a rebuilt corpus is
a different benchmark. Its 60 seeded cases are mostly drop-assert (45 of 60, with
8 off-by-one and 7 drop-err-check). `corpus` takes `spare`, `max_per_op` and
`skip_ops` from `config/eval.json`.

`report` judges an arm by the macro average of strict recall: over the mutation
kinds both arms scored, it takes the baseline's recall minus the arm's for each
kind and averages those gaps, so the 45 drop-assert cases do not decide alone.
Pooled recall is shown for reference, not as the bar. The report's per-kind
table, headed `## Recall by mutation kind`, shows each kind. The false-reject
gap is pooled over the ordinary unmodified cases. The chain halves (unmodified
cases whose landing is the first half of a split chain, so a missing caller is
by design, marked `chain_half` in the manifest) are scored apart in
`Chain-half rejects`, and a `request_changes` on one is a chain-awareness miss,
not an invented claim.

A review that ended at the arm's deadline (`om exit 2: deadline exceeded` in its
stored result) is a timeout: it is no verdict and never an approve or a reject.
The report shows each arm's `Timed out` rate beside its recall and false-reject.
`Decide` rules an arm out (`stay`) when its timeout rate passes
`bar.max_timeout_rate` in `config/eval.json`, 5%, checked before recall and
false-reject. Either arm whose errors other than timeouts, plus missing cases,
pass `bar.max_timeout_rate` of its cases makes the result `inconclusive`. The 5%
was set with the live om stage's 808 landings in view, none of which timed out.

Besides its per-case results, a results date directory holds `run.json` (each
arm's model, backend command, harness commit and om version) and `costs.json`
(a hand-entered map of arm name to US dollars that `report` turns into cost per
review).

`corpus` and `run` need `--yes`; without it they print their plan and exit 2.
Both are human-approved: `corpus` runs as a cluster Job, where `verify_log_dir`
(`/work` in `config/eval.json`) is writable for `verify_cmd`; `run` runs on the
host. `corpus` runs `verify_cmd` in scratch worktrees.

The monthly job (`agent-lab eval monthly`) scores the baseline arm against the
recorded baseline. It needs a native `om` first on `PATH` (not the town wrapper)
and `--live-om` pointing at the town's `om`, whose `version` answers for the live
reviewer: the run refuses, escalating, when the two `om version` outputs differ.
With `--om-src <job folder>/om` given to `--print-plist`, the job rebuilds its
`om` from the live version when the harness `om` differs: it fetches, checks out
that commit and builds `om` beside `agent-lab`. Clone the om repo there once:
`git clone <om clone URL> <job folder>/om`. Move the installed job to this change only together with the baseline re-record; until then leave its checkout and binary as they are.

Each monthly run reviews every case 3 times by default (`--repeats N`; below 1 is refused). Every rate (strict recall, false-reject, seeded-blocked) is the mean of the repeats' rates, not a per-case majority vote, and each repeat's results and `run.json` are kept. The alert limits on that mean are a strict recall fall of 0.10 and a false-reject rise of 0.07.
A baseline is bound to its repeat count: a run with another `--repeats` value is refused before any review, and `--rebase` records the count. A run takes about three times as long: the single run of 2027-01-01 took 21 minutes for 120 reviews, so three repeats take about 63 minutes, a 03:00 start ending near 04:05.

Strict recall no longer counts formatting-only findings. A baseline recorded before that change is higher than a run after it, so the run reports a false drop: do not start the job by hand until the baseline has been re-recorded, and re-record it before the next scheduled run.

`agent-lab eval monthly --print-plist` directs the job's standard output and
standard error to `monthly.log` directly under the `--results` directory;
launchd creates no directories, so that directory must already exist (the first
baseline run makes it). A job installed before this change has no log paths:
print its plist again and load it again.

The job's upkeep: the `agent-lab` binary and the agentlab checkout under the job's folder are never compared with main, so rebuild and update them after a landing that changes the eval.
