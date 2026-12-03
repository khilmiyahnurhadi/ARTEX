package agent

// The rule-engine worker (ADR 0001 slice 3): a planner2-origin intent runs as one
// fixed command, with no LLM call. It keeps the three controls of an LLM Bash
// call: the PreToolUse gate on the same tool name and input, execution in the
// task sandbox only, and the recording-proxy environment. The ingest of its
// output passes the same gate as an ingest_bbot call.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/planner2"
	"github.com/Autumn-27/norma/harness"
	actool "github.com/Autumn-27/norma/tool"
)

const (
	ruleEngineOrigin = "planner2"
	// ruleBashMaxTimeout is the Bash tool's own ceiling on timeout_ms.
	ruleBashMaxTimeout = 10 * time.Minute
)

// ruleIntentSelected reports whether intent is run by the rule engine.
func ruleIntentSelected(intent *db.Node) bool {
	return os.Getenv("ARTEX_RULE_ENGINE") == "1" && intent != nil && intent.Origin == ruleEngineOrigin
}

var shellPlainArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellJoin renders argv as the one bash command line that runs exactly argv.
func shellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if shellPlainArg.MatchString(a) {
			out[i] = a
		} else {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

// ruleSeedDomain is the seed of the planner's and the worker's rule commands: the
// task's single operator-approved scope domain. Assets are not consulted, since
// an upsert can create a root_domain that is out of scope.
func ruleSeedDomain(as *db.AssetStore, taskID int64) (string, error) {
	if as == nil {
		return "", errors.New("no asset store")
	}
	domains, err := as.OperatorSeedDomains(taskID)
	if err != nil {
		return "", fmt.Errorf("seed domain query: %w", err)
	}
	switch {
	case len(domains) == 0:
		return "", errors.New("task has no operator-approved scope domain")
	case len(domains) > 1:
		return "", errors.New("task has more than one operator-approved scope domain: the seed is ambiguous")
	case strings.HasPrefix(domains[0], "-"):
		return "", fmt.Errorf("seed domain %q starts with \"-\"", domains[0])
	}
	return domains[0], nil
}

// resolveRuleIntent rebuilds the command from the rule table and the task's seed
// domain. The stored payload only names the rule: a payload whose skill, argv or
// workdir differs from the rebuilt one is rejected.
func resolveRuleIntent(taskID int64, as *db.AssetStore, intent *db.Node) (planner2.Intent, error) {
	var none planner2.Intent
	var p struct {
		Rule    string   `json:"rule"`
		Skill   string   `json:"skill"`
		Argv    []string `json:"argv"`
		Workdir string   `json:"workdir"`
	}
	if err := json.Unmarshal(intent.Payload, &p); err != nil {
		return none, fmt.Errorf("intent payload: %w", err)
	}
	i := slices.IndexFunc(planner2.ReconRules, func(r planner2.Rule) bool { return r.Name == p.Rule })
	if i < 0 {
		return none, fmt.Errorf("unknown rule %q", p.Rule)
	}
	seed, err := ruleSeedDomain(as, taskID)
	if err != nil {
		return none, err
	}
	want, ok := planner2.ReconRules[i].Action(planner2.GraphState{SeedDomain: seed})
	if !ok {
		return none, fmt.Errorf("rule %q built no command", p.Rule)
	}
	if p.Skill != want.Skill || p.Workdir != want.Workdir || !slices.Equal(p.Argv, want.Argv) {
		return none, fmt.Errorf("intent payload does not match rule %q for the task's seed domain", p.Rule)
	}
	return want, nil
}

// ruleOutputPath is bbot's output.json relative to the run directory:
// <-o>/<-n>/output.json (skills/bbot-recon/SKILL.md).
func ruleOutputPath(in planner2.Intent) (string, error) {
	n := slices.Index(in.Argv, "-n")
	if in.Skill != "bbot-recon" || n < 0 || n+1 >= len(in.Argv) {
		return "", fmt.Errorf("no output parser for skill %q", in.Skill)
	}
	return filepath.Join(in.Workdir, in.Argv[n+1], "output.json"), nil
}

// executeRuleIntent runs one planner2 intent. Every failure returns an error, so
// the engine marks the intent blocked.
func (w *Worker) executeRuleIntent(ctx context.Context, name string, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, intent *db.Node, hooks harness.HookRunner, emit func(db.Activity), enr EnrichTrigger, notifyFinding func(int64, string), message string) (harness.TerminalReason, WriteCounts, error) {
	tsx := NewToolSet(ts, name)
	tsx.SetTaskID(taskID)
	tsx.SetStatefulGuard(intercept.StatefulGuardFromContext(ctx))
	tsx.SetCoverageEnabled(coverageOn(as, taskID))
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetWorkBase(w.workDir)
	tsx.SetOwnerNode(intent.ID)
	tsx.SetEnrich(enr)
	tsx.SetNotifyFinding(notifyFinding)

	intentID := intent.ID
	record := func(r db.Activity) {
		if emit != nil {
			r.NodeID, r.Worker = &intentID, name
			emit(r)
		}
	}
	fail := func(err error) (harness.TerminalReason, WriteCounts, error) {
		err = fmt.Errorf("rule engine: %w", err)
		record(db.Activity{Kind: "result", IsError: true, Summary: firstLine(err.Error(), 200), Detail: err.Error()})
		return "", tsx.Writes(), err
	}

	if message != "" {
		return fail(errors.New("a rule-engine intent takes no chat message"))
	}
	if !SandboxRequired() {
		return fail(errors.New("ARTEX_SANDBOX=required is needed: rule commands never run locally"))
	}
	info, ok := SandboxRunInfoFromContext(ctx)
	if !ok {
		return fail(errors.New("no task sandbox run info in context"))
	}
	if hooks == nil {
		return fail(errors.New("no tool-call gate for this run"))
	}
	rule, err := resolveRuleIntent(taskID, as, intent)
	if err != nil {
		return fail(err)
	}
	outPath, err := ruleOutputPath(rule)
	if err != nil {
		return fail(err)
	}
	runDir := ensureRunDir(w.workDir, taskID, intent.ID)
	// containerWorkdir falls back to the workspace root for a directory outside the
	// task directory; the command would then write where the ingest does not read.
	if containerWorkdir(info.TaskDir, runDir) == "/workspace" {
		return fail(fmt.Errorf("run directory %s is not inside the sandbox task directory %s", runDir, info.TaskDir))
	}

	timeout := min(rule.Timeout, ruleBashMaxTimeout)
	if w.runTimeout > 0 {
		timeout = min(timeout, w.runTimeout)
	}
	timeout, _ = clampMaxDuration(taskClockFrom(ctx).DeadlineUnix, timeout)
	timeoutMS := int(timeout.Milliseconds())
	command := shellJoin(rule.Argv)
	input, err := json.Marshal(map[string]any{"command": command, "timeout_ms": timeoutMS})
	if err != nil {
		return fail(err)
	}

	// The gate runs with the context an LLM Bash call has: review directory and an
	// audit trace that ties an approval record to this call and its result. An
	// "ask" decision waits for the operator inside PreToolUse.
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts), IntentID: intent.ID})
	ctx = intercept.WithReviewContext(ctx, runDir, intercept.ReviewBackground{})
	ctx, trace := intercept.WithTrace(ctx, nodeSummary(intent), nil)
	defer trace.Finish()
	spillDir := TaskToolOutputDir(w.workDir, taskID, runDir)
	hooks = SpillHooks(hooks, spillDir)

	// gate records one tool call and passes it through PreToolUse. toolResult
	// closes the call's activity and trace; on an error the call must not run.
	gate := func(tool string, input []byte) (callID string, toolResult func(string, bool), err error) {
		callID = "rule-" + rand.Text()
		trace.Start(callID, tool, input)
		record(db.Activity{Kind: "tool_use", Tool: tool, ToolUseID: callID, Summary: tool + " " + firstLine(string(input), 200), Detail: string(input)})
		toolResult = func(out string, isError bool) {
			trace.Complete(callID, out, isError)
			record(db.Activity{Kind: "tool_result", Tool: tool, ToolUseID: callID, IsError: isError, Summary: firstLine(out, 200), Detail: out})
		}
		block, msg, updated := hooks.PreToolUse(ctx, tool, input)
		if !block && len(updated) > 0 && string(updated) != string(input) {
			block, msg = true, "the gate rewrote the input of a fixed rule call"
		}
		if block {
			toolResult("Blocked by hook: "+msg, true)
			return callID, toolResult, fmt.Errorf("%s blocked: %s", tool, msg)
		}
		if err := ctx.Err(); err != nil {
			toolResult(err.Error(), true)
			return callID, toolResult, err
		}
		return callID, toolResult, nil
	}

	callID, toolResult, err := gate("Bash", input)
	if err != nil {
		return fail(err)
	}

	// An output file left by an earlier run of this intent must not pass for this
	// run's output.
	fullOut := filepath.Join(runDir, outPath)
	before, err := os.Lstat(fullOut)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		toolResult(err.Error(), true)
		return fail(err)
	}

	resp, err := ExecInSandbox(ctx, []string{"bash", "-c", command}, runDir, timeoutMS, proxyEnv(w.proxyAddr, w.proxyCACert))
	if err != nil {
		toolResult("sandbox execution failed: "+err.Error(), true)
		return fail(fmt.Errorf("sandbox execution: %w", err))
	}
	res := formatSandboxExecResult(resp, &actool.ToolContext{WorkingDir: runDir, OutputDir: spillDir, ToolUseID: callID})
	raw, _ := json.Marshal(res.Flatten())
	hooks.PostToolUse(ctx, "Bash", input, raw, res.IsError)
	toolResult(res.Flatten(), res.IsError)
	if resp.TimedOut {
		return fail(fmt.Errorf("command timed out (exit code %d)", resp.ExitCode))
	}
	if resp.ExitCode != 0 {
		return fail(fmt.Errorf("command exited with code %d", resp.ExitCode))
	}
	if after, err := os.Lstat(fullOut); err == nil && before != nil &&
		os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) {
		return fail(fmt.Errorf("%s was not written by this run", outPath))
	}

	ingestIn, err := json.Marshal(map[string]string{"path": outPath})
	if err != nil {
		return fail(err)
	}
	_, ingestResult, err := gate("ingest_bbot", ingestIn)
	if err != nil {
		return fail(err)
	}
	ingested, err := tsx.ingestBbot().Call(ctx, ingestIn, &actool.ToolContext{WorkingDir: runDir})
	if err != nil {
		ingestResult(err.Error(), true)
		return fail(fmt.Errorf("ingest: %w", err))
	}
	summary := ingested.Flatten()
	ingestRaw, _ := json.Marshal(summary)
	hooks.PostToolUse(ctx, "ingest_bbot", ingestIn, ingestRaw, ingested.IsError)
	ingestResult(summary, ingested.IsError)
	if ingested.IsError {
		return fail(fmt.Errorf("ingest: %s", summary))
	}
	var out struct {
		Assets struct {
			Errors []json.RawMessage `json:"errors"`
		} `json:"assets"`
		FactErrors map[string]string `json:"fact_errors"`
	}
	if err := json.Unmarshal([]byte(summary), &out); err != nil {
		return fail(fmt.Errorf("ingest result: %w", err))
	}
	if len(out.Assets.Errors) > 0 || len(out.FactErrors) > 0 {
		return fail(fmt.Errorf("ingest was incomplete: %s", summary))
	}
	record(db.Activity{Kind: "result", Summary: "rule engine: " + rule.Skill + " ingested", Detail: summary})
	return harness.ReasonCompleted, tsx.Writes(), nil
}
