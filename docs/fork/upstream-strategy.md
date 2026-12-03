# Fork and upstream strategy

Decision record: [ADR 0002](../adr/0002-fork-and-upstream-strategy.md) (Accepted).
Goal: add fork features, keep merging upstream `BaaRai/ARTEX` with little effort, and keep
the option to send changes back upstream.

All numbers below come from the local clone at upstream commit `507309c9` (2026-12-03). No
fetch was done, so upstream may already be ahead. Each number has the command that produced
it; re-run after every sync.

## 1. Remotes

| Remote | URL | Use |
|---|---|---|
| `origin` | `https://github.com/khilmiyahnurhadi/ARTEX.git` | the fork; push target |
| `upstream` (not configured yet) | `https://github.com/BaaRai/ARTEX.git` | fetch only |

One-time setup (not run by this review):

```bash
git -C ~/labs-local/ARTEX remote add upstream https://github.com/BaaRai/ARTEX.git
git -C ~/labs-local/ARTEX remote set-url --push upstream no-push   # fetch-only: a push fails
git -C ~/labs-local/ARTEX config rerere.enabled true               # reuse recorded conflict fixes
git -C ~/labs-local/ARTEX config merge.conflictStyle zdiff3
```

Note: upstream itself is a community continuation of `Autumn-27/ARTEX` (README.md:1138) and
depends on a second fork, `BaaRai/Norma` (`go.mod:83` replace). Do not add `Autumn-27` as a
remote; follow `BaaRai` only.

## 2. Branch model

| Branch | Content | Rule |
|---|---|---|
| `main` | exact mirror of `upstream/main` | fast-forward only, never a fork commit. Already true: `main` = `origin/main` = `507309c9` |
| `fork/main` | `main` + all accepted fork work | the fork's integration branch and GitHub default branch; upstream enters only by merge |
| `feat/<name>` | one fork feature | branches from `fork/main`, merges back with `--no-ff` |
| `up/<topic>` | a change meant for upstream | branches from `main`, contains no fork-only file |

`feat/non-llm-scanner` becomes the first merge into `fork/main` (it already sits directly on
`main`, so the merge is clean).

## 3. Merge, not rebase

Recommendation: **merge** upstream into `fork/main`; do not rebase the fork onto upstream.

| | Merge (`fork/main` ← `main`) | Rebase fork commits onto `upstream/main` |
|---|---|---|
| History | true record of each sync; fork commits keep their SHAs | rewritten each sync; force-push to `origin` |
| Conflict work | each conflict resolved once per sync | every fork commit replayed each sync; the same hunk can conflict once per commit |
| Collaborators, worktrees, open PRs in the fork | unaffected | broken by each force-push |
| Upstream PRs | built separately on `up/*` from `main` | patch stack looks clean, but still carries fork-only files |
| Owner rule "do not rewrite old commits unless asked" | complies | conflicts |

Rebase is used only on short-lived `up/*` branches before a PR, never on `fork/main`.

## 4. Sync procedure and cadence

Cadence: **weekly**, plus before starting any new `feat/*` branch and before any upstream PR.
Reason: upstream moves fast (section 6), and the planner region the fork patches was edited 5
times in November.

```bash
# 1. fetch
git -C ~/labs-local/ARTEX fetch upstream --prune

# 2. advance the mirror
git -C ~/labs-local/ARTEX switch main
git -C ~/labs-local/ARTEX merge --ff-only upstream/main
git -C ~/labs-local/ARTEX push origin main

# 3. preview what will hit fork code
git -C ~/labs-local/ARTEX log --oneline --no-merges ORIG_HEAD..main -- agent/planner.go agent/worker.go db/task_scope.go .gitignore
git -C ~/labs-local/ARTEX diff --stat ORIG_HEAD..main -- agent/sandbox.go agent/bbot_ingest_tool.go guard/ intercept/

# 4. merge into the integration branch
git -C ~/labs-local/ARTEX switch fork/main
git -C ~/labs-local/ARTEX merge --no-ff main -m "sync: upstream main <short-sha>"

# 5. gate (must pass before push)
go build ./...
go vet ./...
go test ./planner2/... 
go test ./agent/ -run 'TestPlannerRuleEngine|TestRuleWorker|TestRuleIntentSelected|TestShellJoin'
scripts/verify.sh          # full upstream CI parity; needs PostgreSQL for db-backed tests

# 6. publish
git -C ~/labs-local/ARTEX push origin fork/main
```

If step 4 conflicts: resolve, then confirm the fork delta did not grow by accident:
`git diff --stat main...fork/main` should list only fork files and the seams in section 5.

## 5. Seams: keep upstream files almost untouched

### 5.1 Upstream files the fork modifies today

Command: `git diff --name-status 507309c9..HEAD` (M = modified upstream file) and
`git diff --numstat 507309c9..HEAD`.

| File | Lines added | Where | Upstream commits, all time | Last 30 days | Commits touching the patched region |
|---|---|---|---|---|---|
| `agent/planner.go` | 52 (incl. 2 import lines) | `planOnce`, lines 589-638 | 80 | 41 | 9 total, 5 in Nov (lines 560-600) |
| `agent/worker.go` | 3 | `execute`, lines 566-568 | 93 | 40 | 9 total, 5 since 2026-11-17 (lines 560-575) |
| `db/task_scope.go` | 23 | new method after `AddOperatorScope`, lines 190-211 | 21 | 12 | 4 total, 2 since 2026-11-30 (lines 180-195) |
| `.gitignore` | 3 | end of file (`.handoff/`) | 17 | 4 | end-of-file appends conflict whenever upstream also appends |

Commands behind the numbers (run against `507309c9`; `--since` is committer date):

```bash
git rev-list --count --no-merges 507309c9 -- agent/planner.go                      # 80
git rev-list --count --no-merges --since=2026-11-03 507309c9 -- agent/planner.go   # 41
git rev-list --count --no-merges 507309c9 -- agent/worker.go                       # 93
git rev-list --count --no-merges --since=2026-11-03 507309c9 -- agent/worker.go    # 40
git rev-list --count --no-merges 507309c9 -- db/task_scope.go                      # 21
git rev-list --count --no-merges --since=2026-11-03 507309c9 -- db/task_scope.go   # 12
git rev-list --count --no-merges 507309c9 -- .gitignore                            # 17
git rev-list --count --no-merges --since=2026-11-03 507309c9 -- .gitignore         # 4
git log -s --no-merges --format='%h %cs %s' -L 560,600:agent/planner.go 507309c9   # 9 commits
git log -s --no-merges --format='%h %cs %s' -L 560,575:agent/worker.go 507309c9    # 9 commits
git log -s --no-merges --format='%h %cs %s' -L 180,195:db/task_scope.go 507309c9   # 4 commits
```

Fork-new files (no textual conflict possible, but compile-coupled to upstream internals):
`agent/rule_worker.go`, `agent/rule_worker_test.go`, `agent/planner_rule_engine_test.go`,
`planner2/*`, `docs/adr/0001-*`. `rule_worker.go` calls unexported `agent` symbols
(`NewToolSet`, `ensureRunDir`, `containerWorkdir`, `clampMaxDuration`,
`formatSandboxExecResult`, `proxyEnv`, `ingestBbot`, `SandboxRunInfoFromContext`). Files that
define them changed in 13 commits in 30 days:
`git rev-list --count --no-merges --since=2026-11-03 507309c9 -- agent/sandbox.go agent/bbot_ingest_tool.go agent/bbot_ingest.go agent/runinfo.go`.
The gate it relies on (`guard/guard.go`, `intercept/intercept.go`) changed in 29:
`git rev-list --count --no-merges --since=2026-11-03 507309c9 -- guard/guard.go intercept/intercept.go`.

### 5.2 Shrink the seams (next fork slice)

Target: under 10 changed lines in upstream files, every one a single call.

| Today | Move to | Upstream lines left |
|---|---|---|
| 52-line block in `planOnce` + `os`, `planner2` imports | new `agent/rule_planner.go` with `func (p *Planner) planRuleRound(...) (bool, string, error)`; `planOnce` keeps `if ruleEngineOn() { return p.planRuleRound(ctx, taskID, as, ts, emit) }` | 3 |
| 3-line dispatch in `execute` | keep as is | 3 |
| `OperatorSeedDomains` in `db/task_scope.go` | new file `db/operator_seed_domains.go`, same package | 0 |
| `.handoff/` in `.gitignore` | `.git/info/exclude` (local, not versioned) | 0 |

Rules for new fork code:

- Never change the module path `github.com/Autumn-27/artex` (it would touch every import in
  every file and conflict on each sync).
- New behaviour goes in new files or new packages; an upstream file gets at most a one-call
  hook, placed at the top of a function (hunks at function entry survive edits below them).
- No edits to upstream docs (`docs/*.md`, `README.md`, `CHANGELOG.md`); fork docs live in
  `docs/fork/` and `docs/adr/`.
- No edits to upstream Dockerfiles or compose files: use a fork overlay
  (`docker-compose.fork.yml`, `Dockerfile.worker.fork` built `FROM artex-worker:local`) for
  needs such as G7 (bbot in the worker image).
- Upstream `db/migrations/*.sql` are numbered; a fork migration with the next number will
  collide. If the fork ever needs schema changes, propose them upstream or name them so they
  sort after any plausible upstream number (unknown U4).

### 5.3 Extension points that need no upstream edit

| Need | Extension point | Path |
|---|---|---|
| New rule (same phase) | append to `planner2.ReconRules` | `planner2/recon_rules.go` |
| New phase or rule table | new `planner2/<phase>_rules.go`; planner hook selects tables | `planner2/` |
| New skill for the LLM path | new `skills/<name>/SKILL.md` (loaded from `SkillDir()`) | `skills/`, `config` |
| New output parser for a rule | new file in `agent/` next to `bbot_ingest.go` | `agent/` |
| Approval policy | intercept rules via API/UI (`/api/tasks/{id}/intercept-rules`), settings, not code | `server/intercept.go` |
| Traffic manipulation | rewrite rules and hooks (data) | [traffic-rewrite-rules.md](../traffic-rewrite-rules.md), [traffic-tamper-hooks.md](../traffic-tamper-hooks.md) |
| Tools via MCP | configured MCP servers | `mcphttp/` |
| Notifications | configured channels | `notify/` |
| Deployment | compose override file | `docker-compose.*.yml` pattern |

## 6. Upstream velocity

| Window | Commits | Command |
|---|---|---|
| all history (root commit 2026-07-26) | 2030 (merges included) | `git rev-list --count 507309c9` |
| last 30 days | 878 | `git rev-list --count --no-merges --since=2026-11-03 507309c9` |
| last 7 days | 318 | `git rev-list --count --no-merges --since=2026-11-26 507309c9` |

At roughly 45 commits per day, a fork that skips a month inherits about 900 commits in one
merge. Weekly sync keeps each merge near 300 commits.

## 7. Preparing upstreamable PRs

Upstream limits (CONTRIBUTING.md): at most 7 open PRs per contributor, one focused change per
PR, aim for at most 2,500 changed lines and 15 files, security, concurrency and database
changes small, a description with problem, behaviour change and tests, provider support
generic. No CLA or DCO sign-off appears in `CONTRIBUTING.md` or
`.github/pull_request_template.md`.

Procedure:

```bash
git -C ~/labs-local/ARTEX fetch upstream
git -C ~/labs-local/ARTEX switch -c up/<topic> upstream/main
git -C ~/labs-local/ARTEX cherry-pick -x <fork-commit>     # or re-apply by hand
git -C ~/labs-local/ARTEX diff --stat upstream/main...HEAD   # within 2,500 lines / 15 files
git -C ~/labs-local/ARTEX diff --name-only upstream/main...HEAD
```

Checklist before opening the PR:

- `git diff --name-only upstream/main...HEAD` lists no `docs/fork/`, no `docs/adr/`, no
  `.handoff/`, no fork overlay files.
- Commit messages and comments do not cite fork ADRs ("ADR 0001 slice 3"); upstream cites
  its own decisions as ADR-001..003 in `docs/ARCHITECTURE.md`.
- Behaviour that only the fork wants stays off by default and is named generically.
- `scripts/verify.sh` passes on the branch.

Best first candidates, smallest first: (1) a neutral planner/worker strategy seam (interface
plus registration, no rule engine) so the fork's hooks become zero upstream lines; (2) the
`ask` default for unmatched calls as an opt-in setting (gap G1); (3) `planner2` itself only if
upstream maintainers want a model-free mode. If (1) is accepted, the fork's conflict surface
drops to new files only.

## 8. AGPL-3.0 obligations to confirm

| Obligation | Applies when | Action to confirm |
|---|---|---|
| Keep `LICENSE` and copyright notices; license the fork AGPL-3.0 (sections 4, 5c) | always | keep `LICENSE` unmodified; new files carry no conflicting header |
| Mark modified files with a notice and date (section 5a) | conveying modified source | confirm whether git history plus `docs/fork/upstream-strategy.md` section 5.1 is enough, or add a short notice in a fork `NOTICE` file |
| Offer Corresponding Source to remote network users of a modified version (section 13) | anyone other than the owner uses the fork's web UI over a network | the UI does not point to the fork's source; `server/update_check.go:18` points to BaaRai releases. Add a source link in a fork overlay before giving others access |
| Third-party AGPL components (bbot, `Dockerfile:232`) | distributing images | already AGPL in upstream image; a fork worker image with bbot inherits the same notice duty |
| Upstream accepts contributions under AGPL-3.0 inbound=outbound | sending PRs | confirm no CLA appears later in the PR flow |

## 9. Where the conflict risk is

1. `agent/planner.go` `planOnce` region: 41 commits in 30 days on the file, 5 in the patched
   region in November. Highest textual risk until the seam in 5.2 lands.
2. `agent/worker.go` `execute` signature: the 3-line hook passes 11 arguments; any signature
   change upstream breaks the call (compile error, not a silent bug).
3. Unexported `agent` internals used by `rule_worker.go`: compile breaks, not textual
   conflicts; caught by step 5 of the sync gate.
4. Gate semantics in `guard/guard.go`/`intercept/`: a behaviour change (for example a new
   default rule matching `bbot`) changes rule-mode outcomes without any conflict. Covered
   only by an end-to-end lab run (gap G3).
5. Release and deploy files: `docker-compose.ghcr.yml` pulls `ghcr.io/baarai/*` images, which
   contain no fork code; `.github/workflows/release.yml` publishes to `ghcr.io/baarai`;
   `update.sh:82-83` suggests `git reset --hard origin/main`, which on this fork would drop
   `fork/main` work if run on the wrong branch. Deploy the fork from a source build of
   `fork/main` only, and keep fork Actions disabled until a fork release workflow exists.
6. `docs/adr/` numbering: if upstream later adds `docs/adr/0001-*.md`, names collide. Fallback:
   move fork ADRs to `docs/fork/adr/` in one commit.

## 10. Unknowns and how to test

| # | Unknown | Test |
|---|---|---|
| U1 | How far upstream is ahead of `507309c9` | after adding the remote: `git rev-list --count main..upstream/main` |
| U2 | Whether upstream accepts a strategy seam PR | open one issue describing the seam (no code) and read the answer |
| U3 | Whether fork Actions are enabled on GitHub | check the fork's Actions settings page; expect disabled |
| U4 | Upstream migration numbering pace | `git log --oneline --no-merges --since=2026-11-03 upstream/main -- db/migrations` |
| U5 | Real merge cost of a week of upstream | first sync: count conflicted files (`git diff --name-only --diff-filter=U`) and time spent; revisit cadence after 4 syncs |
| U6 | Whether section 5a notice needs more than git history | owner decision; ask counsel if the fork is offered to third parties |
