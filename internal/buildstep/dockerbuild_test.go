package buildstep

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDemoImageTag(t *testing.T) {
	const pid = "cc0b6195-46b4-4c29-a167-c0dd321d10d9" // -> id8 "cc0b6195"
	cases := []struct {
		registry, name, projectID string
		buildNo                   int
		want                      string
	}{
		{"", "Cafe Pre-order & Pick-up", pid, 8, "crn-demo-cafe-pre-order-pick-up-cc0b6195:v8"},
		{"registry.gitlab.local/fitt", "Cafe Pre-order & Pick-up", pid, 8, "registry.gitlab.local/fitt/crn-demo-cafe-pre-order-pick-up-cc0b6195:v8"},
		{"registry.gitlab.local/fitt/", "X", pid, 1, "registry.gitlab.local/fitt/crn-demo-x-cc0b6195:v1"}, // trailing slash trimmed
		{"", "", pid, 3, "crn-demo-demo-cc0b6195:v3"},                                                     // empty name -> "demo"
		{"", "My_App.v2", pid, 5, "crn-demo-my-app-v2-cc0b6195:v5"},                                       // non-charset collapsed to "-"
		{"", "X", "", 1, "crn-demo-x:v1"},                                                                 // no project id -> no suffix
		// Two different projects sharing a name do NOT collide (id8 differs):
		{"reg", "Shop", "aaaaaaaa-1111", 1, "reg/crn-demo-shop-aaaaaaaa:v1"},
		{"reg", "Shop", "bbbbbbbb-2222", 1, "reg/crn-demo-shop-bbbbbbbb:v1"},
	}
	for _, c := range cases {
		if got := DemoImageTag(c.registry, c.name, c.projectID, c.buildNo); got != c.want {
			t.Errorf("DemoImageTag(%q,%q,%q,%d) = %q, want %q", c.registry, c.name, c.projectID, c.buildNo, got, c.want)
		}
	}
}

func TestIsNextApp(t *testing.T) {
	dir := t.TempDir()
	// no package.json
	if IsNextApp(dir) {
		t.Error("no package.json should not be a Next app")
	}
	// non-next
	writePkg(t, dir, `{"dependencies":{"vite":"^5"}}`)
	if IsNextApp(dir) {
		t.Error("vite app should not be a Next app")
	}
	// next in dependencies
	writePkg(t, dir, `{"dependencies":{"next":"16.2.9","react":"19"}}`)
	if !IsNextApp(dir) {
		t.Error("next in dependencies should be a Next app")
	}
	// next in devDependencies
	writePkg(t, dir, `{"devDependencies":{"next":"16"}}`)
	if !IsNextApp(dir) {
		t.Error("next in devDependencies should be a Next app")
	}
}

func TestWriteImageBundle(t *testing.T) {
	const appImg = "reg/fitt/demos/crn-demo-shop-cc0b6195:v3"

	// Non-next app: skipped, nothing written.
	static := t.TempDir()
	writePkg(t, static, `{"dependencies":{"vite":"^5"}}`)
	if wrote, err := WriteImageBundle(static, appImg, "reg", 4123, nil); err != nil || wrote {
		t.Fatalf("non-next: wrote=%v err=%v, want false/nil", wrote, err)
	}
	if _, err := os.Stat(filepath.Join(static, "Dockerfile")); err == nil {
		t.Error("bundle written for a non-next app")
	}

	// Next app: full bundle written (no separate migrate image — app self-migrates).
	next := t.TempDir()
	writePkg(t, next, `{"dependencies":{"next":"16"}}`)
	wrote, err := WriteImageBundle(next, appImg, "reg", 4123, nil)
	if err != nil || !wrote {
		t.Fatalf("next: wrote=%v err=%v, want true/nil", wrote, err)
	}
	for _, f := range []string{"Dockerfile", ".dockerignore", "docker-compose.customer.yml", "INSTALL.md"} {
		if _, err := os.Stat(filepath.Join(next, f)); err != nil {
			t.Errorf("%s not written: %v", f, err)
		}
	}
	// No separate migrate image is written anymore.
	if _, err := os.Stat(filepath.Join(next, "Dockerfile.migrate")); err == nil {
		t.Error("Dockerfile.migrate should NOT be written (app self-migrates)")
	}
	// App Dockerfile ships only the standalone output (no source) and self-migrates
	// on start via a data-safe db push (no --accept-data-loss).
	df := readFile(t, filepath.Join(next, "Dockerfile"))
	for _, want := range []string{".next/standalone", "npm run db:deploy", "node server.js"} {
		if !strings.Contains(df, want) {
			t.Errorf("app Dockerfile missing %q", want)
		}
	}
	if strings.Contains(df, "--accept-data-loss") || strings.Contains(df, "db push") || strings.Contains(df, "seed failed (continuing)") {
		t.Error("app Dockerfile must NOT use --accept-data-loss (data-safe migrate)")
	}
	// Customer compose is app-only against an external DATABASE_URL — no bundled DB,
	// no migrate service, rendered port, no leftover placeholders.
	s := readFile(t, filepath.Join(next, "docker-compose.customer.yml"))
	for _, want := range []string{appImg, "DATABASE_URL", ":-4123}:3000"} {
		if !strings.Contains(s, want) {
			t.Errorf("customer compose missing %q", want)
		}
	}
	for _, unwanted := range []string{"postgres:16", "service_completed_successfully", "{{"} {
		if strings.Contains(s, unwanted) {
			t.Errorf("customer compose should not contain %q", unwanted)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func writePkg(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The suspension switch (FITT Billing) is configured per deployment: the bundle
// declares both variables empty, says how to fill them, and never ships a key.
func TestCustomerBundleDeclaresSuspensionSwitch(t *testing.T) {
	dir := t.TempDir()
	writePkg(t, dir, `{"dependencies":{"next":"16"}}`)
	if _, err := WriteImageBundle(dir, "reg/app:v1", "reg", 4123, nil); err != nil {
		t.Fatal(err)
	}
	compose := readFile(t, filepath.Join(dir, "docker-compose.customer.yml"))
	for _, want := range []string{`FITT_STATUS_URL: "${FITT_STATUS_URL:-}"`, `FITT_LICENSE_KEY: "${FITT_LICENSE_KEY:-}"`} {
		if !strings.Contains(compose, want) {
			t.Errorf("customer compose missing %q", want)
		}
	}
	install := readFile(t, filepath.Join(dir, "INSTALL.md"))
	for _, want := range []string{"FITT_STATUS_URL", "FITT_LICENSE_KEY", "https://fitt-builder.fittbsa.com/v1/service-status"} {
		if !strings.Contains(install, want) {
			t.Errorf("INSTALL.md missing %q", want)
		}
	}
	env := NewDemoEnvExample(4123)
	if env.StatusURL != "https://fitt-builder.fittbsa.com/v1/service-status" || env.LicenseKey != "" {
		t.Errorf("env example: status URL %q, license key %q (must be empty)", env.StatusURL, env.LicenseKey)
	}
	raw, _ := json.Marshal(env)
	for _, key := range []string{`"FITT_STATUS_URL"`, `"FITT_LICENSE_KEY"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("env example JSON missing %s", key)
		}
	}
}

// A customer image calls nobody on its own: the entrypoint's npm and Prisma CLI runs
// would otherwise ask registry.npmjs.org for updates and send Prisma telemetry at
// every start, which a customer's network team sees and an offline site can't answer.
func TestCustomerImageMakesNoCallsAtStart(t *testing.T) {
	runner := productionDockerfile[strings.Index(productionDockerfile, "AS runner"):]
	for _, want := range []string{"ENV NEXT_TELEMETRY_DISABLED=1", "ENV NPM_CONFIG_UPDATE_NOTIFIER=false", "ENV CHECKPOINT_DISABLE=1"} {
		if !strings.Contains(runner, want) {
			t.Errorf("runtime stage missing %q", want)
		}
	}
}

// The customer compose passes FITT_FEEDBACK_URL through only when the app
// carries the widget; a delivery without it has nothing to point there.
func TestCustomerComposeFeedbackURLOnlyWithWidget(t *testing.T) {
	without := t.TempDir()
	writePkg(t, without, `{"dependencies":{"next":"16"}}`)
	if _, err := WriteImageBundle(without, "reg/app:v1", "reg", 4123, nil); err != nil {
		t.Fatal(err)
	}
	if s := readFile(t, filepath.Join(without, "docker-compose.customer.yml")); strings.Contains(s, "FITT_FEEDBACK_URL") {
		t.Error("compose names FITT_FEEDBACK_URL for an app without the widget")
	}

	with := t.TempDir()
	writePkg(t, with, `{"dependencies":{"next":"16"}}`)
	if err := os.MkdirAll(filepath.Join(with, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(with, "app", "layout.tsx"), []byte("<html><body>{children}</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, _ := InjectFeedbackWidget(with, "p", "http://localhost:3010/feedback_requests", nil); n != 1 {
		t.Fatalf("inject = %d, want 1", n)
	}
	if _, err := WriteImageBundle(with, "reg/app:v1", "reg", 4123, nil); err != nil {
		t.Fatal(err)
	}
	if s := readFile(t, filepath.Join(with, "docker-compose.customer.yml")); !strings.Contains(s, `FITT_FEEDBACK_URL: "${FITT_FEEDBACK_URL:-}"`) {
		t.Error("compose lost FITT_FEEDBACK_URL for an app with the widget")
	}
}

// One image for a customer's server and for Cloud Run: uploads live in one
// directory a volume can back, npm writes only under /tmp, the schedule ships.
func TestCustomerImageRunsAnywhere(t *testing.T) {
	builder := productionDockerfile[strings.Index(productionDockerfile, "AS builder"):strings.Index(productionDockerfile, "AS runner")]
	if !strings.Contains(builder, "test -f crn.schedule.json || echo '[]' > crn.schedule.json") {
		t.Error("builder must default the schedule")
	}
	runner := productionDockerfile[strings.Index(productionDockerfile, "AS runner"):]
	for _, want := range []string{"ENV UPLOAD_DIR=/data/uploads", "ENV CRN_SCHEDULER=internal", "ENV NPM_CONFIG_CACHE=/tmp/npm-cache",
		"mkdir -p /data/uploads && chown node:node /data/uploads", "/app/crn.schedule.json ./crn.schedule.json"} {
		if !strings.Contains(runner, want) {
			t.Errorf("runner missing %q", want)
		}
	}
	dir := t.TempDir()
	writePkg(t, dir, `{"dependencies":{"next":"16"}}`)
	if _, err := WriteImageBundle(dir, "reg/app:v1", "reg", 4123, nil); err != nil {
		t.Fatal(err)
	}
	compose := readFile(t, filepath.Join(dir, "docker-compose.customer.yml"))
	for _, want := range []string{`CRON_SECRET: "${CRON_SECRET:-}"`, "- uploads:/data/uploads", "volumes:\n  uploads: {}"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose missing %q", want)
		}
	}
	install := readFile(t, filepath.Join(dir, "INSTALL.md"))
	for _, want := range []string{"/data/uploads", "CRON_SECRET"} {
		if !strings.Contains(install, want) {
			t.Errorf("INSTALL missing %q", want)
		}
	}
	raw, _ := json.Marshal(NewDemoEnvExample(4123))
	if !strings.Contains(string(raw), `"CRON_SECRET":""`) {
		t.Errorf("env example: %s", raw)
	}
}

// The customer image's Node comes from one base pinned by digest: a rebuild of an
// unchanged commit gets the same Node, so a customer's deploy check that compares
// the image's env (NODE_VERSION) with what runs does not stop on a CRN rebuild
// (FTC DV, OKR #37: node:22-bookworm-slim moved 22.23.5 -> 22.24.0 under the tag).
// The digest changes only on purpose, in CRN's code.
func TestTheCustomerImageBaseIsPinnedByDigest(t *testing.T) {
	pinned := regexp.MustCompile(`^FROM node:22-bookworm-slim@sha256:[0-9a-f]{64} AS (deps|runner)$`)
	var bases []string
	for _, line := range strings.Split(productionDockerfile, "\n") {
		if !strings.HasPrefix(line, "FROM ") || strings.HasPrefix(line, "FROM deps ") {
			continue
		}
		if !pinned.MatchString(line) {
			t.Errorf("base not pinned by digest: %q", line)
		}
		bases = append(bases, strings.Fields(line)[1])
	}
	if len(bases) != 2 || bases[0] != bases[1] {
		t.Errorf("deps and runner should start from the same pinned base, got %q", bases)
	}
	if bases[0] != nodeBaseImage {
		t.Errorf("base %q, want nodeBaseImage %q", bases[0], nodeBaseImage)
	}
}
