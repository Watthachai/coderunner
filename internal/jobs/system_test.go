package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/buildstep"
	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// A system job is queued on the system's base project (internal/api/system.go).
// When it runs it is one of three things: B-01's first build (a normal build in
// the system layout), a module edit of the system repo (any module, B-01
// included, once the base has built), or a refusal (a later module before B-01
// ever built).

const baseID = "11111111-1111-1111-1111-111111111111"
const bomID = "22222222-2222-2222-2222-222222222222"
const roomsID = "33333333-3333-3333-3333-333333333333"

func systemJobPayload(t *testing.T, code, projectName string) []byte {
	t.Helper()
	modules := []map[string]string{
		{"code": "B-01", "name": "บุคคลและเงินเดือน", "project_id": baseID},
		{"code": "B-02", "name": "สูตรการผลิต (BOM)", "project_id": bomID},
	}
	name := "บุคคลและเงินเดือน"
	switch code {
	case "B-02":
		name = "สูตรการผลิต (BOM)"
	case "F-01":
		name = "จองห้องประชุม"
		modules = append(modules, map[string]string{"code": code, "name": name, "project_id": roomsID})
	}
	raw, err := json.Marshal(map[string]any{
		"mode":       "system_module",
		"name":       projectName,
		"brd":        "BRD of " + code,
		"prd":        "PRD of " + code,
		"zip_name":   "module.zip",
		"zip_base64": "UEsFBgAAAAAAAAAAAAAAAAAAAAAAAA==",
		"system": map[string]any{
			"id": "sys-1", "name": "ระบบโรงงานตัวอย่าง",
			"module":          map[string]string{"code": code, "name": name},
			"base_project_id": baseID,
			"modules":         modules,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAPlainBuildIsNotASystemJob(t *testing.T) {
	spec := parsePayload(json.RawMessage(`{"name":"Shop","brd":"x","zip_base64":"UEsFBgAAAAAAAAAAAAAAAAAAAAAAAA=="}`), nil)
	out, err := systemPlan(spec, true)
	if err != nil || out.Mode != "" || out.System != nil {
		t.Fatalf("a plain build must pass through untouched, got mode %q system %v err %v", out.Mode, out.System, err)
	}
}

func TestB01sFirstBuildIsANormalBuildInTheSystemLayout(t *testing.T) {
	spec := parsePayload(systemJobPayload(t, "B-01", "HR Payroll"), nil)
	out, err := systemPlan(spec, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != "" {
		t.Fatalf("mode = %q, want a normal build (reset + zip)", out.Mode)
	}
	if len(out.Files) != 1 || out.Files[0].Path != "module.zip" {
		t.Errorf("the prototype zip stays at the root for a first build, got %v", paths(out.Files))
	}
	prompt := harnessPrompt(out)
	for _, want := range []string{"B-01", "ระบบโรงงานตัวอย่าง", "references/system-modules.md", "B-02 สูตรการผลิต (BOM)"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the first build's prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestAModuleOfABuiltSystemIsAnEditWithItsPrototypeUnderIncoming(t *testing.T) {
	spec := parsePayload(systemJobPayload(t, "B-02", "HR Payroll"), nil)
	out, err := systemPlan(spec, true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != "edit" {
		t.Fatalf("mode = %q, want edit (pull the system repo, never reset it)", out.Mode)
	}
	if len(out.Files) != 1 || out.Files[0].Path != "incoming/b-02/module.zip" {
		t.Errorf("files = %v, want the zip under incoming/b-02/", paths(out.Files))
	}
	if out.Name != "HR Payroll" {
		t.Errorf("name = %q, want the base project's (the branch is the base's)", out.Name)
	}
	for _, want := range []string{"B-02", "สูตรการผลิต (BOM)", "ระบบโรงงานตัวอย่าง", "incoming/b-02/module.zip", "references/system-modules.md", "B-01 บุคคลและเงินเดือน",
		// The module uses what the system already keeps; it is not handed its own copy.
		"Data the system already keeps", "use that table", "side table", "what the system does not keep yet",
		// An app that already has sections of its own: each becomes the listed module it is.
		"already has sections of its own",
		// Shared data is no way around A-02: editing another module's record needs that module's right.
		"owner module's right"} {
		if !strings.Contains(out.Change, want) {
			t.Errorf("the module instruction lacks %q:\n%s", want, out.Change)
		}
	}
	if strings.Contains(out.Change, "folder and tables") {
		t.Errorf("the instruction still tells the module to make its own tables:\n%s", out.Change)
	}
	if items := buildstep.SplitChange(out.Change); len(items) != 1 {
		t.Errorf("the instruction must stay one item, CRN split it into %d", len(items))
	}
	if !strings.HasPrefix(firstLine(out.Change), "เพิ่มหรืออัปเดตโมดูล B-02") {
		t.Errorf("commit subject = %q", firstLine(out.Change))
	}
}

func TestB01ResentAfterTheSystemBuiltIsAnEditToo(t *testing.T) {
	spec := parsePayload(systemJobPayload(t, "B-01", "HR Payroll"), nil)
	out, err := systemPlan(spec, true)
	if err != nil {
		t.Fatal(err)
	}
	// A normal build would reset the work dir and force-push: every later module gone.
	if out.Mode != "edit" || out.Files[0].Path != "incoming/b-01/module.zip" {
		t.Fatalf("mode %q files %v, want an edit with B-01's zip under incoming/b-01/", out.Mode, paths(out.Files))
	}
}

func TestALaterModuleBeforeB01EverBuiltIsRefused(t *testing.T) {
	spec := parsePayload(systemJobPayload(t, "B-02", "HR Payroll"), nil)
	_, err := systemPlan(spec, false)
	if err == nil || !strings.Contains(err.Error(), "B-01") {
		t.Fatalf("err = %v, want a refusal naming B-01", err)
	}
}

// A Freestyle module is an app of its own, queued on its own project: "the project has
// built" is then about the F itself, and B-01 has no say.
func TestAnFsFirstBuildIsANormalBuildOfItsOwnApp(t *testing.T) {
	spec := parsePayload(systemJobPayload(t, "F-01", "Room Booking"), nil)
	out, err := systemPlan(spec, false)
	if err != nil {
		t.Fatalf("an F waits for nobody: %v", err)
	}
	if out.Mode != "" {
		t.Fatalf("mode = %q, want a normal build (reset + zip)", out.Mode)
	}
	if len(out.Files) != 1 || out.Files[0].Path != "module.zip" {
		t.Errorf("the prototype zip stays at the root for a first build, got %v", paths(out.Files))
	}
	prompt := harnessPrompt(out)
	for _, want := range []string{"F-01", "จองห้องประชุม", "ระบบโรงงานตัวอย่าง", "references/freestyle-apps.md", "freestyle.json",
		"its own database", "BRD of F-01"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the first build's prompt lacks %q:\n%s", want, prompt)
		}
	}
	// The layout of the main app, and the modules in it, are not this app's business.
	for _, not := range []string{"references/system-modules.md", "สูตรการผลิต (BOM)", "Build it in the system layout"} {
		if strings.Contains(prompt, not) {
			t.Errorf("the prompt sends an F down the main app's path (%q):\n%s", not, prompt)
		}
	}
}

// An F holds the customer's data and accounts. A normal build would start its repository
// and its migration history over, so once it has built, sending it again is an edit of it.
// A project that built on its own before it became an F takes the same path.
func TestAnFSentAgainEditsItsOwnRepository(t *testing.T) {
	spec := parsePayload(systemJobPayload(t, "F-01", "Room Booking"), nil)
	out, err := systemPlan(spec, true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != "edit" || len(out.Files) != 1 || out.Files[0].Path != "incoming/f-01/module.zip" {
		t.Fatalf("mode %q files %v, want an edit with the zip under incoming/f-01/", out.Mode, paths(out.Files))
	}
	for _, want := range []string{"F-01", "จองห้องประชุม", "ระบบโรงงานตัวอย่าง", "incoming/f-01/module.zip", "references/freestyle-apps.md",
		"data, accounts and migration history", "if the app does not have it yet"} {
		if !strings.Contains(out.Change, want) {
			t.Errorf("the instruction lacks %q:\n%s", want, out.Change)
		}
	}
	for _, not := range []string{"references/system-modules.md", "(A-01)", "the one app of the customer system"} {
		if strings.Contains(out.Change, not) {
			t.Errorf("the instruction sends an F down the main app's path (%q):\n%s", not, out.Change)
		}
	}
	if items := buildstep.SplitChange(out.Change); len(items) != 1 {
		t.Errorf("the instruction must stay one item, CRN split it into %d", len(items))
	}
	if got := firstLine(out.Change); got != "อัปเดตแอป F-01 จองห้องประชุม ของระบบ ระบบโรงงานตัวอย่าง" {
		t.Errorf("commit subject = %q", got)
	}
}

func paths(files []buildstep.FileEntry) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

type systemTraceStore struct {
	domain.Store
	traces []*domain.BuildTrace
}

func (s *systemTraceStore) ListBuildTraces(context.Context, uuid.UUID) ([]*domain.BuildTrace, error) {
	return s.traces, nil
}

func TestEverBuiltNeedsADoneBuild(t *testing.T) {
	st := &systemTraceStore{traces: []*domain.BuildTrace{{Outcome: "failed"}, {Outcome: "cancelled"}}}
	m := &manager{store: st}
	if built, err := m.everBuilt(context.Background(), uuid.New()); err != nil || built {
		t.Fatalf("failed and cancelled builds only: built=%v err=%v, want false", built, err)
	}
	st.traces = append(st.traces, &domain.BuildTrace{Outcome: string(domain.JobDone)})
	if built, err := m.everBuilt(context.Background(), uuid.New()); err != nil || !built {
		t.Fatalf("with a done build: built=%v err=%v, want true", built, err)
	}
}

func TestIncomingIsReplacedAndNeverLeftBehind(t *testing.T) {
	work := t.TempDir()
	stale := filepath.Join(work, "incoming", "b-02", "old.zip")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("from a failed run"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeIncoming(work, []buildstep.FileEntry{{Path: "incoming/b-02/module.zip", Content: "zip"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a stale prototype from an earlier run is still there")
	}
	if got, err := os.ReadFile(filepath.Join(work, "incoming", "b-02", "module.zip")); err != nil || string(got) != "zip" {
		t.Errorf("the module's zip was not written: %q %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(work, "app.ts"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dropIncoming(work); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, "incoming")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("incoming/ is still in the work dir: it would be committed")
	}
	if _, err := os.Stat(filepath.Join(work, "app.ts")); err != nil {
		t.Errorf("dropIncoming touched the app: %v", err)
	}
}

// systemJob makes the pipeline harness run a system request instead of its plain edit.
func systemJob(t *testing.T, code string) func(map[string]any) {
	return func(f map[string]any) {
		clear(f)
		if err := json.Unmarshal(systemJobPayload(t, code, "app"), &f); err != nil {
			t.Fatal(err)
		}
	}
}

// The whole job, through the pipeline harness: a module of a system that has built
// is an edit of the base's branch — on top of what it held, not a fresh force-push —
// the agent finds the module's prototype under incoming/b-02/, and nothing of it is
// in the commit.
func TestASystemModuleIsAddedToTheBaseRepoAndItsPrototypeNeverCommitted(t *testing.T) {
	var sawZip bool
	var prompt string
	run := runPipelineWith(t, pipelineOpts{
		builtBefore: true,
		payload:     systemJob(t, "B-02"),
		agent: func(a agentRun) {
			_, err := os.Stat(filepath.Join(a.spec.WorkDir, "incoming", "b-02", "module.zip"))
			sawZip = err == nil
			prompt = a.spec.Prompt
		},
	})
	if !hasStatus(run, "released") {
		t.Fatalf("no released:\n%s\n%s", strings.Join(run.events, "\n"), run.logs)
	}
	if !sawZip {
		t.Errorf("the agent did not find the module's prototype under incoming/b-02/")
	}
	if !strings.Contains(prompt, "เพิ่มหรืออัปเดตโมดูล B-02") || !strings.Contains(prompt, "You are editing an existing project") {
		t.Errorf("the agent was not asked to add the module to the existing repo:\n%s", prompt)
	}
	head := run.head(t)
	if parent := git(t, run.remote, "rev-parse", head+"^"); parent != run.seed {
		t.Errorf("the module was not committed on top of the system's branch (parent %s, seed %s)", parent, run.seed)
	}
	for _, name := range strings.Split(git(t, run.remote, "ls-tree", "-r", "--name-only", head), "\n") {
		if strings.HasPrefix(name, "incoming/") {
			t.Errorf("the commit holds %s: a module's prototype must never be committed", name)
		}
		if name == buildstep.FreestyleFile {
			t.Errorf("the system's repo holds %s: it is an F's alone", name)
		}
	}
}

// What CRN writes in F-01's repo to say what it is.
const roomsFreestyle = "{\n  \"code\": \"F-01\",\n  \"name\": \"จองห้องประชุม\",\n  \"system\": \"ระบบโรงงานตัวอย่าง\"\n}"

// An F's first build, the whole job: a new app in its own repo, and freestyle.json there
// before the agent starts and as CRN wrote it in the commit.
func TestAnFsFirstBuildShipsItsFreestyleFile(t *testing.T) {
	var seen, prompt string
	run := runPipelineWith(t, pipelineOpts{
		payload: systemJob(t, "F-01"),
		agent: func(a agentRun) {
			raw, _ := os.ReadFile(filepath.Join(a.spec.WorkDir, "freestyle.json"))
			seen, prompt = string(raw), a.spec.Prompt
			for name, body := range map[string]string{
				"package.json": `{"name":"app","dependencies":{"next":"16.2.9"}}`, "crn-delivery.json": tlsDelivery, "crn.runtime.json": `{"env":[]}`,
				"freestyle.json": `{"code":"F-09","name":"the agent's"}`,
			} {
				if err := os.WriteFile(filepath.Join(a.spec.WorkDir, name), []byte(body), 0o644); err != nil {
					t.Error(err)
				}
			}
		},
	})
	if !hasStatus(run, "released") {
		t.Fatalf("no released:\n%s\n%s", events(run), run.logs)
	}
	if strings.TrimSpace(seen) != roomsFreestyle {
		t.Errorf("the agent worked beside %q", seen)
	}
	if !strings.Contains(prompt, "FITT Builder export") || !strings.Contains(prompt, "FREESTYLE MODULE") {
		t.Errorf("not a first build told it is an F:\n%s", prompt)
	}
	if got := git(t, run.remote, "show", run.head(t)+":freestyle.json"); got != roomsFreestyle {
		t.Errorf("committed %q", got)
	}
}

// An F sent again: an edit on top of its own branch, the new prototype beside it and
// nothing of it in the commit.
func TestAnFSentAgainIsCommittedOnTopOfItsOwnBranch(t *testing.T) {
	var sawZip bool
	var prompt string
	run := runPipelineWith(t, pipelineOpts{
		builtBefore: true,
		payload:     systemJob(t, "F-01"),
		agent: func(a agentRun) {
			_, err := os.Stat(filepath.Join(a.spec.WorkDir, "incoming", "f-01", "module.zip"))
			sawZip = err == nil
			prompt = a.spec.Prompt
		},
	})
	if !hasStatus(run, "released") {
		t.Fatalf("no released:\n%s\n%s", events(run), run.logs)
	}
	if !sawZip || !strings.Contains(prompt, "อัปเดตแอป F-01") {
		t.Errorf("the agent did not get the new prototype (zip %v):\n%s", sawZip, prompt)
	}
	head := run.head(t)
	if parent := git(t, run.remote, "rev-parse", head+"^"); parent != run.seed {
		t.Errorf("not committed on top of the F's branch (parent %s, seed %s): its history would start over", parent, run.seed)
	}
	if got := git(t, run.remote, "show", head+":freestyle.json"); got != roomsFreestyle {
		t.Errorf("an app that was built before it became an F is not told what it is: %q", got)
	}
	if strings.Contains(git(t, run.remote, "ls-tree", "-r", "--name-only", head), "incoming/") {
		t.Errorf("the prototype was committed")
	}
}

// A later edit of an F comes as any edit does, with nothing about a system: its repo says
// what it is, and goes on saying it whatever the agent does.
func TestALaterEditOfAnFKeepsItsFreestyleFile(t *testing.T) {
	run := runPipelineWith(t, pipelineOpts{
		seed: map[string]string{buildstep.FreestyleFile: roomsFreestyle + "\n"},
		agent: func(a agentRun) {
			if err := os.Remove(filepath.Join(a.spec.WorkDir, "freestyle.json")); err != nil {
				t.Error(err)
			}
		},
	})
	if !hasStatus(run, "released") {
		t.Fatalf("no released:\n%s\n%s", events(run), run.logs)
	}
	if got := git(t, run.remote, "show", run.head(t)+":freestyle.json"); got != roomsFreestyle {
		t.Errorf("committed %q", got)
	}
}

// A freestyle.json that does not say what it must stops the build before the agent runs.
func TestAnEditOfARepoWithABrokenFreestyleFileDoesNotStart(t *testing.T) {
	run := runPipelineWith(t, pipelineOpts{
		seed:  map[string]string{buildstep.FreestyleFile: "{"},
		agent: func(agentRun) {},
	})
	if hasStatus(run, "released") || run.agentRan {
		t.Errorf("released %v, agent ran %v", hasStatus(run, "released"), run.agentRan)
	}
	if !strings.Contains(run.logs, "freestyle.json") {
		t.Errorf("the log does not name the file:\n%s", run.logs)
	}
}
