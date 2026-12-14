package api

import (
	"math"
	"net/http"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// The routes a stats-only token opens (internalAuth), GET only.
const (
	statsTodayPath   = "/internal/stats/today"
	statsHistoryPath = "/internal/stats/history"
)

// isStatsPath is whether a stats-only token may read this path.
func isStatsPath(path string) bool { return path == statsTodayPath || path == statsHistoryPath }

// statsHistoryDays is how many Bangkok days the history lists, today included.
const statsHistoryDays = 30

// bangkok is the day today's stats count in. Thailand keeps +07:00 all year, so a
// fixed zone needs no time zone database on the build machine.
var bangkok = time.FixedZone("Asia/Bangkok", 7*60*60)

// statsNameRunes is how much of a project's name today's stats carry, so the reply
// stays small for a display (Thai names are 3 bytes a rune).
const statsNameRunes = 60

// Option sets something on the server NewServer builds.
type Option func(*server)

// WithStatsTokens lets bearer tokens with these SHA-256 hashes (name -> hex) read
// GET /internal/stats/today and /internal/stats/history, and nothing else.
func WithStatsTokens(hashes map[string]string) Option {
	return func(s *server) { s.statsTokens = hashes }
}

func (s *server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// handleStatsToday answers GET /internal/stats/today: the build figures for the
// Bangkok day so far, from its midnight. Times go out in UTC to the second, cost in
// USD to the cent.
func (s *server) handleStatsToday(w http.ResponseWriter, r *http.Request) {
	now := s.clock()
	local := now.In(bangkok)
	from := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, bangkok)
	st, err := s.store.StatsToday(r.Context(), from, from.AddDate(0, 0, 1))
	if err != nil {
		s.logger.Error("stats today failed", "err", err)
		s.writeError(w, r, http.StatusInternalServerError, "stats failed")
		return
	}
	st.Date = from.Format("2006-01-02")
	st.TZ = "Asia/Bangkok"
	st.GeneratedAt = now.UTC().Truncate(time.Second)
	st.CostUSDTotal = cents(st.CostUSDTotal)
	st.Recent = statsBuilds(st.Recent)
	if st.BuildingNow == nil {
		st.BuildingNow = []domain.StatsBuilding{}
	}
	for i := range st.BuildingNow {
		b := &st.BuildingNow[i]
		b.Project = firstRunes(b.Project, statsNameRunes)
		b.StartedAt = b.StartedAt.UTC().Truncate(time.Second)
	}
	s.writeJSON(w, r, http.StatusOK, st)
}

// handleStatsHistory answers GET /internal/stats/history: totals for the Bangkok
// day, month and all time, the last 30 Bangkok days oldest first, and the newest
// finished builds of any day. Same rules as today's stats.
func (s *server) handleStatsHistory(w http.ResponseWriter, r *http.Request) {
	now := s.clock()
	local := now.In(bangkok)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, bangkok)
	month := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, bangkok)
	from := today.AddDate(0, 0, 1-statsHistoryDays)
	h, err := s.store.StatsHistory(r.Context(), month, from, today.AddDate(0, 0, 1))
	if err != nil {
		s.logger.Error("stats history failed", "err", err)
		s.writeError(w, r, http.StatusInternalServerError, "stats failed")
		return
	}
	h.TZ = "Asia/Bangkok"
	h.GeneratedAt = now.UTC().Truncate(time.Second)
	if h.Days == nil {
		h.Days = []domain.StatsDay{}
	}
	for i := range h.Days {
		h.Days[i].Date = from.AddDate(0, 0, i).Format("2006-01-02")
		h.Days[i].CostUSD = cents(h.Days[i].CostUSD)
	}
	if n := len(h.Days); n > 0 {
		h.Totals.Today = h.Days[n-1].StatsPeriod
	}
	h.Totals.Month.CostUSD = cents(h.Totals.Month.CostUSD)
	h.Totals.All.CostUSD = cents(h.Totals.All.CostUSD)
	if h.Totals.Since != nil {
		since := h.Totals.Since.UTC().Truncate(time.Second)
		h.Totals.Since = &since
	}
	h.Recent = statsBuilds(h.Recent)
	s.writeJSON(w, r, http.StatusOK, h)
}

// statsBuilds readies finished builds for the display: never null, names cut,
// cost in cents, times UTC to the second.
func statsBuilds(builds []domain.StatsBuild) []domain.StatsBuild {
	if builds == nil {
		return []domain.StatsBuild{}
	}
	for i := range builds {
		b := &builds[i]
		b.Project = firstRunes(b.Project, statsNameRunes)
		b.CostUSD = cents(b.CostUSD)
		b.FinishedAt = b.FinishedAt.UTC().Truncate(time.Second)
	}
	return builds
}

func cents(usd float64) float64 { return math.Round(usd*100) / 100 }

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
