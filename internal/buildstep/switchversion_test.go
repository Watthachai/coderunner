package buildstep

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An app built before 23 Nov 2026 carries switch version 1, which knows no read-only; the
// release check now refuses it, so CRN tells the agent to put version 2 in. OKR keeps its
// copy at src/platform/service-status.mjs.
func TestAnOlderSwitchIsFound(t *testing.T) {
	write := func(dir, rel, body string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	old := "// FITT service-status switch — shipped by Code Runner.\nexport const EXEMPT_PATHS = [];\n"
	current := "// FITT service-status switch, version 2\nexport const SWITCH_VERSION = 2;\n"

	dir := t.TempDir()
	write(dir, "src/platform/service-status.mjs", old)
	write(dir, "node_modules/x/service-status.mjs", current)
	if !OlderServiceStatusSwitch(dir) {
		t.Error("version 1 at src/platform not found")
	}
	write(dir, "src/platform/service-status.mjs", current)
	if OlderServiceStatusSwitch(dir) {
		t.Error("version 2 taken for an older one")
	}
	write(dir, ".next/server/service-status.mjs", old)
	if OlderServiceStatusSwitch(dir) {
		t.Error("build output counted as the app's switch")
	}
	if OlderServiceStatusSwitch(t.TempDir()) {
		t.Error("an app without the switch has no older one")
	}
}

// A copy of version 2 in an app is CRN's file ("copy it unchanged"), so every build
// puts the current one in, the way it does the widget: 💬 writing while read-only (DV,
// 17 Dec 2026) reaches every app at its next build, with nothing for the agent to do.
// Version 1 is left for the agent, whose upgrade also changes the proxy.
func TestEveryBuildPutsCRNsCurrentSwitchInPlaceOfAnOlderVersion2(t *testing.T) {
	write := func(dir, rel, body string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	read := func(dir, rel string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, rel))
		return string(raw)
	}
	if !strings.Contains(serviceStatusSwitch, "export const SWITCH_VERSION = 2;") || !strings.Contains(serviceStatusSwitch, "'/api/fitt-feedback'") {
		t.Fatal("CRN's switch is not version 2 with the 💬 route")
	}
	v1 := "// FITT service-status switch — shipped by Code Runner.\nexport const EXEMPT_PATHS = [];\n"
	v2 := "// FITT service-status switch, version 2\nexport const SWITCH_VERSION = 2;\n"

	dir := t.TempDir()
	write(dir, "src/platform/service-status.mjs", v2)
	write(dir, "lib/service-status.mjs", v1)
	write(dir, "node_modules/x/service-status.mjs", v2)
	write(dir, ".next/server/service-status.mjs", v2)
	n, err := RefreshServiceStatusSwitch(dir)
	if err != nil || n != 1 {
		t.Fatalf("refreshed %d, %v; want 1", n, err)
	}
	if read(dir, "src/platform/service-status.mjs") != serviceStatusSwitch {
		t.Error("the app's version 2 is not CRN's current switch")
	}
	if read(dir, "lib/service-status.mjs") != v1 {
		t.Error("version 1 changed; its upgrade is the agent's")
	}
	if read(dir, "node_modules/x/service-status.mjs") != v2 || read(dir, ".next/server/service-status.mjs") != v2 {
		t.Error("a dependency or build output changed")
	}
	if n, err := RefreshServiceStatusSwitch(dir); err != nil || n != 0 {
		t.Errorf("a current switch rewritten: %d, %v", n, err)
	}
	if n, err := RefreshServiceStatusSwitch(t.TempDir()); err != nil || n != 0 {
		t.Errorf("an app without the switch got one: %d, %v", n, err)
	}
}
