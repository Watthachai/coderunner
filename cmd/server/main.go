// Command server is the CRN entrypoint. It loads configuration, constructs the
// structured logger, opens the store, wires the job manager + Claude runner +
// notifier, builds the chi HTTP/WebSocket router via the api package, and runs
// until SIGINT/SIGTERM, then shuts down gracefully.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/aiassist"
	"github.com/Watthachai/fitt-coderunner/internal/api"
	"github.com/Watthachai/fitt-coderunner/internal/buildinfo"
	"github.com/Watthachai/fitt-coderunner/internal/buildsettings"
	"github.com/Watthachai/fitt-coderunner/internal/claude"
	"github.com/Watthachai/fitt-coderunner/internal/config"
	"github.com/Watthachai/fitt-coderunner/internal/domain"
	"github.com/Watthachai/fitt-coderunner/internal/feedback"
	"github.com/Watthachai/fitt-coderunner/internal/jobs"
	"github.com/Watthachai/fitt-coderunner/internal/lan"
	"github.com/Watthachai/fitt-coderunner/internal/store"
)

func main() {
	if err := run(); err != nil {
		// Logger may not exist yet; use a last-resort handler.
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := newLogger(cfg)
	slog.SetDefault(logger)
	build := buildinfo.Read()
	logger.Info("starting CRN", "env", cfg.Environment, "addr", cfg.ListenAddr,
		"run_claude", cfg.RunClaude, "claude_model", cfg.ClaudeModel, "claude_effort", cfg.ClaudeEffort,
		"git_remote", cfg.GitRemote, "github_owner", cfg.GithubOwner,
		"revision", build.Revision, "built", build.Time, "modified", build.Modified)

	// Ensure the per-project working-dir root exists so file materialization and
	// git pushes can write into it.
	if err := os.MkdirAll(cfg.ProjectsDir, 0o755); err != nil {
		return err
	}

	// rootCtx is cancelled on the first SIGINT/SIGTERM and used for shutdown.
	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// --- Store (Postgres via pgx) ---
	// TODO(store): store.New must open the pgx pool, ping, and return domain.Store.
	st, err := store.New(rootCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	// (Re)seed the built-in `fitt-build` harness skill. The code is the source of
	// truth: EnsureBuiltinSkill re-applies this body/description/files on every
	// restart (ON CONFLICT DO UPDATE) so the canonical harness is always current,
	// while PRESERVING the operator's enabled flag (enable/disable stays an
	// operator decision). fitt-build ships SKILL.md plus reference guides and
	// Docker templates under references/ and assets/ (builtinSkillFiles).
	if err := st.EnsureBuiltinSkill(rootCtx, &domain.Skill{
		Name:        builtinSkillName,
		Description: builtinSkillDescription,
		Body:        builtinSkillBody,
		Files:       builtinSkillFiles,
		Enabled:     true,
		IsBuiltin:   true,
	}); err != nil {
		return err
	}

	// --- Notifier (writes build_events to the central DB) ---
	// TODO(store): store.NewNotifier targets the central DSN for fan-out.
	notifier, err := store.NewNotifier(rootCtx, cfg.CentralDatabaseURL)
	if err != nil {
		return err
	}

	// --- Claude runner (spawns `claude --output-format stream-json`) ---
	// TODO(claude): claude.NewRunner wires the binary path + projects dir.
	runner := claude.NewRunner(cfg.ClaudeBinPath, cfg.ProjectsDir, cfg.ClaudeModel, logger)

	// --- Job manager (queue + lifecycle + per-project advisory lock) ---
	// jobs.NewManager composes store + runner + notifier and the build-step
	// config (projects dir, git remote, run-Claude toggle, build concurrency).
	// The environment's model/effort. The dashboard can save a different
	// choice (build_settings); these apply until it does.
	claudeDefaults := buildsettings.Defaults{Model: cfg.ClaudeModel, Effort: cfg.ClaudeEffort}
	if len(cfg.InternalTokenHashes) == 0 {
		logger.Warn("CRN_INTERNAL_TOKEN_SHA256 names no token: /internal/* takes requests without one")
	}
	if len(cfg.StatsTokenHashes) > 0 {
		names := make([]string, 0, len(cfg.StatsTokenHashes))
		for n := range cfg.StatsTokenHashes {
			names = append(names, n)
		}
		sort.Strings(names)
		logger.Info("stats-only tokens read GET /internal/stats/today and /internal/stats/history and nothing else", "names", names)
	}
	if len(cfg.InternalOpenIPs) > 0 {
		logger.Info("/internal/* takes requests without a token from these addresses", "ips", cfg.InternalOpenIPs)
	}
	if cfg.FTCDVCallbackURL != "" && len(cfg.FTCDVCallbackOrgs) == 0 {
		logger.Warn("CRN_FTC_DV_CALLBACK_URL is set but CRN_FTC_DV_CALLBACK_ORGS names no org: no build-status callback is sent")
	}
	jobManager := jobs.NewManager(st, runner, notifier, logger, cfg.ProjectsDir, cfg.GitRemote, cfg.GithubOwner, cfg.RepoPrivate, cfg.RunClaude, cfg.FeedbackIngestURL, cfg.FTCDVCallbackURL, cfg.FTCDVCallbackToken, cfg.FTCDVCallbackOrgs, cfg.FTCDVCallbackCA, cfg.BuildImage, cfg.ImageRegistry, cfg.OrgImageRegistries, cfg.MirrorRegistry, cfg.ArtifactDir, cfg.MaxConcurrentBuilds, claudeDefaults)
	logger.Info("build concurrency", "max_concurrent_builds", cfg.MaxConcurrentBuilds)

	// The pictures edit requests carry live here, a folder a job, until the build ends.
	// Set before ReconcileOrphans, which deletes those no waiting job needs.
	if pictures, ok := jobManager.(interface{ SetAttachmentsDir(string) }); ok {
		pictures.SetAttachmentsDir(cfg.AttachmentsDir)
		logger.Info("request pictures", "dir", cfg.AttachmentsDir)
	}
	// After a build with pictures a project's next build starts a new session, except
	// for these (DV's own projects).
	if keep, ok := jobManager.(interface{ SetKeepSessionAfterPictures([]uuid.UUID) }); ok {
		keep.SetKeepSessionAfterPictures(cfg.KeepSessionAfterPictures)
		logger.Info("projects that keep their session after pictures", "projects", cfg.KeepSessionAfterPictures)
	}

	// Reconcile ghost builds: any job still 'building' at boot was orphaned by a
	// prior process (restart/crash mid-build). Fail them now so the dashboard
	// doesn't show a build stuck "building" forever, and subscribers get a
	// terminal event. Runs before ListenAndServe so the state is clean on first
	// request.
	jobManager.ReconcileOrphans(rootCtx)

	// Resume any queue stranded by the restart: a job queued while a prior build
	// held its project has no Enqueue/trigger to chain to it once that process is
	// gone, so it would sit 'queued' forever. Kick the dispatcher per org now
	// (after the orphan reconcile made those projects read as idle again).
	jobManager.ResumeQueued(rootCtx)

	// --- Feedback→GitHub watcher (owner model only) ---
	// Mirrors every in-demo feedback row into a GitHub issue so the panel's
	// history is visible in the repo. No-op when CRN_GITHUB_OWNER is unset.
	if cfg.GithubOwner != "" {
		watcher := feedback.NewWatcher(st, feedback.NewGHIssuer(logger),
			cfg.GithubOwner, cfg.FeedbackIssuePollInterval, logger)
		go watcher.Run(rootCtx)
		logger.Info("feedback→issue watcher started", "interval", cfg.FeedbackIssuePollInterval)
	}

	// --- Claude login monitor ---
	// Every build runs Claude Code on this machine's login. The monitor reads it
	// every CRN_CLAUDE_AUTH_CHECK_INTERVAL (free), sends one minimal real request
	// every CRN_CLAUDE_AUTH_PROBE_INTERVAL, and checks again before each build, so
	// the console shows "logged out" before a build fails on it. It never holds
	// or fails a build.
	authMonitor := claude.NewAuthMonitor(cfg.ClaudeBinPath, cfg.ClaudeTokenExpires, logger)
	if gated, ok := jobManager.(interface{ SetForbiddenValuesDir(string) }); ok {
		gated.SetForbiddenValuesDir(cfg.ForbiddenValuesDir)
	}
	if reviewed, ok := jobManager.(interface{ SetReviewMinItems(int) }); ok {
		reviewed.SetReviewMinItems(cfg.ReviewMinItems)
	}
	if gated, ok := jobManager.(interface{ SetPushCredentialDir(string) }); ok {
		gated.SetPushCredentialDir(cfg.PushCredentialDir)
	}
	if helped, ok := jobManager.(interface {
		SetPushHelper([]string)
		SetPushHelperProjects([]string)
	}); ok && len(cfg.PushHelper) > 0 {
		helped.SetPushHelper(cfg.PushHelper)
		helped.SetPushHelperProjects(cfg.PushHelperProjects)
		logger.Info("builds for these projects push through the push helper", "helper", strings.Join(cfg.PushHelper, " "), "projects", strings.Join(cfg.PushHelperProjects, " "))
	}
	if windowed, ok := jobManager.(interface{ SetPushWindowProjects([]string) }); ok && len(cfg.PushWindowProjects) > 0 {
		windowed.SetPushWindowProjects(cfg.PushWindowProjects)
		logger.Info("every build for these projects pushes through the push window", "projects", strings.Join(cfg.PushWindowProjects, " "))
	}
	if routed, ok := jobManager.(interface {
		SetProjectRegistries(map[uuid.UUID]string)
	}); ok && len(cfg.ProjectImageRegistries) > 0 {
		routed.SetProjectRegistries(cfg.ProjectImageRegistries)
		logger.Info("projects with a registry of their own", "projects", len(cfg.ProjectImageRegistries))
	}
	if hooked, ok := jobManager.(interface{ SetBeforeBuild(func(context.Context)) }); ok {
		hooked.SetBeforeBuild(authMonitor.CheckStatus)
	}
	go authMonitor.Run(rootCtx, cfg.ClaudeAuthCheckInterval, cfg.ClaudeAuthProbeInterval)
	logger.Info("claude login monitor started", "check_every", cfg.ClaudeAuthCheckInterval, "probe_every", cfg.ClaudeAuthProbeInterval, "token_expires", cfg.ClaudeTokenExpires)

	// --- HTTP / WebSocket server (chi router) ---
	// api.NewServer registers all routes and returns an http.Handler. The git
	// remote is echoed back to FBD in the ingest response.
	handler := api.NewServer(logger, st, jobManager, cfg.GitRemote, cfg.GithubOwner, cfg.ProjectsDir, cfg.TerminalShell, cfg.TerminalEnabled, cfg.ClaudeBinPath, claudeDefaults, cfg.InternalTokenHashes, cfg.InternalOpenIPs, authMonitor.Status,
		api.WithStatsTokens(cfg.StatsTokenHashes), api.WithFTCDVOrgs(cfg.FTCDVCallbackOrgs))

	// /feedback-ai is the 💬 assistant's AI, which apps' routes call server to server
	// with their own key (internal/aiassist); everything else is the API.
	// macOS fails the server's first connections to the local network while it checks its
	// permission (internal/lan): make them now, for up to 30 minutes, not with the AI
	// Router's or DV's first call.
	go lan.Warm(rootCtx, logger, lan.Hosts(cfg.AIRouterURL, cfg.FTCDVCallbackURL), 60, 30*time.Second)

	mux := http.NewServeMux()
	mux.Handle("/feedback-ai", aiassist.Handler(aiassist.Config{
		GeminiKeyFile: cfg.GeminiKeyFile,
		AppKeyFile:    cfg.FeedbackAIKeyFile,
		AppKeyDir:     cfg.FeedbackAIKeyDir,
		Model:         cfg.GeminiModel,
		Endpoint:      cfg.GeminiEndpoint,
		RouterURL:     cfg.AIRouterURL,
		RouterModel:   cfg.AIRouterModel,
		RouterKeyFile: cfg.AIRouterKeyFile,
		RouterSites:   cfg.AIRouterSites,
		Logger:        logger,
	}))
	mux.Handle("/", handler)

	srv := &http.Server{
		Addr:    cfg.ListenAddr,
		Handler: mux,
	}

	// Run the server; report ListenAndServe errors through a channel so we can
	// select against shutdown.
	serverErr := make(chan error, 1)
	go func() {
		logger.Info("http listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return err
	case <-rootCtx.Done():
		logger.Info("shutdown signal received, draining")
	}

	// Graceful shutdown bounded by the configured timeout.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "err", err)
		return err
	}
	logger.Info("shutdown complete")
	return nil
}

// newLogger builds the slog logger: JSON in production, human-readable text in
// development, at the configured level.
func newLogger(cfg *config.Config) *slog.Logger {
	var level slog.Level
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if cfg.Environment == "production" {
		h = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(h)
}
