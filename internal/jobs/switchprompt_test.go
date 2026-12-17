package jobs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The release check refuses an app whose switch knows no read-only (23 Nov 2026). An edit
// of an app that still carries version 1 tells the agent so, rather than leave it to
// notice that the skill changed.
func TestAnEditOfAnAppWithAnOlderSwitchAsksForVersion2(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ask        bool
	}{
		{"version 1", "// FITT service-status switch — shipped by Code Runner.\n", true},
		{"version 2", "export const SWITCH_VERSION = 2;\n", false},
	} {
		var prompt string
		run := runPipelineWith(t, pipelineOpts{
			seed: map[string]string{"src/platform/service-status.mjs": tc.body},
			agent: func(a agentRun) {
				if prompt == "" {
					prompt = a.spec.Prompt
				}
			},
		})
		if !hasStatus(run, "released") {
			t.Fatalf("%s: no released:\n%s\n%s", tc.name, events(run), run.logs)
		}
		if got := strings.Contains(prompt, "references/service-status.md"); got != tc.ask {
			t.Errorf("%s: asked for version 2 = %v, want %v:\n%s", tc.name, got, tc.ask, prompt)
		}
	}
}

// The app's version 2 switch is CRN's file: the agent works beside CRN's current one,
// and that is what ships whatever the agent leaves (💬 writing while read-only, DV 17 Dec
// 2026, reaches every app at its next build).
func TestTheSwitchThatShipsIsCRNsCurrentOne(t *testing.T) {
	const stale = "// FITT service-status switch, version 2 — an earlier one\nexport const SWITCH_VERSION = 2;\n"
	const rel = "src/platform/service-status.mjs"
	var seen string
	run := runPipelineWith(t, pipelineOpts{
		seed: map[string]string{rel: stale},
		agent: func(a agentRun) {
			if seen != "" {
				return // a later turn
			}
			raw, _ := os.ReadFile(filepath.Join(a.spec.WorkDir, rel))
			seen = string(raw)
			os.WriteFile(filepath.Join(a.spec.WorkDir, rel), []byte(stale), 0o644)
		},
	})
	if !hasStatus(run, "released") {
		t.Fatalf("no released:\n%s\n%s", events(run), run.logs)
	}
	if !strings.Contains(seen, "READ_ONLY_WRITES") {
		t.Errorf("the agent ran beside an earlier switch:\n%s", seen)
	}
	shipped, _ := os.ReadFile(filepath.Join(run.workDir, rel))
	if !strings.Contains(string(shipped), "READ_ONLY_WRITES") {
		t.Errorf("an earlier switch shipped:\n%s", shipped)
	}
}
