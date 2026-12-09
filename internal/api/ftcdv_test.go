package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// FTC DV knows only the jobs it asked for, and answers 409 to a callback for any
// other (agreed at the 28 Oct switch). Warehouse_MTS #5 (9 Dec 2026) was started
// with the operator's key in DV's org, and its first callback got that 409. A build
// the operator starts in an org that reports to DV is a rehearsal: it reports
// nothing to DV. Builds DV starts, and any caller not known to be the operator,
// report as before.

const laptop = "172.168.1.140"

func ftcdvServer(t *testing.T) (http.Handler, *rehearsalJobs, uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	dvOrg := uuid.New()
	inDV, elsewhere := uuid.New(), uuid.New()
	st := &orgStore{projects: map[uuid.UUID]*domain.Project{
		inDV:      {ID: inDV, OrgID: dvOrg, Name: "Warehouse_MTS"},
		elsewhere: {ID: elsewhere, OrgID: uuid.New(), Name: "Own"},
	}}
	jm := &rehearsalJobs{}
	s := &server{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), store: st, jm: jm,
		internalTokens:  map[string]string{"fittcore": sha("ftc-secret"), "operator": sha("op-secret")},
		internalOpenIPs: map[netip.Addr]bool{netip.MustParseAddr(laptop): true},
		ftcdvOrgs:       map[uuid.UUID]bool{dvOrg: true},
	}
	r := chi.NewRouter()
	r.Use(s.peerAddr)
	r.Use(s.internalAuth)
	r.Post("/internal/projects", s.handleIngest)
	r.Post("/internal/projects/{id}/edit", s.handleEditProject)
	return r, jm, dvOrg, inDV, elsewhere
}

func send(h http.Handler, from, bearer, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.RemoteAddr = from + ":51234"
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestAnEditTheOperatorStartsInDVsOrgReportsNothingToDV(t *testing.T) {
	cases := []struct {
		name      string
		from      string
		bearer    string
		dvProject bool
		rehearsal bool
	}{
		{"operator's key, DV's org", "127.0.0.1", "op-secret", true, true},
		{"operator's laptop, DV's org", laptop, "", true, true},
		{"DV's key, DV's org", "172.168.1.222", "ftc-secret", true, false},
		{"operator's key, another org", "127.0.0.1", "op-secret", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, jm, _, inDV, elsewhere := ftcdvServer(t)
			pid := elsewhere
			if c.dvProject {
				pid = inDV
			}
			w := send(h, c.from, c.bearer, "/internal/projects/"+pid.String()+"/edit", `{"change":"x"}`)
			if w.Code != http.StatusAccepted {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			got := len(jm.with) == 1 && jm.with[0].Rehearsal
			if got != c.rehearsal {
				t.Fatalf("rehearsal %v (with %+v, plain %d), want %v", got, jm.with, jm.plain, c.rehearsal)
			}
			if c.rehearsal && (!strings.Contains(w.Body.String(), `"rehearsal":true`) || !strings.Contains(w.Body.String(), "FTC DV")) {
				t.Errorf("the reply does not say the build reports nothing to FTC DV: %s", w.Body.String())
			}
			if !c.rehearsal && jm.plain != 1 {
				t.Errorf("want the usual enqueue, got plain %d with %+v", jm.plain, jm.with)
			}
		})
	}
}

func TestAnIngestTheOperatorStartsInDVsOrgReportsNothingToDV(t *testing.T) {
	h, jm, dvOrg, inDV, _ := ftcdvServer(t)
	body := `{"project_id":"` + inDV.String() + `","org_id":"` + dvOrg.String() + `","name":"Warehouse_MTS"}`
	if w := send(h, "127.0.0.1", "op-secret", "/internal/projects", body); w.Code != http.StatusAccepted || len(jm.with) != 1 || !jm.with[0].Rehearsal {
		t.Fatalf("operator ingest: %d %s, with %+v", w.Code, w.Body.String(), jm.with)
	}
	if w := send(h, "172.168.1.222", "ftc-secret", "/internal/projects", body); w.Code != http.StatusAccepted || jm.plain != 1 || len(jm.with) != 1 {
		t.Fatalf("DV ingest: %d %s, plain %d with %+v", w.Code, w.Body.String(), jm.plain, jm.with)
	}
}

// With /internal open (no tokens), nobody is known to be the operator: unchanged.
func TestWithoutTokensNothingIsWithheld(t *testing.T) {
	dvOrg, inDV := uuid.New(), uuid.New()
	jm := &rehearsalJobs{}
	srv := &server{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), jm: jm,
		store:     &orgStore{projects: map[uuid.UUID]*domain.Project{inDV: {ID: inDV, OrgID: dvOrg}}},
		ftcdvOrgs: map[uuid.UUID]bool{dvOrg: true}}
	w := httptest.NewRecorder()
	srv.handleEditProject(w, withID(httptest.NewRequest("POST", "/internal/projects/x/edit", strings.NewReader(`{"change":"x"}`)), inDV))
	if w.Code != http.StatusAccepted || jm.plain != 1 || len(jm.with) != 0 {
		t.Fatalf("%d, plain %d with %+v", w.Code, jm.plain, jm.with)
	}
}
