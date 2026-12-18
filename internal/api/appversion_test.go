package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
	"github.com/google/uuid"
)

type versionJobs struct {
	domain.JobManager
	payload []byte
}

func (j *versionJobs) Enqueue(_ context.Context, _, _ uuid.UUID, p []byte) (*domain.Job, error) {
	j.payload = p
	return &domain.Job{ID: uuid.New(), BuildNo: 43}, nil
}

// DV names the app's version in every edit request (18 Dec 2026); CRN hands it to the build,
// refuses one that is not ปี.เดือน.feature.function, and a request without one is still taken.
func TestAnEditRequestNamesTheAppVersion(t *testing.T) {
	s, _, _, pid := rehearsalServer()
	jm := &versionJobs{}
	s.jm = jm

	for _, tc := range []struct {
		body, want string // want: the payload's app_version, "" = absent
		code       int
	}{
		{`{"change":"x","app_version":"6.12.1.0"}`, `"6.12.1.0"`, 202},
		{`{"change":"x"}`, "", 202},
		{`{"change":"x","app_version":""}`, "", 202},
		{`{"change":"x","app_version":"1.0.0"}`, "", 400},
		{`{"change":"x","app_version":"6.13.1.0"}`, "", 400},
	} {
		jm.payload = nil
		w := httptest.NewRecorder()
		s.handleEditProject(w, withID(httptest.NewRequest("POST", "/internal/projects/x/edit", strings.NewReader(tc.body)), pid))
		if w.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.body, w.Code, w.Body.String(), tc.code)
			continue
		}
		if tc.code != 202 {
			if jm.payload != nil || !strings.Contains(w.Body.String(), "app_version") {
				t.Errorf("%s: queued, or the refusal does not name app_version: %s", tc.body, w.Body.String())
			}
			continue
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(jm.payload, &got); err != nil {
			t.Fatal(err)
		}
		if string(got["app_version"]) != tc.want {
			t.Errorf("%s: payload app_version %q, want %q", tc.body, got["app_version"], tc.want)
		}
	}
}
