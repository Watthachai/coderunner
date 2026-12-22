package config

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Watthachai/fitt-coderunner/internal/buildsettings"
)

// requiredEnv sets the three values Load refuses to start without.
func requiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("CRN_DATABASE_URL", "postgres://unused")
	t.Setenv("CRN_CLAUDE_BIN", "/usr/bin/true")
	t.Setenv("CRN_DOCKER_USER", "crn")
}

// With no saved choice and no CRN_CLAUDE_MODEL (or a store that cannot be read), a build
// runs on the latest Opus, the first model the dashboard offers.
func TestClaudeModelDefaultsToTheFirstOffered(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_CLAUDE_MODEL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := buildsettings.Models[0].ID; cfg.ClaudeModel != want {
		t.Errorf("ClaudeModel %q, want %q", cfg.ClaudeModel, want)
	}
}

func TestClaudeEffortDefaultsToXhigh(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_CLAUDE_EFFORT", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeEffort != "xhigh" {
		t.Errorf("ClaudeEffort = %q, want xhigh", cfg.ClaudeEffort)
	}
}

func TestClaudeEffortComesFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_CLAUDE_EFFORT", "high")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeEffort != "high" {
		t.Errorf("ClaudeEffort = %q, want high", cfg.ClaudeEffort)
	}
}

// A mistyped effort would reach every build's command line and fail it there,
// one at a time. Refusing to start says so once, where the mistake is.
func TestClaudeEffortTypoStopsStartup(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_CLAUDE_EFFORT", "extreme")
	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted CRN_CLAUDE_EFFORT=extreme")
	}
	if !strings.Contains(err.Error(), "CRN_CLAUDE_EFFORT") || !strings.Contains(err.Error(), "xhigh") {
		t.Errorf("error should name the variable and the valid values: %v", err)
	}
}

// A customer's images go to that customer's registry project (Fittcore's UAT pulls
// from fitt/ftcdv-uat), every other org's stay in the shared one.
func TestOrgImageRegistriesComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_ORG_IMAGE_REGISTRIES", " 088c8070-3ec3-46a9-b53f-52dcff35c23e=172.168.1.234:5050/fitt/ftcdv-uat/ , ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	org := uuid.MustParse("088c8070-3ec3-46a9-b53f-52dcff35c23e")
	if got := cfg.OrgImageRegistries[org]; got != "172.168.1.234:5050/fitt/ftcdv-uat" || len(cfg.OrgImageRegistries) != 1 {
		t.Errorf("OrgImageRegistries = %v", cfg.OrgImageRegistries)
	}
}

// A mistyped entry would send that customer's images to the shared registry
// without a word, so CRN refuses to start instead.
func TestOrgImageRegistriesTypoStopsStartup(t *testing.T) {
	for _, bad := range []string{"088c8070=reg/fitt/x", "088c8070-3ec3-46a9-b53f-52dcff35c23e", "088c8070-3ec3-46a9-b53f-52dcff35c23e="} {
		requiredEnv(t)
		t.Setenv("CRN_ORG_IMAGE_REGISTRIES", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_ORG_IMAGE_REGISTRIES") {
			t.Errorf("%q: err = %v, want one naming CRN_ORG_IMAGE_REGISTRIES", bad, err)
		}
	}
}

// One project's images can go elsewhere than its org's: OKR's go to fitt/demos.
func TestProjectImageRegistriesComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_PROJECT_IMAGE_REGISTRIES", "4ddc9371-7938-4cab-ad33-23cc1d8eee75=172.168.1.234:5050/fitt/demos/")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	project := uuid.MustParse("4ddc9371-7938-4cab-ad33-23cc1d8eee75")
	if got := cfg.ProjectImageRegistries[project]; got != "172.168.1.234:5050/fitt/demos" || len(cfg.ProjectImageRegistries) != 1 {
		t.Errorf("ProjectImageRegistries = %v", cfg.ProjectImageRegistries)
	}
}

func TestProjectImageRegistriesTypoStopsStartup(t *testing.T) {
	for _, bad := range []string{"4ddc9371=reg/fitt/demos", "4ddc9371-7938-4cab-ad33-23cc1d8eee75", "4ddc9371-7938-4cab-ad33-23cc1d8eee75="} {
		requiredEnv(t)
		t.Setenv("CRN_PROJECT_IMAGE_REGISTRIES", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_PROJECT_IMAGE_REGISTRIES") {
			t.Errorf("%q: err = %v, want one naming CRN_PROJECT_IMAGE_REGISTRIES", bad, err)
		}
	}
}

// The helper is used only for the GitLab projects it holds a login for.
func TestPushHelperProjectsComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_PUSH_HELPER", "/usr/bin/sudo -n -u _crnpush /opt/crn-push/crn-push")
	t.Setenv("CRN_PUSH_HELPER_PROJECTS", " fitt/demos ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.PushHelper) != 5 || len(cfg.PushHelperProjects) != 1 || cfg.PushHelperProjects[0] != "fitt/demos" {
		t.Errorf("PushHelper = %q, PushHelperProjects = %q", cfg.PushHelper, cfg.PushHelperProjects)
	}
}

func TestPushHelperProjectsMustBeProjectsAndNeedTheHelper(t *testing.T) {
	for name, env := range map[string][2]string{
		"a group":         {"/opt/crn-push/crn-push", "fitt"},
		"an image":        {"/opt/crn-push/crn-push", "172.168.1.234:5050/fitt/demos"},
		"no helper":       {"", "fitt/demos"},
		"helper, no list": {"/opt/crn-push/crn-push", ""},
	} {
		t.Run(name, func(t *testing.T) {
			requiredEnv(t)
			t.Setenv("CRN_PUSH_HELPER", env[0])
			t.Setenv("CRN_PUSH_HELPER_PROJECTS", env[1])
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_PUSH_HELPER") {
				t.Errorf("err = %v, want one naming CRN_PUSH_HELPER", err)
			}
		})
	}
}

// Every build whose images go to a customer project pushes through the push window.
func TestPushWindowProjectsComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_PUSH_WINDOW_PROJECTS", " fitt/ftcdv-uat  fitt/cust-aec ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.PushWindowProjects, ",") != "fitt/ftcdv-uat,fitt/cust-aec" {
		t.Errorf("PushWindowProjects = %q", cfg.PushWindowProjects)
	}
	for _, bad := range []string{"fitt", "172.168.1.234:5050/fitt/ftcdv-uat"} {
		t.Setenv("CRN_PUSH_WINDOW_PROJECTS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_PUSH_WINDOW_PROJECTS") {
			t.Errorf("%q: err = %v, want one naming CRN_PUSH_WINDOW_PROJECTS", bad, err)
		}
	}
}

func TestTerminalIsOffUnlessEnabled(t *testing.T) {
	requiredEnv(t)
	for env, want := range map[string]bool{"": false, "false": false, "yes please": false, "true": true, "1": true} {
		t.Setenv("CRN_TERMINAL_ENABLED", env)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TerminalEnabled != want {
			t.Errorf("CRN_TERMINAL_ENABLED=%q: TerminalEnabled = %v, want %v", env, cfg.TerminalEnabled, want)
		}
	}
}

func TestFTCDVCallbackOrgsComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_FTC_DV_CALLBACK_ORGS", " 088c8070-3ec3-46a9-b53f-52dcff35c23e ,")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	ftc := uuid.MustParse("088c8070-3ec3-46a9-b53f-52dcff35c23e")
	if len(cfg.FTCDVCallbackOrgs) != 1 || !cfg.FTCDVCallbackOrgs[ftc] {
		t.Errorf("FTCDVCallbackOrgs = %v, want only %s", cfg.FTCDVCallbackOrgs, ftc)
	}
}

func TestFTCDVCallbackOrgsTypoStopsStartup(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_FTC_DV_CALLBACK_ORGS", "088c8070-3ec3-46a9-b53f")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_FTC_DV_CALLBACK_ORGS") {
		t.Errorf("Load() err = %v, want one naming CRN_FTC_DV_CALLBACK_ORGS", err)
	}
}

func TestFTCDVCallbackCAIsReadFromItsFile(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_FTC_DV_CALLBACK_CA", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FTCDVCallbackCA != nil {
		t.Error("no CRN_FTC_DV_CALLBACK_CA: want the system's CAs (nil pool)")
	}

	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CRN_FTC_DV_CALLBACK_CA", ca)
	if cfg, err = Load(); err != nil {
		t.Fatal(err)
	}
	if cfg.FTCDVCallbackCA == nil || !cfg.FTCDVCallbackCA.Equal(func() *x509.CertPool { p := x509.NewCertPool(); p.AddCert(srv.Certificate()); return p }()) {
		t.Error("FTCDVCallbackCA does not hold the file's certificate")
	}
}

func TestFTCDVCallbackCAThatIsNoCertificateStopsStartup(t *testing.T) {
	requiredEnv(t)
	bad := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{bad, filepath.Join(t.TempDir(), "missing.crt")} {
		t.Setenv("CRN_FTC_DV_CALLBACK_CA", path)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_FTC_DV_CALLBACK_CA") {
			t.Errorf("CRN_FTC_DV_CALLBACK_CA=%s: Load() err = %v, want one naming the variable", path, err)
		}
	}
}

func TestInternalTokenHashesComeFromEnv(t *testing.T) {
	requiredEnv(t)
	ftc := strings.Repeat("6e", 32)
	op := strings.Repeat("AB", 32)
	t.Setenv("CRN_INTERNAL_TOKEN_SHA256", " fittcore="+ftc+" , operator="+op+",")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.InternalTokenHashes) != 2 || cfg.InternalTokenHashes["fittcore"] != ftc || cfg.InternalTokenHashes["operator"] != strings.ToLower(op) {
		t.Errorf("InternalTokenHashes = %v", cfg.InternalTokenHashes)
	}
}

func TestInternalTokenHashThatIsNoSHA256StopsStartup(t *testing.T) {
	requiredEnv(t)
	for _, raw := range []string{"fittcore=abc", "=" + strings.Repeat("6e", 32), "fittcore", "fittcore=" + strings.Repeat("zz", 32)} {
		t.Setenv("CRN_INTERNAL_TOKEN_SHA256", raw)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_INTERNAL_TOKEN_SHA256") {
			t.Errorf("%q: Load() err = %v, want one naming CRN_INTERNAL_TOKEN_SHA256", raw, err)
		}
	}
}

// The Claude login monitor checks every 15 minutes and probes daily unless told
// otherwise; a long-lived token's expiry is a date the operator sets.
func TestClaudeAuthMonitorSettings(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_CLAUDE_TOKEN_EXPIRES", "")
	t.Setenv("CRN_CLAUDE_AUTH_CHECK_INTERVAL", "")
	t.Setenv("CRN_CLAUDE_AUTH_PROBE_INTERVAL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeAuthCheckInterval != 15*time.Minute || cfg.ClaudeAuthProbeInterval != 24*time.Hour || cfg.ClaudeTokenExpires != nil {
		t.Fatalf("defaults: check %v probe %v expires %v", cfg.ClaudeAuthCheckInterval, cfg.ClaudeAuthProbeInterval, cfg.ClaudeTokenExpires)
	}

	t.Setenv("CRN_CLAUDE_TOKEN_EXPIRES", "2027-11-05")
	t.Setenv("CRN_CLAUDE_AUTH_CHECK_INTERVAL", "5m")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeTokenExpires == nil || !cfg.ClaudeTokenExpires.Equal(time.Date(2027, 11, 5, 0, 0, 0, 0, time.UTC)) || cfg.ClaudeAuthCheckInterval != 5*time.Minute {
		t.Fatalf("set: expires %v check %v", cfg.ClaudeTokenExpires, cfg.ClaudeAuthCheckInterval)
	}

	t.Setenv("CRN_CLAUDE_TOKEN_EXPIRES", "5/11/2027")
	if _, err := Load(); err == nil {
		t.Fatal("a malformed expiry date was accepted")
	}
}

func TestInternalOpenIPsComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_INTERNAL_OPEN_IPS", " 172.168.1.128, ::1 ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.InternalOpenIPs) != 2 || cfg.InternalOpenIPs[0].String() != "172.168.1.128" || cfg.InternalOpenIPs[1].String() != "::1" {
		t.Errorf("InternalOpenIPs = %v", cfg.InternalOpenIPs)
	}
	for _, raw := range []string{"172.168.1.0/24", "laptop", "172.168.1.128:80"} {
		t.Setenv("CRN_INTERNAL_OPEN_IPS", raw)
		if _, err := Load(); err == nil {
			t.Errorf("CRN_INTERNAL_OPEN_IPS=%q loaded; want an error: one address each, no ranges", raw)
		}
	}
}

// A request of ten items or more goes to a second agent that checks each one; the
// operator can move the threshold, or turn the review off with 0.
func TestReviewMinItemsDefaultsToTen(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_REVIEW_MIN_ITEMS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReviewMinItems != 10 {
		t.Errorf("ReviewMinItems = %d, want 10", cfg.ReviewMinItems)
	}
	t.Setenv("CRN_REVIEW_MIN_ITEMS", "0")
	if cfg, err = Load(); err != nil || cfg.ReviewMinItems != 0 {
		t.Errorf("CRN_REVIEW_MIN_ITEMS=0: %d, %v; want 0 (off)", cfg.ReviewMinItems, err)
	}
	for _, bad := range []string{"-1", "ten"} {
		t.Setenv("CRN_REVIEW_MIN_ITEMS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_REVIEW_MIN_ITEMS") {
			t.Errorf("CRN_REVIEW_MIN_ITEMS=%s: err = %v", bad, err)
		}
	}
}

// The pictures edit requests carry are kept beside the project workspaces, never inside one.
func TestAttachmentsDirSitsBesideTheProjects(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_PROJECTS_DIR", "/Users/crn/fitt-coderunner/.crn-workspaces")
	t.Setenv("CRN_ATTACHMENTS_DIR", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AttachmentsDir != "/Users/crn/fitt-coderunner/.crn-attachments" {
		t.Errorf("AttachmentsDir = %q, want beside the workspaces", cfg.AttachmentsDir)
	}
	t.Setenv("CRN_ATTACHMENTS_DIR", "/var/crn/pictures")
	if cfg, err = Load(); err != nil || cfg.AttachmentsDir != "/var/crn/pictures" {
		t.Errorf("CRN_ATTACHMENTS_DIR set: %q, %v", cfg.AttachmentsDir, err)
	}
	for _, inside := range []string{"/Users/crn/fitt-coderunner/.crn-workspaces", "/Users/crn/fitt-coderunner/.crn-workspaces/x", "relative/dir"} {
		t.Setenv("CRN_ATTACHMENTS_DIR", inside)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_ATTACHMENTS_DIR") {
			t.Errorf("CRN_ATTACHMENTS_DIR=%s: err = %v", inside, err)
		}
	}
}

func TestAttachmentsDirBesideRelativeProjectsIsAbsolute(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_PROJECTS_DIR", "./.crn-workspaces")
	t.Setenv("CRN_ATTACHMENTS_DIR", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if cfg.AttachmentsDir != filepath.Join(wd, ".crn-attachments") {
		t.Errorf("AttachmentsDir = %q, want %s", cfg.AttachmentsDir, filepath.Join(wd, ".crn-attachments"))
	}
	t.Setenv("CRN_ATTACHMENTS_DIR", filepath.Join(wd, ".crn-workspaces", "pictures"))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "outside CRN_PROJECTS_DIR") {
		t.Errorf("a folder inside relative workspaces: err = %v", err)
	}
}

// The projects that keep their session after a build with pictures are DV's own; none
// is the default, so a customer's project is never on the list by omission.
func TestKeepSessionAfterPicturesNamesProjects(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_KEEP_SESSION_AFTER_PICTURES", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.KeepSessionAfterPictures) != 0 {
		t.Errorf("unset: %v, want no project", cfg.KeepSessionAfterPictures)
	}
	okr := uuid.MustParse("4ddc9371-7938-4cab-ad33-23cc1d8eee75")
	t.Setenv("CRN_KEEP_SESSION_AFTER_PICTURES", " "+okr.String()+" ,")
	if cfg, err = Load(); err != nil || len(cfg.KeepSessionAfterPictures) != 1 || cfg.KeepSessionAfterPictures[0] != okr {
		t.Errorf("one project: %v, %v", cfg.KeepSessionAfterPictures, err)
	}
	t.Setenv("CRN_KEEP_SESSION_AFTER_PICTURES", "OKR")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), `CRN_KEEP_SESSION_AFTER_PICTURES entry "OKR" is not a project uuid`) {
		t.Errorf("a name for a uuid: err = %v", err)
	}
}

// The AI Router serves only the sites named (NTC's router, only NTC's apps).
func TestAIRouterSitesComeFromEnv(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_AI_ROUTER_SITES", " ntc, ,ntc-uat ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.AIRouterSites, "|") != "ntc|ntc-uat" {
		t.Errorf("AIRouterSites = %q", cfg.AIRouterSites)
	}
	t.Setenv("CRN_AI_ROUTER_SITES", "")
	if cfg, _ = Load(); len(cfg.AIRouterSites) != 0 {
		t.Errorf("empty: AIRouterSites = %q", cfg.AIRouterSites)
	}
}

// The desk display's token reads today's stats and nothing else; its hash sits
// apart from the /internal tokens.
func TestStatsTokenHashesComeFromEnv(t *testing.T) {
	requiredEnv(t)
	display := strings.Repeat("5A", 32)
	t.Setenv("CRN_STATS_TOKEN_SHA256", "display="+display)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.StatsTokenHashes) != 1 || cfg.StatsTokenHashes["display"] != strings.ToLower(display) {
		t.Errorf("StatsTokenHashes = %v", cfg.StatsTokenHashes)
	}
	if _, ok := cfg.InternalTokenHashes["display"]; ok {
		t.Errorf("the stats token leaked into InternalTokenHashes: %v", cfg.InternalTokenHashes)
	}
}

func TestStatsTokenHashThatIsNoSHA256StopsStartup(t *testing.T) {
	requiredEnv(t)
	t.Setenv("CRN_STATS_TOKEN_SHA256", "display=abc")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CRN_STATS_TOKEN_SHA256") {
		t.Errorf("Load() err = %v, want one naming CRN_STATS_TOKEN_SHA256", err)
	}
}
