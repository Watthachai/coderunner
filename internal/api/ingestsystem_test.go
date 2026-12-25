package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// A customer system is several FITT Builder projects (modules B-01, B-02, …)
// that CRN builds into ONE repo: B-01's. Every request carrying a system block
// is queued on that base project, so the system's builds run one at a time on
// its branch; the job decides at run time whether it is B-01's first build or a
// module edit (internal/jobs/system.go).

type queued struct {
	project uuid.UUID
	org     uuid.UUID
	payload map[string]any
}

type systemJobs struct {
	domain.JobManager
	queued []queued
}

func (j *systemJobs) Enqueue(_ context.Context, projectID, orgID uuid.UUID, payload []byte) (*domain.Job, error) {
	var p map[string]any
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	j.queued = append(j.queued, queued{projectID, orgID, p})
	return &domain.Job{ID: uuid.New(), BuildNo: len(j.queued)}, nil
}

type systemCase struct {
	store *orgStore
	jobs  *systemJobs
	s     *server
	org   uuid.UUID
}

func newSystemCase() *systemCase {
	store := &orgStore{projects: map[uuid.UUID]*domain.Project{}}
	jobs := &systemJobs{}
	return &systemCase{
		store: store,
		jobs:  jobs,
		s:     &server{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), store: store, jm: jobs},
		org:   uuid.New(),
	}
}

func (c *systemCase) post(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c.s.handleIngest(w, httptest.NewRequest("POST", "/internal/projects", strings.NewReader(string(raw))))
	return w
}

func system(base, module uuid.UUID, code string) map[string]any {
	modules := []map[string]any{{"code": "B-01", "name": "บุคคล", "project_id": base.String()}}
	name := "บุคคล"
	if module != base {
		name = "โมดูล " + code
		modules = append(modules, map[string]any{"code": code, "name": name, "project_id": module.String()})
	}
	return map[string]any{
		"id":              uuid.NewString(),
		"name":            "ระบบโรงงาน",
		"module":          map[string]any{"code": code, "name": name},
		"base_project_id": base.String(),
		"modules":         modules,
	}
}

func ingest(org, project uuid.UUID, name string, sys map[string]any) map[string]any {
	body := map[string]any{"org_id": org.String(), "project_id": project.String(), "name": name, "zip_base64": "UEsFBgAAAAAAAAAAAAAAAAAAAAAAAA==", "zip_bytes": 22}
	if sys != nil {
		body["system"] = sys
	}
	return body
}

func TestIngestWithoutSystemIsUnchanged(t *testing.T) {
	c := newSystemCase()
	p := uuid.New()
	if w := c.post(t, ingest(c.org, p, "Shop", nil)); w.Code != 202 {
		t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
	}
	got := c.jobs.queued[0]
	if got.project != p {
		t.Errorf("job on %s, want the project %s", got.project, p)
	}
	if _, has := got.payload["mode"]; has {
		t.Errorf("a plain build has no mode, got %v", got.payload["mode"])
	}
}

func TestIngestQueuesB01OnItself(t *testing.T) {
	c := newSystemCase()
	base := uuid.New()
	if w := c.post(t, ingest(c.org, base, "HR", system(base, base, "B-01"))); w.Code != 202 {
		t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
	}
	got := c.jobs.queued[0]
	if got.project != base || got.payload["mode"] != "system_module" {
		t.Errorf("job on %s mode %v, want on the base %s mode system_module", got.project, got.payload["mode"], base)
	}
	if c.store.projects[base] == nil {
		t.Errorf("B-01's project was not created")
	}
}

func TestIngestQueuesEveryModuleOnTheBaseProject(t *testing.T) {
	c := newSystemCase()
	base, module := uuid.New(), uuid.New()
	c.store.projects[base] = &domain.Project{ID: base, OrgID: c.org, Name: "HR Payroll"}
	w := c.post(t, ingest(c.org, module, "BOM", system(base, module, "B-02")))
	if w.Code != 202 {
		t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
	}
	got := c.jobs.queued[0]
	if got.project != base {
		t.Errorf("B-02's job on %s, want on the base project %s", got.project, base)
	}
	if got.payload["mode"] != "system_module" {
		t.Errorf("mode = %v, want system_module", got.payload["mode"])
	}
	// The branch comes from the project's name: the base's, or B-02 would push elsewhere.
	if got.payload["name"] != "HR Payroll" {
		t.Errorf("name = %v, want the base project's stored name", got.payload["name"])
	}
	sys, _ := got.payload["system"].(map[string]any)
	if mod, _ := sys["module"].(map[string]any); mod["code"] != "B-02" || mod["name"] != "โมดูล B-02" {
		t.Errorf("the module's own code and name must ride along, got %v", sys["module"])
	}
	if c.store.projects[module] != nil {
		t.Errorf("a module's own project is not created: its builds are the base's")
	}
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if reply["project_id"] != base.String() {
		t.Errorf("reply project_id = %v, want the base's (where the build runs)", reply["project_id"])
	}
}

func TestIngestRefusesAModuleBeforeItsBaseExists(t *testing.T) {
	c := newSystemCase()
	base, module := uuid.New(), uuid.New()
	w := c.post(t, ingest(c.org, module, "BOM", system(base, module, "B-02")))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "ต้องส่ง B-01") {
		t.Fatalf("got %d %s, want 409 asking for B-01 first", w.Code, w.Body.String())
	}
	if len(c.jobs.queued) != 0 {
		t.Errorf("nothing may be queued")
	}
}

func TestIngestRefusesABaseOfAnotherOrg(t *testing.T) {
	c := newSystemCase()
	base, module := uuid.New(), uuid.New()
	c.store.projects[base] = &domain.Project{ID: base, OrgID: uuid.New(), Name: "Someone else's"}
	w := c.post(t, ingest(c.org, module, "BOM", system(base, module, "B-02")))
	if w.Code != 409 {
		t.Fatalf("got %d %s, want 409", w.Code, w.Body.String())
	}
	if len(c.jobs.queued) != 0 {
		t.Errorf("nothing may be queued into another org's repo")
	}
}

// A consult module (C-01, …) is a module like any other: queued on the base project.
func TestIngestQueuesAConsultModuleOnTheBaseProject(t *testing.T) {
	c := newSystemCase()
	base, module := uuid.New(), uuid.New()
	c.store.projects[base] = &domain.Project{ID: base, OrgID: c.org, Name: "OKR"}
	w := c.post(t, ingest(c.org, module, "NeuroSelling", system(base, module, "C-01")))
	if w.Code != 202 {
		t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
	}
	if got := c.jobs.queued[0]; got.project != base {
		t.Errorf("C-01's job on %s, want on the base project %s", got.project, base)
	}
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if reply["module"] != "C-01" {
		t.Errorf("reply module = %v, want C-01", reply["module"])
	}
}

// A Freestyle module (F-01, …) is an app of its own: its job runs on its own project, in
// its own repository, whether or not B-01 was ever sent.
func TestIngestQueuesAnFOnItsOwnProject(t *testing.T) {
	c := newSystemCase()
	base, module := uuid.New(), uuid.New()
	w := c.post(t, ingest(c.org, module, "Room Booking", system(base, module, "F-01")))
	if w.Code != 202 {
		t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
	}
	got := c.jobs.queued[0]
	if got.project != module {
		t.Errorf("F-01's job on %s, want on its own project %s", got.project, module)
	}
	if got.payload["mode"] != "system_module" {
		t.Errorf("mode = %v, want system_module: the job tells an F by its system block", got.payload["mode"])
	}
	if c.store.projects[module] == nil {
		t.Errorf("F-01's project was not created")
	}
	if c.store.projects[base] != nil {
		t.Errorf("the base project was created for an F: B-01 has not been sent")
	}
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if reply["project_id"] != module.String() || reply["module"] != "F-01" {
		t.Errorf("reply project_id %v module %v, want the F's own project %s and F-01", reply["project_id"], reply["module"], module)
	}
}

// The branch comes from the project's stored name, so an F renamed in FITT Builder is still
// built into the repository it already has.
func TestAnFSentAgainKeepsItsStoredName(t *testing.T) {
	c := newSystemCase()
	base, module := uuid.New(), uuid.New()
	c.store.projects[module] = &domain.Project{ID: module, OrgID: c.org, Name: "Room Booking"}
	if w := c.post(t, ingest(c.org, module, "Meeting Rooms", system(base, module, "F-01"))); w.Code != 202 {
		t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
	}
	if got := c.jobs.queued[0].payload["name"]; got != "Room Booking" {
		t.Errorf("name = %v, want the stored one", got)
	}
}

// An F is listed in its own request only. In any other list the main app's build would be
// told to make it a module of the main app.
func TestIngestRefusesAnFInAnotherModulesList(t *testing.T) {
	for _, code := range []string{"B-02", "F-01"} {
		t.Run(code, func(t *testing.T) {
			c := newSystemCase()
			base, module := uuid.New(), uuid.New()
			c.store.projects[base] = &domain.Project{ID: base, OrgID: c.org, Name: "HR"}
			sys := system(base, module, code)
			sys["modules"] = append(sys["modules"].([]map[string]any), map[string]any{"code": "F-02", "name": "อีกแอป", "project_id": uuid.NewString()})
			w := c.post(t, ingest(c.org, module, "BOM", sys))
			if w.Code != 400 || !strings.Contains(w.Body.String(), "F-02") {
				t.Errorf("got %d %s, want 400 naming F-02", w.Code, w.Body.String())
			}
			if len(c.jobs.queued) != 0 {
				t.Errorf("nothing may be queued")
			}
		})
	}
}

func TestIngestRefusesABadSystemBlock(t *testing.T) {
	base, module := uuid.New(), uuid.New()
	cases := map[string]func(map[string]any){
		"bad module code": func(s map[string]any) { s["module"] = map[string]any{"code": "X-2", "name": "x"} },
		"another letter":  func(s map[string]any) { s["module"] = map[string]any{"code": "D-01", "name": "x"} },
		"base not a uuid": func(s map[string]any) { s["base_project_id"] = "nope" },
		"project not in the menu": func(s map[string]any) {
			s["modules"] = []map[string]any{{"code": "B-01", "name": "บุคคล", "project_id": base.String()}}
		},
		"no system name": func(s map[string]any) { s["name"] = " " },
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			c := newSystemCase()
			c.store.projects[base] = &domain.Project{ID: base, OrgID: c.org, Name: "HR"}
			sys := system(base, module, "B-02")
			spoil(sys)
			if w := c.post(t, ingest(c.org, module, "BOM", sys)); w.Code != 400 {
				t.Errorf("got %d %s, want 400", w.Code, w.Body.String())
			}
			if len(c.jobs.queued) != 0 {
				t.Errorf("nothing may be queued")
			}
		})
	}
}
