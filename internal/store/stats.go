package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/domain"
)

// StatsToday reads the figures for the day [from, to). A build belongs to the day
// it finished in; its seconds are started to finished; its cost is what its trace
// recorded (none when it has no trace).
func (s *pgStore) StatsToday(ctx context.Context, from, to time.Time) (*domain.StatsToday, error) {
	out := &domain.StatsToday{Recent: []domain.StatsBuild{}, BuildingNow: []domain.StatsBuilding{}}

	const counts = `
		WITH day AS (
			SELECT j.status,
			       EXTRACT(EPOCH FROM j.finished_at - j.started_at) AS secs,
			       COALESCE(t.cost_usd, 0) AS cost
			FROM project_jobs j
			LEFT JOIN job_traces t ON t.job_id = j.id
			WHERE j.status IN ('done', 'failed', 'cancelled')
			  AND j.finished_at >= $1 AND j.finished_at < $2
		)
		SELECT
			(SELECT count(*) FROM day WHERE status = 'done'),
			(SELECT count(*) FROM day WHERE status = 'failed'),
			(SELECT count(*) FROM day WHERE status = 'cancelled'),
			(SELECT count(*) FROM project_jobs WHERE status = 'building'),
			(SELECT count(*) FROM project_jobs WHERE status = 'queued'),
			(SELECT COALESCE(round(sum(secs)), 0)::bigint FROM day WHERE status IN ('done', 'failed') AND secs IS NOT NULL),
			(SELECT count(*) FROM day WHERE status IN ('done', 'failed') AND secs IS NOT NULL),
			(SELECT COALESCE(sum(cost), 0)::double precision FROM day)`
	var timed int64
	if err := s.pool.QueryRow(ctx, counts, from, to).Scan(
		&out.Done, &out.Failed, &out.Cancelled, &out.Building, &out.Queued,
		&out.BuildSecondsTotal, &timed, &out.CostUSDTotal,
	); err != nil {
		return nil, fmt.Errorf("store: stats today: %w", err)
	}
	if timed > 0 {
		out.BuildSecondsAvg = out.BuildSecondsTotal / timed
	}

	const recent = `
		SELECT p.name, j.status,
		       COALESCE(round(EXTRACT(EPOCH FROM j.finished_at - j.started_at)), 0)::bigint,
		       COALESCE(t.cost_usd, 0)::double precision, j.finished_at
		FROM project_jobs j
		JOIN projects p ON p.id = j.project_id
		LEFT JOIN job_traces t ON t.job_id = j.id
		WHERE j.status IN ('done', 'failed', 'cancelled')
		  AND j.finished_at >= $1 AND j.finished_at < $2
		ORDER BY j.finished_at DESC
		LIMIT 5`
	rows, err := s.pool.Query(ctx, recent, from, to)
	if err != nil {
		return nil, fmt.Errorf("store: stats today recent: %w", err)
	}
	for rows.Next() {
		var b domain.StatsBuild
		if err := rows.Scan(&b.Project, &b.Outcome, &b.Seconds, &b.CostUSD, &b.FinishedAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: stats today recent scan: %w", err)
		}
		out.Recent = append(out.Recent, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: stats today recent: %w", err)
	}

	const building = `
		SELECT p.name, COALESCE(j.started_at, j.queued_at)
		FROM project_jobs j
		JOIN projects p ON p.id = j.project_id
		WHERE j.status = 'building'
		ORDER BY j.started_at DESC NULLS LAST
		LIMIT 3`
	rows, err = s.pool.Query(ctx, building)
	if err != nil {
		return nil, fmt.Errorf("store: stats today building: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var b domain.StatsBuilding
		if err := rows.Scan(&b.Project, &b.StartedAt); err != nil {
			return nil, fmt.Errorf("store: stats today building scan: %w", err)
		}
		out.BuildingNow = append(out.BuildingNow, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: stats today building: %w", err)
	}
	return out, nil
}
