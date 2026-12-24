# agent-lab design

Bead: claude-cl7.12 (map epic claude-cl7). Date: 2026-10-10. Revised 2026-12-24.
Status: built. As of the commit that makes this change, the code implements this design; the code is the authority where the two differ.

## 1. Purpose and scope

This repository makes no model call of its own. The model-call library that
used to live here (the SDK provider, the decorator layers, the stub, replay and
structured output) had no caller and was deleted. What remains:

| Package | Does | Depends on |
|---|---|---|
| `llm` | `Provider`, `Request`, `Response`, `Price`, `Registry`, error values | nothing |
| `llm/config` | tiers, tags, prices, approvals, key file path; the only code that reads the key path | `llm` |
| `llm/ledger` | append-only spend file, lock, month sum, reserve and settle | `llm` |
| `internal/eval` (`corpus`, `evalcfg`, `execx`, `mutate`, `omrun`, `results`, `runner`, `score`) | om-review eval: selects landings, runs `om` through `execx`, seeds mutants, scores arms; makes no model call and reads no key | stdlib and its own subpackages; no `llm` import |

`agent-lab ledger reconcile` reads the ledger and the config and compares them
with observed spend (section 2).

## 2. Ledger, prices, reconciliation

- File: `<state-dir>/ledger/YYYY-MM.jsonl`, one file per UTC month, on the
  host, never in a polecat worktree.
- Lines are newline-delimited JSON, each written with a single `write` on an
  `O_APPEND` file:

  ```json
  {"v":1,"id":"c_8f3a","kind":"reserve","ts":"2026-10-10T14:03:11Z","tag":"om-judge","model":"deepseek-v4-flash","usd":0.0041}
  {"v":1,"id":"c_8f3a","kind":"settle","ts":"2026-10-10T14:03:14Z","in":1820,"out":412,"usd":0.00057}
  ```

  A settle line may add `"unbilled":true` (usd 0).
- A line that does not parse is unknown spend: `Reserve` fails closed and
  refuses calls until someone repairs the file.
- A third line kind, `reclaim`, carries the id and `released_usd`, the worst-case
  usd of the reserve it stops counting. `Reserve` appends one for every reserve
  that is still open (no settle, no earlier reclaim) and older than
  `orphan_after_sec`; lines are never edited. A reserve whose timestamp does not
  parse cannot be aged and fails closed. A reclaim for an unknown id is
  corruption.
- `Reserve` takes the month's total plus the worst case and the cap, and under
  the lock refuses a reserve that would exceed the cap; otherwise it appends the
  reserve line while still holding the lock. `Settle` appends the actual tokens
  and cost. An unbilled failure settles at $0. A crash leaves a reserve counted
  at worst case (fails safe).
- Month sum: per id, a settle line counts its actual usd, even when it arrives
  after the reserve was reclaimed. With no settle, the reserve counts at worst
  case until a reclaim line releases it, so an open reserve never silently
  drops out. With `orphan_after_sec` at 0 nothing is reclaimed.
- Locking: `flock` on a sibling `.lock` file, held only for check-plus-reserve
  and for the settle append, never across a network call. If the lock cannot
  be taken within `lock_wait_ms` (3 s), `ErrLedgerBusy`; the caller does not
  proceed unrecorded.
- Price table in config, per model: input and output USD per million tokens,
  plus a `priced_at` date. v1 stores one rate per model, the peak rate, which
  overestimates (the safe side); off-peak rates are not modelled. A model
  missing from the table fails the cost lookup.
- Cap ($50) is config, read once at startup.
- Reconciliation: host-only `agent-lab ledger reconcile` compares the month's
  ledger total with observed DeepSeek spend from the town's `deepseek-spend.py
  --json` (found under the town tools directory; `--observed-usd` supplies the
  figure instead). That spend is account-wide (all polecats and tools), so the ledger
  is a subset of it. The command prints ledger total, observed total and the
  untagged remainder, and exits nonzero only if the ledger exceeds observed
  spend by more than the tolerance (default 10%), meaning an overcount or a
  wrong price entry. It never edits the ledger. Detecting calls that bypass
  the ledger stays with the town's `deepseek-attrib.py`.

## 3. Settled values

The values live in `config/llm.json` and the code; the state directory is
`$AGENT_LAB_STATE_DIR` (default: `.local/state/agent-lab` under the user's home directory) and the config path
is `$AGENT_LAB_CONFIG` (default `config/llm.json`, strict decode).

| Value | Setting | Where |
|---|---|---|
| Monthly cap | $50 (`cap_usd`) | `config/llm.json` |
| Lock wait | 3 s (`lock_wait_ms`), then `ErrLedgerBusy` | `config/llm.json` |
| Orphan window | 180 s (`orphan_after_sec`) | `config/llm.json` |
