package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// A trace keeps its steps, module and image, and reads back with the last callback FTC DV
// got for its job; a trace FTC DV was never told about reads back with none.
func TestATraceReadsBackItsSummaryAndTheLastCallback(t *testing.T) {
	st := openScratchStore(t)
	ctx := context.Background()
	org := &domain.Org{Name: "it"}
	if err := st.EnsureOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	proj := &domain.Project{ID: uuid.New(), OrgID: org.ID, Name: "it-project", Status: domain.ProjectActive}
	if err := st.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	job := func(n int) uuid.UUID {
		j := &domain.Job{ID: uuid.New(), ProjectID: proj.ID, OrgID: org.ID, Status: domain.JobQueued, BuildNo: n, Payload: []byte(`{}`)}
		if err := st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	at := time.Date(2026, 12, 20, 10, 1, 19, 0, time.UTC)
	told, quiet := job(18), job(19)
	if err := st.SaveJobTrace(ctx, &domain.BuildTrace{JobID: told, ProjectID: proj.ID, BuildNo: 18, Outcome: "done", Mode: "edit",
		Marks:      []domain.TraceMark{{Phase: "materialize", At: at}, {Phase: "verify", At: at.Add(70 * time.Minute)}},
		ModuleCode: "B-02", ImageRef: "reg/fitt/app:v18"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJobTrace(ctx, &domain.BuildTrace{JobID: quiet, ProjectID: proj.ID, BuildNo: 19, Outcome: "failed", Mode: "edit"}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordFTCCallback(ctx, told, "building", 200); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordFTCCallback(ctx, told, "released", 409); err != nil {
		t.Fatal(err)
	}

	recent, err := st.RecentBuildTraces(ctx, 4)
	if err != nil {
		t.Fatal(err)
	}
	byNo := map[int]*domain.BuildTrace{}
	for _, tr := range recent {
		byNo[tr.BuildNo] = tr
	}
	got := byNo[18]
	if got == nil || len(got.Marks) != 2 || got.Marks[1].Phase != "verify" || !got.Marks[1].At.Equal(at.Add(70*time.Minute)) ||
		got.ModuleCode != "B-02" || got.ImageRef != "reg/fitt/app:v18" {
		t.Fatalf("build 18 read back %+v", got)
	}
	if got.FTCStatus != "released" || got.FTCHTTP != 409 || got.FTCSentAt == nil {
		t.Errorf("build 18 callback %q %d %v, want the last one: released 409", got.FTCStatus, got.FTCHTTP, got.FTCSentAt)
	}
	if q := byNo[19]; q == nil || q.FTCStatus != "" || q.FTCHTTP != 0 || q.FTCSentAt != nil || q.Marks == nil || len(q.Marks) != 0 {
		t.Errorf("build 19 read back %+v", q)
	}
	one, err := st.GetBuildTrace(ctx, told)
	if err != nil || one.FTCStatus != "released" || one.ModuleCode != "B-02" {
		t.Errorf("GetBuildTrace: %+v %v", one, err)
	}
	if list, err := st.ListBuildTraces(ctx, proj.ID); err != nil || len(list) != 2 || list[0].BuildNo != 19 {
		t.Errorf("ListBuildTraces: %d %v", len(list), err)
	}
}

// Migration 0014 fills the summary of traces saved before it from what they hold.
func TestMigration0014FillsEarlierTraces(t *testing.T) {
	st, dsn := openScratchStoreDSN(t)
	ctx := context.Background()
	org := &domain.Org{Name: "it"}
	if err := st.EnsureOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	proj := &domain.Project{ID: uuid.New(), OrgID: org.ID, Name: "it-project", Status: domain.ProjectActive}
	if err := st.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	j := &domain.Job{ID: uuid.New(), ProjectID: proj.ID, OrgID: org.ID, Status: domain.JobQueued, BuildNo: 18,
		Payload: []byte(`{"mode":"system_module","system":{"module":{"code":"B-02"}}}`)}
	if err := st.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if err := st.SetJobDockerTag(ctx, j.ID, "reg/fitt/app:v18"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJobTrace(ctx, &domain.BuildTrace{JobID: j.ID, ProjectID: proj.ID, BuildNo: 18, Outcome: "done", Mode: "edit",
		Events: []domain.BuildEventMsg{
			{Kind: domain.WSBuildPhase, Phase: "pull", Timestamp: time.Date(2026, 12, 20, 10, 1, 17, 0, time.UTC)},
			{Kind: domain.WSToolCall, Tool: "Bash", Timestamp: time.Date(2026, 12, 20, 10, 2, 0, 0, time.UTC)},
			{Kind: domain.WSBuildPhase, Phase: "verify", Timestamp: time.Date(2026, 12, 20, 11, 11, 49, 0, time.UTC)},
		}}); err != nil {
		t.Fatal(err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// As a trace saved before 0014: nothing in the new columns.
	if _, err := conn.Exec(ctx, `UPDATE job_traces SET marks = '[]', module_code = '', image_ref = ''`); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../migrations/0014_trace_summary.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("0014 again: %v", err)
	}
	got, err := st.GetBuildTrace(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Marks) != 2 || got.Marks[0].Phase != "pull" || got.Marks[1].Phase != "verify" ||
		!got.Marks[1].At.Equal(time.Date(2026, 12, 20, 11, 11, 49, 0, time.UTC)) {
		t.Errorf("marks %+v", got.Marks)
	}
	if got.ModuleCode != "B-02" || got.ImageRef != "reg/fitt/app:v18" {
		t.Errorf("module %q image %q", got.ModuleCode, got.ImageRef)
	}
}
