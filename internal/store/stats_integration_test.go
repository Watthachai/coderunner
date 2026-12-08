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
