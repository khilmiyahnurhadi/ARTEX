package agent

// The rule-engine planner round (ADR 0001): one rule-table pass in place of the
// LLM round. planOnce hooks into it after its empty-context checks.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/planner2"
)

// ruleEngineOn reports whether ARTEX_RULE_ENGINE selects the rule engine.
func ruleEngineOn() bool {
	return os.Getenv("ARTEX_RULE_ENGINE") == "1"
}

// planRuleRound queues at most one intent from the rule table. Its results are
// those of planOnce.
func (p *Planner) planRuleRound(taskID int64, as *db.AssetStore, ts *db.ExplorationStore, emit func(db.Activity)) (bool, string, error) {
	var state planner2.GraphState
	if seed, seedErr := ruleSeedDomain(as, taskID); seedErr != nil {
		log.Printf("[planner] task %d: planner2 has no seed domain: %v", taskID, seedErr)
	} else {
		state.SeedDomain = seed
	}
	if intents, intentErr := ts.ListByKind("intent", 0); intentErr != nil {
		log.Printf("[planner] task %d: planner2 intent query failed: %v", taskID, intentErr)
	} else {
		for _, n := range intents {
			var payload map[string]any
			if err := json.Unmarshal(n.Payload, &payload); err != nil {
				continue
			}
			if payload["rule"] == "bbot-passive-subdoms" {
				state.HasPassiveSubdomsScan = true
				break
			}
		}
	}
	intent, ok := planner2.Evaluate(state, planner2.ReconRules)
	if !ok {
		msg := "planner2: no rule fired"
		if emit != nil {
			emit(db.Activity{Worker: "planner", Kind: "result", IsError: false, Summary: msg, Detail: msg})
		}
		return false, msg, nil
	}
	payload := map[string]any{
		"rule":    "bbot-passive-subdoms",
		"skill":   intent.Skill,
		"argv":    intent.Argv,
		"workdir": intent.Workdir,
		"summary": "planner2: " + intent.Skill + " " + strings.Join(intent.Argv, " "),
	}
	if _, err := ts.AddIntent(payload, 0, nil, "planner2"); err != nil {
		msg := fmt.Sprintf("task %d: planner2 failed to record intent: %v", taskID, err)
		log.Printf("[planner] %s", msg)
		if emit != nil {
			emit(db.Activity{Worker: "planner", Kind: "result", IsError: true, Summary: msg, Detail: msg})
		}
		return false, "", err
	}
	msg := "planner2: queued " + intent.Skill
	if emit != nil {
		emit(db.Activity{Worker: "planner", Kind: "result", IsError: false, Summary: msg, Detail: msg})
	}
	return false, msg, nil
}
