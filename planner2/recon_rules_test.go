package planner2

import (
	"reflect"
	"testing"
)

func TestReconRulesPassiveSubdoms(t *testing.T) {
	wantArgv := []string{
		"bbot",
		"-s", "example.com",
		"-m", "crt,crt_db,certspotter,dnsdumpster,hackertarget,anubisdb,rapiddns,subdomaincenter,urlscan",
		"-n", "passive-subdoms",
		"-om", "json,txt",
		"-o", "bbot-output",
		"-y", "--no-deps",
	}

	cases := []struct {
		name    string
		state   GraphState
		wantOK  bool
		wantSet bool // only meaningful when wantOK
	}{
		{
			name:    "seed set, no prior scan fires with exact argv",
			state:   GraphState{SeedDomain: "example.com", HasPassiveSubdomsScan: false},
			wantOK:  true,
			wantSet: true,
		},
		{
			name:   "seed set, scan already recorded does not fire",
			state:  GraphState{SeedDomain: "example.com", HasPassiveSubdomsScan: true},
			wantOK: false,
		},
		{
			name:   "empty seed does not fire",
			state:  GraphState{SeedDomain: "", HasPassiveSubdomsScan: false},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent, ok := Evaluate(tc.state, ReconRules)
			if ok != tc.wantOK {
				t.Fatalf("Evaluate() ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if intent.Skill != "bbot-recon" {
				t.Errorf("Intent.Skill = %q, want %q", intent.Skill, "bbot-recon")
			}
			if !reflect.DeepEqual(intent.Argv, wantArgv) {
				t.Errorf("Intent.Argv = %#v, want %#v", intent.Argv, wantArgv)
			}
		})
	}
}
