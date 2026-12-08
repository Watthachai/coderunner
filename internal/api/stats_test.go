package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// statsGuarded runs one request through internalAuth with the /internal tokens
// and the stats-only tokens, and reports the status and whether the handler ran.
func statsGuarded(t *testing.T, req *http.Request) (int, bool) {
	t.Helper()
	s := &server{logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		internalTokens: map[string]string{"operator": sha("op-secret")},
		statsTokens:    map[string]string{"display": sha("display-secret")}}
	ran := false
	h := s.internalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran = true
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, ran
}

// The desk display's token reads today's stats and is refused everywhere else,
// above all where builds are started, edited or cancelled.
func TestTheStatsTokenOpensOnlyTodaysStats(t *testing.T) {
	cases := []struct {
		name   string
		method string
		target string
		bearer string
		proto  string
		want   int
	}{
		{"stats token reads today's stats", http.MethodGet, "/internal/stats/today", "display-secret", "", http.StatusOK},
		{"operator token reads them too", http.MethodGet, "/internal/stats/today", "op-secret", "", http.StatusOK},
		{"no token", http.MethodGet, "/internal/stats/today", "", "", http.StatusUnauthorized},
		{"stats token cannot post there", http.MethodPost, "/internal/stats/today", "display-secret", "", http.StatusUnauthorized},
		{"stats token on another path under it", http.MethodGet, "/internal/stats/today/x", "display-secret", "", http.StatusUnauthorized},
		{"stats token on the dashboard", http.MethodGet, "/internal/dashboard", "display-secret", "", http.StatusUnauthorized},
		{"stats token starting an edit build", http.MethodPost, "/internal/projects/p/edit", "display-secret", "", http.StatusUnauthorized},
		{"stats token ingesting a build", http.MethodPost, "/internal/projects", "display-secret", "", http.StatusUnauthorized},
		{"stats token cancelling a build", http.MethodPost, "/internal/jobs/x/cancel", "display-secret", "", http.StatusUnauthorized},
		{"stats token as a WebSocket subprotocol", http.MethodGet, "/internal/projects/p/jobs/1/logs", "", "crn-bearer, display-secret", http.StatusUnauthorized},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, c.target, nil)
			if c.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+c.bearer)
			}
			if c.proto != "" {
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
				req.Header.Set("Sec-WebSocket-Protocol", c.proto)
			}
			code, ran := statsGuarded(t, req)
			if code != c.want || ran != (c.want == http.StatusOK) {
				t.Errorf("status %d, handler ran %v; want %d", code, ran, c.want)
			}
		})
	}
}

type statsStore struct {
	domain.Store
	from, to time.Time
	stats    *domain.StatsToday
}

func (s *statsStore) StatsToday(_ context.Context, from, to time.Time) (*domain.StatsToday, error) {
	s.from, s.to = from, to
	return s.stats, nil
}

func getStats(t *testing.T, st *statsStore, now time.Time) (int, map[string]any, []byte) {
	t.Helper()
	s := &server{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), store: st,
		now: func() time.Time { return now }}
	rec := httptest.NewRecorder()
	s.handleStatsToday(rec, httptest.NewRequest(http.MethodGet, "/internal/stats/today", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, rec.Body.String())
	}
	return rec.Code, body, rec.Body.Bytes()
}

// "Today" is the Bangkok day: 01:30 on 8 Dec in Bangkok is still 7 Dec in UTC,
// and the day runs from Bangkok midnight to the next.
func TestStatsTodayIsTheBangkokDay(t *testing.T) {
	st := &statsStore{stats: &domain.StatsToday{}}
	now := time.Date(2026, 12, 7, 18, 30, 0, 0, time.UTC)
	code, body, _ := getStats(t, st, now)
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if body["date"] != "2026-12-08" || body["tz"] != "Asia/Bangkok" {
		t.Errorf("date %v tz %v, want 2026-12-08 Asia/Bangkok", body["date"], body["tz"])
	}
	if want := time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC); !st.from.Equal(want) {
		t.Errorf("from %v, want %v", st.from, want)
	}
	if want := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC); !st.to.Equal(want) {
		t.Errorf("to %v, want %v", st.to, want)
	}
	if body["generated_at"] != "2026-12-07T18:30:00Z" {
		t.Errorf("generated_at %v, want UTC now", body["generated_at"])
	}
}

// The store's figures go out under the agreed names; lists are [] when empty,
// cost is rounded to cents, and long project names are cut so the reply stays small.
func TestStatsTodayCarriesTheFigures(t *testing.T) {
	long := strings.Repeat("ระบบ", 50) // 200 runes of Thai
	finished := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	started := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	st := &statsStore{stats: &domain.StatsToday{
		Done: 3, Failed: 1, Cancelled: 1, Building: 1, Queued: 2,
		BuildSecondsTotal: 3600, BuildSecondsAvg: 900, CostUSDTotal: 41.23456,
		Recent: []domain.StatsBuild{
			{Project: long, Outcome: "done", Seconds: 960, CostUSD: 11.69687, FinishedAt: finished},
		},
		BuildingNow: []domain.StatsBuilding{{Project: "okr", StartedAt: started}},
	}}
	_, body, raw := getStats(t, st, time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC))

	for k, want := range map[string]float64{"done": 3, "failed": 1, "cancelled": 1, "building": 1, "queued": 2,
		"build_seconds_total": 3600, "build_seconds_avg": 900, "cost_usd_total": 41.23} {
		if body[k] != want {
			t.Errorf("%s = %v, want %v", k, body[k], want)
		}
	}
	recent, _ := body["recent"].([]any)
	if len(recent) != 1 {
		t.Fatalf("recent = %v", body["recent"])
	}
	r := recent[0].(map[string]any)
	if name, _ := r["project"].(string); len([]rune(name)) != 60 || !strings.HasPrefix(long, name) {
		t.Errorf("project %q (%d runes), want the first 60 runes", name, len([]rune(name)))
	}
	if r["outcome"] != "done" || r["seconds"] != float64(960) || r["cost_usd"] != 11.70 || r["finished_at"] != "2026-12-08T03:00:00Z" {
		t.Errorf("recent[0] = %v", r)
	}
	now, _ := body["building_now"].([]any)
	if len(now) != 1 || now[0].(map[string]any)["project"] != "okr" || now[0].(map[string]any)["started_at"] != "2026-12-08T04:00:00Z" {
		t.Errorf("building_now = %v", body["building_now"])
	}
	if len(raw) > 4096 {
		t.Errorf("reply is %d bytes, want under 4 KB", len(raw))
	}

	empty := &statsStore{stats: &domain.StatsToday{}}
	_, body, raw = getStats(t, empty, time.Now())
	if !strings.Contains(string(raw), `"recent":[]`) || !strings.Contains(string(raw), `"building_now":[]`) {
		t.Errorf("empty lists should be [], got %s", raw)
	}
}
