# 0002. Fork and upstream strategy: mirror main, merge-based fork branch, thin seams

Status: Accepted
Date: 2026-12-03

## Context

This repository is a fork (`origin` = `khilmiyahnurhadi/ARTEX`) of the community-maintained
`BaaRai/ARTEX` (AGPL-3.0). The owner wants to add and customise features, keep pulling
upstream with easy merges, and possibly contribute back.

Facts from the local clone at upstream `507309c9` (commands in
[docs/fork/upstream-strategy.md](../fork/upstream-strategy.md)):

- Upstream velocity: 878 non-merge commits in the last 30 days, 318 in the last 7
  (`git rev-list --count --no-merges --since=<date> 507309c9`).
- The fork delta (`git diff --stat 507309c9..HEAD`) is 12 files, +1103 lines; 4 are upstream
  files: `agent/planner.go` (+52), `db/task_scope.go` (+23), `agent/worker.go` (+3),
  `.gitignore` (+3). The two agent files each changed in about 40 upstream commits in the last
  30 days; the patched `planOnce` region was edited 5 times in November.
- Fork code calls unexported `agent` internals, and its hooks sit inside function bodies, so
  it cannot live out of tree today.
- No `upstream` remote is configured; `main` equals `origin/main` equals `507309c9`.
- Upstream PR rules (CONTRIBUTING.md): at most 7 open PRs, ≤2,500 lines / 15 files per PR,
  security/DB changes small, no CLA or DCO stated.
- The fork's dual mode is [ADR 0001](0001-deterministic-planner-worker.md); its open gaps are
  listed in [docs/fork/architecture.md section 4](../fork/architecture.md#4-built-vs-not-built).

## Decision

1. `main` is a fast-forward-only mirror of `upstream/main`. No fork commit ever lands on it.
2. `fork/main` is the integration branch (and the fork's GitHub default). Upstream enters it
   only by `git merge --no-ff main`, weekly and before each new feature branch. No rebase of
   `fork/main`, no force-push.
3. Fork features branch from `fork/main` as `feat/*`; upstream contributions branch from
   `main` as `up/*` and contain no fork-only files.
4. Fork code goes in new files or packages. An upstream file gets at most a one-call hook at
   function entry. Next slice: move the `planOnce` block into `agent/rule_planner.go`, move
   `OperatorSeedDomains` into a new `db/` file, move `.handoff/` to `.git/info/exclude`
   (target: ≤10 changed lines in upstream files).
5. Never change the Go module path, upstream docs, Dockerfiles or compose files; use fork
   overlays (`docker-compose.fork.yml`, a worker image built `FROM artex-worker:local`).
6. First upstream PR to attempt: a neutral planner/worker strategy seam. If accepted, the
   fork's upstream-file delta becomes zero and option C below becomes reachable.
7. `remote set-url --push upstream no-push` and `rerere.enabled true` are part of setup.

## Options considered

| Option | Pros | Cons | Cost | Risk |
|---|---|---|---|---|
| **A. Mirror `main` + merge-based `fork/main` + thin seams (chosen)** | Conflicts resolved once per sync; history never rewritten; clean base for `up/*` PRs; works with today's in-function hooks | Merge commits in history; fork delta must be policed (seam rule) or it grows | Estimate, untested: 1-2 h per weekly sync at current seam size, less after the seam slice (measure with U5 in upstream-strategy.md) | Medium: planner region churn; drops to low after seams |
| B. Rebase patch stack on `upstream/main` each sync | Linear history; fork delta always visible as a patch list; easy to cherry-pick upstream | Every fork commit replayed each sync, at ~300 upstream commits a week; force-push breaks worktrees and open fork PRs; against owner rule on rewriting commits | Grows with each fork commit | High once the fork has more than a handful of commits |
| C. Out-of-tree extension (separate module importing upstream via `go.mod`) | Zero textual conflicts; upstream used as a library version | Not possible today: fork uses unexported `agent` symbols and needs hooks inside `planOnce`/`execute`; needs an upstream plugin seam first | Low after the seam exists; blocked before | Blocked until upstream accepts a seam PR |

## Consequences

Positive
- Upstream fixes (many are security fixes in `agent/`, `intercept/`, `guard/`) reach the fork
  within a week.
- Every upstream file the fork touches is listed and counted; a sync preview command shows
  which upstream commits hit them.
- Contributions start from pure upstream, so fork-only content cannot leak into a PR by
  default.

Negative
- Weekly sync is a standing chore for a single owner; skipped weeks compound (about 300
  commits a week).
- Compile coupling to unexported internals remains even with thin seams; breaks surface at
  build time on sync.
- The fork does not get upstream release images: `docker-compose.ghcr.yml` pulls
  `ghcr.io/baarai/*` without fork code, so the fork must build its own images.
- AGPL section 13: if anyone other than the owner uses the fork over a network, the fork must
  offer its source; today the UI and update check point at upstream.

## Pre-mortem

It is 2027-12 and the strategy failed:

1. **Sync stopped.** Syncs slipped to monthly, each merge had 1,000+ commits and a dozen
   conflicts, and the fork froze on an old upstream with missing security fixes.
   - Early signal: `git rev-list --count fork/main..upstream/main` above 500, or two missed
     weekly syncs in a row.
   - Mitigation: sync is a recurring calendar item with a 1-hour budget; above the budget,
     stop and land the seam slice first. Revisit trigger: average sync over 3 hours for a month.
2. **Seams eroded.** New fork features edited upstream files directly; the upstream-file
   delta grew from 81 lines to thousands and every sync conflicted.
   - Early signal: `git diff --numstat main...fork/main --diff-filter=M` total above 100 lines,
     or a new upstream file appearing in that list.
   - Mitigation: review gate on fork PRs checks that list; any growth needs a written reason.
3. **Upstream diverged under the seam.** Upstream refactored planner/worker (new loop,
   renamed `execute`, different intent shape), so the hooks and `rule_worker.go` no longer fit
   and the dual mode broke silently or by compile error.
   - Early signal: upstream commits touching `agent/planner.go` signatures or
     `db.ExplorationStore.AddIntent`; fork rule tests failing after a sync.
   - Mitigation: get the strategy seam accepted upstream (decision 6) so upstream owns the
     interface; revisit trigger: two consecutive syncs that need a rewrite of fork hooks.

## Diagram

```mermaid
flowchart LR
    UP["upstream BaaRai/ARTEX main"]
    M["main (mirror)"]
    FM["fork/main (integration)"]
    F["feat/* (fork features)"]
    U["up/* (upstream PRs)"]
    O["origin khilmiyahnurhadi/ARTEX"]
    UP -->|"fetch + ff-only, weekly"| M
    M -->|"merge --no-ff, weekly"| FM
    FM -->|"branch"| F
    F -->|"merge --no-ff"| FM
    M -->|"branch, no fork files"| U
    U -->|"pull request"| UP
    M -->|"push"| O
    FM -->|"push"| O
```

## Sources

- [docs/fork/upstream-strategy.md](../fork/upstream-strategy.md): commands, counts, seams, AGPL checklist
- [docs/fork/architecture.md](../fork/architecture.md): component map, dual mode, gaps
- [ADR 0001](0001-deterministic-planner-worker.md)
- `CONTRIBUTING.md`, `LICENSE`, `go.mod`, `docker-compose.ghcr.yml`, `.github/workflows/release.yml`, `update.sh`
