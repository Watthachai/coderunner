package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// A customer system: several FITT Builder projects, each a module with a code
// (B-01, B-02, …), built by CRN into ONE repo — the first module's. FITT
// Builder sends the block with every module's ingest; CRN queues every such
// request on the base project so the system's builds run one at a time on its
// branch (handleIngest), and the job decides when it runs whether this is the
// first build of B-01 or a module edit of the system repo (internal/jobs).
//
// A Freestyle module (F-01, F-02, …) is not part of that repo. It is an app of its
// own that the customer opens from the system's menu, so its request takes the
// ordinary path: its own project, its own repo, no wait for B-01.

// systemModule is one entry of the system's menu. The ingest's own module
// carries no project_id: it is the request's project.
type systemModule struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id,omitempty"`
}

type systemSpec struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Module        systemModule   `json:"module"`
	BaseProjectID string         `json:"base_project_id"`
	Modules       []systemModule `json:"modules"`
}

// A module is B-NN, C-NN for a consult module (a module like any other,
// numbered on its own and listed after the B modules), or F-NN for a Freestyle
// module (an app of its own).
var moduleCode = regexp.MustCompile(`^[BCF]-\d{2}$`)

// freestyle reports whether the module is an app of its own.
func (m systemModule) freestyle() bool { return strings.HasPrefix(m.Code, "F-") }

// validateSystem checks a system block against the request's project and
// returns the project the job is queued on: the base, or an F's own.
func validateSystem(s *systemSpec, projectID uuid.UUID) (uuid.UUID, error) {
	if strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.Name) == "" {
		return uuid.Nil, errors.New("system: id and name are required")
	}
	if !moduleCode.MatchString(s.Module.Code) {
		return uuid.Nil, fmt.Errorf("system: module code %q is not B-NN, C-NN or F-NN", s.Module.Code)
	}
	base, err := uuid.Parse(s.BaseProjectID)
	if err != nil || base == uuid.Nil {
		return uuid.Nil, errors.New("system: base_project_id must be a uuid")
	}
	seen := map[string]bool{}
	var self, hasBase bool
	for _, m := range s.Modules {
		if !moduleCode.MatchString(m.Code) || seen[m.Code] {
			return uuid.Nil, fmt.Errorf("system: module code %q is not B-NN, C-NN or F-NN, or repeats", m.Code)
		}
		if m.freestyle() && m.Code != s.Module.Code {
			return uuid.Nil, fmt.Errorf("system: %s is an app of its own; only its own request lists it", m.Code)
		}
		seen[m.Code] = true
		id, err := uuid.Parse(m.ProjectID)
		if err != nil {
			return uuid.Nil, fmt.Errorf("system: module %s has no project_id", m.Code)
		}
		self = self || (id == projectID && m.Code == s.Module.Code)
		hasBase = hasBase || id == base
	}
	if !self {
		return uuid.Nil, errors.New("system: the project sent is not in the system's modules under its code")
	}
	if !hasBase {
		return uuid.Nil, errors.New("system: the base project is not in the system's modules")
	}
	if s.Module.freestyle() {
		return projectID, nil
	}
	return base, nil
}

// systemJobPayload is the job payload of a system request: the ingest body, the
// mode that sends the job down the system path, and the base project's name —
// the branch is named after the project the job runs on.
func systemJobPayload(body ingestBody, baseName string) ([]byte, error) {
	body.Name = baseName
	return json.Marshal(struct {
		ingestBody
		Mode string `json:"mode"`
	}{body, "system_module"})
}

// ingestModule queues a later module (B-02, …) on the system's base project:
// its repo, its branch, its queue. The base must be known to CRN — B-01 sent
// first — and be the same org's: a request must not build into another org's
// repo. Whether B-01 has actually built is the job's to check when it runs, so
// a module sent right behind B-01 waits for it in the same queue.
func (s *server) ingestModule(w http.ResponseWriter, r *http.Request, body ingestBody, orgID, baseID uuid.UUID) {
	base, err := s.store.GetProject(r.Context(), baseID)
	if errors.Is(err, domain.ErrNotFound) {
		s.writeError(w, r, http.StatusConflict, "ต้องส่ง B-01 ของระบบ "+body.System.Name+" ไป Code Runner ก่อน แล้วจึงส่งโมดูลนี้")
		return
	}
	if err != nil {
		s.logger.Error("get base project failed", "err", err, "project_id", baseID)
		s.writeError(w, r, http.StatusInternalServerError, "lookup failed")
		return
	}
	if base.OrgID != orgID {
		s.logger.Warn("system module names a base project of another org", "base", baseID, "base_org", base.OrgID, "request_org", orgID)
		s.writeError(w, r, http.StatusConflict, "โมดูลแรกของระบบนี้อยู่คนละองค์กรกับโมดูลที่ส่งมา")
		return
	}
	payload, err := systemJobPayload(body, base.Name)
	if err != nil {
		s.logger.Error("marshal module payload failed", "err", err, "project_id", baseID)
		s.writeError(w, r, http.StatusInternalServerError, "could not encode payload")
		return
	}
	job, withheld, err := s.enqueueBuild(r, base.ID, base.OrgID, payload, domain.EnqueueOptions{})
	if err != nil {
		s.logger.Error("enqueue module job failed", "err", err, "project_id", baseID)
		s.writeError(w, r, http.StatusInternalServerError, "could not enqueue build")
		return
	}
	s.writeJSON(w, r, http.StatusAccepted, withFTCDV(map[string]any{
		"project_id": base.ID,
		"job_id":     job.ID,
		"build_no":   job.BuildNo,
		"org_id":     base.OrgID,
		"git_remote": s.gitRemote,
		"git_branch": "crn/" + branchSlug(base.Name) + "-" + base.ID.String()[:8],
		"status":     job.Status,
		"module":     body.System.Module.Code,
	}, withheld))
}
