package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// Today's stats count what finished inside the day, time what finished done or
// failed, add up every finished build's cost, and name projects as CRN does.
func TestStatsTodayCountsTheDay(t *testing.T) {
	st, dsn := openScratchStoreDSN(t)
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)

	org := &domain.Org{Name: "it"}
	if err := st.EnsureOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	proj := &domain.Project{ID: uuid.New(), OrgID: org.ID, Name: "งานตรวจสอบ", Status: domain.ProjectActive}
	if err := st.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	n := 0
	job := func(status string, started, finished *time.Time, cost float64) uuid.UUID {
		t.Helper()
		n++
		j := &domain.Job{ID: uuid.New(), ProjectID: proj.ID, OrgID: org.ID, Status: domain.JobQueued, BuildNo: n, Payload: []byte(`{}`)}
		if err := st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `UPDATE project_jobs SET status = $2, started_at = $3, finished_at = $4 WHERE id = $1`,
			j.ID, status, started, finished); err != nil {
			t.Fatal(err)
		}
		if cost > 0 {
			if err := st.SaveJobTrace(ctx, &domain.BuildTrace{JobID: j.ID, ProjectID: proj.ID, BuildNo: n, Outcome: status, Mode: "edit", CostUSD: cost}); err != nil {
				t.Fatal(err)
			}
		}
		return j.ID
	}
	at := func(d time.Duration) *time.Time { v := from.Add(d); return &v }

	job("done", at(-2*time.Hour), at(-time.Minute), 100)                // finished yesterday: left out
	job("done", at(time.Hour), at(time.Hour+10*time.Minute), 1.5)       // 600 s
	job("failed", at(2*time.Hour), at(2*time.Hour+5*time.Minute), 0.25) // 300 s
	job("cancelled", at(3*time.Hour), at(3*time.Hour+time.Hour), 0)     // counted, not timed
	job("done", at(24*time.Hour), at(25*time.Hour), 7)                  // tomorrow: left out
	job("building", at(4*time.Hour), nil, 0)
	job("queued", nil, nil, 0)

	got, err := st.StatsToday(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got.Done != 1 || got.Failed != 1 || got.Cancelled != 1 || got.Building != 1 || got.Queued != 1 {
		t.Errorf("counts done %d failed %d cancelled %d building %d queued %d, want 1 each",
			got.Done, got.Failed, got.Cancelled, got.Building, got.Queued)
	}
	if got.BuildSecondsTotal != 900 || got.BuildSecondsAvg != 450 {
		t.Errorf("seconds total %d avg %d, want 900 and 450", got.BuildSecondsTotal, got.BuildSecondsAvg)
	}
	if got.CostUSDTotal != 1.75 {
		t.Errorf("cost %v, want 1.75", got.CostUSDTotal)
	}
	if len(got.Recent) != 3 {
		t.Fatalf("recent = %+v, want the 3 builds finished today", got.Recent)
	}
	first := got.Recent[0]
	if first.Outcome != "cancelled" || first.Project != "งานตรวจสอบ" || first.Seconds != 3600 || !first.FinishedAt.Equal(*at(4 * time.Hour)) {
		t.Errorf("recent[0] = %+v, want the cancelled build, newest first", first)
	}
	if got.Recent[2].Outcome != "done" || got.Recent[2].CostUSD != 1.5 || got.Recent[2].Seconds != 600 {
		t.Errorf("recent[2] = %+v", got.Recent[2])
	}
	if len(got.BuildingNow) != 1 || got.BuildingNow[0].Project != "งานตรวจสอบ" || !got.BuildingNow[0].StartedAt.Equal(*at(4 * time.Hour)) {
		t.Errorf("building now = %+v", got.BuildingNow)
	}
}

// The history sums all time, the month and each 24 hours of the window by when
// builds finished, keeps empty days as zeros, and names when the first build
// was queued.
func TestStatsHistorySumsByWhenBuildsFinished(t *testing.T) {
	st, dsn := openScratchStoreDSN(t)
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)

	empty, err := st.StatsHistory(ctx, time.Now().Add(-time.Hour), time.Now().Add(-48*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if empty.Totals.Since != nil || len(empty.Days) != 2 || len(empty.Recent) != 0 || empty.Totals.All != (domain.StatsPeriod{}) {
		t.Errorf("empty history = %+v, want 2 zero days, no since, no builds", empty)
	}

	org := &domain.Org{Name: "it"}
	if err := st.EnsureOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	proj := &domain.Project{ID: uuid.New(), OrgID: org.ID, Name: "งานตรวจสอบ", Status: domain.ProjectActive}
	if err := st.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	// Bangkok midnights: the window is 3 days, 5..7 Dec; the month began 1 Dec.
	daysFrom := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	monthFrom := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	to := daysFrom.Add(72 * time.Hour)
	at := func(d time.Duration) *time.Time { v := daysFrom.Add(d); return &v }
	first := time.Date(2026, 10, 1, 2, 0, 0, 0, time.UTC)
	n := 0
	job := func(status string, queued time.Time, started, finished *time.Time, cost float64) {
		t.Helper()
		n++
		j := &domain.Job{ID: uuid.New(), ProjectID: proj.ID, OrgID: org.ID, Status: domain.JobQueued, BuildNo: n, Payload: []byte(`{}`)}
		if err := st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `UPDATE project_jobs SET status = $2, queued_at = $3, started_at = $4, finished_at = $5 WHERE id = $1`,
			j.ID, status, queued, started, finished); err != nil {
			t.Fatal(err)
		}
		if cost > 0 {
			if err := st.SaveJobTrace(ctx, &domain.BuildTrace{JobID: j.ID, ProjectID: proj.ID, BuildNo: n, Outcome: status, Mode: "edit", CostUSD: cost}); err != nil {
				t.Fatal(err)
			}
		}
	}
	end := func(s *time.Time, d time.Duration) *time.Time { v := s.Add(d); return &v }

	oct := first.Add(time.Hour)
	job("done", first, &first, &oct, 50)                                         // October: all time only, 3600 s
	job("failed", *at(-72 * time.Hour), at(-72*time.Hour), at(-71*time.Hour), 2) // 2 Dec: month, not the window
	job("done", *at(time.Hour), at(time.Hour), end(at(time.Hour), 10*time.Minute), 1.5)
	job("cancelled", *at(2 * time.Hour), at(2*time.Hour), at(3*time.Hour), 0.5)         // day 0, counted, not timed
	job("done", *at(71 * time.Hour), at(71*time.Hour), at(72*time.Hour-time.Second), 7) // last second of day 2
	job("done", *at(72 * time.Hour), at(72*time.Hour), at(73*time.Hour), 100)           // after `to`: left out
	job("building", *at(5 * time.Hour), at(5*time.Hour), nil, 0)
	job("queued", *at(6 * time.Hour), nil, nil, 0)

	got, err := st.StatsHistory(ctx, monthFrom, daysFrom, to)
	if err != nil {
		t.Fatal(err)
	}
	wantAll := domain.StatsPeriod{Done: 3, Failed: 1, Cancelled: 1, BuildSeconds: 3600 + 3600 + 600 + 3599, CostUSD: 61}
	if got.Totals.All != wantAll {
		t.Errorf("all = %+v, want %+v", got.Totals.All, wantAll)
	}
	wantMonth := domain.StatsPeriod{Done: 2, Failed: 1, Cancelled: 1, BuildSeconds: 3600 + 600 + 3599, CostUSD: 11}
	if got.Totals.Month != wantMonth {
		t.Errorf("month = %+v, want %+v", got.Totals.Month, wantMonth)
	}
	if len(got.Days) != 3 {
		t.Fatalf("days = %+v, want 3", got.Days)
	}
	if d := got.Days[0].StatsPeriod; d != (domain.StatsPeriod{Done: 1, Cancelled: 1, BuildSeconds: 600, CostUSD: 2}) {
		t.Errorf("day 0 = %+v", d)
	}
	if d := got.Days[1].StatsPeriod; d != (domain.StatsPeriod{}) {
		t.Errorf("day 1 = %+v, want zeros", d)
	}
	if d := got.Days[2].StatsPeriod; d != (domain.StatsPeriod{Done: 1, BuildSeconds: 3599, CostUSD: 7}) {
		t.Errorf("day 2 = %+v", d)
	}
	if got.Totals.Since == nil || !got.Totals.Since.Equal(first) {
		t.Errorf("since = %v, want %v", got.Totals.Since, first)
	}
	if len(got.Recent) != 5 || got.Recent[0].CostUSD != 7 || got.Recent[4].Outcome != "done" || got.Recent[4].CostUSD != 50 {
		t.Errorf("recent = %+v, want the 5 finished builds up to `to`, newest first", got.Recent)
	}
}
