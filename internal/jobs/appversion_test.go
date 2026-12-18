package jobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/buildstep"
)

// DV's version standard (18 Dec 2026): every build ships app-version.json with the version
// the request names, else the previous build's, else this month's first; the agent works
// beside it, whatever the agent leaves in it is replaced, and the image is labelled with it.
func TestEveryBuildShipsItsAppVersion(t *testing.T) {
	const earlier = `{"version":"6.11.3.2","build":2,"built_at":"2026-11-30T03:00:00Z"}`
	first := buildstep.FirstAppVersion(time.Now())
	for _, tc := range []struct {
		name, seed, asked, want, from string
	}{
		{"named in the request", earlier, "6.12.1.0", "6.12.1.0", "request"},
		{"carried over", earlier, "", "6.11.3.2", "previous"},
		{"first", "", "", first, "first"},
	} {
		var seen string
		seed := map[string]string{}
		if tc.seed != "" {
			seed[buildstep.AppVersionFile] = tc.seed
		}
		run := runPipelineWith(t, pipelineOpts{
			seed: seed,
			payload: func(f map[string]any) {
				if tc.asked != "" {
					f["app_version"] = tc.asked
				}
			},
			agent: func(a agentRun) {
				if seen != "" {
					return
				}
				file := filepath.Join(a.spec.WorkDir, buildstep.AppVersionFile)
				raw, _ := os.ReadFile(file)
				seen = string(raw)
				os.WriteFile(file, []byte(`{"version":"9.9.9.9","build":1}`), 0o644)
			},
		})
		if !hasStatus(run, "released") {
			t.Fatalf("%s: no released:\n%s\n%s", tc.name, events(run), run.logs)
		}
		if !strings.Contains(seen, `"version": "`+tc.want+`"`) || !strings.Contains(seen, `"build": 3`) {
			t.Errorf("%s: the agent saw %s", tc.name, seen)
		}
		raw, err := os.ReadFile(filepath.Join(run.workDir, buildstep.AppVersionFile))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var shipped buildstep.AppVersion
		if err := json.Unmarshal(raw, &shipped); err != nil || shipped.Version != tc.want || shipped.Build != 3 || shipped.BuiltAt.IsZero() {
			t.Errorf("%s: shipped %s (%v)", tc.name, raw, err)
		}
		if !strings.Contains(run.logs, "app_version="+tc.want) || !strings.Contains(run.logs, "from="+tc.from) {
			t.Errorf("%s: the log does not say version %s from %s:\n%s", tc.name, tc.want, tc.from, run.logs)
		}
		if i := indexOf(run.events, "docker build"); i < 0 || !strings.Contains(run.events[i], "--label fitt.crn.app_version="+tc.want) {
			t.Errorf("%s: the image is not labelled with the version:\n%s", tc.name, events(run))
		}
	}
}

// An edit of an app that does not show its version yet asks for it, since the release check
// now refuses such an app; one that already reads app-version.json is not asked again.
func TestAnEditOfAnAppThatDoesNotShowItsVersionAsksForIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed map[string]string
		ask  bool
	}{
		{"not shown", nil, true},
		{"shown", map[string]string{"lib/app-version.ts": `import stamp from "../app-version.json";`}, false},
	} {
		var prompt string
		run := runPipelineWith(t, pipelineOpts{
			seed: tc.seed,
			agent: func(a agentRun) {
				if prompt == "" {
					prompt = a.spec.Prompt
				}
			},
		})
		if !hasStatus(run, "released") {
			t.Fatalf("%s: no released:\n%s\n%s", tc.name, events(run), run.logs)
		}
		if got := strings.Contains(prompt, "references/app-version.md"); got != tc.ask {
			t.Errorf("%s: asked = %v, want %v:\n%s", tc.name, got, tc.ask, prompt)
		}
	}
}
