package planner2

import "time"

// ReconRules is the recon-phase rule table. It currently ports one recipe
// from skills/bbot-recon/SKILL.md: the passive subdomain sweep
// (recipe #1, SKILL.md:76), combined with the common tail every bbot run
// needs (SKILL.md:64).
var ReconRules = []Rule{
	{
		Name: "bbot-passive-subdoms",
		Trigger: func(state GraphState) bool {
			return state.SeedDomain != "" && !state.HasPassiveSubdomsScan
		},
		Action: func(state GraphState) (Intent, bool) {
			argv := []string{
				"bbot",
				"-s", state.SeedDomain,
				"-m", "crt,crt_db,certspotter,dnsdumpster,hackertarget,anubisdb,rapiddns,subdomaincenter,urlscan",
				"-n", "passive-subdoms",
				"-om", "json,txt",
				"-o", "bbot-output",
				"-y", "--no-deps",
			}
			return Intent{
				Skill: "bbot-recon",
				Argv:  argv,
				// TODO(slice 2b): Workdir should be this intent's own work
				// directory (the default CWD bbot runs from), per
				// skills/bbot-recon/SKILL.md:65-66 ("Run bbot from your
				// working directory ... and keep -o relative"). Placeholder
				// until the worker wiring that assigns per-intent CWDs lands.
				Workdir: "bbot-output",
				// TODO(slice 2b): placeholder timeout pending real budget
				// wiring from agent/planner_progress.go.
				Timeout: 10 * time.Minute,
			}, true
		},
	},
}
