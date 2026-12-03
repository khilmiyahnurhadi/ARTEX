package agent

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// ruleEngineProbeProvider fails the test if the LLM is ever called: the
// ARTEX_RULE_ENGINE=1 path must short-circuit planOnce before any LLM round.
type ruleEngineProbeProvider struct {
	t *testing.T
}

func (p *ruleEngineProbeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.t.Fatal("planner2 rule-engine path must not call the LLM provider")
	return llm.Message{}, "", llm.Usage{}, nil
}
func (p *ruleEngineProbeProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, context.Canceled) }
}

func TestPlannerRuleEngine(t *testing.T) {
	t.Setenv("ARTEX_RULE_ENGINE", "1")

	d := testDB(t)
	t.Cleanup(func() { d.Close() })
	task, err := d.CreateTask("Recon seed.example.com", "Enumerate subdomains of seed.example.com", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	ts := d.Exploration(task.ExplorationID)
	as := d.Assets()
	// A newer root_domain asset outside the scope must never be queued as the seed.
	if _, err := as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: "outofscope.example.org", TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE domain='outofscope.example.org'`) })

	provider := &ruleEngineProbeProvider{t: t}
	p := NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 4)
	p.SetNonStreaming(func() bool { return true })

	noIntent := func(t *testing.T) {
		t.Helper()
		_, reason, err := p.planOnce(t.Context(), task.ID, as, ts, "Enumerate subdomains of seed.example.com", nil, nil, nil)
		if err != nil || reason != "planner2: no rule fired" {
			t.Fatalf("reason=%q err=%v, want no rule fired", reason, err)
		}
		if intents, err := ts.ListByKind("intent", 0); err != nil || len(intents) != 0 {
			t.Fatalf("%d intents queued (err %v), want none", len(intents), err)
		}
	}
	scope := func(t *testing.T, domain string) {
		t.Helper()
		if _, err := as.AddOperatorScope(task.ID, "subdomain", domain, ""); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("no approved scope queues nothing", noIntent)

	t.Run("two approved domains queue nothing", func(t *testing.T) {
		scope(t, "seed.example.com")
		scope(t, "other.example.com")
		noIntent(t)
		if _, err := d.Exec(`DELETE FROM task_scope WHERE task_id=$1 AND domain='other.example.com'`, task.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fires rule and queues intent", func(t *testing.T) {
		met, reason, err := p.planOnce(t.Context(), task.ID, as, ts, "Enumerate subdomains of seed.example.com", nil, nil, nil)
		if err != nil {
			t.Fatalf("planOnce error: %v", err)
		}
		if met {
			t.Fatalf("met=%v, want false", met)
		}
		if reason != "planner2: queued bbot-recon" {
			t.Fatalf("reason=%q, want %q", reason, "planner2: queued bbot-recon")
		}

		intents, err := ts.ListByKind("intent", 0)
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, n := range intents {
			if n.Origin != "planner2" {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal(n.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["rule"] == "bbot-passive-subdoms" {
				if s, _ := payload["summary"].(string); !strings.Contains(s, " -s seed.example.com ") {
					t.Fatalf("queued seed is not the approved domain: %q", s)
				}
				found = true
			}
		}
		if !found {
			t.Fatal("expected an intent node with origin=planner2 and payload.rule=bbot-passive-subdoms")
		}
	})

	t.Run("second round does not re-fire", func(t *testing.T) {
		_, reason, err := p.planOnce(t.Context(), task.ID, as, ts, "Enumerate subdomains of seed.example.com", nil, nil, nil)
		if err != nil {
			t.Fatalf("planOnce error: %v", err)
		}
		if reason != "planner2: no rule fired" {
			t.Fatalf("reason=%q, want %q", reason, "planner2: no rule fired")
		}
	})
}
