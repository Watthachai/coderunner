package domain

import (
	"context"
	"io"
	"time"

	"github.com/google/uuid"
)

// ports.go declares the cross-package interfaces (hexagonal "ports"). The
// concrete adapters live in their own packages:
//
//	Store        -> internal/store   (pgx-backed Postgres)
//	ClaudeRunner -> internal/claude  (spawns `claude --output-format stream-json`)
//	JobManager   -> internal/jobs    (queue + lifecycle + per-org advisory lock)
//	Notifier     -> internal/store   (writes build_events to the central DB)
//
// Implementers MUST satisfy these exactly. Method sets are final — do not add,
// remove, or re-type methods without updating every implementer and main.go.

// Store is the persistence port over the CRN Postgres database. All methods
// take a context for cancellation/deadlines. Implementations must be safe for
// concurrent use by multiple goroutines.
type Store interface {
	// --- Orgs ---
	// EnsureOrg upserts an org by id (INSERT ... ON CONFLICT (id) DO UPDATE SET
	// name = EXCLUDED.name). A zero id is replaced with gen_random_uuid(). The
	// persisted row (id, name, created_at) is read back into org.
	EnsureOrg(ctx context.Context, org *Org) error

	// --- Projects ---
	CreateProject(ctx context.Context, p *Project) error
	GetProject(ctx context.Context, id uuid.UUID) (*Project, error)
	ListProjectsByOrg(ctx context.Context, orgID uuid.UUID) ([]*Project, error)
	// BumpBuildNo atomically increments and returns the project's next build number.
	BumpBuildNo(ctx context.Context, projectID uuid.UUID) (int, error)
	// SetProjectRepo records the project's dedicated GitHub repo https clone URL
	// (the "one repo per project" model). Idempotent: called once per project the
	// first time its repo is ensured.
	SetProjectRepo(ctx context.Context, projectID uuid.UUID, repoURL string) error

	// --- Jobs ---
	CreateJob(ctx context.Context, j *Job) error
	GetJob(ctx context.Context, id uuid.UUID) (*Job, error)
	// JobByBuildNo resolves the job for a project's build number (used by the
	// live-logs WS to turn {project_id, build_no} into a job to subscribe to).
	// Returns ErrNotFound when no such build exists.
	JobByBuildNo(ctx context.Context, projectID uuid.UUID, buildNo int) (*Job, error)
	// UpdateJobStatus moves a job to a new status. errMsg is stored only for
	// JobFailed; pass "" otherwise.
	UpdateJobStatus(ctx context.Context, id uuid.UUID, status JobStatus, errMsg string) error
	// FailOrphanedBuilds marks every job still in 'building' as failed (stamping
	// error_msg + finished_at) and returns the reconciled rows with id, org_id,
	// build_no and docker_tag populated. A single-process server has no genuine in-flight
	// build at startup, so any lingering 'building' row is a ghost left by a
	// restart/crash mid-build. Called once on boot.
	FailOrphanedBuilds(ctx context.Context, errMsg string) ([]*Job, error)
	// SetJobSession persists the Claude Code session id (for --resume).
	SetJobSession(ctx context.Context, id uuid.UUID, sessionID string) error
	// SetJobDockerTag persists the produced image tag.
	SetJobDockerTag(ctx context.Context, id uuid.UUID, dockerTag string) error
	// SetJobClaudeConfig records the model and effort a build's Claude run
	// uses, so the dashboard can show them while it runs.
	SetJobClaudeConfig(ctx context.Context, id uuid.UUID, model, effort string) error
	// NextRunnableJob returns the oldest queued job that can start right now,
	// across every org, or (nil, nil) if none can. A queued job is runnable only
	// when its project has no build already in flight: two builds of one project
	// would share a working dir, so the scan skips that project and moves on.
	// Global FIFO order means no org starves another. This is the dispatcher's
	// only queue read.
	NextRunnableJob(ctx context.Context) (*Job, error)
	// FreezeProject lets no queued job of the project run except allowJob,
	// until UnfreezeProject. Other queued jobs wait; nothing is failed.
	FreezeProject(ctx context.Context, id uuid.UUID, reason string, allowJob uuid.UUID) error
	// UnfreezeProject lifts a freeze; a project that is not frozen is a no-op.
	UnfreezeProject(ctx context.Context, id uuid.UUID) error
	// NextQueuedJobForProject returns the project's oldest queued job, or
	// (nil, nil) when it has none. Status read model only — it ignores whether
	// the project is already building.
	NextQueuedJobForProject(ctx context.Context, projectID uuid.UUID) (*Job, error)
	// LastSession returns the session_id of the project's most recent job other than
	// jobID that has one ("" when none), which an edit build --resumes, and whether a
	// build that carried pictures has started since that job was queued (that job
	// included), so the pictures are in that session's history.
	LastSession(ctx context.Context, projectID, jobID uuid.UUID) (sessionID string, picturesSince bool, err error)
	// QueueDepth counts jobs in JobQueued for a project.
	QueueDepth(ctx context.Context, projectID uuid.UUID) (int, error)

	// GetProjectBuildCache returns the source hash + image tag of the project's last
	// successful fresh build (both "" when none). A fresh build whose source hash
	// matches can skip the AI conversion and reuse the image.
	GetProjectBuildCache(ctx context.Context, projectID uuid.UUID) (sourceHash, imageRef string, err error)
	// SetProjectBuildCache records the source hash + produced image tag after a build
	// (empty sourceHash for edit builds, which diverge the source).
	SetProjectBuildCache(ctx context.Context, projectID uuid.UUID, sourceHash, imageRef string) error

	// --- Edit requests ---
	CreateEditRequest(ctx context.Context, r *EditRequest) error
	GetEditRequest(ctx context.Context, id uuid.UUID) (*EditRequest, error)
	UpdateEditRequestStatus(ctx context.Context, id uuid.UUID, status EditRequestStatus, jobID *uuid.UUID) error

	// --- API keys (per-org auth) ---
	// OrgByAPIKeyHash resolves an org from a hashed API key, ignoring revoked
	// keys. Returns ErrNotFound when no active key matches.
	OrgByAPIKeyHash(ctx context.Context, hash string) (*Org, error)
	CreateAPIKey(ctx context.Context, k *APIKey) error

	// --- Per-project advisory lock (enforces "max 1 build per project") ---
	// AcquireProjectLock takes a PostgreSQL transaction-less session advisory
	// lock keyed by projectID. It returns ErrProjectLocked if another session
	// holds it (non-blocking pg_try_advisory_lock). The returned release func
	// MUST be called to unlock; it is safe to call multiple times.
	//
	// The lock is per PROJECT because that is what builds actually share: the
	// working dir (projectsDir/<project_id>), the git repo, and the image tag.
	// Different projects share nothing and build concurrently — how many at once
	// is bounded by the job manager's slot count, not by this lock.
	AcquireProjectLock(ctx context.Context, projectID uuid.UUID) (release func(), err error)

	// --- Skills (Claude Agent Skills registry) ---
	// ListSkills returns every skill, name-ordered (each skill's Files map is
	// always non-nil). SetSkillEnabled flips the enabled flag. DeleteSkill refuses
	// built-in skills (returns an error the api layer maps to 409).
	// EnsureBuiltinSkill (re)seeds a built-in skill from code: ON CONFLICT (name)
	// it UPDATEs body/description/files and forces is_builtin = true, but PRESERVES
	// the operator's enabled flag — so restart re-applies the canonical harness
	// while enable/disable stays an operator decision.
	ListSkills(ctx context.Context) ([]*Skill, error)
	GetSkill(ctx context.Context, name string) (*Skill, error)
	UpsertSkill(ctx context.Context, s *Skill) error
	SetSkillEnabled(ctx context.Context, name string, enabled bool) error
	DeleteSkill(ctx context.Context, name string) error
	EnsureBuiltinSkill(ctx context.Context, s *Skill) error

	// RecordSkillVersion snapshots the skill's CURRENT persisted row into
	// skill_versions at version = COALESCE(max,0)+1, tagged with note (e.g.
	// "edited" or "uploaded"). Called after every user-initiated change; never
	// from EnsureBuiltinSkill.
	RecordSkillVersion(ctx context.Context, name, note string) error
	// ListSkillVersions returns a skill's version history, newest first.
	ListSkillVersions(ctx context.Context, name string) ([]*SkillVersion, error)

	// --- Build settings (dashboard-chosen Claude model/effort) ---
	// GetBuildSettings returns the saved choice; ErrNotFound until the first save.
	GetBuildSettings(ctx context.Context) (*BuildSettings, error)
	// SaveBuildSettings upserts the single settings row and sets s.UpdatedAt.
	SaveBuildSettings(ctx context.Context, s *BuildSettings) error

	// --- Dashboard (operator console read model) ---
	// DashboardSnapshot returns a single point-in-time read model for the
	// operator console: vitals (counts), the in-flight builds, the FIFO queue,
	// every project with its latest-job summary, and a recent activity feed.
	// It is computed from a handful of parameter-free queries; slices are always
	// non-nil (so JSON renders [] not null).
	DashboardSnapshot(ctx context.Context) (*DashboardSnapshot, error)
	// StatsToday is the build figures for the day [from, to): counts of what
	// finished in it, build seconds and cost, its newest finished builds, and
	// what is building or queued now. Date, TZ and GeneratedAt are the caller's.
	StatsToday(ctx context.Context, from, to time.Time) (*StatsToday, error)
	// StatsHistory is the build figures up to `to`: totals for all time and for
	// [monthFrom, to), one period per 24 hours from daysFrom to `to` (oldest first,
	// zeros where nothing finished), when the first build was queued, and the
	// newest finished builds. Dates, Totals.Today, TZ and GeneratedAt are the
	// caller's.
	StatsHistory(ctx context.Context, monthFrom, daysFrom, to time.Time) (*StatsHistory, error)

	// --- Build traces (durable per-build state history) ---
	// SaveJobTrace snapshots one build's normalized event stream + derived
	// summary into job_traces (upsert by job_id). Called once, at the terminal
	// state, BEFORE the in-memory live buffer is discarded.
	SaveJobTrace(ctx context.Context, t *BuildTrace) error
	// RecordFTCCallback keeps the last callback CRN sent FTC DV for a job: the status
	// it said and FTC DV's HTTP answer (0 when it never got there).
	RecordFTCCallback(ctx context.Context, jobID uuid.UUID, status string, httpStatus int) error
	// ListBuildTraces returns a project's build traces, newest build first, with
	// Events omitted (the summary list). Empty slice when the project has none.
	ListBuildTraces(ctx context.Context, projectID uuid.UUID) ([]*BuildTrace, error)
	// RecentBuildTraces returns the most recent build traces across all projects,
	// newest first, with Events omitted. limit <= 0 falls back to a sane default.
	RecentBuildTraces(ctx context.Context, limit int) ([]*BuildTrace, error)
	// GetBuildTrace returns a single build trace by job id WITH its full Events
	// stream for replay. Returns ErrNotFound when no trace exists for the job.
	GetBuildTrace(ctx context.Context, jobID uuid.UUID) (*BuildTrace, error)

	// --- In-demo feedback (Edit Request Panel) ---
	// ListFeedback returns feedback requests newest first; status filters by the
	// lifecycle state (e.g. "new"), or "" for all. Always non-nil.
	ListFeedback(ctx context.Context, status string) ([]*FeedbackRequest, error)
	// GetFeedback returns one feedback request by id, ErrNotFound when absent.
	GetFeedback(ctx context.Context, id uuid.UUID) (*FeedbackRequest, error)
	// SetFeedbackStatus updates a request's status and, when jobID is non-nil,
	// links the edit build it was merged into. ErrNotFound when the id is absent.
	SetFeedbackStatus(ctx context.Context, id uuid.UUID, status string, jobID *uuid.UUID) error
	// ListFeedbackNeedingIssue returns feedback rows not yet mirrored to a GitHub
	// issue (issue_number IS NULL), oldest first, capped at limit, excluding ids
	// the caller has given up on (so they can't starve the fixed-size batch).
	ListFeedbackNeedingIssue(ctx context.Context, limit int, exclude []uuid.UUID) ([]*FeedbackRequest, error)
	// SetFeedbackIssue records the GitHub issue a feedback row was mirrored into,
	// only when it has none yet (compare-and-set); reports whether this call won.
	SetFeedbackIssue(ctx context.Context, id uuid.UUID, number int, url string) (bool, error)
	// ClaimFeedbackForApproval atomically moves a request from new/reviewing to
	// approved, reporting whether this call won (guards double-approve).
	ClaimFeedbackForApproval(ctx context.Context, id uuid.UUID) (bool, error)

	// Ping verifies connectivity (used by /healthz and startup checks).
	Ping(ctx context.Context) error
	// Close releases the connection pool.
	Close()
}

// ClaudeRunner spawns Claude Code and streams its decoded output. Owned by
// internal/claude.
type ClaudeRunner interface {
	// Run launches `claude --output-format stream-json` for the given job in
	// the project's working directory and streams decoded events to emit until
	// the process exits or ctx is cancelled.
	//
	// emit is called sequentially (never concurrently) for each event in order.
	// If resumeSessionID is non-empty, the runner passes --resume to continue a
	// prior session. The returned RunResult carries the terminal cost/session.
	//
	// Implementations MUST return a non-nil error if the process exits non-zero
	// or fails to start; emit errors should abort the run and propagate.
	Run(ctx context.Context, spec RunSpec, emit func(ClaudeEvent) error) (RunResult, error)
}

// RunSpec is the fully-resolved input for one Claude Code invocation.
type RunSpec struct {
	JobID           uuid.UUID
	ProjectID       uuid.UUID
	WorkDir         string // /projects/{project_id}
	Prompt          string // change description / requirement handed to Claude
	ResumeSessionID string // empty for a fresh session
	// Model / Effort are this build's snapshot of the model and effort
	// (internal/buildsettings), passed as --model / --effort.
	Model  string
	Effort string
	// Tools, when set, are the only tools the agent gets (--tools): the reviewer of a
	// build's items reads and does not write.
	Tools []string
	// StdoutTrace and StderrTrace, when set, also receive every byte the CLI prints,
	// unparsed: the agent's whole output, for the check of what a build may not print.
	StdoutTrace io.Writer
	StderrTrace io.Writer
	// StopGroupOnExit kills what is left of the agent's process group as soon as the
	// agent exits, however it exits.
	StopGroupOnExit bool
}

// RunResult is the terminal outcome of a Claude Code run, from its last result
// line.
type RunResult struct {
	SessionID string
	// CostUSD is Claude's total_cost_usd: the session's running total, which a
	// --resume carries over from the session's earlier runs.
	CostUSD float64
	Success bool
}

// JobManager owns the queue, the build lifecycle, and the per-org concurrency
// rule (1 building job per org). Owned by internal/jobs.
type JobManager interface {
	// Enqueue records a new job (status=queued) and, if the org is idle, kicks
	// off processing asynchronously. Returns the created job (with build_no).
	Enqueue(ctx context.Context, projectID, orgID uuid.UUID, payload []byte) (*Job, error)

	// EnqueueWith is Enqueue with the operator's choices for this one job: an
	// id allocated in advance and/or the rehearsal switch (no FTC DV callbacks).
	EnqueueWith(ctx context.Context, projectID, orgID uuid.UUID, payload []byte, opts EnqueueOptions) (*Job, error)

	// HandleTrigger is invoked when FTC DV signals a queued job exists. It
	// attempts to start the next queued job for the org, respecting the lock.
	HandleTrigger(ctx context.Context, t TriggerRequest) error

	// Cancel requests cancellation of a queued or building job.
	Cancel(ctx context.Context, jobID uuid.UUID) error

	// Subscribe registers a live listener for normalized build events of a job
	// (used by the WebSocket handler). It returns the buffered history so far
	// (replayed to a client that connects/refreshes mid-build) plus a live
	// channel that is closed when the job finishes or ctx is cancelled;
	// unsubscribe via the returned func.
	Subscribe(ctx context.Context, jobID uuid.UUID) (history []BuildEventMsg, events <-chan BuildEventMsg, unsubscribe func())

	// Status returns the read model for a project's current/last job.
	Status(ctx context.Context, projectID uuid.UUID) (*ProjectStatusView, error)

	// ReconcileOrphans fails every job left in 'building' by a prior process
	// (restart/crash mid-build) and reports each as build_failed to subscribers
	// and FTC DV. A single-process server has no real in-flight build at boot, so
	// a lingering 'building' row is always a ghost. Runs once, at startup, before
	// the HTTP server accepts work.
	ReconcileOrphans(ctx context.Context)

	// ResumeQueued kicks the per-org worker for every org that still has queued
	// jobs at boot. Queued work is otherwise only drained on Enqueue/HandleTrigger;
	// a job queued before a restart would sit forever. Runs once at startup, after
	// ReconcileOrphans has cleared orphaned 'building' jobs.
	ResumeQueued(ctx context.Context)
}

// Notifier writes build_events to the central DB for fan-out to FBD and
// FTC DV (CRN-architecture.md §2.2). Owned by internal/store (it shares the
// pgx pool but targets the central DB DSN).
type Notifier interface {
	// Notify appends a build event. Implementations should also emit a Postgres
	// NOTIFY so subscribers using LISTEN are woken (TODO: channel name convention).
	Notify(ctx context.Context, e *BuildEvent) error
}
