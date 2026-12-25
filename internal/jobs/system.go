package jobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/buildstep"
	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// A customer system is several FITT Builder projects (modules B-01, B-02, …)
// built into ONE repo, the first module's. The API queues every system request
// on that base project (internal/api/system.go); here the job decides what it
// is when it runs, because only then is it known whether the base has built:
//
//   - B-01's first build: a normal build (reset, zip, harness) that lays the
//     app out as a system from the start.
//   - any module once the base has built — B-01 re-sent included: an edit of
//     the system repo, the module's prototype under incoming/<code>/. A normal
//     build here would reset the work dir and force-push, and every other
//     module would be gone.
//   - a later module before B-01 ever built: refused.
//
// How the layout looks is fitt-build's references/system-modules.md.
//
// A Freestyle module (F-01, F-02, …) is none of these: it is an app of its own that
// the customer opens from the system's menu. Its job is queued on its own project, so
// "has built" is about the F itself and B-01 has no say:
//
//   - its first build: a normal build, told that people come in through the main app.
//   - once it has built: an edit of its own repo, the new prototype under
//     incoming/<code>/. A normal build would start the repo and its migration history
//     over, and the customer's data in it could not be migrated.
//
// How an F lets people in is fitt-build's references/freestyle-apps.md.

// systemModeName is the payload mode the API gives a system request.
const systemModeName = "system_module"

// systemReference is the fitt-build reference holding the layout rules.
const systemReference = "references/system-modules.md"

// freestyleReference is the fitt-build reference for an F and for the main app's
// Freestyle group.
const freestyleReference = "references/freestyle-apps.md"

type systemModule struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id"`
}

// systemPayload is the ingest's system block as the job reads it.
type systemPayload struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Module        systemModule   `json:"module"`
	BaseProjectID string         `json:"base_project_id"`
	Modules       []systemModule `json:"modules"`
}

// isBase reports whether the request's module is the system's first one.
func (s *systemPayload) isBase() bool {
	for _, m := range s.Modules {
		if m.ProjectID == s.BaseProjectID {
			return m.Code == s.Module.Code
		}
	}
	return false
}

// isFreestyle reports whether the request's module is an app of its own.
func (s *systemPayload) isFreestyle() bool {
	return strings.HasPrefix(s.Module.Code, "F-")
}

// incomingDir is where a module's prototype waits in the work dir of the repo it goes into.
func incomingDir(code string) string {
	return "incoming/" + strings.ToLower(code)
}

// systemPlan turns a parsed system job into the build it runs as. everBuilt
// says whether the job's project — the base, or an F's own — has a successful build.
func systemPlan(spec payloadSpec, everBuilt bool) (payloadSpec, error) {
	sys := spec.System
	if sys == nil {
		return spec, nil
	}
	if !everBuilt {
		if !sys.isBase() && !sys.isFreestyle() {
			return spec, fmt.Errorf("ระบบ %s ยังไม่มี B-01 ที่ build สำเร็จ — ส่ง B-01 ให้สำเร็จก่อน แล้วส่งโมดูล %s ใหม่", sys.Name, sys.Module.Code)
		}
		return spec, nil // a first build: harnessPrompt adds B-01's layout, or an F's note
	}
	if len(spec.Files) != 1 {
		return spec, errors.New("the module's prototype zip did not arrive; nothing to add to the system")
	}
	dir := incomingDir(sys.Module.Code)
	zip := path.Join(dir, path.Base(spec.Files[0].Path))
	out := spec
	out.Mode = "edit"
	out.Files = []buildstep.FileEntry{{Path: zip, Content: spec.Files[0].Content}}
	if out.Change = moduleChange(sys, zip); sys.isFreestyle() {
		out.Change = freestyleChange(sys, zip)
	}
	out.Prompt = out.Change
	return out, nil
}

// menu lists the system's modules in order, one per line, marking one.
func menu(sys *systemPayload, mark string) string {
	var b strings.Builder
	for _, m := range sys.Modules {
		b.WriteString("- " + m.Code + " " + m.Name)
		if m.ProjectID == sys.BaseProjectID {
			b.WriteString(" (the first module: the system's look)")
		}
		if m.Code == sys.Module.Code && mark != "" {
			b.WriteString(" " + mark)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// moduleChange is the edit instruction that adds or updates one module. It is
// one item to CRN's item split: no line starts with a number.
func moduleChange(sys *systemPayload, zip string) string {
	code := sys.Module.Code
	return "เพิ่มหรืออัปเดตโมดูล " + code + " " + sys.Module.Name + " ในระบบ " + sys.Name + "\n\n" +
		"This repository is the one app of the customer system \"" + sys.Name + "\". Its modules, in menu order:\n" +
		menu(sys, "← this request") + "\n" +
		"Module " + code + "'s FITT Builder prototype is the zip at " + zip + ". Extract it in that folder, read its docs/BRD.md and docs/PRD.md, " +
		"and put the module in the system as the fitt-build skill's " + systemReference + " describes:\n" +
		"- If the repository is not in the system layout yet (one app, no module menu), convert it first without changing any existing screen, route, table, account or migration: the existing app becomes module B-01. " +
		"If the app already has sections of its own that the module list names (matched by meaning), each section becomes that listed module, keeping its routes, folder, tables and label.\n" +
		"- If module " + code + " is already in the system, update it to match the prototype: change only what differs, keep its data and migration history.\n" +
		"- Otherwise add module " + code + " with its own route segment and folder, and tables only for what the system does not keep yet; give it its entry in the module menu (A-01) and in users and rights (A-02).\n" +
		"- Before you create any table, use the data the system already keeps: list what module " + code + " keeps (its PRD, its prototype's types and data) and what the system's Prisma schema already holds, and match them by what they are in the business. " +
		"Where the system already keeps a thing (customers, products, staff, documents), use that table, with a side table of " + code + "'s own for fields it lacks. " +
		"Ownership the module's PRD claims covers only what the system does not keep yet. " +
		"Rights stay in force on shared data: " + code + "'s actions check " + code + "'s own rights, and editing or deleting a record another module owns also needs the owner module's right for that action. " +
		"The reference's \"Data the system already keeps\" section says how.\n" +
		"- Leave every other module's screens, routes and tables as they are.\n" +
		"- Delete " + path.Dir(zip) + " when the module is in place; CRN removes incoming/ before it commits in any case.\n"
}

// systemLayoutNote is what B-01's first build adds to the harness prompt.
func systemLayoutNote(sys *systemPayload) string {
	return "\n\nSYSTEM: this app is module " + sys.Module.Code + " \"" + sys.Module.Name + "\" of the customer system \"" + sys.Name + "\", whose modules, in menu order, are:\n" +
		menu(sys, "← this build") +
		"Build it in the system layout from the start, as the fitt-build skill's " + systemReference + " describes: " +
		"the module menu (A-01) as the home page, users and rights per module (A-02), and this prototype as module " + sys.Module.Code + ". " +
		"Only this module's screens are built now; the menu lists the modules the app contains, and later builds add the others."
}

// freestyleFor is what the build's app is as a Freestyle module: what the request says, or
// for any other build of it what its repository says. Nil for every other app.
func freestyleFor(spec payloadSpec, workDir string) (*buildstep.Freestyle, error) {
	sys := spec.System
	if sys == nil {
		return buildstep.ReadFreestyle(workDir)
	}
	if !sys.isFreestyle() {
		return nil, nil
	}
	return &buildstep.Freestyle{Code: sys.Module.Code, Name: sys.Module.Name, System: sys.Name}, nil
}

// freestyleNote is what an F's first build adds to the harness prompt.
func freestyleNote(sys *systemPayload) string {
	return "\n\nFREESTYLE MODULE: this app is " + sys.Module.Code + " \"" + sys.Module.Name + "\" of the customer system \"" + sys.Name + "\". " +
		"It is an app of its own, with its own repository, its own database, its own look and its own install. " +
		"The customer opens it from the menu of the system's main app, which is another application and is not in this repository. " +
		"All the two share is who the person is: people come in through the main app, and this app keeps one reserve administrator of its own. " +
		"Build that entrance as the fitt-build skill's " + freestyleReference + " describes for the F app. " +
		"Read no other module's data and build no module menu. " + buildstep.FreestyleFile + " at the root holds the module's code, name and system; it is CRN's file."
}

// freestyleChange is the edit instruction for an F that has built before. Like
// moduleChange it is one item to CRN's item split.
func freestyleChange(sys *systemPayload, zip string) string {
	code := sys.Module.Code
	return "อัปเดตแอป " + code + " " + sys.Module.Name + " ของระบบ " + sys.Name + "\n\n" +
		"This repository is " + code + " \"" + sys.Module.Name + "\", a Freestyle module of the customer system \"" + sys.Name + "\": an app of its own, with its own database, that the customer opens from the system's menu. " +
		"Its newest FITT Builder prototype is the zip at " + zip + ". Extract it in that folder, read its docs/BRD.md and docs/PRD.md, and bring this app up to date with it:\n" +
		"- Change only what differs. Keep the app's data, accounts and migration history: what the prototype adds comes as new migrations, and nothing already stored is dropped.\n" +
		"- People come in through the system's main app, as the fitt-build skill's " + freestyleReference + " describes for the F app. Add that entrance if the app does not have it yet: an app that was built before it became a Freestyle module still has only a sign-in of its own.\n" +
		"- It stays an app of its own: it reads no other module's data and has no module menu.\n" +
		"- Delete " + path.Dir(zip) + " when the app is up to date; CRN removes incoming/ before it commits in any case.\n"
}

// everBuilt reports whether the project has a successful build: for a system
// job's base project, whether the system repo exists to add a module to; for an
// F's own, whether its app does.
func (m *manager) everBuilt(ctx context.Context, projectID uuid.UUID) (bool, error) {
	traces, err := m.store.ListBuildTraces(ctx, projectID)
	if err != nil {
		return false, err
	}
	for _, t := range traces {
		if t.Outcome == string(domain.JobDone) {
			return true, nil
		}
	}
	return false, nil
}

// writeIncoming puts the module's prototype into the work dir of the repo it goes into,
// replacing whatever an earlier run left under incoming/.
func writeIncoming(workDir string, files []buildstep.FileEntry) error {
	if err := dropIncoming(workDir); err != nil {
		return err
	}
	return buildstep.WriteFiles(workDir, files)
}

// dropIncoming removes incoming/ so no prototype is ever committed or shipped.
func dropIncoming(workDir string) error {
	return os.RemoveAll(filepath.Join(workDir, "incoming"))
}
