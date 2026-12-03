# 0001. Deterministic rule engine replaces the LLM planner/worker brain

Status: Accepted
Date: 2026-12-03

## Context

ARTEX's exploration loop has two decision points that require an LLM:

- `(*Planner).planOnce` (`agent/planner.go:564`) builds `agentcore.Options` and runs an LLM
  round to decide the next attack intent, reading the asset graph and exploration graph.
- `(*Worker).execute` (`agent/worker.go:565`) runs the same LLM round pattern to carry out
  one claimed intent — deciding which tool/skill to call and with what arguments.

Everything else in the loop is already plain Go: budget/compaction bookkeeping and the
`Plan` wrapper (`agent/planner_progress.go:98`), the capability ledger
(`agent/capability.go:175`), coverage gating (`agent/coverage.go`), cold-graph folding
(`agent/coldgraph.go`). Tool execution itself needs no LLM: every `actool.CoreTool`
(`agent/tools.go`, e.g. `recordFact` at line 2154) is a Go closure that unmarshals JSON and
calls `db.ExplorationStore`/`db.AssetStore` writers (`db/exploration.go:227,2457`,
`db/assets.go:87`). Sandboxed execution (`agent/sandbox.go:90` → `sandbox/docker.go:632`)
and the MITM evidence layer take plain context/argv/env in, stdout/stderr/exit code out —
no model types anywhere in that path. The intercept rule gate (`server/intercept.go`) is a
deterministic argv/string/regex matcher; only a call matched by no rule falls through to an
optional LLM "judge" (`wireInterceptReviewer`, line 37).

The one piece that is not directly reusable is `skills/*/SKILL.md`: each is prose for a
model to read, which then composes an ad-hoc Bash command from documented flags (e.g.
`bbot -t ... -s ...`, `playwright-cli open/goto/click ...`). There is no callable
`skills.APIRecon(...)` Go function — reuse means porting each skill's documented CLI
knowledge into a fixed, parameterized argv template, not calling the markdown itself.

Goal: a self-hosted scanner with the same audit trail (graphs, evidence, intercept/approval
gate, sandboxed exec) but no model dependency for deciding what to do next.

## Decision

Introduce a new package, `planner2/`, implementing a declarative rule/state-machine engine:

```go
type Rule struct {
    Trigger func(state GraphState) bool
    Action  func(ctx context.Context, state GraphState) (Intent, bool)
}
```

- Triggers read the same `db.AssetStore`/`db.ExplorationStore` state the LLM planner used to
  read (asset kinds present, open findings, capability-ledger gates, coverage flags).
- Actions emit a fixed `Intent` (skill name + target + argv-template parameters) — the same
  shape `add_intent` used to produce, so the rest of the exploration graph (budget, capability
  ledger, coverage) needs no change.
- A rule table is organized per phase (recon → enumerate → vuln-probe → verify/report), each
  rule's action backed by one argv template ported from the corresponding skill's SKILL.md
  (first ported skill: `bbot-recon`, chosen for its pinned binary and structured output).
- `Planner.Plan` keeps its existing budget/retry/compaction wrapper (`agent/planner_progress.go`
  unchanged); only the LLM round inside `planOnce` is swapped for one rule-table evaluation pass.
- `Worker.execute`'s LLM round is swapped the same way: a claimed intent resolves to
  `(argv template, timeout, scope)`, runs via the unchanged `agent.ExecInSandbox`, and a
  per-skill `Parser` turns tool output into direct `db.ExplorationStore.AddStandaloneFinding`/
  `AddNode` and `db.AssetStore` upsert calls — bypassing the JSON `CoreTool` layer entirely,
  since there is no LLM-shaped JSON tool call to unmarshal.
- `server/intercept.go`'s fallback judge default action becomes `ask` (human-in-the-loop) for
  any call matched by no rule, rather than `allow`/`deny`: the rule engine should only ever
  emit pre-approved argv patterns, so an unmatched call signals a template/allow-rule drift
  that a human should see.
- The existing LLM path (`agent/provider.go`, `agent/mainagent.go`, `agent/goals.go`,
  `llmpool/`, `llmrec/`, `chatbridge/`) is kept permanently as an optional mode, switched by
  `ARTEX_RULE_ENGINE=1` (rule engine) vs. unset/`0` (original LLM planner/worker) — not removed.
  This is a deliberate dual-mode decision: the LLM path stays available for comparison/fallback
  and future A/B of attack-case coverage; it is not dead code pending deletion.

Toggled by `ARTEX_RULE_ENGINE=1`, both modes write to the same graphs and go through the same
intercept gate and sandbox, so results are directly comparable.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Rule/state-machine over the graph (chosen)** | Matches the existing fact-graph/capability-ledger shape already in the codebase; a new attack-case is a new rule, no pipeline reshaping; naturally handles a newly discovered asset mid-run | Rule-conflict/priority logic needs its own test coverage; less visually obvious as a single flow than a fixed pipeline |
| DAG/tool-pipeline per attack-case | Easy to diagram and reason about one attack-case at a time | Rigid: a newly discovered asset type needs an explicit new DAG branch; duplicates logic the capability ledger/coverage gate already provide |
| Delete the LLM path outright, rule engine only | Simplest codebase, no dual-mode maintenance | Rejected by the user this session: no rollback/comparison path if a rule-table gap shows up against a new target; removes the only way to A/B rule coverage against actual LLM behavior |

## Consequences

**Positive**
- No model/API key/network dependency required to run a scan — fully self-hosted, deterministic, reproducible given the same rule table and target state.
- Every decision is now traceable to a specific rule + trigger state, not an LLM's judgment call — stronger audit trail for the "why did it do that" question.
- Existing graph schema, sandbox, evidence/MITM layer, and intercept gate are untouched: this is additive, low blast-radius for everything except the two swapped call sites.

**Negative**
- Attack-case coverage is now bounded by the rule table: a target shape no rule anticipates produces no action, where the LLM path might have improvised one. Coverage must be grown deliberately, rule by rule, skill by skill.
- Dual-mode means two code paths stay live indefinitely (`planner2/` and the original `agent/planner.go`/`worker.go` LLM path); a future contributor must understand both, and a bug fix to shared graph-writing semantics must be checked against both.
- Porting a skill's SKILL.md knowledge into an argv template is manual, per-skill work — this ADR covers only `bbot-recon` for slice 2; the remaining ~10 skills are separate follow-up slices.

## Pre-mortem

Assume it is a year later and this decision failed. Three plausible ways, each with an early
warning signal and mitigation:

1. **Rule table coverage plateaus**: new target types (an unusual API shape, a non-HTTP
   service) never get a matching rule, so the rule-engine mode silently finds nothing while
   the LLM mode (still available) keeps finding issues on the same target.
   - *Early signal*: lab runs in rule-engine mode report fewer findings than the same target
     run in LLM mode, over several runs, not just once.
   - *Mitigation*: the dual-mode design exists exactly for this — run both modes against new
     target types periodically and treat an LLM-only finding as a rule-table gap ticket, not
     a one-off miss.

2. **Argv template drift**: a skill's underlying CLI (bbot, playwright-cli) changes its flags
   in an upgrade, the hard-coded template silently breaks or misbehaves, and the intercept
   gate's `ask`-on-unmatched default turns every call into a human approval queue instead of
   surfacing the real problem (a stale template).
   - *Early signal*: a spike in intercept `pending`/`ask` rows right after a skill binary
     version bump, visible in `server/intercept.go`'s approval history.
   - *Mitigation*: pin skill binary versions in the lab/CI images (already a pattern for
     `bbot` at `/usr/local/bin/bbot`); a template change ships in the same commit as a binary
     version bump, never silently.

3. **Dual-mode maintenance cost exceeds its value**: nobody actually runs the LLM mode for
   comparison after the first few months, but every change to the graph-writing contract
   still has to be checked against both `planner2/` and the original planner/worker, slowing
   every future slice.
   - *Early signal*: `ARTEX_LLM_PROVIDER` has not been set in any lab/CI run for 3+ months
     (grep run logs / CI config), yet changes still touch both paths.
   - *Mitigation*: no forced trigger to revisit this session — the user chose dual-mode
     explicitly over "delete once proven" for the rollback/comparison value, accepting the
     maintenance cost. If the early signal above shows up, that is the trigger to revisit
     this ADR and reconsider deletion as a superseding decision, not a sign this ADR was wrong.

## Diagram

```mermaid
flowchart TB
    subgraph Old["Old: LLM-driven loop"]
        OP["Planner.Plan"] --> OPO["planOnce: LLM round\n(agentcore.NewSession)"]
        OPO --> OI["add_intent (LLM tool call)"]
        OI --> OW["Worker.execute: LLM round"]
        OW --> OT["CoreTool JSON dispatch"]
    end

    subgraph New["New: planner2/ rule engine (ARTEX_RULE_ENGINE=1)"]
        NP["Planner.Plan (unchanged wrapper)"] --> NR["planner2: rule table eval"]
        NR --> NI["Intent (skill + argv template)"]
        NI --> NW["Worker.execute: rule-resolved argv"]
        NW --> NX["ExecInSandbox (unchanged)"]
        NX --> ND["Direct db.AssetStore / ExplorationStore writes"]
    end

    OT --> G["Graphs: asset + exploration"]
    ND --> G
    G --> IC["Intercept gate (unchanged, default ask on unmatched)"]
```
