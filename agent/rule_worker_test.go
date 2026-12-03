package agent

import (
	"context"
	"errors"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/planner2"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

const ruleSeed = "rule-worker.example.com"

const ruleFixture = `{"type":"DNS_NAME","data":"a.rule-worker.example.com","host":"a.rule-worker.example.com","scope_distance":0,"module":"crt"}
{"type":"DNS_NAME","data":"rule-intel.example.net","host":"rule-intel.example.net","scope_distance":1,"module":"crt"}
`

// ruleProvider records every model call and fails it.
type ruleProvider struct{ calls int }

func (p *ruleProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.calls++
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("no model in this test"))
	}
}

func (p *ruleProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	return llm.Message{}, "", llm.Usage{}, errors.New("no model in this test")
}

type ruleHooks struct {
	deny   string // tool name to block
	names  []string
	inputs []string
}

func (h *ruleHooks) PreToolUse(_ context.Context, name string, input []byte) (bool, string, []byte) {
	h.names = append(h.names, name)
	h.inputs = append(h.inputs, string(input))
	return h.deny == name, "denied by test", nil
}
func (h *ruleHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}
func (h *ruleHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	return false, nil, ""
}

type ruleRunner struct {
	calls  int
	req    sandbox.ExecRequest
	resp   sandbox.ExecResponse
	runDir string
	output string // written to the run directory when non-empty
}

func (r *ruleRunner) Exec(_ context.Context, _ string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
	r.calls++
	r.req = req
	if r.output != "" {
		dir := filepath.Join(r.runDir, "bbot-output", "passive-subdoms")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return sandbox.ExecResponse{}, err
		}
		if err := os.WriteFile(filepath.Join(dir, "output.json"), []byte(r.output), 0o600); err != nil {
			return sandbox.ExecResponse{}, err
		}
	}
	return r.resp, nil
}

func TestRuleWorker(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	type env struct {
		ctx    context.Context
		w      *Worker
		prov   *ruleProvider
		hooks  *ruleHooks
		runner *ruleRunner
		taskID int64
		store  *db.ExplorationStore
		intent *db.Node
		acts   []db.Activity
	}
	setup := func(t *testing.T, mode string, tamper func([]string) []string) *env {
		t.Helper()
		t.Setenv("ARTEX_RULE_ENGINE", "1")
		task, err := d.CreateTaskWithOptions("rule_worker", ruleSeed, db.TaskCreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		cleanAssets := func() {
			_, _ = d.Exec(`DELETE FROM assets WHERE domain LIKE '%rule-worker.example.com' OR domain IN ('rule-intel.example.net','rule-outofscope.example.org') OR root_domain='rule-outofscope.example.org'`)
		}
		cleanAssets()
		t.Cleanup(func() { _ = d.DeleteTask(task.ID); cleanAssets() })
		if _, err := d.Assets().AddOperatorScope(task.ID, "subdomain", ruleSeed, ""); err != nil {
			t.Fatal(err)
		}
		rule, ok := planner2.Evaluate(planner2.GraphState{SeedDomain: ruleSeed}, planner2.ReconRules)
		if !ok {
			t.Fatal("no rule fired")
		}
		argv := rule.Argv
		if tamper != nil {
			argv = tamper(slices.Clone(argv))
		}
		store := d.Exploration(task.ExplorationID)
		id, err := store.AddIntent(map[string]any{"rule": "bbot-passive-subdoms", "skill": rule.Skill, "argv": argv, "workdir": rule.Workdir, "summary": "planner2"}, 0, nil, "planner2")
		if err != nil {
			t.Fatal(err)
		}
		intent, err := store.GetNode(id)
		if err != nil {
			t.Fatal(err)
		}

		base := t.TempDir()
		tid := strconv.FormatInt(task.ID, 10)
		taskDir := filepath.Join(base, "tasks", tid)
		runner := &ruleRunner{runDir: filepath.Join(taskDir, "i"+strconv.FormatInt(id, 10)), output: ruleFixture}
		prev := CurrentSandboxExecutor()
		SetSandboxExecutor(&SandboxExecutor{Mode: mode, Runner: runner})
		t.Cleanup(func() { SetSandboxExecutor(prev) })
		prov := &ruleProvider{}
		w := NewWorker(prov, "test", base, nil, 0, 1)
		w.SetProxy("http://127.0.0.1:18080", "/ca.pem")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		t.Cleanup(cancel)
		ctx = WithSandboxRunInfo(ctx, SandboxRunInfo{TaskID: tid, TaskDir: taskDir})
		return &env{ctx: ctx, w: w, prov: prov, hooks: &ruleHooks{}, runner: runner, taskID: task.ID, store: store, intent: intent}
	}
	run := func(e *env) (harness.TerminalReason, WriteCounts, error) {
		emit := func(a db.Activity) { e.acts = append(e.acts, a) }
		return e.w.Execute(e.ctx, "worker-1", e.taskID, d.Assets(), e.store, e.intent, e.hooks, emit, nil, nil)
	}
	refused := func(t *testing.T, e *env, want string, execs int) {
		t.Helper()
		reason, wrote, err := run(e)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if reason == harness.ReasonCompleted || wrote != (WriteCounts{}) {
			t.Fatalf("reason %q, wrote %+v on a failed run", reason, wrote)
		}
		if e.runner.calls != execs || e.prov.calls != 0 {
			t.Fatalf("runner calls %d (want %d), provider calls %d", e.runner.calls, execs, e.prov.calls)
		}
	}
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		if _, err := d.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("success", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		// A newer root_domain outside the approved scope must not become the seed.
		if _, err := d.Assets().UpsertRootDomain(db.UpsertRootDomainReq{Domain: "rule-outofscope.example.org", TaskID: e.taskID}); err != nil {
			t.Fatal(err)
		}
		reason, wrote, err := run(e)
		if err != nil || reason != harness.ReasonCompleted {
			t.Fatalf("reason %q, err %v", reason, err)
		}
		if wrote.Assets != 1 || wrote.Facts != 1 || wrote.Findings != 0 {
			t.Fatalf("wrote %+v, want 1 asset, 1 fact", wrote)
		}
		if e.prov.calls != 0 || e.runner.calls != 1 || !slices.Equal(e.hooks.names, []string{"Bash", "ingest_bbot"}) {
			t.Fatalf("provider %d, runner %d, gate %v", e.prov.calls, e.runner.calls, e.hooks.names)
		}
		var calls []string
		for _, a := range e.acts {
			if a.Kind == "tool_use" || a.Kind == "tool_result" {
				calls = append(calls, a.Kind+" "+a.Tool)
			}
		}
		if want := []string{"tool_use Bash", "tool_result Bash", "tool_use ingest_bbot", "tool_result ingest_bbot"}; !slices.Equal(calls, want) {
			t.Fatalf("activity %q, want %q", calls, want)
		}
		command := e.runner.req.Argv[2]
		if e.runner.req.Argv[0] != "bash" || !strings.HasPrefix(command, "bbot -s "+ruleSeed+" ") ||
			!strings.Contains(e.hooks.inputs[0], `"command":"`+command+`"`) {
			t.Fatalf("argv %q, gate input %s", e.runner.req.Argv, e.hooks.inputs[0])
		}
		if want := "/workspace/i" + strconv.FormatInt(e.intent.ID, 10); e.runner.req.Workdir != want {
			t.Fatalf("workdir %q, want %q", e.runner.req.Workdir, want)
		}
		// The same filtered env an LLM Bash call hands the runner.
		if want := sandbox.FilterPanelEnv(proxyEnv("http://127.0.0.1:18080", "/ca.pem")); !maps.Equal(e.runner.req.Env, want) || want["SSL_CERT_FILE"] != "/ca.pem" {
			t.Fatalf("env %q, want %q", e.runner.req.Env, want)
		}
	})
	t.Run("gate deny", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		e.hooks.deny = "Bash"
		refused(t, e, "Bash blocked", 0)
	})
	t.Run("ingest gate deny", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		e.hooks.deny = "ingest_bbot"
		refused(t, e, "ingest_bbot blocked", 1)
		var n int
		if err := d.QueryRow(`SELECT count(*) FROM assets WHERE domain='a.rule-worker.example.com'`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d assets written after a denied ingest (err %v)", n, err)
		}
	})
	t.Run("no approved scope", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		exec(t, `UPDATE task_scope SET approved_by_operator=false WHERE task_id=$1`, e.taskID)
		refused(t, e, "no operator-approved scope domain", 0)
	})
	t.Run("expanded scope", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		exec(t, `UPDATE task_scope SET expanded=true WHERE task_id=$1`, e.taskID)
		refused(t, e, "no operator-approved scope domain", 0)
	})
	t.Run("two approved domains", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		if _, err := d.Assets().AddOperatorScope(e.taskID, "subdomain", "second.rule-worker.example.com", ""); err != nil {
			t.Fatal(err)
		}
		refused(t, e, "ambiguous", 0)
	})
	t.Run("seed starting with dash", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		exec(t, `UPDATE task_scope SET domain='-rule-worker.example.com' WHERE task_id=$1`, e.taskID)
		refused(t, e, `starts with "-"`, 0)
	})
	t.Run("sandbox not required", func(t *testing.T) {
		refused(t, setup(t, "off", nil), "ARTEX_SANDBOX=required", 0)
	})
	t.Run("tampered argv", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, func(a []string) []string { return append(a, ";id") })
		refused(t, e, "does not match rule", 0)
		if len(e.hooks.names) != 0 {
			t.Fatal("a rejected payload reached the gate")
		}
	})
	t.Run("non-zero exit", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		e.runner.resp.ExitCode = 2
		refused(t, e, "exited with code 2", 1)
	})
	t.Run("timeout", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		e.runner.resp.TimedOut = true
		refused(t, e, "timed out", 1)
	})
	t.Run("missing output", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		e.runner.output = ""
		refused(t, e, "ingest:", 1)
	})
	t.Run("stale output", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		if _, err := e.runner.Exec(context.Background(), "", sandbox.ExecRequest{}); err != nil {
			t.Fatal(err)
		}
		e.runner.calls, e.runner.output = 0, ""
		refused(t, e, "was not written by this run", 1)
	})
	t.Run("flag unset", func(t *testing.T) {
		e := setup(t, sandbox.ModeRequired, nil)
		t.Setenv("ARTEX_RULE_ENGINE", "")
		_, _, _ = run(e)
		if e.prov.calls == 0 || e.runner.calls != 0 {
			t.Fatalf("provider calls %d, runner calls %d: want the LLM path", e.prov.calls, e.runner.calls)
		}
	})
}

func TestRuleIntentSelected(t *testing.T) {
	t.Setenv("ARTEX_RULE_ENGINE", "1")
	if !ruleIntentSelected(&db.Node{Origin: "planner2"}) || ruleIntentSelected(&db.Node{Origin: "planner"}) {
		t.Fatal("only a planner2-origin intent takes the rule path")
	}
}

func TestShellJoin(t *testing.T) {
	if got, want := shellJoin([]string{"bbot", "-s", "a'; id", ""}), `bbot -s 'a'\''; id' ''`; got != want {
		t.Fatalf("shellJoin = %s, want %s", got, want)
	}
}
