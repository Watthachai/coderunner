package jobs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Watthachai/fitt-coderunner/internal/buildstep"
)

// A system job is queued on the system's base project (internal/api/system.go).
// When it runs it is one of three things: B-01's first build (a normal build in
// the system layout), a module edit of the system repo (any module, B-01
// included, once the base has built), or a refusal (a later module before B-01
// ever built).

const baseID = "11111111-1111-1111-1111-111111111111"
const bomID = "22222222-2222-2222-2222-222222222222"

func systemJobPayload(t *testing.T, code, projectName string) []byte {
	t.Helper()
	modules := []map[string]string{
		{"code": "B-01", "name": "บุคคลและเงินเดือน", "project_id": baseID},
		{"code": "B-02", "name": "สูตรการผลิต (BOM)", "project_id": bomID},
	}
	name := "บุคคลและเงินเดือน"
	if code == "B-02" {
		name = "สูตรการผลิต (BOM)"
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
	for _, want := range []string{"B-02", "สูตรการผลิต (BOM)", "ระบบโรงงานตัวอย่าง", "incoming/b-02/module.zip", "references/system-modules.md", "B-01 บุคคลและเงินเดือน"} {
		if !strings.Contains(out.Change, want) {
			t.Errorf("the module instruction lacks %q:\n%s", want, out.Change)
		}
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

func paths(files []buildstep.FileEntry) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}
