package api

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// operatorToken is the name of the operator's own /internal token, whose value stays
// on the build machine (~/crn-secrets/operator-key).
const operatorToken = "operator"

type callerKey struct{}

// caller is who internalAuth let in: a token by its name, or one of the open
// addresses. operator is true for the operator's token and the open addresses.
type caller struct {
	name     string
	operator bool
}

func withCaller(r *http.Request, c caller) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
}

// WithFTCDVOrgs names the orgs whose builds report to FTC DV (CRN_FTC_DV_CALLBACK_ORGS).
func WithFTCDVOrgs(orgs map[uuid.UUID]bool) Option {
	return func(s *server) { s.ftcdvOrgs = orgs }
}

// withheldFromFTCDV says why a build the operator starts in an org that reports to
// FTC DV reports nothing to it, or "" when it reports as usual. FTC DV knows only
// the jobs it asked for and answers 409 to a callback for any other (agreed at the
// 28 Oct 2026 switch); Warehouse_MTS #5 (9 Dec) was the operator's, and got that 409.
// A caller not known to be the operator (FTC DV's own token, or none when /internal
// is open) changes nothing.
func (s *server) withheldFromFTCDV(r *http.Request, orgID uuid.UUID) string {
	c, _ := r.Context().Value(callerKey{}).(caller)
	if !c.operator || !s.ftcdvOrgs[orgID] {
		return ""
	}
	return "started by " + c.name + " in an org that reports to FTC DV, which knows only the jobs it asked for: " +
		"a rehearsal, so it reports nothing to FTC DV"
}

// enqueueBuild queues a build, as a rehearsal when withheldFromFTCDV says so, and
// returns that reason ("" for none) with the job.
func (s *server) enqueueBuild(r *http.Request, projectID, orgID uuid.UUID, payload []byte, opts domain.EnqueueOptions) (*domain.Job, string, error) {
	withheld := s.withheldFromFTCDV(r, orgID)
	if withheld != "" {
		opts.Rehearsal = true
		s.logger.Info("build reports nothing to FTC DV", "project_id", projectID, "org_id", orgID, "why", withheld)
	}
	if opts.JobID == uuid.Nil && !opts.Rehearsal && len(opts.Attachments) == 0 {
		job, err := s.jm.Enqueue(r.Context(), projectID, orgID, payload)
		return job, withheld, err
	}
	job, err := s.jm.EnqueueWith(r.Context(), projectID, orgID, payload, opts)
	return job, withheld, err
}

// withFTCDV adds to a 202 why the build reports nothing to FTC DV, when it does not.
func withFTCDV(reply map[string]any, withheld string) map[string]any {
	if withheld != "" {
		reply["rehearsal"] = true
		reply["ftc_dv"] = withheld
	}
	return reply
}
