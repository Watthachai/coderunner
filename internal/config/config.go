// Package config loads CRN configuration from the environment. There is
// exactly one entry point — Load — which fails fast on missing required values
// (no silent defaults for anything security- or connectivity-critical).
package config

import (
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/buildsettings"
)

// Config is the fully-resolved runtime configuration.
type Config struct {
	// ListenAddr is the host:port the CRN HTTP/WS server binds to.
	ListenAddr string

	// DatabaseURL is the pgx DSN for the CRN-local Postgres (jobs, projects).
	DatabaseURL string

	// CentralDatabaseURL is the pgx DSN for the shared "DB กลาง" where
	// build_events are written for fan-out. During standalone dev this may
	// equal DatabaseURL (CRN-architecture.md §8 Phase 9).
	CentralDatabaseURL string

	// MongoURL is the document store for BRD/PRD content (CRN-architecture.md §2.2).
	MongoURL string

	// ClaudeBinPath is the absolute path to the `claude` CLI used to spawn runs.
	ClaudeBinPath string

	// ClaudeModel is the model the spawned `claude` runs, passed as --model.
	// It always has a value (defaultClaudeModel when CRN_CLAUDE_MODEL is
	// unset), so a build never silently inherits whatever model the host
	// account happens to default to.
	ClaudeModel string

	// ClaudeEffort is the default passed as --effort (CRN_CLAUDE_EFFORT,
	// default buildsettings.DefaultEffort). Checked at load: a bad value would
	// fail every build, so it stops the server instead. The dashboard can
	// override ClaudeModel and ClaudeEffort; these are the fallback.
	ClaudeEffort string

	// DockerRegistryUser is the Docker Hub user image tags are pushed under:
	// {DockerRegistryUser}/{project_id}:v{build_no}.
	DockerRegistryUser string

	// ProjectsDir is the root holding per-project working dirs (.git + src).
	ProjectsDir string

	// GitRemote is the HTTPS remote the per-build branch is force-pushed to
	// (https://github.com/<owner>/<repo>.git). Optional: when empty the
	// git-push step is skipped (logged notice) and builds still complete.
	GitRemote string

	// GithubOwner opts the whole service into the "one private GitHub repo per
	// project" model. When set, each project gets its OWN repo named
	// "crn-<slug>-<id8>" under this owner and builds/edits push to that repo's
	// "main" (via the `gh` CLI). When EMPTY the legacy shared-remote behavior is
	// used unchanged: a "crn/<slug>-<id8>" branch is pushed to CRN_GIT_REMOTE.
	GithubOwner string

	// RepoPrivate controls whether the per-project GitHub repos created when
	// GithubOwner is set are private (default) or public. Ignored when
	// GithubOwner is empty.
	RepoPrivate bool

	// RunClaude toggles whether the build invokes Claude Code after the files
	// are materialized. Default true: a real Claude session runs the fitt-build
	// harness skill. Set CRN_RUN_CLAUDE=false to materialize + push only.
	RunClaude bool

	// FeedbackIngestURL is the PostgREST endpoint baked into the in-demo feedback
	// widget injected into every build (where the widget POSTs feedback). Defaults
	// to the local PostgREST; set a public URL for deployed demos. Empty disables
	// the widget injection.
	FeedbackIngestURL string

	// ClaudeAuthCheckInterval / ClaudeAuthProbeInterval: how often the Claude
	// login monitor reads the stored login (free) and sends one minimal real
	// request (CRN_CLAUDE_AUTH_CHECK_INTERVAL, default 15m;
	// CRN_CLAUDE_AUTH_PROBE_INTERVAL, default 24h).
	ClaudeAuthCheckInterval time.Duration
	ClaudeAuthProbeInterval time.Duration
	// ClaudeTokenExpires is the expiry of a long-lived token from `claude
	// setup-token` (CRN_CLAUDE_TOKEN_EXPIRES, YYYY-MM-DD); nil when unknown. The
	// console counts down to it.
	ClaudeTokenExpires *time.Time

	// FeedbackIssuePollInterval is how often the feedback→issue watcher scans for
	// un-mirrored feedback. Only used when GithubOwner is set.
	FeedbackIssuePollInterval time.Duration

	// FTCDVCallbackURL / FTCDVCallbackToken: when set, CRN POSTs a build-status
	// callback to FTC DV on each lifecycle transition (in addition to the
	// build_events fan-out). Empty URL disables the callback.
	FTCDVCallbackURL   string
	FTCDVCallbackToken string
	// FTCDVCallbackOrgs are the orgs whose builds FTC DV orders: only their
	// builds are reported to FTCDVCallbackURL, so another org's job ids, images
	// and env never reach it. Set as CRN_FTC_DV_CALLBACK_ORGS="<org uuid>,...";
	// empty sends no callback, and a malformed entry stops startup.
	FTCDVCallbackOrgs map[uuid.UUID]bool
	// FTCDVCallbackCA, from the PEM file CRN_FTC_DV_CALLBACK_CA names, is the
	// only CA the callback client trusts (FTC DV's internal CA); the host's own
	// CAs are left as they are. nil = the system's CAs. An unreadable file or
	// one without a certificate stops startup.
	FTCDVCallbackCA *x509.CertPool

	// InternalTokenHashes are the bearer tokens /internal/* accepts, each by its
	// SHA-256 hex (name -> hash), so no token value sits in .env. Set as
	// CRN_INTERNAL_TOKEN_SHA256="fittcore=<sha256>,operator=<sha256>"; empty
	// leaves /internal open, and a malformed entry stops startup.
	InternalTokenHashes map[string]string

	// StatsTokenHashes are bearer tokens that read GET /internal/stats/today and
	// /internal/stats/history and nothing else (a desk display), each by its SHA-256 hex (name -> hash). Set
	// as CRN_STATS_TOKEN_SHA256="display=<sha256>"; a malformed entry stops startup.
	StatsTokenHashes map[string]string

	// InternalOpenIPs may call /internal/* without a token: the addresses their
	// connections come from, as the server sees them (never a forwarded header).
	// Set as CRN_INTERNAL_OPEN_IPS="172.168.1.128" (comma or space separated, one
	// address each, no ranges). Only matters once InternalTokenHashes is set.
	InternalOpenIPs []netip.Addr

	// BuildImage toggles the docker-image pipeline: after a successful build CRN
	// runs `docker build` on the produced Next standalone app and (if
	// ImageRegistry is set) `docker push`. Default false. Requires a Docker
	// daemon on the CRN host and a prior `docker login` to the registry.
	BuildImage bool
	// ImageRegistry is the registry prefix pushed to, e.g.
	// "registry.gitlab.local/fitt". Empty -> build the image locally only (no
	// push). The full tag is "<registry>/crn-demo-<slug>:v<build_no>".
	ImageRegistry string
	// OrgImageRegistries sends an org's images to that org's own registry
	// project instead of ImageRegistry, e.g. Fittcore's UAT pulls from
	// fitt/ftcdv-uat, which it may read anonymously while the shared project stays
	// closed. Set as CRN_ORG_IMAGE_REGISTRIES="<org uuid>=<registry>,...".
	OrgImageRegistries map[uuid.UUID]string
	// ProjectImageRegistries sends one project's images to a registry project of its
	// own, before its org's: an internal project of a customer org pushes to fitt/demos.
	// Set as CRN_PROJECT_IMAGE_REGISTRIES="<project uuid>=<registry>,...".
	ProjectImageRegistries map[uuid.UUID]string
	// MirrorRegistry, when set (with ImageRegistry), receives a digest-identical
	// copy of every pushed image except those of an org in OrgImageRegistries, e.g. "asia-southeast1-docker.pkg.dev/<project>/<repo>"
	// for the GCP deploy path. The host must be logged in to it (gcloud
	// auth configure-docker). Empty -> no mirror.
	MirrorRegistry string
	// ArtifactDir, when set, is where each build's air-gap bundle is written:
	// <ArtifactDir>/<repo>-v<n>/ with images.tar (docker save of app+migrate),
	// docker-compose.customer.yml, and INSTALL.md — for customers who cannot pull
	// from the registry. Empty -> no tarball (registry delivery only).
	ArtifactDir string

	// ForbiddenValuesDir holds <project id>.txt: hashes of the values that may appear
	// nowhere in that project's image, commits or build logs. Each file is a regular
	// file, mode 600, owned by CRN's user, with exactly three values. A project with a
	// list goes through the candidate gate; an external-tls-only build cannot pass
	// without one. Default $HOME/crn-secrets/forbidden.
	ForbiddenValuesDir string

	// PushCredentialDir is where an operator leaves the registry token for one push of a
	// project with such a list: <dir>/<project id>/config.json, only after CRN wrote READY
	// next to it. Default $HOME/crn-secrets/push.
	PushCredentialDir string

	// The 💬 assistant's AI (internal/aiassist, served at /feedback-ai): the Gemini API
	// key, the key all apps shared at first and the folder of each site's own key (what
	// apps send as Bearer, their FITT_FEEDBACK_AI_KEY), read on every request; and which
	// Gemini to ask. Defaults $HOME/crn-secrets/gemini-key, $HOME/crn-secrets/feedback-ai-key,
	// $HOME/crn-secrets/feedback-ai-keys, gemini-3.1-flash-lite and Google's v1beta endpoint.
	GeminiKeyFile     string
	FeedbackAIKeyFile string
	FeedbackAIKeyDir  string
	GeminiModel       string
	GeminiEndpoint    string
	// The AI Router (the office's OpenAI-style /chat/completions, 26 Nov 2026): when its
	// address is set CRN asks it instead of Gemini. Defaults "" (Gemini), fittcore-auto-crn
	// and $HOME/crn-secrets/ai-router-key.
	AIRouterURL     string
	AIRouterModel   string
	AIRouterKeyFile string
	// AIRouterSites (CRN_AI_ROUTER_SITES, comma-separated, e.g. "ntc") are the sites whose
	// apps ask the router; the rest ask Gemini. Empty: no one asks it.
	AIRouterSites []string

	// PushHelper is the command through which every build pushes by itself: the push
	// helper (cmd/crn-push) that alone reads the registry login, such as
	// "sudo -n -u _crnpush /opt/crn-push/crn-push". Empty keeps the push window for a
	// listed project (an operator hands over a token for each push) and docker's own
	// login for any other.
	PushHelper []string
	// PushHelperProjects are the GitLab projects (group/project) the push helper holds a
	// login for: only a build whose registry is one of them goes through the helper. Set
	// as CRN_PUSH_HELPER_PROJECTS="fitt/demos ...". Needed with PushHelper, and only with it.
	PushHelperProjects []string

	// PushWindowProjects are the GitLab projects (group/project) that hold customers'
	// images: every build whose registry is one of them pushes through the push window,
	// with an operator's token for that build only, whether or not the project holds a
	// list of forbidden values. Set as CRN_PUSH_WINDOW_PROJECTS="fitt/ftcdv-uat ...".
	PushWindowProjects []string

	// MaxConcurrentBuilds caps how many builds run at once, server-wide. Builds
	// of different projects run in parallel (they share no working dir), so this
	// is the resource brake, not a correctness rule: each build ends in a docker
	// build cross-compiled to linux/amd64, which is CPU-heavy and emulated on an
	// ARM host. Raise it to drain a queue faster; lower it if the box thrashes
	// during the docker phase. Default 5, minimum 1.
	MaxConcurrentBuilds int

	// ReviewMinItems is the item count from which a second, read-only agent checks each
	// item of an edit build against the code (internal/jobs/items.go). 0 turns the review
	// off. Set as CRN_REVIEW_MIN_ITEMS; default 10.
	ReviewMinItems int

	// AttachmentsDir keeps the pictures edit requests carry, a folder a job, from before
	// the job is queued until its build ends (internal/attach). It must be absolute and
	// outside ProjectsDir, so no picture sits in a project's tree. Set as
	// CRN_ATTACHMENTS_DIR; default .crn-attachments beside ProjectsDir.
	AttachmentsDir string

	// KeepSessionAfterPictures are the projects whose edit builds resume their Claude
	// session even after a build with pictures: DV's own (OKR), never a customer's. Every
	// other project's next build starts a new session, so a customer's pictures do not
	// ride along in it (DV, 20 Nov 2026). Set as CRN_KEEP_SESSION_AFTER_PICTURES, a
	// comma-separated list of project uuids; default none.
	KeepSessionAfterPictures []uuid.UUID

	// LogLevel controls slog verbosity: "debug" | "info" | "warn" | "error".
	LogLevel string

	// ShutdownTimeout bounds graceful shutdown before forced close.
	ShutdownTimeout time.Duration

	// Environment is "development" | "production"; controls log handler choice.
	Environment string

	// TerminalShell optionally overrides the OS shell spawned for the per-project
	// interactive terminal WebSocket. Empty means fall back to $SHELL, then
	// /bin/zsh, then /bin/bash, then /bin/sh (the first that exists at runtime).
	// The fallback logic lives in the terminal handler; this field only carries
	// the operator's explicit override.
	TerminalShell string
	// TerminalEnabled turns on the per-project terminal WebSocket, a shell on this
	// host with CRN's environment and no auth. Off unless CRN_TERMINAL_ENABLED is
	// true: anyone who can reach the port could otherwise open it.
	TerminalEnabled bool
}

// defaultClaudeModel is the model builds use when CRN_CLAUDE_MODEL is unset:
// the latest Opus. Pinned by full id rather than the CLI's "opus" alias so the
// boot log and the build trace name the exact model that produced a demo.
// Override with a full id ("claude-sonnet-5" — cheaper/faster) or an alias that
// follows the newest of a family ("opus", "sonnet").
const defaultClaudeModel = "claude-opus-5-6"

// Load reads configuration from the environment.
//
// Required (Load errors if unset/empty):
//
//	CRN_DATABASE_URL, CRN_CLAUDE_BIN, CRN_DOCKER_USER
//
// Optional (defaulted):
//
//	CRN_LISTEN_ADDR        (":8080")
//	CRN_CENTRAL_DATABASE_URL (falls back to CRN_DATABASE_URL)
//	CRN_MONGO_URL          ("mongodb://localhost:27017")
//	CRN_PROJECTS_DIR       ("/projects")
//	CRN_GIT_REMOTE         ("" — when empty the git-push step is skipped)
//	CRN_GITHUB_OWNER       ("" — when empty the shared-remote/branch model is used)
//	CRN_REPO_PRIVATE       (true — per-project repos are private; "false"/"0" public)
//	CRN_RUN_CLAUDE         (true — set "false"/"0" to materialize + push only)
//	CRN_LOG_LEVEL          ("info")
//	CRN_SHUTDOWN_TIMEOUT   ("15s")
//	CRN_ENV                ("development")
//	CRN_TERMINAL_SHELL     ("" — falls back to $SHELL, then /bin/zsh/bash/sh)
//	CRN_TERMINAL_ENABLED   (false — "true"/"1" serves the no-auth terminal WebSocket)
//	CRN_CLAUDE_MODEL       (defaultClaudeModel — the latest Opus)
//	CRN_CLAUDE_EFFORT      (buildsettings.DefaultEffort — "xhigh"; must be low|medium|high|xhigh|max)
func Load() (*Config, error) {
	cfg := &Config{
		ListenAddr:         getEnv("CRN_LISTEN_ADDR", ":8080"),
		DatabaseURL:        os.Getenv("CRN_DATABASE_URL"),
		CentralDatabaseURL: os.Getenv("CRN_CENTRAL_DATABASE_URL"),
		MongoURL:           getEnv("CRN_MONGO_URL", "mongodb://localhost:27017"),
		ClaudeBinPath:      os.Getenv("CRN_CLAUDE_BIN"),
		ClaudeModel:        getEnv("CRN_CLAUDE_MODEL", defaultClaudeModel),
		ClaudeEffort:       getEnv("CRN_CLAUDE_EFFORT", buildsettings.DefaultEffort),
		DockerRegistryUser: os.Getenv("CRN_DOCKER_USER"),
		ProjectsDir:        getEnv("CRN_PROJECTS_DIR", "/projects"),
		GitRemote:          os.Getenv("CRN_GIT_REMOTE"),
		GithubOwner:        os.Getenv("CRN_GITHUB_OWNER"),
		RepoPrivate:        getEnvBool("CRN_REPO_PRIVATE", true),
		RunClaude:          getEnvBool("CRN_RUN_CLAUDE", true),
		FeedbackIngestURL:  getEnv("CRN_FEEDBACK_INGEST_URL", "http://localhost:3010/feedback_requests"),
		FTCDVCallbackURL:   os.Getenv("CRN_FTC_DV_CALLBACK_URL"),
		FTCDVCallbackToken: os.Getenv("CRN_FTC_DV_CALLBACK_TOKEN"),
		BuildImage:         getEnvBool("CRN_BUILD_IMAGE", false),
		ImageRegistry:      strings.TrimRight(os.Getenv("CRN_IMAGE_REGISTRY"), "/"),
		MirrorRegistry:     strings.TrimRight(os.Getenv("CRN_MIRROR_REGISTRY"), "/"),
		ArtifactDir:        os.Getenv("CRN_ARTIFACT_DIR"),
		ForbiddenValuesDir: getEnv("CRN_FORBIDDEN_VALUES_DIR", filepath.Join(os.Getenv("HOME"), "crn-secrets", "forbidden")),
		PushCredentialDir:  getEnv("CRN_PUSH_CREDENTIAL_DIR", filepath.Join(os.Getenv("HOME"), "crn-secrets", "push")),
		GeminiKeyFile:      getEnv("CRN_GEMINI_KEY_FILE", filepath.Join(os.Getenv("HOME"), "crn-secrets", "gemini-key")),
		FeedbackAIKeyFile:  getEnv("CRN_FEEDBACK_AI_KEY_FILE", filepath.Join(os.Getenv("HOME"), "crn-secrets", "feedback-ai-key")),
		FeedbackAIKeyDir:   getEnv("CRN_FEEDBACK_AI_KEY_DIR", filepath.Join(os.Getenv("HOME"), "crn-secrets", "feedback-ai-keys")),
		GeminiModel:        getEnv("CRN_GEMINI_MODEL", "gemini-3.1-flash-lite"),
		GeminiEndpoint:     getEnv("CRN_GEMINI_ENDPOINT", "https://generativelanguage.googleapis.com/v1beta"),
		AIRouterURL:        getEnv("CRN_AI_ROUTER_URL", ""),
		AIRouterModel:      getEnv("CRN_AI_ROUTER_MODEL", "fittcore-auto-crn"),
		AIRouterKeyFile:    getEnv("CRN_AI_ROUTER_KEY_FILE", filepath.Join(os.Getenv("HOME"), "crn-secrets", "ai-router-key")),
		AIRouterSites:      splitList(os.Getenv("CRN_AI_ROUTER_SITES")),
		PushHelper:         strings.Fields(os.Getenv("CRN_PUSH_HELPER")),
		LogLevel:           getEnv("CRN_LOG_LEVEL", "info"),
		Environment:        getEnv("CRN_ENV", "development"),
		TerminalShell:      os.Getenv("CRN_TERMINAL_SHELL"),
		TerminalEnabled:    getEnvBool("CRN_TERMINAL_ENABLED", false),
	}

	if cfg.CentralDatabaseURL == "" {
		// Standalone dev: central DB == local DB until the shared VM exists.
		cfg.CentralDatabaseURL = cfg.DatabaseURL
	}

	timeout, err := getEnvDuration("CRN_SHUTDOWN_TIMEOUT", 15*time.Second)
	if err != nil {
		return nil, err
	}
	cfg.ShutdownTimeout = timeout

	if cfg.ClaudeAuthCheckInterval, err = getEnvDuration("CRN_CLAUDE_AUTH_CHECK_INTERVAL", 15*time.Minute); err != nil {
		return nil, err
	}
	if cfg.ClaudeAuthProbeInterval, err = getEnvDuration("CRN_CLAUDE_AUTH_PROBE_INTERVAL", 24*time.Hour); err != nil {
		return nil, err
	}
	if raw := os.Getenv("CRN_CLAUDE_TOKEN_EXPIRES"); raw != "" {
		exp, perr := time.Parse("2006-01-02", raw)
		if perr != nil {
			return nil, fmt.Errorf("config: CRN_CLAUDE_TOKEN_EXPIRES must be a date like 2027-11-05: %w", perr)
		}
		cfg.ClaudeTokenExpires = &exp
	}

	pollInterval, err := getEnvDuration("CRN_FEEDBACK_ISSUE_POLL_INTERVAL", 20*time.Second)
	if err != nil {
		return nil, err
	}
	cfg.FeedbackIssuePollInterval = pollInterval

	maxBuilds, err := getEnvInt("CRN_MAX_CONCURRENT_BUILDS", 5)
	if err != nil {
		return nil, err
	}
	if maxBuilds < 1 {
		return nil, fmt.Errorf("config: CRN_MAX_CONCURRENT_BUILDS must be >= 1, got %d", maxBuilds)
	}
	cfg.MaxConcurrentBuilds = maxBuilds

	reviewMin, err := getEnvInt("CRN_REVIEW_MIN_ITEMS", 10)
	if err != nil {
		return nil, err
	}
	if reviewMin < 0 {
		return nil, fmt.Errorf("config: CRN_REVIEW_MIN_ITEMS must be >= 0 (0 turns the review off), got %d", reviewMin)
	}
	cfg.ReviewMinItems = reviewMin

	cfg.AttachmentsDir = os.Getenv("CRN_ATTACHMENTS_DIR")
	if cfg.AttachmentsDir == "" {
		cfg.AttachmentsDir = filepath.Join(filepath.Dir(filepath.Clean(cfg.ProjectsDir)), ".crn-attachments")
		if abs, err := filepath.Abs(cfg.AttachmentsDir); err == nil {
			cfg.AttachmentsDir = abs
		}
	}
	if !filepath.IsAbs(cfg.AttachmentsDir) {
		return nil, fmt.Errorf("config: CRN_ATTACHMENTS_DIR must be an absolute path, got %q", cfg.AttachmentsDir)
	}
	projects, err := filepath.Abs(cfg.ProjectsDir)
	if err != nil {
		return nil, fmt.Errorf("config: CRN_PROJECTS_DIR: %w", err)
	}
	if rel, err := filepath.Rel(projects, filepath.Clean(cfg.AttachmentsDir)); err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
		return nil, fmt.Errorf("config: CRN_ATTACHMENTS_DIR (%s) must be outside CRN_PROJECTS_DIR (%s)", cfg.AttachmentsDir, cfg.ProjectsDir)
	}

	for _, entry := range strings.Split(os.Getenv("CRN_KEEP_SESSION_AFTER_PICTURES"), ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		id, err := uuid.Parse(entry)
		if err != nil {
			return nil, fmt.Errorf("config: CRN_KEEP_SESSION_AFTER_PICTURES entry %q is not a project uuid", entry)
		}
		cfg.KeepSessionAfterPictures = append(cfg.KeepSessionAfterPictures, id)
	}

	orgRegistries, err := parseOrgRegistries(os.Getenv("CRN_ORG_IMAGE_REGISTRIES"))
	if err != nil {
		return nil, err
	}
	cfg.OrgImageRegistries = orgRegistries

	projectRegistries, err := parseRegistryMap("CRN_PROJECT_IMAGE_REGISTRIES", "<project uuid>=<registry>", os.Getenv("CRN_PROJECT_IMAGE_REGISTRIES"))
	if err != nil {
		return nil, err
	}
	cfg.ProjectImageRegistries = projectRegistries

	cfg.PushHelperProjects = strings.Fields(os.Getenv("CRN_PUSH_HELPER_PROJECTS"))
	if (len(cfg.PushHelper) > 0) != (len(cfg.PushHelperProjects) > 0) {
		return nil, errors.New("config: CRN_PUSH_HELPER and CRN_PUSH_HELPER_PROJECTS go together")
	}
	for _, p := range cfg.PushHelperProjects {
		if !gitlabProject.MatchString(p) {
			return nil, fmt.Errorf("config: CRN_PUSH_HELPER_PROJECTS entry %q is not group/project", p)
		}
	}
	cfg.PushWindowProjects = strings.Fields(os.Getenv("CRN_PUSH_WINDOW_PROJECTS"))
	for _, p := range cfg.PushWindowProjects {
		if !gitlabProject.MatchString(p) {
			return nil, fmt.Errorf("config: CRN_PUSH_WINDOW_PROJECTS entry %q is not group/project", p)
		}
	}

	callbackOrgs, err := parseOrgList("CRN_FTC_DV_CALLBACK_ORGS", os.Getenv("CRN_FTC_DV_CALLBACK_ORGS"))
	if err != nil {
		return nil, err
	}
	cfg.FTCDVCallbackOrgs = callbackOrgs

	tokenHashes, err := parseTokenHashes("CRN_INTERNAL_TOKEN_SHA256", os.Getenv("CRN_INTERNAL_TOKEN_SHA256"))
	if err != nil {
		return nil, err
	}
	cfg.InternalTokenHashes = tokenHashes
	statsHashes, err := parseTokenHashes("CRN_STATS_TOKEN_SHA256", os.Getenv("CRN_STATS_TOKEN_SHA256"))
	if err != nil {
		return nil, err
	}
	cfg.StatsTokenHashes = statsHashes

	for _, raw := range strings.FieldsFunc(os.Getenv("CRN_INTERNAL_OPEN_IPS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		ip, err := netip.ParseAddr(raw)
		if err != nil {
			return nil, fmt.Errorf("config: CRN_INTERNAL_OPEN_IPS entry %q is not one IP address", raw)
		}
		cfg.InternalOpenIPs = append(cfg.InternalOpenIPs, ip)
	}

	if path := os.Getenv("CRN_FTC_DV_CALLBACK_CA"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("config: CRN_FTC_DV_CALLBACK_CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(raw) {
			return nil, fmt.Errorf("config: CRN_FTC_DV_CALLBACK_CA %s holds no PEM certificate", path)
		}
		cfg.FTCDVCallbackCA = pool
	}

	if !buildsettings.ValidEffort(cfg.ClaudeEffort) {
		return nil, fmt.Errorf("config: CRN_CLAUDE_EFFORT must be one of %s, got %q",
			strings.Join(buildsettings.Efforts, ", "), cfg.ClaudeEffort)
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	missing := func(name, val string) error {
		if val == "" {
			return fmt.Errorf("config: required env %s is not set", name)
		}
		return nil
	}
	for _, e := range []error{
		missing("CRN_DATABASE_URL", c.DatabaseURL),
		missing("CRN_CLAUDE_BIN", c.ClaudeBinPath),
		missing("CRN_DOCKER_USER", c.DockerRegistryUser),
	} {
		if e != nil {
			return e
		}
	}
	return nil
}

// parseOrgRegistries reads "<org uuid>=<registry>" pairs separated by commas. A
// malformed pair is an error: it would send that org's images to the shared
// registry without a word.
func parseOrgRegistries(raw string) (map[uuid.UUID]string, error) {
	return parseRegistryMap("CRN_ORG_IMAGE_REGISTRIES", "<org uuid>=<registry>", raw)
}

// parseRegistryMap reads "<uuid>=<registry>" pairs separated by commas for the variable
// name; a malformed pair is an error.
func parseRegistryMap(name, shape, raw string) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		key, registry, ok := strings.Cut(pair, "=")
		id, err := uuid.Parse(strings.TrimSpace(key))
		registry = strings.TrimRight(strings.TrimSpace(registry), "/")
		if !ok || err != nil || registry == "" {
			return nil, fmt.Errorf("config: %s entry %q is not %s", name, pair, shape)
		}
		out[id] = registry
	}
	return out, nil
}

// gitlabProject is group/project (or deeper), as a registry path names it.
var gitlabProject = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(?:/[a-z0-9][a-z0-9._-]*)+$`)

// parseTokenHashes reads CRN_INTERNAL_TOKEN_SHA256: comma-separated
// <name>=<sha256 hex> entries.
func parseTokenHashes(key, raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, hash, ok := strings.Cut(entry, "=")
		name, hash = strings.TrimSpace(name), strings.ToLower(strings.TrimSpace(hash))
		if _, err := hex.DecodeString(hash); !ok || name == "" || len(hash) != 64 || err != nil {
			return nil, fmt.Errorf("config: %s entry %q is not <name>=<sha256 hex>", key, entry)
		}
		out[name] = hash
	}
	return out, nil
}

// parseOrgList reads a comma-separated list of org uuids from the env var key.
func parseOrgList(key, raw string) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		id, err := uuid.Parse(entry)
		if err != nil {
			return nil, fmt.Errorf("config: %s entry %q is not an org uuid", key, entry)
		}
		out[id] = true
	}
	return out, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getEnvDuration(key string, def time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be a Go duration (e.g. 15s): %w", key, err)
	}
	return d, nil
}

// getEnvInt parses a numeric tunable, falling back to def when unset.
func getEnvInt(key string, def int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be an integer: %w", key, err)
	}
	return n, nil
}

// getEnvBool parses a boolean tunable. "true" / "1" (case-insensitive) are true;
// everything else — including an unset or unparseable value — yields def.
func getEnvBool(key string, def bool) bool {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return true
	case "false", "0":
		return false
	default:
		return def
	}
}

// splitList is a comma-separated list, without blanks.
func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
