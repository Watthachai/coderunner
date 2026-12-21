-- 0014_trace_summary.sql — what the idle dashboard shows of a finished build (21 Dec 2026):
-- how long each step took, the module a system build added, the image it named, and the
-- last thing FTC DV was told. Additive only; existing traces are filled from what they hold.

ALTER TABLE job_traces ADD COLUMN IF NOT EXISTS marks       JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE job_traces ADD COLUMN IF NOT EXISTS module_code TEXT  NOT NULL DEFAULT '';
ALTER TABLE job_traces ADD COLUMN IF NOT EXISTS image_ref   TEXT  NOT NULL DEFAULT '';

-- The steps of a build are its build_phase events, in order.
UPDATE job_traces t SET marks = COALESCE((
    SELECT jsonb_agg(jsonb_build_object('phase', x.e->>'phase', 'at', x.e->>'timestamp') ORDER BY x.ord)
    FROM jsonb_array_elements(t.events) WITH ORDINALITY AS x(e, ord)
    WHERE x.e->>'event' = 'build_phase' AND COALESCE(x.e->>'phase', '') <> ''
), '[]'::jsonb)
WHERE t.marks = '[]'::jsonb;

UPDATE job_traces t SET
    module_code = COALESCE(j.payload->'system'->'module'->>'code', ''),
    image_ref   = COALESCE(j.docker_tag, '')
FROM project_jobs j
WHERE j.id = t.job_id AND t.module_code = '' AND t.image_ref = '';

-- The last callback CRN sent FTC DV for a job: what it said, FTC DV's HTTP answer
-- (0: it never got there) and when.
CREATE TABLE IF NOT EXISTS ftc_callbacks (
    job_id      UUID        PRIMARY KEY REFERENCES project_jobs(id) ON DELETE CASCADE,
    status      TEXT        NOT NULL,
    http_status INTEGER     NOT NULL,
    sent_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
