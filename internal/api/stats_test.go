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
		{"stats token reads the history", http.MethodGet, "/internal/stats/history", "display-secret", "", http.StatusOK},
		{"stats token cannot post to the history", http.MethodPost, "/internal/stats/history", "display-secret", "", http.StatusUnauthorized},
		{"stats token under the history", http.MethodGet, "/internal/stats/history/x", "display-secret", "", http.StatusUnauthorized},
		{"stats token on another stats path", http.MethodGet, "/internal/stats", "display-secret", "", http.StatusUnauthorized},
		{"no token on the history", http.MethodGet, "/internal/stats/history", "", "", http.StatusUnauthorized},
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
	from, to  time.Time
	stats     *domain.StatsToday
	monthFrom time.Time
	history   *domain.StatsHistory
}

func (s *statsStore) StatsHistory(_ context.Context, monthFrom, daysFrom, to time.Time) (*domain.StatsHistory, error) {
	s.monthFrom, s.from, s.to = monthFrom, daysFrom, to
	return s.history, nil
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

func getHistory(t *testing.T, st *statsStore, now time.Time) (int, map[string]any, []byte) {
	t.Helper()
	s := &server{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), store: st,
		now: func() time.Time { return now }}
	rec := httptest.NewRecorder()
	s.handleStatsHistory(rec, httptest.NewRequest(http.MethodGet, "/internal/stats/history", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, rec.Body.String())
	}
	return rec.Code, body, rec.Body.Bytes()
}

// thirtyDays is what the store hands back for a 30-day window: zeros but for
// the days given.
func thirtyDays(set map[int]domain.StatsPeriod) []domain.StatsDay {
	days := make([]domain.StatsDay, 30)
	for i, p := range set {
		days[i].StatsPeriod = p
	}
	return days
}

// The history's days are Bangkok days: at 01:30 on 1 Dec in Bangkok (still
// 30 Nov in UTC) the month starts at Bangkok midnight on 1 Dec, the 30 days run
// 2 Nov..1 Dec, and they end at Bangkok midnight on 2 Dec.
func TestStatsHistoryIsInBangkokDays(t *testing.T) {
	st := &statsStore{history: &domain.StatsHistory{Days: thirtyDays(nil)}}
	code, body, _ := getHistory(t, st, time.Date(2026, 11, 30, 18, 30, 0, 0, time.UTC))
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if want := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC); !st.monthFrom.Equal(want) {
		t.Errorf("month from %v, want %v", st.monthFrom, want)
	}
	if want := time.Date(2026, 11, 1, 17, 0, 0, 0, time.UTC); !st.from.Equal(want) {
		t.Errorf("days from %v, want %v", st.from, want)
	}
	if want := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC); !st.to.Equal(want) {
		t.Errorf("to %v, want %v", st.to, want)
	}
	days, _ := body["days"].([]any)
	if len(days) != 30 {
		t.Fatalf("days = %d entries, want 30", len(days))
	}
	if first, last := days[0].(map[string]any)["date"], days[29].(map[string]any)["date"]; first != "2026-11-02" || last != "2026-12-01" {
		t.Errorf("days run %v..%v, want 2026-11-02..2026-12-01", first, last)
	}
	if body["tz"] != "Asia/Bangkok" || body["generated_at"] != "2026-11-30T18:30:00Z" {
		t.Errorf("tz %v generated_at %v", body["tz"], body["generated_at"])
	}
}

// The store's sums go out under the agreed names: today is the last day, costs
// are in cents, since is UTC, names are cut, and the reply stays small for the
// display even with 20 long Thai names.
func TestStatsHistoryCarriesTheFigures(t *testing.T) {
	since := time.Date(2026, 10, 1, 9, 30, 15, 500, time.FixedZone("x", 3600))
	long := strings.Repeat("ระบบ", 50)
	recent := make([]domain.StatsBuild, 20)
	for i := range recent {
		recent[i] = domain.StatsBuild{Project: long, Outcome: "cancelled", Seconds: 99999, CostUSD: 123.456,
			FinishedAt: time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)}
	}
	big := domain.StatsPeriod{Done: 99, Failed: 99, Cancelled: 99, BuildSeconds: 999999, CostUSD: 9999.99}
	days := make([]domain.StatsDay, 30)
	for i := range days {
		days[i].StatsPeriod = big
	}
	days[29].StatsPeriod = domain.StatsPeriod{Done: 2, Failed: 1, BuildSeconds: 5000, CostUSD: 27.166}
	st := &statsStore{history: &domain.StatsHistory{
		Totals: domain.StatsTotals{
			Month: domain.StatsPeriod{Done: 10, Failed: 3, Cancelled: 1, BuildSeconds: 40000, CostUSD: 210.004},
			All:   domain.StatsPeriod{Done: 99, Failed: 20, Cancelled: 5, BuildSeconds: 400000, CostUSD: 1999.995},
			Since: &since,
		},
		Days:   days,
		Recent: recent,
	}}
	_, body, raw := getHistory(t, st, time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC))

	totals := body["totals"].(map[string]any)
	today := totals["today"].(map[string]any)
	for k, want := range map[string]float64{"done": 2, "failed": 1, "cancelled": 0, "build_seconds": 5000, "cost_usd": 27.17} {
		if today[k] != want {
			t.Errorf("totals.today.%s = %v, want %v", k, today[k], want)
		}
	}
	if m := totals["month"].(map[string]any); m["done"] != float64(10) || m["cost_usd"] != 210.0 {
		t.Errorf("totals.month = %v", m)
	}
	if a := totals["all"].(map[string]any); a["done"] != float64(99) || a["build_seconds"] != float64(400000) || a["cost_usd"] != 2000.0 {
		t.Errorf("totals.all = %v", a)
	}
	if totals["since"] != "2026-10-01T08:30:15Z" {
		t.Errorf("since %v, want UTC to the second", totals["since"])
	}
	last := body["days"].([]any)[29].(map[string]any)
	if last["date"] != "2026-12-08" || last["done"] != float64(2) || last["cost_usd"] != 27.17 {
		t.Errorf("days[29] = %v", last)
	}
	r := body["recent"].([]any)
	if len(r) != 20 {
		t.Fatalf("recent = %d, want 20", len(r))
	}
	r0 := r[0].(map[string]any)
	if name, _ := r0["project"].(string); len([]rune(name)) != 60 {
		t.Errorf("project %d runes, want 60", len([]rune(name)))
	}
	if r0["cost_usd"] != 123.46 || r0["finished_at"] != "2026-12-08T03:00:00Z" {
		t.Errorf("recent[0] = %v", r0)
	}
	// 20 names of 60 Thai runes are 3.6 KB alone; real names average 42 bytes,
	// which puts a usual reply near 6 KB. The display sizes its buffer to this.
	if len(raw) > 10*1024 {
		t.Errorf("worst-case reply is %d bytes, want at most 10 KB", len(raw))
	}

	empty := &statsStore{history: &domain.StatsHistory{Days: thirtyDays(nil)}}
	_, body, raw = getHistory(t, empty, time.Now())
	if !strings.Contains(string(raw), `"recent":[]`) || !strings.Contains(string(raw), `"since":null`) {
		t.Errorf("empty history should have recent [] and since null, got %s", raw)
	}
}
