// Package jobs implements domain.JobManager: the build queue, the concurrency
// rules (1 building job per PROJECT, at most maxConcurrent across the whole
// server), and the full build lifecycle (CRN-architecture.md §2.4 "Build
// Lifecycle" and §3 state machine).
//
// OWNED BY: the 'jobs' implementer.
//
// Concurrency: builds of different projects run in parallel — they share
// nothing (own working dir, own repo, own image tag). Two builds of the SAME
// project would share a working dir, so a per-project advisory lock serializes
// those. Total parallelism is capped by a slot semaphore (CRN_MAX_CONCURRENT_
// BUILDS) because every build eventually runs a CPU-heavy docker build.
//
// Lifecycle of processing one job (run under the project lock, in its own goroutine):
//  1. store.AcquireProjectLock(ctx, projectID) — if domain.ErrProjectLocked,
//     leave it queued (another build owns the project); return without error.
//  2. store.UpdateJobStatus(job, JobBuilding); notifier.Notify(build_started).
//  3. runner.Run(ctx, RunSpec{...}, emit) where emit fans each ClaudeEvent out
//     to (a) live WS subscribers via Subscribe (translated to BuildEventMsg)
//     and (b) store.SetJobSession when a session id appears.
//  4. On success: TODO(crn) git commit + docker build/push + SetJobDockerTag,
//     then UpdateJobStatus(JobDone) + notifier.Notify(build_done).
//     On failure: UpdateJobStatus(JobFailed, err) + notifier.Notify(build_failed).
//  5. Release the project lock and the slot, then dispatch whatever is runnable
//     next (store.NextRunnableJob) — never interrupt, only chain.
//
// A simple in-memory map[jobID][]*subscriber guarded by a mutex backs the live
// WebSocket fan-out (Subscribe).
package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/attach"
	"github.com/Watthachai/fitt-coderunner/internal/buildsettings"
	"github.com/Watthachai/fitt-coderunner/internal/buildstep"
	"github.com/Watthachai/fitt-coderunner/internal/domain"
	"github.com/Watthachai/fitt-coderunner/internal/github"
	"github.com/Watthachai/fitt-coderunner/internal/lan"
)

// subscriberBuffer bounds each live WebSocket subscriber's channel. A slow
// consumer that fills its buffer drops events rather than stalling the build —
// the authoritative record is build_events in the central DB; the WS stream is
// best-effort live telemetry.
const subscriberBuffer = 64

// historyCap bounds the per-job replay buffer of live events. A WS that connects
// or refreshes mid-build is sent this history first so the console shows what
// already happened instead of a blank "waiting…" state.
const historyCap = 3000

// manager is the concrete domain.JobManager. It is unexported; callers receive
// it through the domain.JobManager interface from NewManager.
type manager struct {
	store    domain.Store
	runner   domain.ClaudeRunner
	notifier domain.Notifier
	logger   *slog.Logger

	// projectsDir is the absolute root under which each project's working dir
	// (projectsDir/<project_id>) is materialized and git-pushed.
	projectsDir string
	// beforeBuild runs before every build (SetBeforeBuild); nil: nothing.
	beforeBuild func(context.Context)
	// gitRemote is the push target for every build's branch. Empty -> push skipped.
	gitRemote string
	// githubOwner opts into the "one repo per project" model: when non-empty each
	// project gets its own repo "crn-<slug>-<id8>" under this owner and builds/edits
	// push to its "main"; when empty the legacy gitRemote+branch model is used.
	githubOwner string
	// repoPrivate makes per-project repos private (owner-model only).
	repoPrivate bool
	// runClaude toggles invoking Claude Code after files are materialized.
	runClaude bool
	// feedbackIngestURL is baked into the in-demo feedback widget injected into
	// every build (the PostgREST endpoint the widget POSTs to). Empty -> skip.
	feedbackIngestURL string
	// ftcdvCallbackURL / ftcdvCallbackToken: when set, CRN POSTs a build-status
	// callback to FTC DV on each lifecycle transition, IN ADDITION to the
	// build_events fan-out. Empty URL -> callback disabled.
	ftcdvCallbackURL   string
	ftcdvCallbackToken string
	// ftcdvCallbackOrgs are the orgs FTC DV orders builds for; only their
	// builds are reported to ftcdvCallbackURL.
	ftcdvCallbackOrgs map[uuid.UUID]bool
	// ftcdvClient posts the callbacks (callbackClient).
	ftcdvClient *http.Client
	// cbRetry is how a callback is retried; zero is the schedule agreed with
	// FTC DV (agreedCallbackRetry). Tests shorten it.
	cbRetry callbackRetry
	// lanWait waits for the local network to open to addr (host:port) when a
	// callback got no route to it; nil is lan.WaitOpen for lan.WaitLimit.
	lanWait func(ctx context.Context, addr string) error
	// cbLanes holds one lane per job with a callback in flight (callbackLane),
	// guarded by cbMu.
	cbMu    sync.Mutex
	cbLanes map[uuid.UUID]*callbackLane
	// buildImage toggles the docker-image pipeline; imageRegistry is the push
	// target prefix (empty -> build locally, no push); artifactDir, when set, is
	// where the air-gap bundle (docker save tarball + compose + INSTALL) is written.
	buildImage    bool
	imageRegistry string
	artifactDir   string
	// orgRegistries overrides imageRegistry for an org that has its own registry
	// project (Fittcore's UAT pulls from fitt/ftcdv-uat).
	orgRegistries map[uuid.UUID]string
	// mirrorRegistry, when set, receives a digest-identical copy of every pushed
	// image of an org without its own registry (Google Artifact Registry for the
	// GCP deploy path).
	mirrorRegistry string

	// forbiddenValuesDir holds each project's list of forbidden value hashes
	// (SetForbiddenValuesDir).
	forbiddenValuesDir string
	// reviewMinItems is the item count from which a second agent reviews a build's items;
	// zero: never (SetReviewMinItems, items.go).
	reviewMinItems int
	// attach keeps the pictures edit requests carry, a folder a job; nil keeps none
	// (SetAttachmentsDir, attachments.go).
	attach *attach.Store
	// keepSession are the projects whose builds resume their session even after a build
	// with pictures (SetKeepSessionAfterPictures, attachments.go).
	keepSession map[uuid.UUID]bool
	// purged holds, per job, when CRN deleted the pictures its request brought, for the
	// job's final callback (inputs_purged_at, attachments.go).
	purged sync.Map
	// pushCredentialDir, pushCredentialWait and pushCredentialPoll belong to the push
	// window (pushwindow.go).
	pushCredentialDir string
	// pushHelper, when set, pushes the build of a project in pushHelperProjects
	// (autopush.go).
	pushHelper         []string
	pushHelperProjects map[string]bool
	// pushWindowProjects are the GitLab projects whose every build pushes through the
	// window (SetPushWindowProjects).
	pushWindowProjects map[string]bool
	// runJobFn replaces runJob in a test of the dispatcher.
	runJobFn func(ctx context.Context, job *domain.Job)
	// projectRegistries overrides orgRegistries for one project (SetProjectRegistries).
	projectRegistries  map[uuid.UUID]string
	pushCredentialWait time.Duration
	pushCredentialPoll time.Duration
	pushWindowLimit    time.Duration
	revokePoll         time.Duration
	buildBudget        time.Duration
	// stopStrays ends what an agent left running; captureMachine, readRegistryTags and
	// loginCanPush read the machine and GitLab (pushwindow.go).
	stopStrays       func(ctx context.Context, since time.Time, logger *slog.Logger) ([]string, error)
	captureMachine   func(ctx context.Context) (buildstep.MachineState, error)
	readRegistryTags func(ctx context.Context, ref buildstep.ImageRef) (buildstep.RegistryTags, error)
	loginCanPush     func(ctx context.Context, ref buildstep.ImageRef, login string) (bool, error)
	// gates holds the open gate of each running build of a project with such a list,
	// guarded by gateMu (gate.go).
	gateMu sync.RWMutex
	gates  map[uuid.UUID]*jobGate

	// claudeDefaults is the environment's model/effort, used until an operator
	// saves a choice on the dashboard (internal/buildsettings).
	claudeDefaults buildsettings.Defaults

	// builds counts the builds dispatch has started. A build that sees it move, or sees
	// another slot taken, has shared the machine (gate.go: sharedMachine).
	builds atomic.Uint64
	// registryTurn is held by one gated build from its first read of the GitLab project's
	// tags to its last, so no other build's push lands between them (autopush.go).
	registryTurn chan struct{}

	// slots bounds how many builds run at once, server-wide. Every build ends in
	// a CPU-heavy docker build (cross-compiled to linux/amd64 under emulation on
	// macOS hosts), so unbounded fan-out would thrash the box instead of going
	// faster. Buffered to maxConcurrent; a send takes a slot, a receive frees it.
	slots chan struct{}

	mu      sync.Mutex
	subs    map[uuid.UUID][]*subscriber          // jobID -> live listeners
	hist    map[uuid.UUID][]domain.BuildEventMsg // jobID -> capped replay buffer
	cancels map[uuid.UUID]context.CancelFunc     // jobID -> interrupt the running build
}

// subscriber is one live WebSocket listener for a job's normalized events.
type subscriber struct {
	ch     chan domain.BuildEventMsg
	once   sync.Once // guards close(ch) so unsubscribe is idempotent
	closed bool      // guarded by manager.mu
}

// compile-time guard.
var _ domain.JobManager = (*manager)(nil)

// NewManager returns a domain.JobManager composed of the store, Claude runner,
// and notifier. projectsDir is the absolute root for per-project working dirs;
// gitRemote is the push target for the legacy shared-remote model (empty skips
// the push); githubOwner (when non-empty) opts into the "one repo per project"
// model with repoPrivate controlling repo visibility; runClaude toggles the
// Claude Code step; maxConcurrent caps how many builds run at once server-wide
// (values < 1 are clamped to 1). Signature is kept in lockstep with
// cmd/server/main.go.
func NewManager(
	store domain.Store,
	runner domain.ClaudeRunner,
	notifier domain.Notifier,
	logger *slog.Logger,
	projectsDir string,
	gitRemote string,
	githubOwner string,
	repoPrivate bool,
	runClaude bool,
	feedbackIngestURL string,
	ftcdvCallbackURL string,
	ftcdvCallbackToken string,
	ftcdvCallbackOrgs map[uuid.UUID]bool,
	ftcdvCallbackCA *x509.CertPool,
	buildImage bool,
	imageRegistry string,
	orgRegistries map[uuid.UUID]string,
	mirrorRegistry string,
	artifactDir string,
	maxConcurrent int,
	claudeDefaults buildsettings.Defaults,
) domain.JobManager {
	if logger == nil {
		logger = slog.Default()
	}
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	m := &manager{
		store:              store,
		runner:             runner,
		notifier:           notifier,
		logger:             logger.With("component", "jobs"),
		projectsDir:        projectsDir,
		gitRemote:          gitRemote,
		githubOwner:        githubOwner,
		repoPrivate:        repoPrivate,
		hist:               make(map[uuid.UUID][]domain.BuildEventMsg),
		runClaude:          runClaude,
		feedbackIngestURL:  feedbackIngestURL,
		ftcdvCallbackURL:   ftcdvCallbackURL,
		ftcdvCallbackToken: ftcdvCallbackToken,
		ftcdvCallbackOrgs:  ftcdvCallbackOrgs,
		ftcdvClient:        callbackClient(ftcdvCallbackCA),
		buildImage:         buildImage,
		imageRegistry:      imageRegistry,
		orgRegistries:      orgRegistries,
		mirrorRegistry:     mirrorRegistry,
		artifactDir:        artifactDir,
		claudeDefaults:     claudeDefaults,
		slots:              make(chan struct{}, maxConcurrent),
		registryTurn:       make(chan struct{}, 1),
		stopStrays:         buildstep.StopStrayProcesses,
		captureMachine:     buildstep.CaptureMachineState,
		readRegistryTags:   buildstep.ReadRegistryTags,
		loginCanPush:       buildstep.RegistryLoginCanPush,
		subs:               make(map[uuid.UUID][]*subscriber),
		cancels:            make(map[uuid.UUID]context.CancelFunc),
	}
	m.readLogs()
	return m
}

// Enqueue records a new job (status=queued) and kicks the dispatcher, which
// starts it right away if a build slot is free and the project is idle.
// Returns the created job (with build_no).
func (m *manager) Enqueue(ctx context.Context, projectID, orgID uuid.UUID, payload []byte) (*domain.Job, error) {
	return m.EnqueueWith(ctx, projectID, orgID, payload, domain.EnqueueOptions{})
}

// EnqueueWith is Enqueue with the operator's choices for this one job: an id
// allocated in advance (opts.JobID) and the rehearsal switch, which keeps every
// FTC DV callback of this job unsent (reportToFTC).
func (m *manager) EnqueueWith(ctx context.Context, projectID, orgID uuid.UUID, payload []byte, opts domain.EnqueueOptions) (*domain.Job, error) {
	id := opts.JobID
	if id == uuid.Nil {
		id = uuid.New()
	}
	// The pictures are in place before the job exists, so no worker can start it without them.
	if err := m.keepPictures(id, opts.Attachments); err != nil {
		return nil, err
	}
	recorded := false
	defer func() {
		if !recorded {
			m.dropPictures(id, m.logger)
		}
	}()

	buildNo, err := m.store.BumpBuildNo(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("jobs: bump build no: %w", err)
	}

	job := &domain.Job{
		ID:        id,
		ProjectID: projectID,
		OrgID:     orgID,
		Status:    domain.JobQueued,
		BuildNo:   buildNo,
		Payload:   json.RawMessage(payload),
		QueuedAt:  time.Now().UTC(),
		Rehearsal: opts.Rehearsal,
	}
	if err := m.store.CreateJob(ctx, job); err != nil {
		return nil, fmt.Errorf("jobs: create job: %w", err)
	}
	recorded = true

	m.logger.Info("job enqueued",
		"job_id", job.ID, "project_id", projectID, "org_id", orgID, "build_no", buildNo, "rehearsal", job.Rehearsal)

	// Kick off processing in the background. We do NOT inherit the request ctx
	// (it is cancelled when the HTTP handler returns); a build outlives the
	// enqueue call.
	go m.dispatch(context.Background())

	return job, nil
}

// HandleTrigger is invoked when FTC DV signals a queued job exists. It kicks
// the dispatcher, which starts whatever is runnable within the slot cap and the
// per-project lock. The trigger is only a notification — nothing in it is
// trusted; authoritative state is re-read from the store.
func (m *manager) HandleTrigger(ctx context.Context, t domain.TriggerRequest) error {
	m.logger.Info("trigger received",
		"job_id", t.JobID, "project_id", t.ProjectID, "org_id", t.OrgID)
	// Process in the background so the trigger HTTP call returns immediately and
	// the build is not bound to the request ctx.
	go m.dispatch(context.Background())
	return nil
}

// Cancel cancels a queued or building job. A building job is interrupted for
// real: the registered per-job cancel func is called, cancelling runCtx so the
// runner kills the Claude process group; runJob then finalizes the job as
// 'cancelled'. A queued job is simply flipped to cancelled so the worker skips
// it. Pre-validates the transition to return domain.ErrInvalidTransition cleanly
// (rather than relying on the store's CHECK constraint) when already terminal.
func (m *manager) Cancel(ctx context.Context, jobID uuid.UUID) error {
	job, err := m.store.GetJob(ctx, jobID)
	if err != nil {
		return fmt.Errorf("jobs: cancel: load job: %w", err)
	}
	if job.Status.IsTerminal() {
		return fmt.Errorf("jobs: cancel %s: %w", job.Status, domain.ErrInvalidTransition)
	}

	// Running: interrupt the process group. runJob detects the cancelled runCtx
	// and finalizes the job as 'cancelled' (persisting status + events itself), so
	// we must NOT also flip the status here or we would race its finalizer.
	if cancel := m.takeCancel(jobID); cancel != nil {
		m.logger.Info("cancelling running job", "job_id", jobID)
		cancel()
		return nil
	}

	// Queued (not yet running): flip to cancelled so the worker skips it, and
	// close out any listeners.
	if err := m.store.UpdateJobStatus(ctx, jobID, domain.JobCancelled, ""); err != nil {
		return fmt.Errorf("jobs: cancel: update status: %w", err)
	}
	m.logger.Info("cancelled queued job", "job_id", jobID)
	m.dropPictures(jobID, m.logger)
	m.notify(ctx, jobID, domain.EventBuildCancelled, cancelledPayload("cancelled by operator"))
	m.closeSubscribers(jobID)
	return nil
}

// Subscribe registers a live listener for normalized build events of a job. The
// returned channel is closed when the job finishes (via closeSubscribers) or
// when the returned unsubscribe func is called. Unsubscribe is idempotent.
func (m *manager) Subscribe(ctx context.Context, jobID uuid.UUID) ([]domain.BuildEventMsg, <-chan domain.BuildEventMsg, func()) {
	sub := &subscriber{ch: make(chan domain.BuildEventMsg, subscriberBuffer)}

	m.mu.Lock()
	// Snapshot the replay buffer and register the subscriber atomically so no
	// event is missed or duplicated between the snapshot and going live.
	history := append([]domain.BuildEventMsg(nil), m.hist[jobID]...)
	m.subs[jobID] = append(m.subs[jobID], sub)
	m.mu.Unlock()

	unsubscribe := func() { m.removeSubscriber(jobID, sub) }

	// Auto-unsubscribe when the caller's context is done (e.g. the WS
	// disconnects) so we never leak subscriber slots.
	go func() {
		<-ctx.Done()
		unsubscribe()
	}()

	return history, sub.ch, unsubscribe
}

// Status returns the read model for a project's current/last job.
func (m *manager) Status(ctx context.Context, projectID uuid.UUID) (*domain.ProjectStatusView, error) {
	proj, err := m.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("jobs: status: load project: %w", err)
	}

	depth, err := m.store.QueueDepth(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("jobs: status: queue depth: %w", err)
	}

	view := &domain.ProjectStatusView{
		CurrentBuild: proj.CurrentBuild,
		QueueDepth:   depth,
	}

	// Surface this project's next queued job's status/session/tag when one
	// exists. TODO(crn): the store does not expose a "latest job for project"
	// read, so an idle project (no queued job) reports an empty status. Add
	// store.LatestJobByProject and prefer it here.
	next, err := m.store.NextQueuedJobForProject(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("jobs: status: next queued: %w", err)
	}
	if next != nil {
		view.Status = next.Status
		view.SessionID = next.SessionID
		view.DockerTag = next.DockerTag
	}

	return view, nil
}

// --- internal: org processing loop -----------------------------------------

// lockMissLimit caps how many consecutive project-lock misses the dispatch loop
// tolerates before giving up. A miss means another goroutine claimed the same
// head-of-queue job in the window between NextRunnableJob's read and that job
// flipping to 'building'; retrying re-reads the queue, which now skips that
// project. The cap exists only so a pathological case cannot spin.
const lockMissLimit = 3

// dispatch starts as many queued builds as it can right now, up to the slot
// cap. It is safe to call from anywhere and as often as you like — Enqueue,
// HandleTrigger, ResumeQueued, and every finishing build all call it.
//
// Two rules bound the fan-out:
//   - a slot must be free (server-wide cap on concurrent builds), and
//   - the job's project must not already be building (per-project advisory
//     lock; NextRunnableJob pre-filters, the lock closes the race window).
//
// The queue is read in global FIFO order across every org, so a busy org cannot
// starve a quiet one. Nothing is ever dropped: a job that cannot start now stays
// queued, and whichever build frees a slot chains back here.
func (m *manager) dispatch(ctx context.Context) {
	misses := 0
	for {
		if ctx.Err() != nil {
			return
		}

		// Take a build slot up front — no point reading the queue with nothing
		// free to run it on.
		select {
		case m.slots <- struct{}{}:
		default:
			m.logger.Debug("all build slots busy, leaving queued")
			return
		}

		job, err := m.store.NextRunnableJob(ctx)
		if err != nil {
			m.freeSlot()
			m.logger.Error("next runnable job failed", "err", err)
			return
		}
		if job == nil {
			m.freeSlot()
			return // queue drained (or every queued project is already building)
		}

		release, err := m.store.AcquireProjectLock(ctx, job.ProjectID)
		if err != nil {
			m.freeSlot()
			if errors.Is(err, domain.ErrProjectLocked) {
				misses++
				if misses < lockMissLimit {
					continue // re-read; the queue now skips that project
				}
				m.logger.Debug("project busy, leaving queued", "project_id", job.ProjectID)
				return
			}
			m.logger.Error("acquire project lock failed",
				"project_id", job.ProjectID, "err", err)
			return
		}
		misses = 0
		m.builds.Add(1)

		// Run it on its own goroutine so this loop can immediately dispatch the
		// next project's job into another slot.
		go func(j *domain.Job) {
			defer func() {
				release()
				m.freeSlot()
				// A slot just freed — the rest of the queue may now be runnable.
				m.dispatch(ctx)
			}()
			m.checkBeforeBuild(ctx)
			if m.runJobFn != nil {
				m.runJobFn(ctx, j)
				return
			}
			m.runJob(ctx, j)
		}(job)
	}
}

// SetBeforeBuild registers what runs before every build: the Claude login
// check (internal/claude AuthMonitor.CheckStatus), so the console is fresh when
// a build starts. It only reports; it never holds or fails a build.
func (m *manager) SetBeforeBuild(fn func(context.Context)) { m.beforeBuild = fn }

// checkBeforeBuild runs the before-build hook, bounded so it cannot delay a
// build for long.
func (m *manager) checkBeforeBuild(ctx context.Context) {
	if m.beforeBuild == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	m.beforeBuild(ctx)
}

// freeSlot returns a build slot taken by dispatch.
func (m *manager) freeSlot() { <-m.slots }

// runJob drives a single job from queued -> building -> done/failed, fanning
// Claude events out to live subscribers and notifying the central DB at the
// lifecycle boundaries. It assumes the caller holds the project lock and a
// build slot, and releases both once this returns.
func (m *manager) runJob(ctx context.Context, job *domain.Job) {
	log := m.logger.With("job_id", job.ID, "project_id", job.ProjectID, "org_id", job.OrgID, "build_no", job.BuildNo)
	// The request's pictures go when the build ends, however it ends.
	defer m.dropPictures(job.ID, log)

	// Per-job cancellable context so an operator can interrupt THIS build:
	// Cancel(job.ID) calls the registered func, which cancels runCtx → the runner
	// kills the Claude process group. Finalization below deliberately uses the
	// parent ctx (NOT runCtx) so a cancel can still persist the terminal status.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel() // release runCtx resources on every exit (idempotent)
	m.registerCancel(job.ID, cancel)
	defer m.unregisterCancel(job.ID)

	// --- building ---
	if err := m.store.UpdateJobStatus(ctx, job.ID, domain.JobBuilding, ""); err != nil {
		log.Error("mark building failed", "err", err)
		return
	}
	job.Status = domain.JobBuilding
	m.notify(ctx, job.ID, domain.EventBuildStarted, nil)
	go m.reportToFTC(job, job.DockerTag, "", "", "", "", "building", "", nil)
	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSBuildPhase,
		Phase:     string(domain.JobBuilding),
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})

	// A project with a list of forbidden values: the list is pinned here, before anything
	// the agent can touch, and the gate reads all this build prints from here on.
	gate, err := m.openGate(job)
	if err != nil {
		log.Error("forbidden list refused", "err", err)
		m.finishFailed(ctx, job, "candidate acceptance: "+err.Error(), traceMeta{mode: buildMode(parsePayload(job.Payload, m.logger))})
		return
	}
	if gate != nil {
		defer m.closeGate(job.ID)
		if gate.listed() {
			runCtx = m.readCommands(runCtx, job.ID, gate)
		}
		defer m.startBudget(job, gate, cancel).Stop()
		if gate.machine, err = m.captureMachine(runCtx); err != nil {
			m.finishFailed(ctx, job, "candidate acceptance: "+err.Error(), traceMeta{mode: buildMode(parsePayload(job.Payload, m.logger))})
			return
		}
	}

	// The absolute per-project working dir: every file write, Claude run, and
	// git push targets the same directory.
	workDir := filepath.Join(m.projectsDir, job.ProjectID.String())

	spec := parsePayload(job.Payload, m.logger)

	// A module of a customer system: B-01's first build, or a module edit of the
	// system repo once it has built, or refused; an F builds or edits its own app
	// (system.go). Decided now, not when queued: a module sent right behind B-01
	// finds B-01 built by the time it runs.
	if spec.System != nil {
		built, err := m.everBuilt(ctx, job.ProjectID)
		if err != nil {
			m.finishFailed(ctx, job, "look up the system's earlier builds: "+err.Error(), metaFor(spec))
			return
		}
		if spec, err = systemPlan(spec, built); err != nil {
			m.finishFailed(ctx, job, err.Error(), metaFor(spec))
			return
		}
	}

	// meta accumulates what the durable trace will record. It is threaded through
	// every terminal path so a build that dies late still remembers how far it
	// got — a failure at the image step used to lose the commit it had already
	// pushed, which reads as "the code never shipped" when it is sitting on the
	// remote.
	meta := metaFor(spec)

	if len(spec.Attachments) > 0 {
		if err := m.checkPictures(job.ID, spec.Attachments); err != nil {
			m.finishFailed(ctx, job, "the pictures sent with this request: "+err.Error()+"; the agent was not run", meta)
			return
		}
		m.publishText(job.ID, picturesReceived(spec.Attachments))
	}

	// --- resolve the git model for this build ---------------------------------
	// SHARED (githubOwner == ""): push a "crn/<slug>-<id8>" branch to gitRemote —
	//   the legacy behavior, unchanged.
	// PER-PROJECT (githubOwner != ""): ensure the project's own repo
	//   "crn-<slug>-<id8>" exists under the owner and push its "main" branch.
	// pushRemote/pushBranch are the values the git phase (and edit clone/pull) use;
	// repoSlug is set in the owner model so a successful issue-driven edit can
	// comment on the issue.
	slug := slugify(spec.Name)
	id8 := job.ProjectID.String()[:8]
	ownerMode := m.githubOwner != ""

	var pushRemote, pushBranch, repoSlug string
	if ownerMode {
		repoName := "crn-" + slug + "-" + id8
		repoSlug = m.githubOwner + "/" + repoName
		m.publishPhase(job.ID, "repo")
		repoURL, err := github.EnsureRepo(ctx, m.githubOwner, repoName, m.repoPrivate, m.logger)
		if err != nil {
			log.Error("ensure github repo failed", "err", err, "repo", repoSlug)
			m.finishFailed(ctx, job, "ensure github repo failed: "+err.Error(), meta)
			return
		}
		// Record the repo URL on the project once (idempotent SetProjectRepo).
		if err := m.store.SetProjectRepo(ctx, job.ProjectID, repoURL); err != nil {
			log.Warn("persist project repo url failed", "err", err, "repo_url", repoURL)
		}
		pushRemote = repoURL
		pushBranch = "main"
	} else {
		// The build branch name derived from the product name + a short project id,
		// e.g. "crn/expenseflow-70d7409b". Both build modes push to this branch.
		pushRemote = m.gitRemote
		pushBranch = "crn/" + slug + "-" + id8
	}
	// Where this build would push, known before anything can fail — so even a
	// build that dies during materialize records where its code was headed.
	meta.remote, meta.branch = pushRemote, pushBranch

	// --- source-hash dedup ----------------------------------------------------
	// Customer builds rerun conversion and verification with current skills.
	// Only the legacy materialize-only path may reuse the source/image cache.
	srcHash := sourceHash(spec.Files)
	if !m.runClaude && !m.buildImage && spec.Mode != "edit" && srcHash != "" {
		cachedHash, cachedImage, err := m.store.GetProjectBuildCache(ctx, job.ProjectID)
		if err != nil {
			log.Warn("build cache lookup failed (converting normally)", "err", err)
		} else if cachedHash == srcHash && cachedImage != "" {
			m.finishReused(ctx, job, cachedImage, meta, log)
			return
		}
	}

	// resumeSession is the Claude session to --resume for this run; the Claude
	// prompt is the requirement handed to Claude. Both are set per-mode below.
	var resumeSession, claudePrompt string
	var priorMigrations map[string][]byte

	if spec.Mode == "edit" {
		// --- EDIT mode: clone/pull the existing branch, do NOT reset/materialize ---
		if pushRemote == "" {
			log.Error("edit build requires a git remote (set CRN_GIT_REMOTE or CRN_GITHUB_OWNER)")
			m.finishFailed(ctx, job, "edit build requires a git remote (set CRN_GIT_REMOTE or CRN_GITHUB_OWNER)", meta)
			return
		}
		m.publishPhase(job.ID, "pull")
		if gate.listed() {
			if err := buildstep.ReplaceGitDir(runCtx, workDir, pushBranch, m.logger); err != nil {
				m.finishFailed(ctx, job, "candidate acceptance: "+err.Error(), meta)
				return
			}
		}
		if err := buildstep.GitCloneOrPull(runCtx, workDir, pushRemote, pushBranch, m.logger); err != nil {
			log.Error("edit clone/pull failed", "err", err, "branch", pushBranch)
			if runCtx.Err() != nil && ctx.Err() == nil {
				m.finishCancelled(ctx, job, meta)
			} else {
				m.finishFailed(ctx, job, "edit clone/pull failed: "+err.Error(), meta)
			}
			return
		}
		log.Info("edit workspace ready", "workdir", workDir, "branch", pushBranch)
		if spec.System != nil {
			// The module's prototype, beside the system repo it is added to.
			m.publishPhase(job.ID, "materialize")
			if err := writeIncoming(workDir, spec.Files); err != nil {
				m.finishFailed(ctx, job, "materialize the module's prototype: "+err.Error(), meta)
				return
			}
			log.Info("module prototype in place", "module", spec.System.Module.Code, "files", len(spec.Files))
		}
		if gate.listed() {
			if gate.base, err = buildstep.HeadCommit(runCtx, workDir, m.logger); err != nil {
				m.finishFailed(ctx, job, "read the branch's head: "+err.Error(), meta)
				return
			}
		}
		if m.runClaude || m.buildImage {
			var err error
			priorMigrations, err = buildstep.SnapshotMigrations(workDir)
			if err != nil {
				m.finishFailed(ctx, job, "read existing migration history: "+err.Error(), meta)
				return
			}
		}

		claudePrompt = editPrompt(spec.Change)

		// Resume the project's last Claude session so the edit has full context, unless a
		// build with pictures has run since: the pictures are in that session's history,
		// and DV asked on 20 Nov 2026 that they not ride along into later builds.
		sid, pictures, err := m.store.LastSession(ctx, job.ProjectID, job.ID)
		if err != nil {
			log.Warn("look up last session id failed", "err", err)
		}
		if sid != "" && pictures && !m.keepSession[job.ProjectID] {
			log.Info("new session: a build with pictures ran since the last one", "last_session", sid)
			m.publishText(job.ID, newSessionAfterPictures)
			sid = ""
		}
		resumeSession = sid
	} else {
		// --- NORMAL mode: reset the workspace + materialize the export zip ---
		// Reset the workspace so each build starts from a clean slate. Every build
		// ships a full export, so stale artifacts from a prior build (old zips,
		// extracted source, a previous .git) must not leak in — two leftover zips
		// would make the harness ambiguous about which to extract.
		if err := resetWorkspace(workDir, job.ID.String(), log); err != nil {
			log.Error("reset workspace failed", "err", err, "workdir", workDir)
			m.finishFailed(ctx, job, "reset workspace failed: "+err.Error(), meta)
			return
		}

		// --- materialize: write the incoming payload files to disk ---
		m.publishPhase(job.ID, "materialize")
		if err := buildstep.WriteFiles(workDir, spec.Files); err != nil {
			log.Error("materialize files failed", "err", err)
			m.finishFailed(ctx, job, "materialize files failed: "+err.Error(), meta)
			return
		}
		log.Info("materialized files", "count", len(spec.Files), "workdir", workDir)

		claudePrompt = harnessPrompt(spec)
		resumeSession = job.SessionID
	}

	// How the image is built is the repository owner's: crn-image.json, and the Dockerfile it
	// names, as they are before the agent runs (buildstep.RepoImageFile).
	repoImage, err := buildstep.SnapshotRepoImage(workDir)
	if err != nil {
		m.finishFailed(ctx, job, err.Error(), meta)
		return
	}
	// ownNext: a Next.js app built with its own Dockerfile still gets CRN's widget when a
	// build asks for it (Warehouse_MTS, 9 Dec 2026: its owner's Dockerfile, vendored xlsx
	// and prisma db push, which CRN's release check and Dockerfile would not take). The
	// widget is source the owner's Dockerfile builds; nothing of the owner's changes.
	ownNext := repoImage.Image != nil && buildstep.IsNextApp(workDir)
	if repoImage.Image != nil {
		log.Info("the image is built with the repository's own Dockerfile", "dockerfile", repoImage.Image.Dockerfile)
		if spec.Mode == "edit" {
			asked, _ := feedbackWidgetPlan(spec, buildstep.HasFeedbackWidget(workDir))
			claudePrompt = repoImagePrompt(spec.Change, repoImage.Image, ownNext && asked && m.feedbackIngestURL != "")
		}
	}

	// The pictures the request carries: where they are, for the agent to open (attachments.go).
	var pictures string
	if len(spec.Attachments) > 0 {
		pictures = picturesPrompt(m.attach, job.ID, spec.Attachments)
		claudePrompt += pictures
	}

	// A request of several items: CRN counts them, and holds the agent to each one (items.go).
	var items []buildstep.Item
	if spec.Mode == "edit" {
		if items = buildstep.SplitChange(spec.Change); len(items) > 1 {
			claudePrompt += itemsPrompt(items, job.ID)
		} else {
			items = nil
		}
	}

	// The release check refuses a switch that knows no read-only (23 Nov 2026): an edit of
	// an app that still carries version 1 is told so, not left to notice the skill changed.
	if spec.Mode == "edit" && repoImage.Image == nil && buildstep.OlderServiceStatusSwitch(workDir) {
		claudePrompt += switchUpgradePrompt
	}
	// CRN's current switch goes in before the agent too, so the app's tests run beside it.
	if spec.Mode == "edit" && (repoImage.Image == nil || ownNext) {
		refreshSwitch(workDir, log)
	}

	// The agent runs the app's own tests, so it works beside the widget this build ships:
	// an edit that will carry the widget gets this CRN's before the agent starts, and again
	// after (below), so what ships is CRN's whatever the agent did to it. OKR build 17
	// (23 Nov 2026) passed its tests beside an earlier widget, then failed the release
	// check on the one CRN put in after: the app's own test of env names.
	if inject, _ := feedbackWidgetPlan(spec, buildstep.HasFeedbackWidget(workDir)); inject && spec.Mode == "edit" && (repoImage.Image == nil || ownNext) {
		if n, err := buildstep.InjectFeedbackWidget(workDir, job.ProjectID.String(), m.feedbackIngestURL, m.logger); err != nil {
			log.Warn("feedback widget: not in place before the agent; CRN puts it in after", "err", err)
		} else if n > 0 {
			claudePrompt += widgetPrompt()
		}
	}

	// The app's version (DV, 18 Dec 2026) is CRN's file: the agent works beside this build's,
	// and an edit of an app that does not show it yet is asked to.
	appVer, appVerFrom := appVersionFor(spec.AppVersion, workDir, time.Now())
	stamp := buildstep.AppVersion{Version: appVer, Build: job.BuildNo, BuiltAt: time.Now()}
	if err := buildstep.WriteAppVersion(workDir, stamp); err != nil {
		log.Warn("app version: not in place before the agent; CRN puts it in after", "err", err)
	}
	log.Info("app version", "app_version", appVer, "from", appVerFrom)
	m.publishText(job.ID, appVersionNote(stamp, appVerFrom))
	if spec.Mode == "edit" && (repoImage.Image == nil || ownNext) && !buildstep.ShowsAppVersion(workDir) {
		claudePrompt += appVersionPrompt
	}

	// What a Freestyle module is (freestyle.json) is CRN's file too, and stays with its repo:
	// a later edit of the app carries no system block (system.go).
	freestyle, err := freestyleFor(spec, workDir)
	if err == nil && freestyle != nil {
		err = buildstep.WriteFreestyle(workDir, *freestyle)
	}
	if err != nil {
		log.Error("freestyle module file", "err", err)
		m.finishFailed(ctx, job, "the file that says which Freestyle module this is: "+err.Error(), meta)
		return
	}

	// --- run Claude Code (optional) ---
	var result domain.RunResult
	if m.runClaude {
		claudeCfg := m.claudeConfigFor(ctx, job.ID, log)
		meta.model, meta.effort = claudeCfg.Model, claudeCfg.Effort
		log.Info("claude config", "model", claudeCfg.Model, "effort", claudeCfg.Effort, "source", claudeCfg.Source)

		if gate != nil {
			// The machine is taken as it is before the agent first runs.
			if gate.containers, err = buildstep.ContainerIDs(runCtx, log); err != nil {
				m.finishFailed(ctx, job, "candidate acceptance: "+err.Error(), meta)
				return
			}
			gate.agentStarted = time.Now()
		}
		var itemBase string
		if items != nil {
			if itemBase, err = buildstep.HeadCommit(runCtx, workDir, m.logger); err != nil {
				m.finishFailed(ctx, job, "read the branch's head: "+err.Error(), meta)
				return
			}
			m.publishText(job.ID, fmt.Sprintf("CRN แยกคำขอนี้ได้ %d ข้อ", len(items)))
		}

		agent := &agentTurns{m: m, ctx: ctx, runCtx: runCtx, job: job, gate: gate, workDir: workDir, cfg: claudeCfg, log: log, meta: &meta, costBase: resumeSession, pictures: pictures}
		var ok bool
		if result, ok = agent.run(claudePrompt, resumeSession); !ok {
			return
		}
		if items != nil {
			if result, ok = agent.holdToItems(items, itemBase, spec.Change, result); !ok {
				return
			}
		}
		result.CostUSD = meta.cost
	} else {
		log.Info("claude step skipped (CRN_RUN_CLAUDE=false)")
		m.publishPhase(job.ID, "claude_skipped")
	}

	// A build without items does not commit an earlier build's report as its own (items.go).
	if items == nil {
		if err := buildstep.ResetItems(workDir, job.ID.String()); err != nil {
			m.finishFailed(ctx, job, "replace the earlier build's "+buildstep.ItemsFile+": "+err.Error(), meta)
			return
		}
	}

	// A module's prototype never stays in the system repo, whatever the agent left.
	if spec.System != nil {
		if err := dropIncoming(workDir); err != nil {
			m.finishFailed(ctx, job, "remove the module's prototype: "+err.Error(), meta)
			return
		}
	}

	// No picture of the request may leave in the commit or the image, under any name.
	if len(spec.Attachments) > 0 {
		copies, err := attach.FindCopies(workDir, spec.Attachments)
		if err != nil {
			m.finishFailed(ctx, job, err.Error(), meta)
			return
		}
		if len(copies) > 0 {
			m.finishFailed(ctx, job, "the project holds a copy of a picture sent with the request ("+strings.Join(copies, ", ")+
				"); the pictures stay out of the repository and the image, so nothing was committed", meta)
			return
		}
	}

	// The in-demo 💬 feedback widget is opt-in per build (customer deliveries ship
	// without it). When asked for, CRN injects it deterministically (not left to
	// Claude); when turned off, it removes one an earlier build left. Runs after
	// generation, before the git phase, so the result is what is committed and
	// shipped. Injection is best-effort; a widget that cannot be removed fails the
	// build, because shipping it would break the default.
	switch inject, removeOld := feedbackWidgetPlan(spec, buildstep.HasFeedbackWidget(workDir)); {
	case repoImage.Image != nil && !ownNext:
		// CRN puts the widget into a Next.js app or plain HTML; any other app with its own
		// Dockerfile is its owner's to change (FITT Billing: no widget, web/ untouched).
		log.Info("feedback widget: not for an app built with its own Dockerfile that is not Next.js", "asked", inject)
		if inject {
			m.publishText(job.ID, "💬 feedback widget not added: this app is built with its own Dockerfile ("+buildstep.RepoImageFile+") and is not a Next.js app, so CRN does not change it.")
		}
	case inject:
		if n, injErr := buildstep.InjectFeedbackWidget(workDir, job.ProjectID.String(), m.feedbackIngestURL, m.logger); injErr != nil {
			// The earlier widget may be out already: shipping now could drop it unasked.
			m.finishFailed(ctx, job, "feedback widget: "+injErr.Error(), meta)
			return
		} else if n > 0 {
			log.Info("injected feedback widget", "html_files", n)
			if ownNext {
				// CRN writes no crn.runtime.json or compose for this app: say what its
				// deployment has to pass the widget.
				m.publishText(job.ID, "💬 feedback widget added. This app builds with its own Dockerfile, which CRN did not change; "+
					"for 💬 to work, the app's deployment must pass "+strings.Join(buildstep.WidgetEnvNames(), ", ")+".")
			}
		}
	case removeOld:
		if _, rmErr := buildstep.RemoveFeedbackWidget(workDir, m.logger); rmErr != nil {
			m.finishFailed(ctx, job, "remove feedback widget: "+rmErr.Error(), meta)
			return
		}
		log.Info("feedback widget off")
	default:
		log.Info("no feedback widget: not asked for, and the project has none")
	}

	// The app's service-status switch is CRN's file: what ships is CRN's current one.
	if repoImage.Image == nil || ownNext {
		refreshSwitch(workDir, log)
	}
	// So is its version, whatever the agent left in it; built_at is now, near the image.
	stamp.BuiltAt = time.Now()
	if err := buildstep.WriteAppVersion(workDir, stamp); err != nil {
		m.finishFailed(ctx, job, "app version: "+err.Error(), meta)
		return
	}
	if freestyle != nil {
		if err := buildstep.WriteFreestyle(workDir, *freestyle); err != nil {
			m.finishFailed(ctx, job, "the file that says which Freestyle module this is: "+err.Error(), meta)
			return
		}
	}

	// Scaffold a zero-setup runner (docker-compose + QUICKSTART) for DB-backed
	// demos so a cloned repo "just runs". Best-effort; announce it in the stream
	// (and thus the saved trace) so the operator sees how to run the result.
	if repoImage.Image != nil {
		// Nothing to scaffold: the repository says how its image is built.
	} else if scaffolded, sErr := buildstep.ScaffoldRun(workDir, m.logger); sErr != nil {
		log.Warn("scaffold run helpers failed", "err", sErr)
	} else if scaffolded {
		port := buildstep.ScaffoldPort(workDir)
		log.Info("scaffolded one-command run (docker-compose + QUICKSTART)", "port", port)
		m.publish(job.ID, domain.BuildEventMsg{
			Kind:      domain.WSAssistantText,
			Text:      fmt.Sprintf("✓ ready to run — `docker compose up` (Postgres + schema + seed included) → http://localhost:%d · or see QUICKSTART.md", port),
			JobID:     job.ID.String(),
			Timestamp: time.Now().UTC(),
		})
	}

	// Check the finished tree against the harness rules a green build cannot
	// enforce: a login-only seed, a TEST_CASES.md, a ticked PORT_CHECKLIST. Those
	// rules live in the skill as prose, so a model that ignores one still produces
	// a build that looks successful. Findings go into the stream (and so into the
	// durable trace) next to the push line — never fatal, because they are
	// heuristics and the operator is the one who can tell a legitimate reference
	// table from leftover demo rows.
	if findings := buildstep.CheckHarnessRules(workDir); repoImage.Image == nil && len(findings) > 0 {
		buildstep.LogFindings(findings, log)
		for _, f := range findings {
			m.publish(job.ID, domain.BuildEventMsg{
				Kind:      domain.WSAssistantText,
				Text:      f.Text,
				JobID:     job.ID.String(),
				Timestamp: time.Now().UTC(),
			})
		}
	}

	if err := repoImage.Unchanged(workDir); err != nil {
		m.finishFailed(ctx, job, err.Error(), meta)
		return
	}

	// The AI repairs within its single session; this independent gate cannot be
	// satisfied by an authored claim of success. Run after widget/scaffold changes.
	// An app built with its own Dockerfile is checked on the image instead, after the
	// commit it is built from is pushed (buildAndPushImage).
	if (m.runClaude || m.buildImage) && repoImage.Image == nil {
		m.publishPhase(job.ID, "verify")
		if err := releasePrep(workDir, priorMigrations); err != nil {
			m.finishFailed(ctx, job, err.Error(), meta)
			return
		}
		if err := buildstep.VerifyDelivery(runCtx, workDir); err != nil {
			if runCtx.Err() != nil && ctx.Err() == nil {
				m.finishCancelled(ctx, job, meta)
			} else {
				m.finishFailed(ctx, job, err.Error(), meta)
			}
			return
		}
	}

	if err := m.beforeCommit(workDir, gate); err != nil {
		m.finishFailed(ctx, job, err.Error(), meta)
		return
	}

	// Write the on-prem delivery bundle (opaque app + migrate Dockerfiles, customer
	// docker-compose, INSTALL) BEFORE the git push so it is committed alongside the
	// build. Uses the deterministic image tags the push-time image build produces.
	// Gated by CRN_BUILD_IMAGE; no-op for non-Next apps.
	if repoImage.Image == nil {
		m.writeImageBundle(workDir, spec, job, log)
	}

	// --- success: git commit + push the build branch (--force only for a new build) ---
	// pushRemote/pushBranch were resolved above per git model: the owner model
	// pushes the project's own repo "main"; the shared model pushes a
	// "crn/<slug>-<id8>" branch to CRN_GIT_REMOTE. commitSHA is captured so the
	// durable build trace can record exactly what commit this build produced.
	var commitSHA string
	if pushRemote != "" {
		m.publishPhase(job.ID, "git")
		m.publishPhase(job.ID, "push")
		msg := commitMessage(spec, job)
		commit, err := m.commitAndPush(runCtx, workDir, pushRemote, pushBranch, msg, spec.Mode != "edit", gate)
		meta.commit = commit
		if err != nil {
			log.Error("git push failed", "err", err)
			if runCtx.Err() != nil && ctx.Err() == nil {
				m.finishCancelled(ctx, job, meta)
			} else {
				m.finishFailed(ctx, job, err.Error(), meta)
			}
			return
		}
		commitSHA = commit
		log.Info("git pushed", "branch", pushBranch, "commit", commit, "remote", pushRemote)
		// Surface the push in the live stream so it also lands in the saved trace:
		// the operator sees exactly what was committed and where it went.
		m.publish(job.ID, domain.BuildEventMsg{
			Kind:      domain.WSAssistantText,
			Text:      fmt.Sprintf("✓ pushed %s · %s → %s", pushBranch, shortSHA(commit), pushRemote),
			JobID:     job.ID.String(),
			Timestamp: time.Now().UTC(),
		})
		// Reuse docker_tag to record the produced branch (no docker pipeline yet).
		if err := m.store.SetJobDockerTag(ctx, job.ID, "branch:"+pushBranch); err != nil {
			log.Warn("persist branch tag failed", "err", err)
		}
		job.DockerTag = "branch:" + pushBranch

	} else {
		log.Info("git push skipped (no CRN_GIT_REMOTE / CRN_GITHUB_OWNER)", "branch", pushBranch)
		m.publishPhase(job.ID, "push_skipped")
	}

	// Build + push the opaque production image (gated by CRN_BUILD_IMAGE). Runs
	// before the done status so job.DockerTag holds the image tag when the
	// "released" callback fires. When image mode is ON, the image IS the
	// deliverable: if it can't be built/pushed, FAIL the build rather than
	// releasing with a "branch:main" tag that would make a consumer fall back to
	// git-cloning the source repo. (When image mode is off, this is a no-op.)
	imageDigest, err := m.buildAndPushImage(runCtx, workDir, spec, job, commitSHA, gate, repoImage, log)
	if err != nil {
		log.Error("image build failed; failing the build", "err", err)
		if runCtx.Err() != nil && ctx.Err() == nil {
			m.finishCancelled(ctx, job, meta)
		} else {
			m.finishFailed(ctx, job, err.Error(), meta)
		}
		return
	}

	if runCtx.Err() != nil {
		if ctx.Err() == nil {
			m.finishCancelled(ctx, job, meta)
		}
		return
	}
	envEx := buildstep.NewDemoEnvExample(buildstep.ScaffoldPort(workDir))
	if gate.listed() {
		body, err := callbackBody(job.ID, job.BuildNo, job.DockerTag, imageDigest, pushRemote, pushBranch, commitSHA, "released", "", envEx, time.Time{})
		if err == nil {
			err = gate.beforeRelease(body)
		}
		if err != nil {
			log.Error("the build may not be released", "err", err)
			m.finishFailed(ctx, job, err.Error(), meta)
			return
		}
	}
	if err := m.store.UpdateJobStatus(ctx, job.ID, domain.JobDone, ""); err != nil {
		log.Error("mark done failed", "err", err)
		// Best-effort failure path so subscribers are not left hanging.
		m.finishFailed(ctx, job, "persist done status failed: "+err.Error(), meta)
		return
	}
	// Owner model: an edit driven by a GitHub issue comments the commit back on
	// the issue (best-effort — never fails the build).
	if ownerMode && spec.Mode == "edit" && spec.IssueNumber > 0 && repoSlug != "" {
		summary := fmt.Sprintf("🛠 Fixed by CRN — build #%d\n\nBranch `%s` · commit `%s`",
			job.BuildNo, pushBranch, shortSHA(commitSHA))
		if err := github.CloseIssue(ctx, repoSlug, spec.IssueNumber, "completed", summary, m.logger); err != nil {
			log.Warn("close issue failed", "err", err, "issue", spec.IssueNumber)
		}
	}
	job.Status = domain.JobDone
	log.Info("build done", "cost_usd", result.CostUSD, "session_id", result.SessionID, "branch", job.DockerTag)

	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSResult,
		Phase:     string(domain.JobDone),
		CostUSD:   result.CostUSD,
		SessionID: result.SessionID,
		File:      job.DockerTag, // carries "branch:crn/<project_id>" for the dashboard
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	// The request's pictures go before "released" does, which says when (inputs_purged_at).
	m.dropPictures(job.ID, log)
	m.notify(ctx, job.ID, domain.EventBuildDone, donePayload(result, job.DockerTag, pushRemote, pushBranch, commitSHA,
		identify(job.ID, job.BuildNo, job.DockerTag, imageDigest, commitSHA), envEx))
	go m.reportToFTC(job, job.DockerTag, imageDigest, pushRemote, pushBranch, commitSHA, "released", "", envEx)

	// Cache this source → image so an identical resubmission reuses it (skips the AI
	// conversion). srcHash is "" for edit builds, which clears the cache so a later
	// fresh build re-converts the diverged source.
	if err := m.store.SetProjectBuildCache(ctx, job.ProjectID, srcHash, job.DockerTag); err != nil {
		log.Warn("persist build cache failed", "err", err)
	}

	// Snapshot the full live event stream + derived summary into the durable
	// trace store BEFORE closeSubscribers discards the in-memory buffer. This is
	// what makes the build inspectable retroactively (state trace).
	m.saveTrace(ctx, job, meta)
	m.closeSubscribers(job.ID)
}

// publishPhase fans a lifecycle phase marker out to live subscribers.
func (m *manager) publishPhase(jobID uuid.UUID, phase string) {
	m.publish(jobID, domain.BuildEventMsg{
		Kind:      domain.WSBuildPhase,
		Phase:     phase,
		JobID:     jobID.String(),
		Timestamp: time.Now().UTC(),
	})
}

// finishReused completes a build WITHOUT converting: the source is identical to a
// prior successful build, so we re-emit that build's image (no agent run, no git,
// no docker). Same terminal events as a normal done (build_done + FTC callback)
// with the reused image_ref and zero cost.
func (m *manager) finishReused(ctx context.Context, job *domain.Job, imageRef string, meta traceMeta, log *slog.Logger) {
	if err := m.store.UpdateJobStatus(ctx, job.ID, domain.JobDone, ""); err != nil {
		log.Error("mark done (reused) failed", "err", err)
		m.finishFailed(ctx, job, "persist done status failed: "+err.Error(), meta)
		return
	}
	job.Status = domain.JobDone
	job.DockerTag = imageRef
	if err := m.store.SetJobDockerTag(ctx, job.ID, imageRef); err != nil {
		log.Warn("persist reused image tag failed", "err", err)
	}
	log.Info("build reused — source unchanged, skipped conversion", "image", imageRef)

	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSAssistantText,
		Text:      "✓ source unchanged — reused image " + imageRef + " (skipped conversion)",
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSResult,
		Phase:     string(domain.JobDone),
		File:      imageRef,
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	envEx := buildstep.NewDemoEnvExample(buildstep.ScaffoldPort(filepath.Join(m.projectsDir, job.ProjectID.String())))
	m.dropPictures(job.ID, log)
	digest := m.reusedDigest(ctx, job, imageRef, log)
	m.notify(ctx, job.ID, domain.EventBuildDone, donePayload(domain.RunResult{}, imageRef, meta.remote, meta.branch, meta.commit,
		identify(job.ID, job.BuildNo, imageRef, digest, meta.commit), envEx))
	go m.reportToFTC(job, imageRef, digest, meta.remote, meta.branch, meta.commit, "released", "", envEx)

	// A reused build is still a build the operator may need to inspect later.
	m.saveTrace(ctx, job, meta)
	m.closeSubscribers(job.ID)
}

// finishFailed records the failure, notifies the central DB, pushes a terminal
// error to live subscribers, and closes their channels.
func (m *manager) finishFailed(ctx context.Context, job *domain.Job, errMsg string, meta traceMeta) {
	if gate := m.gateOf(job.ID); gate != nil && gate.overBudget.Load() {
		errMsg = "candidate acceptance: this build ran past its time budget: " + errMsg
	}
	errMsg = m.safeMessage(job.ID, errMsg)
	meta.errMsg = errMsg
	if err := m.store.UpdateJobStatus(ctx, job.ID, domain.JobFailed, errMsg); err != nil {
		m.logger.Error("mark failed failed", "job_id", job.ID, "err", err)
	}
	job.Status = domain.JobFailed

	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSError,
		Phase:     string(domain.JobFailed),
		Text:      errMsg,
		CostUSD:   meta.cost,
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	m.dropPictures(job.ID, m.logger)
	m.notify(ctx, job.ID, domain.EventBuildFailed, failedPayload(errMsg))
	go m.reportToFTC(job, job.DockerTag, "", "", "", "", "failed", errMsg, nil)

	// Persist the trace for the failed build too — the operator needs to see how
	// far it got and what Claude did before it broke. Save BEFORE closeSubscribers
	// discards the in-memory buffer.
	m.saveTrace(ctx, job, meta)
	m.closeSubscribers(job.ID)
}

// finishCancelled records an operator-cancelled build: status=cancelled, a
// terminal event to live subscribers, a build_failed fan-out (build_events has
// no 'cancelled' type — a cancelled build simply did not succeed), the trace,
// and a best-effort FTC callback. Uses the caller's ctx (the parent, alive on a
// user cancel) — never the cancelled runCtx.
func (m *manager) finishCancelled(ctx context.Context, job *domain.Job, meta traceMeta) {
	if gate := m.gateOf(job.ID); gate != nil && gate.overBudget.Load() {
		m.finishFailed(ctx, job, "the build was stopped", meta)
		return
	}
	const msg = "build cancelled by operator"
	meta.errMsg = msg
	if err := m.store.UpdateJobStatus(ctx, job.ID, domain.JobCancelled, ""); err != nil {
		m.logger.Error("mark cancelled failed", "job_id", job.ID, "err", err)
	}
	job.Status = domain.JobCancelled

	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSError,
		Phase:     string(domain.JobCancelled),
		Text:      msg,
		CostUSD:   meta.cost,
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	// build_events gets the distinct 'build_cancelled' (dashboard shows
	// "cancelled" not "failed"); the FTC HTTP callback maps to "failed" since its
	// vocabulary is only building/released/failed.
	m.dropPictures(job.ID, m.logger)
	m.notify(ctx, job.ID, domain.EventBuildCancelled, cancelledPayload(msg))
	go m.reportToFTC(job, job.DockerTag, "", "", "", "", "failed", msg, nil)

	m.saveTrace(ctx, job, meta)
	m.closeSubscribers(job.ID)
}

// registerCancel stores a running job's interrupt func so Cancel can find it.
func (m *manager) registerCancel(jobID uuid.UUID, cancel context.CancelFunc) {
	m.mu.Lock()
	m.cancels[jobID] = cancel
	m.mu.Unlock()
}

// unregisterCancel removes a job's interrupt func and (idempotently) calls it.
// Invoked via defer at the end of runJob so WithCancel resources are released.
func (m *manager) unregisterCancel(jobID uuid.UUID) {
	m.mu.Lock()
	cancel := m.cancels[jobID]
	delete(m.cancels, jobID)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// takeCancel removes and returns a running job's interrupt func, or nil if the
// job is not currently running (queued, or already finished).
func (m *manager) takeCancel(jobID uuid.UUID) context.CancelFunc {
	m.mu.Lock()
	cancel := m.cancels[jobID]
	delete(m.cancels, jobID)
	m.mu.Unlock()
	return cancel
}

// imageTag returns the deterministic app image tag for this build. The app image
// self-migrates on start, so there is no separate migrate image.
func (m *manager) imageTag(spec payloadSpec, job *domain.Job) string {
	return buildstep.DemoImageTag(m.registryFor(job), spec.Name, job.ProjectID.String(), job.BuildNo)
}

// registryFor is where this build's image is pushed: the org's own registry
// project when it has one, else the shared imageRegistry ("" = no push).
func (m *manager) registryFor(job *domain.Job) string {
	if registry, ok := m.projectRegistries[job.ProjectID]; ok {
		return registry
	}
	if registry, ok := m.orgRegistries[job.OrgID]; ok {
		return registry
	}
	return m.imageRegistry
}

// sourceHash is a deterministic content hash of a build's materialized source
// files (a downloaded prototype zip arrives as one file entry, so this covers both
// the file-array and zip inputs). Used to detect an identical resubmission and skip
// the AI conversion. Returns "" when there are no files (e.g. an edit build), which
// disables reuse for that build.
func sourceHash(files []buildstep.FileEntry) string {
	if len(files) == 0 {
		return ""
	}
	sorted := make([]buildstep.FileEntry, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	for _, f := range sorted {
		// Length-prefix path + content so no two distinct file sets can collide by
		// concatenation (e.g. {"ab","c"} vs {"a","bc"}).
		fmt.Fprintf(h, "%d:%s%d:%s", len(f.Path), f.Path, len(f.Content), f.Content)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writeImageBundle writes the on-prem delivery bundle (self-migrating app Dockerfile,
// customer docker-compose, INSTALL) into workDir so the git push commits it. Uses
// the deterministic image tag buildAndPushImage will produce. Gated by
// CRN_BUILD_IMAGE; no-op for non-Next apps.
func (m *manager) writeImageBundle(workDir string, spec payloadSpec, job *domain.Job, log *slog.Logger) {
	if !m.buildImage {
		return
	}
	appTag := m.imageTag(spec, job)
	port := buildstep.ScaffoldPort(workDir)
	wrote, err := buildstep.WriteImageBundle(workDir, appTag, m.registryFor(job), port, log)
	if err != nil {
		log.Warn("write image bundle failed", "err", err)
		return
	}
	if wrote {
		log.Info("wrote on-prem image bundle", "app", appTag, "port", port)
	}
}

// mirrorImage copies the pushed image to the mirror registry with its digest
// unchanged (buildstep.MirrorImage). Best effort: the delivery registry already
// holds the image the customer pulls, so a failed mirror is reported in the
// build's stream and the build carries on. An org with its own registry project
// takes delivery from it alone, so its images are not copied anywhere else.
func (m *manager) mirrorImage(ctx context.Context, appTag string, job *domain.Job, log *slog.Logger) {
	if _, own := m.orgRegistries[job.OrgID]; own {
		return
	}
	if _, own := m.projectRegistries[job.ProjectID]; own {
		return
	}
	registry := m.registryFor(job)
	if m.mirrorRegistry == "" || registry == "" {
		return
	}
	dest := buildstep.MirrorTag(registry, m.mirrorRegistry, appTag)
	text := ""
	if digest, err := buildstep.MirrorImage(ctx, appTag, dest, log); err != nil {
		log.Warn("image mirror failed", "dest", dest, "err", err)
		text = fmt.Sprintf("⚠ mirror to %s failed (the delivered image is unaffected): %s", dest, err.Error())
	} else {
		log.Info("image mirrored", "dest", dest, "digest", digest)
		text = fmt.Sprintf("✓ mirrored → %s@%s (digest unchanged)", dest, digest)
	}
	m.publish(job.ID, domain.BuildEventMsg{Kind: domain.WSAssistantText, Text: text, JobID: job.ID.String(), Timestamp: time.Now().UTC()})
}

// buildAndPushImage builds + pushes the opaque, self-migrating APP image (its
// Dockerfile was written by writeImageBundle before the git push). Sets
// job.DockerTag to the app image tag. Returns nil on success — or as a no-op when
// image mode is off / the app is not Next. When image mode is ON, the APP image is
// the deliverable: a build OR push failure returns an error so the caller FAILS
// the build (never releases a "branch:main" tag that would make a consumer fall
// back to git-cloning the source). The app self-migrates its schema on start, so
// there is no separate migrate image. The air-gap tarball stays best-effort.
// It also returns the digest the registry gave the push ("" when nothing was
// pushed or the digest could not be read; that never fails the build).
//
// A gated build (gate.go) takes its image from the commit alone: its context is an export
// of the pushed commit, so nothing untracked or ignored in the workspace can reach the
// image, and the labels are read from the same export.
func (m *manager) buildAndPushImage(ctx context.Context, workDir string, spec payloadSpec, job *domain.Job, commitSHA string, gate *jobGate, repo *buildstep.RepoImageBase, log *slog.Logger) (string, error) {
	if !m.buildImage {
		return "", nil
	}
	// own: the repository's crn-image.json says how its image is built (buildstep.RepoImageFile).
	own := repo != nil && repo.Image != nil
	if !own && !buildstep.IsNextApp(workDir) {
		log.Info("docker image skipped (not a Next app)")
		return "", nil
	}
	m.publishPhase(job.ID, "docker")
	appTag := m.imageTag(spec, job)
	buildDir := workDir
	if gate.listed() || own {
		if commitSHA == "" {
			if own {
				return "", errors.New("an app built with its own Dockerfile is built from the commit this build pushed, and there is none")
			}
			return "", errors.New("candidate acceptance: this build has no commit to build from")
		}
		exported, err := os.MkdirTemp("", "crn-build-context-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(exported)
		source := workDir
		if gate.listed() {
			source = gate.repo.Dir
		}
		if err := buildstep.ExportCommit(ctx, source, commitSHA, exported); err != nil {
			if own && !gate.listed() {
				return "", err
			}
			return "", fmt.Errorf("candidate acceptance: %w", err)
		}
		buildDir = exported
	}
	dockerfile, buildArgs := "Dockerfile", map[string]string(nil)
	var labels map[string]string
	var err error
	if own {
		// What is built is the pushed commit: it must hold the owner's files as they were.
		if err := repo.Unchanged(buildDir); err != nil {
			return "", err
		}
		appTag = buildstep.CommitImageTag(m.registryFor(job), spec.Name, job.ProjectID.String(), commitSHA)
		dockerfile, buildArgs = repo.Image.Dockerfile, repo.Image.BuildArgs(commitSHA)
		labels = repoImageLabels(job, commitSHA, buildstep.ReadAppVersion(buildDir), repo.Image)
		if m.registryFor(job) != "" && (gate != nil || m.helperPushes(job)) {
			digest, found, err := m.commitImageInRegistry(ctx, appTag)
			if err != nil {
				return "", fmt.Errorf("candidate acceptance: %w", err)
			}
			if found {
				if err := m.store.SetJobDockerTag(ctx, job.ID, appTag); err != nil {
					log.Warn("persist image tag failed", "err", err)
				}
				job.DockerTag = appTag
				m.publishText(job.ID, fmt.Sprintf("✓ %s is already in the registry = %s: the image of this commit, which an earlier build built and pushed. "+
					"This build changed nothing, so it ships that image and builds and pushes nothing.", appTag, digest))
				log.Info("docker image ready: the commit's image is already in the registry", "app", appTag, "digest", digest)
				return digest, nil
			}
		}
	} else if labels, err = imageLabels(buildDir, job, commitSHA); err != nil {
		return "", err
	}
	if gate != nil {
		if m.registryFor(job) == "" {
			return "", errors.New("candidate acceptance: a build that pushes through the window needs a registry to push to")
		}
		// docker reads no ~/.docker, which an agent can write, from here on, and no keychain.
		registryHost, _, _ := strings.Cut(m.registryFor(job), "/")
		if gate.dockerDir, err = buildstep.NewBuildDockerConfig(registryHost); err != nil {
			return "", fmt.Errorf("candidate acceptance: %w", err)
		}
		ctx = buildstep.WithDockerConfig(ctx, gate.dockerDir)
	}

	// App image (opaque, self-migrating) — REQUIRED. Build failure fails the build.
	if err := buildstep.BuildImageFrom(ctx, buildDir, dockerfile, appTag, buildArgs, labels, log); err != nil {
		m.publish(job.ID, domain.BuildEventMsg{
			Kind: domain.WSError, Text: "docker build (app) failed: " + err.Error(),
			JobID: job.ID.String(), Timestamp: time.Now().UTC(),
		})
		return "", fmt.Errorf("docker build (app) failed: %w", err)
	}
	// An image CRN did not write the Dockerfile of must say what it is before it goes up.
	if own {
		if err := buildstep.CheckRepoImage(ctx, appTag, commitSHA, repo.Image.User); err != nil {
			m.publish(job.ID, domain.BuildEventMsg{
				Kind: domain.WSError, Text: err.Error(),
				JobID: job.ID.String(), Timestamp: time.Now().UTC(),
			})
			return "", err
		}
		m.publishText(job.ID, fmt.Sprintf("✓ built %s with %s from %s: linux/amd64, revision label = the commit%s", appTag, dockerfile, shortSHA(commitSHA), userNote(repo.Image.User)))
	}
	// App image must be PULLABLE for a registry consumer — push failure fails too.
	digest := ""
	registry := m.registryFor(job)
	if registry != "" && gate != nil {
		push := m.pushThroughWindow
		if m.helperPushes(job) {
			push = m.pushAutomatically
		}
		if digest, err = push(ctx, job, gate, appTag, log); err != nil {
			return "", err
		}
	} else if registry != "" && m.helperPushes(job) {
		if digest, err = m.pushUnlisted(ctx, job, appTag, log); err != nil {
			m.publish(job.ID, domain.BuildEventMsg{
				Kind: domain.WSError, Text: "docker push (app) failed: " + err.Error(),
				JobID: job.ID.String(), Timestamp: time.Now().UTC(),
			})
			return "", fmt.Errorf("docker push (app) failed: %w", err)
		}
	} else if registry != "" {
		if err := buildstep.PushImage(ctx, appTag, log); err != nil {
			m.publish(job.ID, domain.BuildEventMsg{
				Kind: domain.WSError, Text: "docker push (app) failed: " + err.Error(),
				JobID: job.ID.String(), Timestamp: time.Now().UTC(),
			})
			return "", fmt.Errorf("docker push (app) failed: %w", err)
		}
		d, err := buildstep.PushedDigest(ctx, appTag, log)
		if err != nil {
			log.Warn("image digest unknown; the callback goes without it", "err", err)
		}
		digest = d
	}

	m.mirrorImage(ctx, appTag, job, log)

	// Air-gap bundle (docker save tarball + compose + INSTALL) when configured.
	m.writeArtifactBundle(ctx, workDir, appTag, log)

	// v3 is pushed but not released: it reads as this build's image only once it passes.
	digest, err = m.acceptCandidate(ctx, buildDir, spec, job, appTag, digest, commitSHA, gate, log)
	if err != nil {
		m.publish(job.ID, domain.BuildEventMsg{
			Kind: domain.WSError, Text: err.Error(),
			JobID: job.ID.String(), Timestamp: time.Now().UTC(),
		})
		return "", err
	}

	if err := m.store.SetJobDockerTag(ctx, job.ID, appTag); err != nil {
		log.Warn("persist image tag failed", "err", err)
	}
	job.DockerTag = appTag
	dest := "local"
	if registry != "" {
		dest = registry
	}
	built := "✓ image built (self-migrating)"
	if own {
		built = "✓ image built with " + dockerfile
	}
	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSAssistantText,
		Text:      fmt.Sprintf("%s → %s → %s", built, appTag, dest),
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	log.Info("docker image ready", "app", appTag, "pushed", registry != "", "digest", digest)
	return digest, nil
}

// commitImageInRegistry says whether the registry already holds appTag, the image of a
// commit of an app with its own Dockerfile, and its digest. Its tag is the commit, so
// it is that commit's image: a build that changed nothing (FTC DV asked Warehouse_MTS
// #6, 9 Dec 2026, for a new build with no change) ships it rather than fail on pushing a
// tag twice. A tag the registry names without a sha256 digest is an error.
func (m *manager) commitImageInRegistry(ctx context.Context, appTag string) (string, bool, error) {
	ref, err := buildstep.ParseImageRef(appTag)
	if err != nil {
		return "", false, err
	}
	tags, err := m.readRegistryTags(ctx, ref)
	if err != nil {
		return "", false, err
	}
	digest, found := tags[ref.Repository][ref.Tag]
	if !found {
		return "", false, nil
	}
	if !sha256Digest.MatchString(digest) {
		return "", false, fmt.Errorf("%s:%s is already in the registry, but the registry gives it no digest (%q), and a tag is never pushed twice", ref.Repository, ref.Tag, digest)
	}
	return digest, true, nil
}

// SetForbiddenValuesDir says where each project's list of forbidden value hashes lives
// (<dir>/<project id>.txt). Without a list an external-tls-only build cannot pass.
func (m *manager) SetForbiddenValuesDir(dir string) { m.forbiddenValuesDir = dir }

// SetPushCredentialDir says where an operator leaves a registry credential for a listed
// project's push (<dir>/<project id>/config.json, see pushwindow.go).
func (m *manager) SetPushCredentialDir(dir string) { m.pushCredentialDir = dir }

// acceptCandidate is the gate between the push and "released" for a project with a list
// of forbidden values. The release check before the commit ran on a build for this
// machine's CPU; this one runs on the linux/amd64 image the registry holds, named by the
// digest the registry gives, and returns that digest. Any other app keeps the path it
// had. buildDir holds what the image was built from: the mode is read from there.
func (m *manager) acceptCandidate(ctx context.Context, buildDir string, spec payloadSpec, job *domain.Job, appTag, pushedDigest, commitSHA string, gate *jobGate, log *slog.Logger) (string, error) {
	if !gate.listed() {
		return pushedDigest, nil
	}
	mode, err := buildstep.ReadDBMode(buildDir)
	if err != nil {
		return "", err
	}
	if mode != buildstep.DBModeExternalTLS {
		return "", fmt.Errorf("candidate acceptance: the commit is not %s", buildstep.DBModeExternalTLS)
	}
	if m.registryFor(job) == "" {
		return "", errors.New("candidate acceptance: an external-tls-only build needs a registry to push to")
	}
	if commitSHA == "" {
		return "", errors.New("candidate acceptance: this build has no commit to check")
	}
	m.publishPhase(job.ID, "accept")
	digest, err := buildstep.RegistryDigest(ctx, appTag, log)
	if err != nil {
		return "", fmt.Errorf("candidate acceptance: %w", err)
	}
	if pushedDigest != "" && pushedDigest != digest {
		return "", fmt.Errorf("candidate acceptance: pushed %s, but the registry says %s is %s", pushedDigest, appTag, digest)
	}
	image := buildstep.DigestRef(appTag, digest)
	if err := buildstep.PullDigest(ctx, image, log); err != nil {
		return "", fmt.Errorf("candidate acceptance: %w", err)
	}
	wantWidget := buildstep.HasFeedbackWidget(buildDir)
	if spec.FeedbackWidget != nil {
		wantWidget = *spec.FeedbackWidget
	}
	acceptance := buildstep.Acceptance{
		Image: image, Commit: commitSHA, ProjectID: job.ProjectID.String(), Widget: wantWidget,
		Forbidden: gate.list,
	}
	if m.artifactDir != "" {
		acceptance.ReceiptPath = filepath.Join(m.artifactDir, "acceptance", job.ID.String()+".json")
	}
	if err := buildstep.AcceptCandidate(ctx, gate.repo.Dir, acceptance, log); err != nil {
		return "", err
	}
	gate.accepted = true
	m.publish(job.ID, domain.BuildEventMsg{
		Kind:      domain.WSAssistantText,
		Text:      "✓ candidate accepted: " + image,
		JobID:     job.ID.String(),
		Timestamp: time.Now().UTC(),
	})
	return digest, nil
}

// releasePrep readies the tree for the independent release check: the existing
// migrations must be untouched, and the app's crn.runtime.json is rewritten with
// what CRN owns (and the widget's variable), so the checker validates the very
// file the image will carry. Either failing stops the build.
// editPrompt is what an edit build asks of the agent, which resumes the
// project's last session and so may carry rules older than the current skill.
// A project built before crn.runtime.json existed must add it here, or the
// release gate refuses the build after the agent has finished.
func editPrompt(change string) string {
	return "You are editing an existing project in the current directory. " +
		"Use the fitt-build skill and its delivery checks for this edit. Preserve migration history, accounts and customer data. " +
		"If the project has no crn.runtime.json yet, add it as the skill's references/runs-anywhere.md says, declaring only the variables the app already reads. " +
		"Keep the edit to what the change asks: no unrelated refactors, dependency, schema or migration changes unless the change needs them. " +
		ownInstructions +
		politeQuestions +
		everyItem +
		"Apply this change and keep everything else working:\n\n" + change
}

// refreshSwitch puts CRN's current service-status switch in place of the app's older
// version 2 copy (buildstep.RefreshServiceStatusSwitch). An app keeping its older copy
// still passes the release check, so a failure is logged, not fatal.
func refreshSwitch(workDir string, log *slog.Logger) {
	if n, err := buildstep.RefreshServiceStatusSwitch(workDir); err != nil {
		log.Warn("service-status switch: CRN's current one not put in", "err", err)
	} else if n > 0 {
		log.Info("service-status switch: CRN's current one put in", "copies", n)
	}
}

// switchUpgradePrompt asks for service-status switch version 2, which knows read-only.
const switchUpgradePrompt = "\n\nThis app carries an older FITT service-status switch, without read-only mode, and the release check now refuses it. " +
	"As part of this build, follow the skill's references/service-status.md again: replace the app's copy of service-status.mjs with assets/service-status.mjs, " +
	"pass the app's sign-in and sign-out paths as allowWrites in the proxy, add GET /api/service-status, and copy assets/fitt-service-status.js to public/ " +
	"with its script tag and placeholder in the root layout. "

// widgetPrompt tells the agent the widget in the app is CRN's, and what its route reads.
func widgetPrompt() string {
	return "\n\nCRN's feedback widget is in the app: public/fitt-feedback.js, the api/fitt-feedback route and its script tag in the root layout. " +
		"CRN puts its own copy back after you finish, so leave them as they are. " +
		"Its route reads " + strings.Join(buildstep.WidgetEnvNames(), ", ") + ": where the app's own tests check which environment variables its code reads, allow these. " +
		"Where the app runs with FITT_TICKET_WINDOW=1, the route sends the request's cookie to PLATFORM_FITTCORE_ORIGIN's /api/auth/get-session to learn who the user is: " +
		"on the 📋 window's calls (?op=state, list, images, image, login, poll, submit, logout) and on 💬 reports (POST /api/fitt-feedback without op). " +
		"If the app's own session cookie is not that fittcore's (for example the app keeps the user's fittcore session on its server), " +
		"the app must hand the route the user's fittcore cookie on every one of those requests, and never its own cookie or any other. " +
		"With a 💬 report from a user the fittcore knows, the route also sends that user's fittcore cookies, and no other cookie, on to FITT_FEEDBACK_URL (the same fittcore), " +
		"which asks for itself who sent the report. Every fittcore names them paperclip-<instance id>.session_token, .session_data and .dont_remember (with __Secure- in front over https): " +
		"hand the fittcore cookie on under the names the fittcore set (for example paperclip-default.session_token), never renamed. " +
		"The route takes a POST only with the header X-Fitt-Feedback: 1, which the widget sends, and answers 403 to one without it or from another site's page: " +
		"an app test that posts to /api/fitt-feedback must send that header. "
}

// ownInstructions: a team that hands its part of a repository to CRN leaves its rules in
// a CRN-HANDOFF.md, as Billing does in OKR from 1 Dec 2026 (docs/billing/CRN-HANDOFF.md:
// money and accounting rules, tests to pass before a build, what not to do).
const ownInstructions = "Before you change a part of the project, read the repository's own instructions for it and follow them: " +
	"AGENTS.md, CLAUDE.md and CRN.md where they exist, and every CRN-HANDOFF.md, which a team leaves for CRN with the rules of its part, " +
	"the tests to pass and what not to do (for example docs/billing/CRN-HANDOFF.md, before changing src/modules/billing). " +
	"Run the tests they ask for that can run here, and say in your summary which could not. "

// politeQuestions: customers ask for changes as questions ("ย้ายปุ่มบันทึกไปไว้ใต้ตารางได้ไหม"),
// and builds answered "ทำได้ครับ" without changing anything (23 Nov 2026).
const politeQuestions = "Customers often ask for a change as a polite question, such as \"ย้ายปุ่มบันทึกไปไว้ใต้ตารางได้ไหม\" or \"can the total be bigger?\": " +
	"that asks for the change, so make it. Answer without changing anything only a question that asks for information, such as how something works or why it is so. "

// everyItem is what an edit build asks of a change with several items (OKR #6, 16 Nov:
// 16 from UAT, 14 handed to sub-agents and lost when the session ended). The session
// ends with the agent's turn, and CRN ships what is in the tree then.
const everyItem = "The change may hold several items: do every item in this session yourself, and get every sub-agent's result before you go on; " +
	"your session ends when your turn does, and CRN ships what is in the tree then. " +
	"End with a list, item by item, of what you did: changed (what), already so, or not changed, and why; " +
	"for an item that is a question, answer it there. "

func releasePrep(workDir string, priorMigrations map[string][]byte) error {
	if err := buildstep.CheckMigrationHistory(workDir, priorMigrations); err != nil {
		return err
	}
	return buildstep.FinalizeRuntime(workDir)
}

// imageLabels are the labels a delivered image carries: project, build, commit,
// scheduled work, the hash of its crn.runtime.json, and its database mode.
func imageLabels(workDir string, job *domain.Job, commitSHA string) (map[string]string, error) {
	schedule, err := buildstep.ReadSchedule(workDir)
	if err != nil {
		return nil, err
	}
	runtimeSHA, err := buildstep.RuntimeSHA256(workDir)
	if err != nil {
		return nil, err
	}
	dbMode, err := buildstep.ReadDBMode(workDir)
	if err != nil {
		return nil, err
	}
	return buildstep.ImageLabels{
		ProjectID: job.ProjectID.String(), JobID: job.ID.String(), Commit: commitSHA,
		BuildNo: job.BuildNo, Schedule: schedule, RuntimeSHA256: runtimeSHA, DBMode: dbMode,
		AppVersion: buildstep.ReadAppVersion(workDir),
	}.Map(), nil
}

// repoImageLabels are the labels CRN adds to an image built with the repository's own
// Dockerfile: project and build, and the commit when no build argument carries it to the
// Dockerfile. None of CRN's run-anywhere labels: CRN did not write or check that app's runtime.
func repoImageLabels(job *domain.Job, commitSHA, appVersion string, img *buildstep.RepoImage) map[string]string {
	labels := map[string]string{
		"fitt.crn.project_id": job.ProjectID.String(),
		"fitt.crn.job_id":     job.ID.String(),
		"fitt.crn.build_no":   strconv.Itoa(job.BuildNo),
	}
	if appVersion != "" {
		labels["fitt.crn.app_version"] = appVersion
	}
	if img.RevisionBuildArg == "" {
		labels["org.opencontainers.image.revision"] = commitSHA
	}
	return labels
}

func userNote(user string) string {
	if user == "" {
		return ""
	}
	return ", user " + user
}

// repoImagePrompt is what an edit build asks of the agent when the repository builds its
// image with its own Dockerfile: CRN builds and pushes it, and the repository's own rules
// say what the agent may change.
//
// crnWidget says CRN puts its feedback widget into this (Next.js) app in this build; the
// widget's own prompt (widgetPrompt) follows then.
func repoImagePrompt(change string, img *buildstep.RepoImage, crnWidget bool) string {
	add := "do not add a Dockerfile, crn-delivery.json, Next.js or a feedback widget. "
	if crnWidget {
		add = "do not add a Dockerfile or crn-delivery.json, and no feedback widget of your own: CRN puts its own in, as said below. "
	}
	return "You are working in an existing repository in the current directory. " +
		"It builds its image with its own Dockerfile, " + img.Dockerfile + ", named in " + buildstep.RepoImageFile + ". " +
		"When you finish, CRN commits your changes, builds that commit with that Dockerfile and pushes the image itself: " +
		"do not run docker build or docker push, and " + add +
		"Do not change " + buildstep.RepoImageFile + ", " + img.Dockerfile + " or any .dockerignore: a build that does is stopped. " +
		ownInstructions +
		everyItem +
		"Apply this change:\n\n" + change
}

// reusedDigest is the registry digest of a reused build's image, read from the
// local image store so the released callback carries it as for a fresh build.
// Best-effort: "" when the image is no longer local, nothing was pushed, or it
// was pushed to another registry than this build's org uses.
func (m *manager) reusedDigest(ctx context.Context, job *domain.Job, imageRef string, log *slog.Logger) string {
	registry := m.registryFor(job)
	if registry == "" || !strings.HasPrefix(imageRef, registry+"/") {
		return ""
	}
	digest, err := buildstep.PushedDigest(ctx, imageRef, log)
	if err != nil {
		log.Warn("reused image digest unknown; the callback goes without it", "err", err)
	}
	return digest
}

// writeArtifactBundle writes the air-gap delivery bundle for this build when
// CRN_ARTIFACT_DIR is set: <artifactDir>/<repo>-v<n>/ with images.tar (docker
// save of the self-migrating app image) plus the customer compose + INSTALL copied
// from the workspace. Best-effort: a failure is logged, never fails the build. Lets
// a customer who cannot reach the registry `docker load` + run it.
func (m *manager) writeArtifactBundle(ctx context.Context, workDir, appTag string, log *slog.Logger) {
	if m.artifactDir == "" {
		return
	}
	// Bundle dir name from the app tag: strip registry + turn ":v" into "-v".
	repo := appTag
	if i := strings.LastIndex(repo, "/"); i >= 0 {
		repo = repo[i+1:]
	}
	repo = strings.ReplaceAll(repo, ":", "-")
	bundleDir := filepath.Join(m.artifactDir, repo)
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		log.Warn("artifact bundle: mkdir failed", "err", err, "dir", bundleDir)
		return
	}

	images := []string{appTag}
	if err := buildstep.SaveImages(ctx, filepath.Join(bundleDir, "images.tar"), images, log); err != nil {
		log.Error("artifact bundle: docker save failed", "err", err)
		return
	}
	for _, f := range []string{"docker-compose.customer.yml", "INSTALL.md"} {
		src, err := os.ReadFile(filepath.Join(workDir, f))
		if err != nil {
			log.Warn("artifact bundle: read failed", "file", f, "err", err)
			continue
		}
		if err := os.WriteFile(filepath.Join(bundleDir, f), src, 0o644); err != nil {
			log.Warn("artifact bundle: copy failed", "file", f, "err", err)
		}
	}
	log.Info("wrote air-gap bundle", "dir", bundleDir)
}

// ReconcileOrphans fails every job the store still has in 'building' and reports
// each as build_failed. A single-process server has no genuine in-flight build
// at boot, so a lingering 'building' row is a ghost from a restart/crash
// mid-build (otherwise it would show as "building" forever with an ever-growing
// elapsed timer). The build_events fan-out is emitted synchronously (source of
// truth); the FTC DV callback is fired best-effort so consumers see the build
// closed out. Runs once at startup, before the HTTP server accepts work.
func (m *manager) ReconcileOrphans(ctx context.Context) {
	// Then only a job still waiting to run keeps the pictures it came with.
	defer m.sweepPictures(ctx)
	const msg = "build orphaned: server restarted mid-build"
	orphans, err := m.store.FailOrphanedBuilds(ctx, msg)
	if err != nil {
		m.logger.Error("reconcile orphaned builds failed", "err", err)
		return
	}
	for _, o := range orphans {
		m.dropPictures(o.ID, m.logger)
		m.notify(ctx, o.ID, domain.EventBuildFailed, failedPayload(msg))
		go m.reportToFTC(o, o.DockerTag, "", "", "", "", "failed", msg, nil)
	}
	if len(orphans) > 0 {
		m.logger.Warn("reconciled orphaned builds on startup", "count", len(orphans))
	}
}

// ResumeQueued kicks the dispatcher at startup so work stranded by a restart
// runs. Queued work is otherwise only drained when Enqueue/HandleTrigger fires;
// a job queued before a restart (while a prior build held its project) has no
// one to chain to it once that process is gone, so it would sit 'queued'
// forever. Runs once at boot, after ReconcileOrphans has cleared orphaned
// 'building' jobs (so their projects read as idle again).
func (m *manager) ResumeQueued(ctx context.Context) {
	m.logger.Info("resuming queued builds")
	// Background ctx: a build outlives this startup call.
	go m.dispatch(context.Background())
}

// resetWorkspace clears workDir for a fresh (non-edit) build WITHOUT removing it
// in place. An in-place os.RemoveAll(workDir) races with concurrent writers of
// the same tree — on the macOS build box, Spotlight/fseventsd indexing a large
// node_modules, or a leftover watcher/dev-server from a prior build — so the
// final rmdir of workDir fails with ENOTEMPTY ("directory not empty") and kills
// the build on resubmit. Instead: atomically rename the current tree aside (the
// inode moves; a new entry appearing in the renamed dir no longer blocks
// creating a fresh workDir), then remove the aside copy best-effort. A stale
// tree a racing indexer keeps alive can no longer fail the build; asides left
// behind are swept on the next reset. uniq must be unique per build (the job id)
// so rapid resubmits never collide on the aside name.
func resetWorkspace(workDir, uniq string, logger *slog.Logger) error {
	if _, err := os.Stat(workDir); errors.Is(err, os.ErrNotExist) {
		return nil // first build for this project — nothing to reset
	} else if err != nil {
		return fmt.Errorf("stat workspace: %w", err)
	}

	// Sweep asides left by prior builds whose removal couldn't finish at the time
	// (an indexer/watcher held a handle); best-effort — the handle is usually
	// gone by now.
	if olds, _ := filepath.Glob(workDir + ".stale-*"); olds != nil {
		for _, old := range olds {
			_ = os.RemoveAll(old)
		}
	}

	// Atomic swap: free the canonical path immediately. uniq (job id) guarantees
	// the aside name is unused, so rename never hits an existing target.
	stale := workDir + ".stale-" + uniq
	if err := os.Rename(workDir, stale); err != nil {
		return fmt.Errorf("rename workspace aside: %w", err)
	}
	if err := os.RemoveAll(stale); err != nil {
		// Best-effort: workDir is already free for materialize. A racing indexer
		// can keep the aside non-empty; it's swept on the next reset.
		logger.Warn("stale workspace cleanup incomplete (harmless)", "dir", stale, "err", err)
	}
	return nil
}

// traceMeta carries the terminal metadata a build trace records beyond the
// event stream itself: commit/branch/remote from the git phase, cost from the
// Claude result, errMsg from a failure. Zero values are fine (e.g. a failed
// build has no commit).
type traceMeta struct {
	mode   string
	module string // the module a system_module build adds ("B-02") or is ("F-01"), "" otherwise
	commit string
	branch string
	remote string
	cost   float64
	errMsg string

	// model/effort are what the Claude run used. Left empty on paths that
	// never invoke Claude, so the trace never names a model that did not run.
	model  string
	effort string
}

// metaFor starts a build's trace from its request: the kind of build and the module it adds.
func metaFor(spec payloadSpec) traceMeta {
	meta := traceMeta{mode: buildMode(spec)}
	if spec.System != nil {
		meta.module = spec.System.Module.Code
	}
	return meta
}

// claudeConfigFor settles the model and effort this build's Claude run uses and
// records them on the job, so the dashboard can show them while it runs. It is
// called once, right before the run: a change on the dashboard reaches the
// next build to get here, never one already running. Recording is best-effort
// — a failure costs the dashboard its label, not the build.
func (m *manager) claudeConfigFor(ctx context.Context, jobID uuid.UUID, log *slog.Logger) buildsettings.Resolved {
	res := buildsettings.Resolve(ctx, m.store, m.claudeDefaults, log)
	if err := m.store.SetJobClaudeConfig(ctx, jobID, res.Model, res.Effort); err != nil {
		log.Warn("record claude config on job failed", "err", err, "model", res.Model, "effort", res.Effort)
	}
	return res
}

// runCost is what one Claude run cost, given the session's running total at its
// end (total_cost_usd). A resumed session's total carries over its earlier runs,
// which the project's traces of that session already count; a total below them
// means Claude started this run's total from zero.
func runCost(total float64, resumed string, jobID uuid.UUID, traces []*domain.BuildTrace) float64 {
	if resumed == "" {
		return total
	}
	before := 0.0
	for _, t := range traces {
		if t.SessionID == resumed && t.JobID != jobID {
			before += t.CostUSD
		}
	}
	if total < before {
		return total
	}
	return total - before
}

// saveTrace snapshots the job's in-memory live event buffer plus derived
// metadata into the durable job_traces store. It MUST run before
// closeSubscribers, which discards the buffer. Tool/file counts are derived from
// the stream; started/finished are the first/last event timestamps. Best-effort:
// a failure is logged, never changing the (already persisted) build outcome.
func (m *manager) saveTrace(ctx context.Context, job *domain.Job, meta traceMeta) {
	m.mu.Lock()
	events := append([]domain.BuildEventMsg(nil), m.hist[job.ID]...)
	m.mu.Unlock()

	toolCount := 0
	files := map[string]struct{}{}
	for _, e := range events {
		if e.Kind == domain.WSToolCall {
			toolCount++
			if e.File != "" {
				files[e.File] = struct{}{}
			}
		}
	}

	var startedAt, finishedAt *time.Time
	if len(events) > 0 {
		s := events[0].Timestamp
		f := events[len(events)-1].Timestamp
		startedAt, finishedAt = &s, &f
	}

	tr := &domain.BuildTrace{
		JobID:        job.ID,
		ProjectID:    job.ProjectID,
		BuildNo:      job.BuildNo,
		Outcome:      string(job.Status),
		Mode:         meta.mode,
		CommitSHA:    meta.commit,
		Branch:       meta.branch,
		Remote:       meta.remote,
		SessionID:    job.SessionID,
		CostUSD:      meta.cost,
		ToolCount:    toolCount,
		FileCount:    len(files),
		ErrorMsg:     meta.errMsg,
		ClaudeModel:  meta.model,
		ClaudeEffort: meta.effort,
		Marks:        domain.TraceMarks(events),
		ModuleCode:   meta.module,
		ImageRef:     job.DockerTag,
		Events:       events,
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
	}
	if err := m.store.SaveJobTrace(ctx, tr); err != nil {
		m.logger.Error("save job trace failed", "job_id", job.ID, "err", err)
		return
	}
	m.logger.Info("build trace saved",
		"job_id", job.ID, "events", len(events), "tool_count", toolCount, "file_count", len(files))
}

// buildMode maps a payload spec to the trace mode label ("edit" | "build").
func buildMode(spec payloadSpec) string {
	if spec.Mode == "edit" {
		return "edit"
	}
	return "build"
}

// shortSHA truncates a git commit sha to a display length.
func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

// notify appends a build_event to the central DB; failures are logged, never
// fatal — the build outcome is already persisted in the jobs table.
func (m *manager) notify(ctx context.Context, jobID uuid.UUID, kind domain.BuildEventType, payload json.RawMessage) {
	ev := &domain.BuildEvent{
		ID:        uuid.New(),
		JobID:     jobID,
		EventType: kind,
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}
	if err := m.notifier.Notify(ctx, ev); err != nil {
		m.logger.Error("notify failed", "job_id", jobID, "event_type", kind, "err", err)
	}
}

// commitAndPush publishes what the build left in workDir. A listed project goes through
// its gate; the error says what to report either way.
func (m *manager) commitAndPush(ctx context.Context, workDir, remote, branch, message string, force bool, gate *jobGate) (string, error) {
	if gate.listed() {
		return gate.commitAndPush(ctx, workDir, remote, branch, message, force, m.logger)
	}
	commit, err := buildstep.GitCommitAndPush(ctx, workDir, remote, branch, message, force, m.logger)
	if err != nil {
		return "", fmt.Errorf("git push failed: %w", err)
	}
	return commit, nil
}

// ftcCallback POSTs a build-status callback to FTC DV, IN ADDITION to the
// build_events fan-out. Config-gated (no-op unless ftcdvCallbackURL is set and
// orgID is one FTC DV orders for) and best-effort: failures are logged, never
// fatal. status is FTC DV's vocabulary
// ("building" / "released" / "failed").
// Takes job fields by value so callers can dispatch it in a goroutine (it is
// best-effort telemetry — never block the build lifecycle on a slow FTC DV).
// A job's callbacks go out one at a time, in order, each retried as agreed
// (deliverCallback); once FTC DV answers 409 for a build, nothing more is sent
// for it, and a callback that gave up is never sent again.
// reportToFTC is the one way a build reports to FTC DV. A rehearsal job
// (domain.Job.Rehearsal, set by the operator for that job only) reports
// nothing — no building, released or failed — and logs that it was withheld,
// so its outbound record shows zero callback attempts.
func (m *manager) reportToFTC(job *domain.Job, imageRef, imageDigest, gitRemote, gitBranch, gitCommit, status, message string, env any) {
	if job.Rehearsal {
		m.takePurged(job.ID, status)
		m.logger.Info("ftc callback withheld: rehearsal job",
			"job_id", job.ID, "build_no", job.BuildNo, "status", status)
		return
	}
	m.ftcCallback(job.ID, job.OrgID, job.BuildNo, imageRef, imageDigest, gitRemote, gitBranch, gitCommit, status, message, env)
}

func (m *manager) ftcCallback(jobID, orgID uuid.UUID, buildNo int, imageRef, imageDigest, gitRemote, gitBranch, gitCommit, status, message string, env any) {
	purged := m.takePurged(jobID, status)
	if m.ftcdvCallbackURL == "" || !m.ftcdvCallbackOrgs[orgID] {
		return
	}
	body, err := callbackBody(jobID, buildNo, imageRef, imageDigest, gitRemote, gitBranch, gitCommit, status, message, env, purged)
	if err != nil {
		m.logger.Warn("ftc callback marshal failed", "err", err, "job_id", jobID)
		return
	}
	sum := sha256.Sum256(body)
	log := m.logger.With("job_id", jobID, "build_no", buildNo, "status", status, "payload_sha256", hex.EncodeToString(sum[:]))

	lane := m.callbackLane(jobID)
	lane.mu.Lock()
	defer lane.mu.Unlock()
	if status == "released" || status == "failed" {
		defer m.dropCallbackLane(jobID)
	}
	if lane.stopped[buildNo] {
		log.Error("ftc callback not sent: FTC DV answered 409 for this build; agree with FTC DV before anything more is sent for it")
		return
	}
	code := m.deliverCallback(log, body)
	// What FTC DV was last told, for the dashboard; a store that fails never stops a callback.
	if m.store != nil {
		if err := m.store.RecordFTCCallback(context.Background(), jobID, status, code); err != nil {
			log.Warn("ftc callback not recorded", "err", err)
		}
	}
	if code == http.StatusConflict {
		if lane.stopped == nil {
			lane.stopped = map[int]bool{}
		}
		lane.stopped[buildNo] = true
		log.Error("ftc callback 409: stopped this build's callbacks; report job_id, build_no, status and payload_sha256 to FTC DV")
	}
}

// callbackBody is one callback's payload, as it goes out. purged is when CRN deleted
// what the request brought (pictures), zero when it brought nothing or is not yet done.
func callbackBody(jobID uuid.UUID, buildNo int, imageRef, imageDigest, gitRemote, gitBranch, gitCommit, status, message string, env any, purged time.Time) ([]byte, error) {
	payload := map[string]any{
		"status":   status,
		"job_id":   jobID,
		"build_no": buildNo,
	}
	if message != "" {
		payload["message"] = message
	}
	if imageRef != "" {
		payload["image_ref"] = imageRef
	}
	// The registry's manifest digest for image_ref: FTC DV pulls by digest only.
	if imageDigest != "" {
		payload["image_digest"] = imageDigest
	}
	// The same names for the build as build_done gives (identify).
	id := identify(jobID, buildNo, imageRef, imageDigest, gitCommit)
	if id.ImageRefCanonical != "" {
		payload["image_ref_canonical"] = id.ImageRefCanonical
		payload["image_platform"] = id.ImagePlatform
	}
	if id.Revision != "" {
		payload["revision"] = id.Revision
	}
	if !purged.IsZero() {
		payload["inputs_purged_at"] = purged.UTC().Format(time.RFC3339)
	}
	// On "released", the example runtime env contract for the delivered image
	// (DATABASE_URL + ports) so FTC DV knows what to inject to run it.
	if env != nil {
		payload["env"] = env
	}
	// On "released", carry the ACTUAL push target so FTC DV clones the right repo
	// regardless of git model (owner: per-project repo + "main"; shared:
	// CRN_GIT_REMOTE + "crn/<slug>-<id8>"). The 202 ingest response can't know
	// this — in owner mode it always advertises the shared remote.
	if gitRemote != "" {
		payload["git_remote"] = gitRemote
	}
	if gitBranch != "" {
		payload["git_branch"] = gitBranch
	}
	// The full commit the build pushed, so FTC DV records what the image was built
	// from without asking in chat (agreed with Fittcore 3 Nov 2026).
	if gitCommit != "" {
		payload["git_commit"] = gitCommit
	}
	return json.Marshal(payload)
}

// buildIdentity names a build the same way in its released callback and in build_done,
// so FTC DV's auto-deploy can match the two field by field (asked 27 Nov 2026). The image
// fields are there only for an image in a registry with a sha256 digest, and revision only
// for a full commit.
type buildIdentity struct {
	JobID             uuid.UUID `json:"job_id"`
	BuildNo           int       `json:"build_no"`
	ImageDigest       string    `json:"image_digest,omitempty"`
	ImageRefCanonical string    `json:"image_ref_canonical,omitempty"`
	ImagePlatform     string    `json:"image_platform,omitempty"`
	Revision          string    `json:"revision,omitempty"`
}

var (
	sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	fullCommit   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func identify(jobID uuid.UUID, buildNo int, imageRef, digest, commit string) buildIdentity {
	id := buildIdentity{JobID: jobID, BuildNo: buildNo, ImageDigest: digest}
	if repo := imageRepository(imageRef); repo != "" && sha256Digest.MatchString(digest) {
		id.ImageRefCanonical = repo + "@" + digest
		id.ImagePlatform = buildstep.ImagePlatform
	}
	if fullCommit.MatchString(commit) {
		id.Revision = commit
	}
	return id
}

// imageRepository is ref without its tag or digest: "reg:5050/fitt/app:v3" is
// "reg:5050/fitt/app". A placeholder such as "branch:crn/x" is no repository.
func imageRepository(ref string) string {
	if ref == "" || strings.HasPrefix(ref, "branch:") {
		return ""
	}
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	if !strings.Contains(ref, "/") {
		return ""
	}
	return ref
}

// callbackLane serializes one job's callbacks, so "released" never overtakes a
// "building" that is still being retried, and remembers the builds FTC DV
// answered 409 for.
type callbackLane struct {
	mu      sync.Mutex
	stopped map[int]bool
}

func (m *manager) callbackLane(jobID uuid.UUID) *callbackLane {
	m.cbMu.Lock()
	defer m.cbMu.Unlock()
	if m.cbLanes == nil {
		m.cbLanes = map[uuid.UUID]*callbackLane{}
	}
	l := m.cbLanes[jobID]
	if l == nil {
		l = &callbackLane{}
		m.cbLanes[jobID] = l
	}
	return l
}

// dropCallbackLane forgets a job once its last callback has gone.
func (m *manager) dropCallbackLane(jobID uuid.UUID) {
	m.cbMu.Lock()
	delete(m.cbLanes, jobID)
	m.cbMu.Unlock()
}

// callbackRetry is how a callback is retried, as agreed with FTC DV
// (2026-10-30): at most len(waits)+1 sends, the first included, every one
// starting within window of the first, further apart each time, the same body
// and X-Correlation-Id on each.
type callbackRetry struct {
	window  time.Duration
	waits   []time.Duration // before the 2nd, 3rd... send
	attempt time.Duration   // one send's limit
}

// Worst case 10+5+10+15+10 = 50s, inside the minute.
var agreedCallbackRetry = callbackRetry{
	window:  time.Minute,
	waits:   []time.Duration{5 * time.Second, 15 * time.Second},
	attempt: 10 * time.Second,
}

// deliverCallback POSTs body to FTC DV, sending again only after a timeout, a
// connection reset or refused, or HTTP 408, 429 or 5xx (429 waits at least its
// Retry-After). It returns the last HTTP status, 0 when none came.
func (m *manager) deliverCallback(log *slog.Logger, body []byte) int {
	r := m.cbRetry
	if r.window == 0 {
		r = agreedCallbackRetry
	}
	client := m.ftcdvClient
	if client == nil {
		client = callbackClient(nil)
	}
	correlation := uuid.NewString()
	log = log.With("correlation_id", correlation)
	start := time.Now()
	waited := false
	for n := 1; ; n++ {
		code, retryAfter, err := m.postCallback(client, body, correlation, r.attempt)
		if err == nil && code < 300 {
			log.Info("ftc callback sent", "code", code, "attempt", n)
			return code
		}
		// No route to the host: the send never left this machine, which is how macOS
		// fails crn-server while it keeps the local network shut to it (3 Dec 2026, build
		// 12's "failed" was lost to it). Wait once for the network, then go as agreed,
		// counting from the first send that leaves.
		if err != nil && lan.Shut(err) && !waited {
			waited = true
			log.Warn("ftc callback not sent: no route to FTC DV; waiting for the local network to open", "err", err, "attempt", n)
			if werr := m.waitLAN(log); werr != nil {
				log.Warn("ftc callback failed; not sent, the local network stayed shut", "err", werr)
				return 0
			}
			start, n = time.Now(), 0
			continue
		}
		if (err != nil && !retryableSend(err)) || (err == nil && !retryableCode(code)) {
			log.Warn("ftc callback failed; not retried", "code", code, "err", err, "attempt", n)
			return code
		}
		if n > len(r.waits) {
			log.Warn("ftc callback failed; gave up", "code", code, "err", err, "attempt", n)
			return code
		}
		wait := r.waits[n-1]
		if code == http.StatusTooManyRequests {
			wait = max(wait, retryAfter)
		}
		if time.Since(start)+wait >= r.window {
			log.Warn("ftc callback failed; gave up, the next send would fall outside the window", "code", code, "err", err, "attempt", n, "wait", wait)
			return code
		}
		log.Warn("ftc callback failed; sending again", "code", code, "err", err, "attempt", n, "wait", wait)
		time.Sleep(wait)
	}
}

// waitLAN waits for the local network to open to the callback's host.
func (m *manager) waitLAN(log *slog.Logger) error {
	hosts := lan.Hosts(m.ftcdvCallbackURL)
	if len(hosts) == 0 {
		return errors.New("the callback address names no host")
	}
	if m.lanWait != nil {
		return m.lanWait(context.Background(), hosts[0])
	}
	return lan.WaitOpen(context.Background(), log, hosts[0], lan.WaitLimit, lan.WaitEvery)
}

// postCallback makes one send. retryAfter is the answer's Retry-After, 0 if none.
func (m *manager) postCallback(client *http.Client, body []byte, correlation string, limit time.Duration) (code int, retryAfter time.Duration, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.ftcdvCallbackURL, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Correlation-Id", correlation)
	if m.ftcdvCallbackToken != "" {
		req.Header.Set("Authorization", "Bearer "+m.ftcdvCallbackToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, parseRetryAfter(resp.Header.Get("Retry-After")), nil
}

// retryableSend reports whether a send that got no answer may go again: a
// timeout, or the connection reset or refused. A certificate that does not
// verify, or a name that does not resolve, is not retried. No route to the host
// is not a send at all: deliverCallback waits for the local network instead.
func retryableSend(err error) bool {
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func retryableCode(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500 && code <= 599
}

// parseRetryAfter reads Retry-After as seconds or an HTTP date; 0 if neither.
func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0)
	}
	return 0
}

// callbackClient is the client the FTC DV callbacks go out on. Given a CA pool
// it trusts that pool alone (FTC DV's internal CA, for its HTTPS endpoint),
// without touching the host's CAs or any other client; nil keeps the system's
// CAs. It never follows a redirect: a 3xx is an answer, not a new address.
func callbackClient(ca *x509.CertPool) *http.Client {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if ca == nil {
		return &http.Client{CheckRedirect: noRedirect}
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: ca, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: t, CheckRedirect: noRedirect}
}

// --- internal: live subscriber fan-out -------------------------------------

// publish delivers msg to every live subscriber of jobID. A subscriber whose
// buffer is full is skipped (best-effort live telemetry; the build is never
// blocked by a slow WebSocket client).
func (m *manager) publish(jobID uuid.UUID, msg domain.BuildEventMsg) {
	m.readEvent(jobID, msg)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Buffer for replay so a WS connecting/refreshing mid-build sees history.
	h := append(m.hist[jobID], msg)
	if len(h) > historyCap {
		h = append([]domain.BuildEventMsg(nil), h[len(h)-historyCap:]...)
	}
	m.hist[jobID] = h
	for _, sub := range m.subs[jobID] {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- msg:
		default:
			m.logger.Warn("dropping event for slow subscriber", "job_id", jobID, "kind", msg.Kind)
		}
	}
}

// closeSubscribers closes every subscriber channel for jobID and forgets them.
// Called once a job reaches a terminal state.
func (m *manager) closeSubscribers(jobID uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sub := range m.subs[jobID] {
		sub.closeLocked()
	}
	delete(m.subs, jobID)
	delete(m.hist, jobID)
}

// removeSubscriber drops a single subscriber (explicit unsubscribe / ctx done)
// and closes its channel. Idempotent.
func (m *manager) removeSubscriber(jobID uuid.UUID, target *subscriber) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.subs[jobID]
	for i, sub := range list {
		if sub == target {
			sub.closeLocked()
			m.subs[jobID] = append(list[:i], list[i+1:]...)
			if len(m.subs[jobID]) == 0 {
				delete(m.subs, jobID)
			}
			return
		}
	}
}

// closeLocked closes the subscriber's channel exactly once. Caller holds
// manager.mu.
func (s *subscriber) closeLocked() {
	s.once.Do(func() {
		s.closed = true
		close(s.ch)
	})
}

// --- internal: skill injection + harness prompt ----------------------------

// injectSkills writes every enabled skill into {workDir}/.claude/skills so the
// spawned `claude` discovers the fitt-build harness. Each skill's SKILL.md (its
// Body) plus every entry in its Files map (scripts/, references/, ...) is
// written under {workDir}/.claude/skills/{name}/. Customer builds require the
// core fitt-build skill to be enabled. The caller removes .claude before the git
// phase so the harness is never committed.
func (m *manager) injectSkills(ctx context.Context, workDir string) error {
	skills, err := m.store.ListSkills(ctx)
	if err != nil {
		return fmt.Errorf("list skills: %w", err)
	}
	var files []buildstep.SkillFile
	var manifest []map[string]string
	for _, sk := range skills {
		if !sk.Enabled {
			continue
		}
		files = append(files, buildstep.SkillFile{Name: sk.Name, Body: sk.Body, Files: sk.Files})
		raw, err := json.Marshal(struct {
			Body  string
			Files map[string]string
		}{sk.Body, sk.Files})
		if err != nil {
			return err
		}
		hash := sha256.Sum256(raw)
		manifest = append(manifest, map[string]string{"name": sk.Name, "sha256": hex.EncodeToString(hash[:])})
	}
	if len(files) == 0 {
		return fmt.Errorf("no enabled build skills")
	}
	core := false
	for _, sk := range files {
		if sk.Name == "fitt-build" {
			core = true
		}
	}
	if !core {
		return fmt.Errorf("fitt-build must be enabled for customer builds")
	}
	if err := buildstep.InjectSkills(workDir, files); err != nil {
		return err
	}
	sort.Slice(manifest, func(i, j int) bool { return manifest[i]["name"] < manifest[j]["name"] })
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(workDir, "CRN_SKILLS.json"), raw, 0o644); err != nil {
		return err
	}
	m.logger.Info("injected skills", "count", len(files), "workdir", workDir)
	return nil
}

// harnessPrompt composes the prompt that invokes the fitt-build skill on the
// FITT Builder export, embedding the briefs. When no brief is present it falls
// back to the parsed legacy/edit-request prompt so the run is never empty.
func harnessPrompt(spec payloadSpec) string {
	system := ""
	if spec.System != nil {
		if system = systemLayoutNote(spec.System); spec.System.isFreestyle() {
			system = freestyleNote(spec.System)
		}
	}
	if spec.Idea == "" && spec.BRD == "" && spec.PRD == "" {
		return "Use the fitt-build skill and its delivery checks.\n\n" + spec.Prompt + system
	}
	return fmt.Sprintf(
		"You are in a fresh project directory containing a FITT Builder export "+
			"(a zip). Use the fitt-build skill to extract it and set it up as a "+
			"clean, runnable project that reproduces the prototype. Product briefs "+
			"follow:\n\nIDEA:\n%s\n\nBRD:\n%s\n\nPRD:\n%s%s",
		spec.Idea, spec.BRD, spec.PRD, system,
	)
}

// commitMessage builds the git commit message for a build. An edit build reads
// "crn: edit build {n} — {first line of change}"; a normal build reads
// "crn: build {n} — {name}" (falling back to the project id when unnamed).
func commitMessage(spec payloadSpec, job *domain.Job) string {
	if spec.Mode == "edit" {
		return fmt.Sprintf("crn: edit build %d — %s", job.BuildNo, firstLine(spec.Change))
	}
	if spec.Name == "" {
		return fmt.Sprintf("crn: build %d — %s", job.BuildNo, job.ProjectID)
	}
	return fmt.Sprintf("crn: build %d — %s", job.BuildNo, spec.Name)
}

// firstLine returns the first non-empty line of s, trimmed. Empty input yields
// "edit" so the commit subject is never blank.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return "edit"
}

// slugify turns a product name into a git-branch-safe slug: lowercase, keeping
// only [a-z0-9]; every other run of characters collapses to a single '-';
// leading/trailing '-' are trimmed and the result is capped at ~40 chars. A
// name that yields nothing (e.g. Thai-only text) falls back to "project" so the
// branch is never empty.
func slugify(s string) string {
	const maxLen = 40
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > maxLen {
		slug = strings.Trim(slug[:maxLen], "-")
	}
	if slug == "" {
		return "project"
	}
	return slug
}

// --- internal: payload + event translation helpers -------------------------

// payloadSpec is the parsed view of a job payload the build needs: the files to
// materialize, the briefs (idea/brd/prd) the harness prompt embeds, and the
// fallback prompt used when Claude is run without the skill harness (legacy /
// edit-request shapes).
type payloadSpec struct {
	Files  []buildstep.FileEntry
	Name   string
	Idea   string
	BRD    string
	PRD    string
	Prompt string

	// Mode selects the build path: "edit" edits the project's existing repo in
	// place (clone/pull the branch, run Claude with Change, push the same branch);
	// "" (default) is the normal reset -> materialize -> harness path.
	Mode string
	// Change is the edit instruction for an edit build (Mode == "edit").
	Change string
	// IssueNumber, when > 0, is the GitHub issue that drove this edit build. After
	// a successful edit push (owner model) the build comments the commit on it.
	IssueNumber int
	// FeedbackWidget is the request's "feedback_widget": nil when it did not say.
	// See feedbackWidgetPlan for what each value does.
	FeedbackWidget *bool
	// Attachments are the pictures an edit request carried, without their bytes.
	Attachments []domain.Attachment
	// System is the customer system this build is a module of (system.go); nil
	// for a project that builds on its own. systemPlan turns it into the build.
	System *systemPayload
	// AppVersion is the request's "app_version" (ปี.เดือน.feature.function); "" when it
	// named none, and the build keeps the previous build's (appVersionFor).
	AppVersion string
}

// ingestPayload mirrors the FBD -> CRN ingest body (api.ingestBody). Only the
// fields the build consumes are decoded; unknown fields are ignored here (the
// strict decode happens at the API boundary). The prototype arrives as one
// base64 zip, not a file array.
type ingestPayload struct {
	Name      string   `json:"name"`
	Idea      string   `json:"idea"`
	BRD       string   `json:"brd"`
	PRD       string   `json:"prd"`
	Prompts   []string `json:"prompts"`
	ZipName   string   `json:"zip_name"`
	ZipBase64 string   `json:"zip_base64"`
	// ZipURI (alternative to ZipBase64): a URL the build fetches the zip from.
	ZipURI string `json:"zip_uri"`

	// Edit build fields. When Mode == "edit" the payload carries a Change
	// instruction instead of a prototype zip; the existing repo is edited in place.
	Mode   string `json:"mode"`
	Change string `json:"change"`
	// IssueNumber, when > 0, is the GitHub issue that drove this edit build (the
	// /issues/{number}/fix flow). The build comments on it after a successful push.
	IssueNumber int `json:"issue_number"`
	// FeedbackWidget opts the build into the 💬 feedback widget (absent = not asked).
	FeedbackWidget *bool `json:"feedback_widget"`
	// Attachments name the pictures an edit request carried; the pictures themselves are
	// in the job's folder (attachments.go).
	Attachments []domain.Attachment `json:"attachments"`
	// System is the customer system block of a "system_module" job (system.go).
	System *systemPayload `json:"system"`
	// AppVersion is the app's version this build ships (DV, 18 Dec 2026).
	AppVersion string `json:"app_version"`
}

// zipDialAllowed reports whether downloadZip may connect to a resolved dial
// address. It blocks loopback / link-local / unspecified targets — closing the
// SSRF vectors that matter (the cloud metadata endpoint 169.254.169.254 and
// localhost admin ports) while ALLOWING private LAN addresses, which are exactly
// what zip_uri is for. Checked on every dial (post-DNS), so it also defends
// against DNS rebinding. A package var so tests can point at a loopback server.
var zipDialAllowed = func(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("zip_uri: blocked address %s", address)
	}
	return nil
}

// downloadZip fetches the prototype zip from a (LAN) URL for the zip_uri ingest
// path — an alternative to inline base64 for large or cross-machine exports.
// Hardened against SSRF (the ingest route is unauthenticated): only http/https,
// redirects are NOT followed, and the resolved address is screened by
// zipDialAllowed. Bounded by a timeout and a hard size cap — an oversize body is
// an error, not a silent truncation.
func downloadZip(rawurl string) ([]byte, error) {
	u, err := url.Parse(rawurl)
	if err != nil {
		return nil, fmt.Errorf("zip_uri: parse %q: %w", rawurl, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("zip_uri: scheme %q not allowed", u.Scheme)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	dialer.Control = func(_, address string, _ syscall.RawConn) error {
		return zipDialAllowed(address)
	}
	client := &http.Client{
		Timeout:       60 * time.Second,
		Transport:     &http.Transport{DialContext: dialer.DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(rawurl)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("zip_uri %s: HTTP %d", rawurl, resp.StatusCode)
	}
	const maxZip = 26 << 20 // 26 MB cap (just above the 25 MB contract limit)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxZip+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxZip {
		return nil, fmt.Errorf("zip_uri %s: body exceeds %d-byte cap", rawurl, maxZip)
	}
	return raw, nil
}

// feedbackWidgetPlan decides the 💬 widget for a build; present says the project
// already carries one. A request that says "feedback_widget" gets exactly that: true
// injects it, false removes any the project already carries. A new build that does not
// say ships without it. An edit that does not say keeps the project as it is, so a
// demo's feedback loop survives its own fix builds: a widget it has is injected again,
// which puts this CRN's version in place of the earlier one (20 Nov 2026).
func feedbackWidgetPlan(spec payloadSpec, present bool) (inject, removeOld bool) {
	if spec.FeedbackWidget != nil {
		return *spec.FeedbackWidget, !*spec.FeedbackWidget
	}
	if spec.Mode == "edit" {
		return present, false
	}
	return false, true
}

// parsePayload materializes the prototype zip and composes the Claude prompt
// from idea/brd/prd/prompts. The zip is written into the workdir as a single
// file; the build agent extracts it itself (see the "# Source" prompt section).
// When no brief/prompt is present it falls back to promptFromPayload (raw JSON /
// legacy "prompt"/"change" shapes). logger is used only to report a failed
// zip_uri download (best-effort; may be nil).
func parsePayload(payload json.RawMessage, logger *slog.Logger) payloadSpec {
	var p ingestPayload
	_ = json.Unmarshal(payload, &p) // best-effort; an unknown shape yields zero values

	var spec payloadSpec
	spec.Name = p.Name
	spec.FeedbackWidget = p.FeedbackWidget
	if buildstep.ValidAppVersion(p.AppVersion) {
		spec.AppVersion = p.AppVersion
	} else if p.AppVersion != "" {
		logger.Warn("app_version is not year.month.feature.function; the build keeps the previous one", "app_version", p.AppVersion)
	}
	spec.Idea = p.Idea
	spec.BRD = p.BRD
	spec.PRD = p.PRD
	if p.Mode == systemModeName {
		spec.System = p.System
	}

	// Edit build: no zip to materialize and no harness prompt — the repo already
	// exists on disk (cloned/pulled by runJob) and Change is the edit instruction.
	if p.Mode == "edit" {
		spec.Mode = "edit"
		spec.Change = p.Change
		spec.Prompt = p.Change
		spec.IssueNumber = p.IssueNumber
		spec.Attachments = p.Attachments
		return spec
	}

	// Drop the prototype zip into the workdir as one file. Decoded zip bytes go
	// through FileEntry.Content (a Go string) byte-for-byte — WriteFiles does
	// []byte(content), so binary survives intact.
	zipName := p.ZipName
	if zipName == "" {
		zipName = "_fitt_export.zip"
	}
	if p.ZipBase64 != "" {
		if raw, err := base64.StdEncoding.DecodeString(p.ZipBase64); err == nil {
			spec.Files = []buildstep.FileEntry{{Path: zipName, Content: string(raw)}}
		} else {
			zipName = "" // bad base64 → nothing materialized; don't ask the agent to extract
		}
	} else if p.ZipURI != "" {
		if raw, err := downloadZip(p.ZipURI); err == nil {
			spec.Files = []buildstep.FileEntry{{Path: zipName, Content: string(raw)}}
		} else {
			if logger != nil {
				logger.Warn("zip_uri download failed", "url", p.ZipURI, "err", err)
			}
			zipName = "" // download failed → nothing materialized
		}
	} else {
		zipName = ""
	}

	var b strings.Builder
	if p.Idea != "" {
		b.WriteString("# IDEA\n")
		b.WriteString(p.Idea)
		b.WriteString("\n\n")
	}
	if p.BRD != "" {
		b.WriteString("# BRD\n")
		b.WriteString(p.BRD)
		b.WriteString("\n\n")
	}
	if p.PRD != "" {
		b.WriteString("# PRD\n")
		b.WriteString(p.PRD)
		b.WriteString("\n\n")
	}
	for _, m := range p.Prompts {
		if m == "" {
			continue
		}
		b.WriteString("# Requirement\n")
		b.WriteString(m)
		b.WriteString("\n\n")
	}
	if zipName != "" {
		b.WriteString("# Source\n")
		b.WriteString(fmt.Sprintf(
			"ไฟล์ `%s` ใน working directory คือ zip ของ prototype เดิม (Vite SPA + เอกสารใน docs/). "+
				"ขั้นแรกให้แตกไฟล์ออกมาก่อน (เช่น `unzip -o %s` หรือเครื่องมือที่มีในระบบ) แล้วลบ zip ทิ้ง "+
				"จากนั้นต่อยอดเป็น production app จาก source ที่แตกออกมา\n\n",
			zipName, zipName,
		))
	}

	spec.Prompt = strings.TrimSpace(b.String())
	if spec.Prompt == "" {
		spec.Prompt = promptFromPayload(payload)
	}
	return spec
}

// promptFromPayload extracts the change description handed to Claude Code from a
// job's JSON payload. The payload shape is { "prompt": "...", ... } (or the
// edit-request "change" field); unknown shapes fall back to the raw JSON so the
// run is never empty.
func promptFromPayload(payload json.RawMessage) string {
	if len(payload) == 0 {
		return ""
	}
	var p struct {
		Prompt string `json:"prompt"`
		Change string `json:"change"`
	}
	if err := json.Unmarshal(payload, &p); err == nil {
		if p.Prompt != "" {
			return p.Prompt
		}
		if p.Change != "" {
			return p.Change
		}
	}
	// TODO(crn): formalize the payload contract with the api / edit-request
	// layer; for now pass the raw JSON through so Claude has the full requirement.
	return string(payload)
}

// translate normalizes one raw Claude stream-json event into the GUI-facing
// BuildEventMsg the dashboard consumes over the WebSocket.
func translate(jobID uuid.UUID, ev domain.ClaudeEvent) domain.BuildEventMsg {
	msg := domain.BuildEventMsg{
		JobID:     jobID.String(),
		Timestamp: time.Now().UTC(),
	}
	switch ev.Type {
	case domain.ClaudeAssistant:
		// stream-json nests tool_use blocks inside assistant messages; decodeLine
		// surfaces the tool on the same event. Show it as a tool call so the live
		// console reads as Claude's actions, not empty "text" rows.
		if ev.ToolName != "" {
			msg.Kind = domain.WSToolCall
			msg.Tool = ev.ToolName
			msg.File, msg.Text = detailFromToolInput(ev.ToolInput)
			msg.Before, msg.After = codeFromToolInput(ev.ToolName, ev.ToolInput)
		} else {
			msg.Kind = domain.WSAssistantText
			msg.Text = ev.Text
		}
	case domain.ClaudeToolUse:
		msg.Kind = domain.WSToolCall
		msg.Tool = ev.ToolName
		msg.File, msg.Text = detailFromToolInput(ev.ToolInput)
		msg.Before, msg.After = codeFromToolInput(ev.ToolName, ev.ToolInput)
	case domain.ClaudeToolResult:
		msg.Kind = domain.WSToolResult
		msg.Tool = ev.ToolName
	case domain.ClaudeResult:
		msg.Kind = domain.WSResult
		msg.CostUSD = ev.CostUSD
		msg.SessionID = ev.SessionID
	default: // ClaudeSystem and any unknown type
		msg.Kind = domain.WSAssistantText
		msg.Text = ev.Text
	}
	return msg
}

// backgroundCall is a tool call the agent asked to run in the background.
type backgroundCall struct {
	id   string // the tool_use id; "" when the event does not carry the line
	what string // e.g. Agent "Investigate BSA feedback items"
}

// backgroundWork lists each tool call in ev that asks to run in the background: a
// sub-agent or a command whose result the agent gets only later, if its session still
// runs. It reads every call of an assistant line, not only the first that ev.ToolName names.
func backgroundWork(ev domain.ClaudeEvent) []backgroundCall {
	type call struct {
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	calls := []call{{Name: ev.ToolName, Input: ev.ToolInput}}
	var line struct {
		Message *struct {
			Content []struct {
				Type string `json:"type"`
				call
			} `json:"content"`
		} `json:"message"`
	}
	if ev.Type == domain.ClaudeAssistant && json.Unmarshal(ev.Raw, &line) == nil && line.Message != nil {
		calls = calls[:0]
		for _, b := range line.Message.Content {
			if b.Type == "tool_use" {
				calls = append(calls, b.call)
			}
		}
	}
	var found []backgroundCall
	for _, c := range calls {
		var in struct {
			Background  bool   `json:"run_in_background"`
			Description string `json:"description"`
			Command     string `json:"command"`
		}
		if c.Name == "" || json.Unmarshal(c.Input, &in) != nil || !in.Background {
			continue
		}
		what := in.Description
		if what == "" {
			what = in.Command
		}
		if len(what) > 80 {
			what = what[:80] + "…"
		}
		found = append(found, backgroundCall{id: c.ID, what: fmt.Sprintf("%s %q", c.Name, what)})
	}
	return found
}

// refusedCalls are the tool_use ids whose result in ev is an error: the CLI did not run
// them (with background tasks off it refuses run_in_background as an unexpected
// parameter), so a background call among them started nothing.
func refusedCalls(ev domain.ClaudeEvent) []string {
	var line struct {
		Message *struct {
			Content []struct {
				Type      string `json:"type"`
				ToolUseID string `json:"tool_use_id"`
				IsError   bool   `json:"is_error"`
			} `json:"content"`
		} `json:"message"`
	}
	if ev.Type != "user" || json.Unmarshal(ev.Raw, &line) != nil || line.Message == nil {
		return nil
	}
	var ids []string
	for _, b := range line.Message.Content {
		if b.Type == "tool_result" && b.IsError && b.ToolUseID != "" {
			ids = append(ids, b.ToolUseID)
		}
	}
	return ids
}

// stillInBackground is what of calls the CLI did not refuse.
func stillInBackground(calls []backgroundCall, refused map[string]bool) []string {
	var what []string
	for _, c := range calls {
		if c.id == "" || !refused[c.id] {
			what = append(what, c.what)
		}
	}
	return what
}

// detailFromToolInput best-effort extracts a human-meaningful detail from a
// tool_use input so the live console reads like Claude's actions. A file path
// (Read/Edit/Write) is the file; the command (Bash), the pattern (Grep/Glob) or a
// URL is text, so the console can show it and FILES counts only files.
func detailFromToolInput(input json.RawMessage) (file, text string) {
	if len(input) == 0 {
		return "", ""
	}
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Command  string `json:"command"`
		Pattern  string `json:"pattern"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return "", ""
	}
	switch {
	case in.FilePath != "":
		return in.FilePath, ""
	case in.Command != "":
		return "", truncateOneLine(in.Command, 100)
	case in.Pattern != "":
		return "", in.Pattern
	case in.Path != "":
		return in.Path, ""
	case in.URL != "":
		return "", in.URL
	}
	return "", ""
}

// maxDiffRunes caps the code carried per Write/Edit event so large files don't
// bloat the live stream or the persisted trace JSONB.
const maxDiffRunes = 8000

// codeFromToolInput extracts the code a file-editing tool call produced so the
// GUI can render a diff. Write -> (before="", after=content); Edit -> (old,new);
// MultiEdit -> the edits' old/new blocks joined. Other tools yield ("","").
func codeFromToolInput(tool string, input json.RawMessage) (before, after string) {
	if len(input) == 0 {
		return "", ""
	}
	switch tool {
	case "Write":
		var in struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(input, &in) == nil {
			return "", capDiff(in.Content)
		}
	case "Edit":
		var in struct {
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		}
		if json.Unmarshal(input, &in) == nil {
			return capDiff(in.OldString), capDiff(in.NewString)
		}
	case "MultiEdit":
		var in struct {
			Edits []struct {
				OldString string `json:"old_string"`
				NewString string `json:"new_string"`
			} `json:"edits"`
		}
		if json.Unmarshal(input, &in) == nil {
			var ob, ab strings.Builder
			for _, e := range in.Edits {
				ob.WriteString(e.OldString + "\n")
				ab.WriteString(e.NewString + "\n")
			}
			return capDiff(ob.String()), capDiff(ab.String())
		}
	}
	return "", ""
}

// capDiff truncates s to maxDiffRunes on a rune boundary (never splitting a
// multibyte character), appending a marker when it had to cut.
func capDiff(s string) string {
	r := []rune(s)
	if len(r) <= maxDiffRunes {
		return s
	}
	return string(r[:maxDiffRunes]) + "\n… (truncated)"
}

// truncateOneLine collapses a value to a single line and caps its length so a
// long command/pattern stays a compact one-row entry in the live console.
func truncateOneLine(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// donePayload builds the build_done event payload (cost + session) for the
// central DB.
func donePayload(r domain.RunResult, imageRef, gitRemote, gitBranch, gitCommit string, id buildIdentity, env any) json.RawMessage {
	b, err := json.Marshal(struct {
		// The same names for the build as its released callback gives.
		buildIdentity
		GitCommit string  `json:"git_commit,omitempty"`
		CostUSD   float64 `json:"cost_usd"`
		SessionID string  `json:"session_id,omitempty"`
		// ImageRef is the pullable docker image tag when the image pipeline is on
		// (e.g. "registry/fitt/demos/crn-demo-<slug>-<id8>:v<n>"); otherwise the
		// "branch:<name>" placeholder. Consumers pull the image from this.
		ImageRef  string `json:"image_ref,omitempty"`
		GitRemote string `json:"git_remote,omitempty"`
		GitBranch string `json:"git_branch,omitempty"`
		// Env is the example runtime env contract for the delivered image (e.g.
		// DATABASE_URL + ports) so a consumer knows what to inject at run time.
		Env any `json:"env,omitempty"`
	}{
		buildIdentity: id,
		GitCommit:     gitCommit,
		CostUSD:       r.CostUSD,
		SessionID:     r.SessionID,
		ImageRef:      imageRef,
		GitRemote:     gitRemote,
		GitBranch:     gitBranch,
		Env:           env,
	})
	if err != nil {
		return nil
	}
	return b
}

// failedPayload builds the build_failed event payload (error message) for the
// central DB.
func failedPayload(errMsg string) json.RawMessage {
	b, err := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: errMsg})
	if err != nil {
		return nil
	}
	return b
}

// cancelledPayload is the build_events payload for a build_cancelled event:
// { "reason": "..." } — a deliberate stop, not an error.
func cancelledPayload(reason string) json.RawMessage {
	b, err := json.Marshal(struct {
		Reason string `json:"reason"`
	}{Reason: reason})
	if err != nil {
		return nil
	}
	return b
}
