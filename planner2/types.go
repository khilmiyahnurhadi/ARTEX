// Package planner2 implements the deterministic, LLM-free rule engine
// described in docs/adr/0001-deterministic-planner-worker.md. It is pure
// Go: no model dependency, no DB access. Wiring this into agent/planner.go
// and agent/worker.go is a separate, future slice.
package planner2

import "time"

// Intent is the deterministic analog of the "add_intent" shape the LLM
// planner used to produce: a skill name plus the exact argv to run it,
// the working directory it should run from, and a timeout budget.
type Intent struct {
	Skill   string
	Argv    []string
	Workdir string
	Timeout time.Duration
}

// GraphState is the slice of asset-graph/exploration-graph state a rule's
// Trigger reads to decide whether it fires. This slice (2a) keeps it to a
// plain struct the caller constructs by hand; reading the real
// db.AssetStore/db.ExplorationStore state into a GraphState is the next
// slice's job, not this one.
type GraphState struct {
	// SeedDomain is the task's root seed domain, passed to bbot via -s.
	SeedDomain string
	// HasPassiveSubdomsScan reports whether the passive-subdoms intent has
	// already been recorded for this task (so the rule does not re-fire).
	HasPassiveSubdomsScan bool
}

// Rule pairs a Trigger (reads GraphState, decides whether this rule fires)
// with an Action (builds the Intent to emit). Rules are evaluated in table
// order by Evaluate; the first Trigger to return true wins.
type Rule struct {
	Name    string
	Trigger func(GraphState) bool
	Action  func(GraphState) (Intent, bool)
}
