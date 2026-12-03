package planner2

// Evaluate walks rules in order and returns the Intent built by the first
// rule whose Trigger fires. If no rule fires (or the firing rule's Action
// declines), it returns a zero Intent and ok=false.
func Evaluate(state GraphState, rules []Rule) (Intent, bool) {
	for _, rule := range rules {
		if !rule.Trigger(state) {
			continue
		}
		intent, ok := rule.Action(state)
		if !ok {
			continue
		}
		return intent, true
	}
	return Intent{}, false
}
