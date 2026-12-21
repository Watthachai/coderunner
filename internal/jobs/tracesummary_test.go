package jobs

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// The idle dashboard (fitt-builder, 21 Dec 2026) shows a finished build without its event
// stream: when each step started, the image it named, and what FTC DV was last told.
func TestAFinishedBuildKeepsItsStepsImageAndWhatFTCDVWasTold(t *testing.T) {
	run := runPipelineWith(t, pipelineOpts{})
	if !hasStatus(run, "released") {
		t.Fatalf("no released:\n%s\n%s", events(run), run.logs)
	}
	run.store.mu.Lock()
	tr := run.store.trace
	run.store.mu.Unlock()
	if tr == nil {
		t.Fatal("no trace saved")
	}
	var phases []string
	for i, mk := range tr.Marks {
		phases = append(phases, mk.Phase)
		if mk.At.IsZero() || (i > 0 && mk.At.Before(tr.Marks[i-1].At)) {
			t.Errorf("mark %d (%s) at %v: not a time in order", i, mk.Phase, mk.At)
		}
	}
	for _, want := range []string{"pull", "verify", "git", "push", "docker"} {
		if !slices.Contains(phases, want) {
			t.Errorf("marks %v lack %q", phases, want)
		}
	}
	if !strings.HasSuffix(tr.ImageRef, ":v3") {
		t.Errorf("image_ref %q, want the build's image :v3", tr.ImageRef)
	}

	var told []string
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		run.store.mu.Lock()
		told = append([]string(nil), run.store.ftc...)
		run.store.mu.Unlock()
		if slices.Contains(told, "released 200") {
			break
		}
	}
	if !slices.Contains(told, "released 200") {
		t.Errorf("callbacks recorded %v, want released 200 among them", told)
	}
}

// A system build names the module it adds, for the "Module B-02 added" label.
func TestATraceNamesTheModuleASystemBuildAdds(t *testing.T) {
	if got := metaFor(payloadSpec{System: &systemPayload{Module: systemModule{Code: "B-02"}}}); got.module != "B-02" {
		t.Errorf("module %q", got.module)
	}
	if got := metaFor(payloadSpec{Mode: "edit"}); got.module != "" || got.mode != "edit" {
		t.Errorf("an edit: %+v", got)
	}
	marks := domain.TraceMarks([]domain.BuildEventMsg{
		{Kind: domain.WSBuildPhase, Phase: "pull"},
		{Kind: domain.WSToolCall, Tool: "Bash"},
		{Kind: domain.WSBuildPhase},
		{Kind: domain.WSBuildPhase, Phase: "verify"},
	})
	if len(marks) != 2 || marks[0].Phase != "pull" || marks[1].Phase != "verify" {
		t.Errorf("marks %+v", marks)
	}
}
