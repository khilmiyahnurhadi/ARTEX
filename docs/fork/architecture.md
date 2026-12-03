# Fork architecture: platform map and dual mode

Scope: this fork (`khilmiyahnurhadi/ARTEX`, branch `feat/non-llm-scanner`) on top of upstream
`BaaRai/ARTEX` at `507309c9` (2026-12-03). Upstream's own design lives in
[docs/ARCHITECTURE.md](../ARCHITECTURE.md) (package map, two graphs, end-to-end flow, trust
boundaries) and [docs/SANDBOX.md](../SANDBOX.md) (runner, worker, egress proxy). This page
does not repeat them; it adds what the fork changes and what the fork depends on. The
decision behind the dual mode is [ADR 0001](../adr/0001-deterministic-planner-worker.md);
the fork/upstream model is [ADR 0002](../adr/0002-fork-and-upstream-strategy.md).

Facts below were checked against the code at `268c4c9f`. Line numbers drift with upstream
merges; re-check with `rg` before relying on them.

## 1. Component map and data flow

```mermaid
flowchart LR
    OP["Operator browser<br/>web/ (embedded: server/webui_embed.go)"]
    API["Panel: server/ (routes.go, Manager, Engine engine.go)<br/>cmd/artex"]
    PL["Planner agent/planner.go"]
    WK["Worker agent/worker.go"]
    P2["Fork: planner2/ rule table"]
    RW["Fork: agent/rule_worker.go"]
    LLM["LLM providers<br/>agent/provider.go, llmpool/, Norma (go.mod replace)"]
    GATE["Gate: guard/guard.go + intercept/"]
    JUDGE["Fallback judge (LLM)<br/>server/intercept.go wireInterceptReviewer"]
    DB["PostgreSQL: db/ asset + exploration graphs"]
    RUN["artex-runner<br/>cmd/artex-runner, sandbox/"]
    WC["artex-worker-id container<br/>Dockerfile.worker, cmd/artex-exec-wrap"]
    EG["artex-egress-id proxy<br/>cmd/artex-egress-proxy"]
    TR["Recording proxy + evidence<br/>traffic/, evidence/"]
    TGT["Targets (internet)"]

    OP -->|"HTTPS + JWT, SSE"| API
    API -->|"planner loop, N worker loops"| PL
    API --> WK
    PL -->|"ARTEX_RULE_ENGINE=1"| P2
    PL -->|"default: LLM round"| LLM
    WK -->|"origin=planner2 + flag"| RW
    WK -->|"default: LLM round"| LLM
    PL -->|"intents, facts"| DB
    RW -->|"PreToolUse Bash + ingest_bbot"| GATE
    WK -->|"PreToolUse every tool"| GATE
    GATE -->|"no rule matched, judge on"| JUDGE
    RW -->|"ExecInSandbox (bearer token)"| RUN
    RUN -->|"create/exec per task"| WC
    WC -->|"only network path"| EG
    EG -->|"scope allowlist, DNS pinned"| TGT
    RW -->|"ingest assets/facts"| DB
    TR -->|"captured exchanges"| DB
```

Components (all paths relative to repo root):

| Component | Path | Role | Fork-touched |
|---|---|---|---|
| Panel entry point | `cmd/artex/main.go` | Process, flags, config snapshot | no |
| HTTP API, orchestration | `server/routes.go`, `server/manager.go`, `server/engine.go` | Routes, task lifecycle, planner and worker loops (`Engine.Run`) | no |
| Per-task agent bundle | `server/task_llm.go:788-817` (`agentsForTask`) | Builds `agent.Planner`/`agent.Worker` from LLM runtimes | no |
| Planner | `agent/planner.go` (`planOnce`) | LLM planning round; fork hook at lines 589-591 | yes (+3) |
| Worker | `agent/worker.go` (`execute`) | LLM execution round; fork dispatch at lines 566-568 | yes (+3) |
| Rule engine | `planner2/engine.go`, `planner2/types.go`, `planner2/recon_rules.go` | Pure-Go `Evaluate(GraphState, []Rule)`; one rule | new |
| Rule planner | `agent/rule_planner.go` | Builds `GraphState`, evaluates the rule table, queues the intent | new |
| Rule worker | `agent/rule_worker.go` | Rebuilds the command from the rule table, gates, runs in sandbox, ingests | new |
| Seed scope query | `db/operator_seed_domains.go` (`OperatorSeedDomains`) | Operator-approved, non-expanded domain scope (max 2 rows) | new |
| Approval gate | `guard/guard.go`, `intercept/intercept.go`, `intercept/target_gate.go` | Rule match, target gate, ask/deny/allow, audit history | no |
| Fallback judge | `server/intercept.go:37` → `intercept.Judge` (`intercept/intercept.go:607`) | LLM verdict for calls no rule matched | no |
| Sandbox client | `agent/sandbox.go` (`ExecInSandbox`), `sandbox/client.go` | Sends argv to the runner; fails closed with `ARTEX_SANDBOX=required` | no |
| Runner, worker, egress | `cmd/artex-runner`, `cmd/artex-exec-wrap`, `cmd/artex-egress-proxy`, `Dockerfile.worker`, `Dockerfile.egress-proxy` | Per-task container + scope-allowlist proxy ([SANDBOX.md](../SANDBOX.md)) | no |
| Ingest | `agent/bbot_ingest.go`, `agent/bbot_ingest_tool.go` | bbot `output.json` → assets and facts | no (reused) |
| Recording proxy, evidence | `traffic/`, `evidence/` | MITM capture tied to findings | no |
| Persistence | `db/` (`schema.sql`, `migrations/`) | Asset and exploration graphs | no (one new file) |
| LLM stack | `agent/provider.go`, `llmpool/`, `llmrec/`, Norma (`go.mod:83` replace → `BaaRai/Norma v0.4.13`) | Providers, rotation, recording | no |
| Outputs | `report/`, `notify/` | Reports and notifications | no |
| Skills | `skills/*/SKILL.md` | Prose for the LLM; `bbot-recon` is the one ported to a rule | no |

## 2. Trust boundaries

Upstream's boundaries are in [ARCHITECTURE.md section 5](../ARCHITECTURE.md#5-trust-boundaries).
The ones that matter for the fork:

| Boundary | Control as built | Fork impact |
|---|---|---|
| Operator → panel | JWT auth (`server/auth.go`), CSRF and route permissions | none |
| Panel → runner | Bearer `ARTEX_RUNNER_TOKEN` on `runner-net` ([SANDBOX.md](../SANDBOX.md)) | rule worker refuses to run unless `ARTEX_SANDBOX=required` (`agent/rule_worker.go:151`) |
| Worker container → internet | Per-task egress proxy, domain-suffix/CIDR allowlist, deny by default | bbot passive sources (crt.sh, certspotter, ...) are third-party hosts, not task scope: see gap G7 |
| Stored intent → executed command | Rule worker ignores stored argv and rebuilds it from the rule table and the operator-approved seed; mismatch = blocked (`agent/rule_worker.go:81-108`) | fork control; the payload is not trusted |
| Seed → command line | Seed must be exactly one operator-approved domain, not starting with `-` (`agent/rule_worker.go:59-76`); argv quoted by `shellJoin` | fork control |
| Command → gate | Same `PreToolUse` as an LLM Bash call; a gate rewrite of input blocks the call (`agent/rule_worker.go:208-211`) | fork control |
| Unmatched call → judge | Judge off: allow (`guard/guard.go:204-208`). Judge on: LLM call, data leaves to the provider | conflicts with ADR 0001 (wants `ask`): see G1, G2 |
| Tool output → model | Nonce-tagged untrusted boundary (`agent/untrusted_boundary.go`) | not used in rule mode (no model reads output) |
| Panel → LLM provider | Outbound to a configured profile; task data in prompts | in rule mode still needed by the engine: see G6 |

## 3. Dual mode as built

Switch: environment variable `ARTEX_RULE_ENGINE=1`, read on every call (no restart flag, no
per-task setting). Both modes share the engine loops, graphs, gate, sandbox and ingest.

```mermaid
sequenceDiagram
    participant E as Engine (server/engine.go)
    participant P as Planner.planOnce
    participant R as planner2.Evaluate
    participant DB as db (task_scope, exploration)
    participant W as Worker.execute
    participant G as Gate (guard/intercept)
    participant S as Runner + worker container
    E->>E: planner from agentsForTask; nil = idle (engine.go:1110)
    E->>P: Plan (open goals required, engine.go:1134)
    P->>DB: OperatorSeedDomains, list intents
    P->>R: GraphState{SeedDomain, HasPassiveSubdomsScan}
    R-->>P: Intent bbot-recon or none
    P->>DB: AddIntent(origin "planner2", rule name, argv)
    E->>W: claim intent
    W->>W: ruleIntentSelected: flag=1 and origin=planner2
    W->>DB: rebuild argv from rule + seed, compare payload
    W->>G: PreToolUse Bash {command, timeout_ms}
    G-->>W: allow / ask (waits) / deny
    W->>S: ExecInSandbox bash -c command
    S-->>W: exit code, output.json in run dir
    W->>G: PreToolUse ingest_bbot {path}
    W->>DB: ingestBbot: assets + facts
```

Mode behaviour:

| Step | LLM mode (unset/`0`) | Rule mode (`1`) |
|---|---|---|
| Planner object | built from LLM runtime | same object; still built from LLM runtime |
| Planning decision | LLM round (`agentcore`) | `planner2.Evaluate` over one rule; "no rule fired" ends the round |
| Intent origin | LLM tool call | `ts.AddIntent(..., "planner2")` |
| Worker | LLM round, CoreTool JSON dispatch | fixed argv, two gated calls (`Bash`, `ingest_bbot`) |
| Sandbox | optional (`ARTEX_SANDBOX=off` allowed) | mandatory, else intent blocked |
| Gate fallback for unmatched calls | judge or allow | same (not `ask` as ADR 0001 decided) |
| Mixed task | an LLM-origin intent under flag=1 still runs the LLM worker (origin check) | a planner2 intent under flag=0 runs the LLM worker with that payload |

## 4. Built vs not built

Built (on `feat/non-llm-scanner`, tests in `agent/planner_rule_engine_test.go`,
`agent/rule_worker_test.go`, `planner2/recon_rules_test.go`):

- B1. `planner2` package: `Rule`, `GraphState`, `Intent`, first-match `Evaluate`.
- B2. Rule `bbot-passive-subdoms` (passive subdomain sweep ported from `skills/bbot-recon/SKILL.md`).
- B3. Planner branch behind `ARTEX_RULE_ENGINE=1`: seed from operator-approved scope, de-dup by rule name, intent with origin `planner2`.
- B4. Rule worker: payload re-derivation, sandbox-only, gate on `Bash` and `ingest_bbot`, stale-output check, ingest error = failure.
- B5. `AssetStore.OperatorSeedDomains` (operator-approved, non-expanded, at most 2).

Not built / open gaps:

| # | Gap | Evidence | Source |
|---|---|---|---|
| G1 | Unmatched command is **allowed** when the fallback judge is off; ADR 0001 decided `ask` | `guard/guard.go:204-208`; judge default off `intercept/intercept.go:511` | security review |
| G2 | When the judge is enabled, an unmatched rule command triggers an LLM call (data to provider) | `server/intercept.go:37-55` | security review |
| G3 | No end-to-end run yet: no real runner, no real bbot execution | only unit tests exist | security review |
| G4 | One rule only; phases enumerate, vuln-probe, verify/report have none | `planner2/recon_rules.go` | security review |
| G5 | Rule mode idles until the operator adds exactly one approved domain scope (zero or two+ = no seed) | `agent/rule_worker.go:67-71` | security review |
| G6 | Rule mode is not model-free: the engine idles without a resolvable LLM profile for every agent key, and the planner needs open goals | `server/task_llm.go:762-779`, `server/engine.go:1110,1134`, `agent/planner.go:581-586` | this review, to test (U1) |
| G7 | bbot is installed in the panel image only, not in the worker image the sandbox uses; passive sources are outside the task egress allowlist | `Dockerfile:240-262` vs `Dockerfile.worker` (no bbot); [SANDBOX.md](../SANDBOX.md) egress policy | this review, to test (U2, U3) |
| G8 | Placeholders: `Workdir: "bbot-output"` and a fixed 10 min timeout | `planner2/recon_rules.go` TODOs | code |
| G9 | No per-task mode; the flag is process-wide, no UI indicator of mode | `os.Getenv` in `agent/rule_planner.go` (`ruleEngineOn`), `agent/rule_worker.go:38` | code |
| G10 | No A/B comparison harness between modes (ADR 0001 pre-mortem 1 relies on it) | none | ADR 0001 |

## 5. Unknowns and cheap tests

| # | Unknown | Test |
|---|---|---|
| U1 | Does rule mode run with no LLM profile configured? | Start a lab stack with `ARTEX_RULE_ENGINE=1` and no model profile, create a task with one approved domain; expect the planner to stay idle (confirms G6) |
| U2 | Is bbot on the worker image's PATH? | `docker run --rm artex-worker:local sh -c 'command -v bbot'` |
| U3 | Can bbot passive modules reach their sources through the egress proxy? | Run the rule against a lab domain; read `/app/data/egress-audit/<id>/egress.jsonl` for denied hosts |
| U4 | Does a seed-goal-only task (no goals role) satisfy `HasOpenGoal`? | Create a task with a seed goal and the flag set; check for a `planner2: queued` activity row |
| U5 | Does a default intercept rule match the bbot command (allow) or is it unmatched (G1 path)? | Run once with judge off; read `/api/intercept/history` for the call's `decided_by` |
