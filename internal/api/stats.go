package api

import (
	"math"
	"net/http"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// statsTodayPath is the one route a stats-only token opens (internalAuth).
const statsTodayPath = "/internal/stats/today"

// bangkok is the day today's stats count in. Thailand keeps +07:00 all year, so a
// fixed zone needs no time zone database on the build machine.
var bangkok = time.FixedZone("Asia/Bangkok", 7*60*60)

// statsNameRunes is how much of a project's name today's stats carry, so the reply
// stays small for a display (Thai names are 3 bytes a rune).
const statsNameRunes = 60

// Option sets something on the server NewServer builds.
type Option func(*server)

// WithStatsTokens lets bearer tokens with these SHA-256 hashes (name -> hex) read
// GET /internal/stats/today, and nothing else.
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
	if st.Recent == nil {
		st.Recent = []domain.StatsBuild{}
	}
	for i := range st.Recent {
		b := &st.Recent[i]
		b.Project = firstRunes(b.Project, statsNameRunes)
		b.CostUSD = cents(b.CostUSD)
		b.FinishedAt = b.FinishedAt.UTC().Truncate(time.Second)
	}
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

func cents(usd float64) float64 { return math.Round(usd*100) / 100 }

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
