package buildstep

import (
	"bytes"
	_ "embed"
	"io/fs"
	"os"
	"path/filepath"
)

// serviceStatusSwitch is the switch the skill ships (assets/service-status.mjs), kept
// byte-identical here (TestDeliveryAssetsMatchRuntime) so CRN can put it in itself.
//
//go:embed service-status.mjs
var serviceStatusSwitch string

// switchV2 marks the service-status switch that knows read-only (FITT Billing, 23 Nov 2026).
var switchV2 = []byte("export const SWITCH_VERSION = 2;")

// appSwitches calls visit with each copy of the service-status switch in the app under
// dir and its contents. Dependencies and build output are not the app's copy.
func appSwitches(dir string, visit func(path string, raw []byte) error) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".next", ".git", ".claude", "out", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "service-status.mjs" || !d.Type().IsRegular() {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		return visit(path, raw)
	})
}

// OlderServiceStatusSwitch reports whether the app under dir carries a copy of the
// service-status switch older than version 2.
func OlderServiceStatusSwitch(dir string) bool {
	older := false
	_ = appSwitches(dir, func(_ string, raw []byte) error {
		if !bytes.Contains(raw, switchV2) {
			older = true
			return fs.SkipAll
		}
		return nil
	})
	return older
}

// RefreshServiceStatusSwitch puts CRN's current switch in place of every version 2 copy
// in the app under dir that differs from it, and returns how many it replaced. The copy
// is CRN's file ("copy it unchanged"), so a change to the switch (💬 writes while
// read-only, DV 17 Dec 2026) reaches each app at its next build, like the widget does.
// A version 1 copy is left alone: its upgrade also changes the proxy, which is the
// agent's (switchUpgradePrompt).
func RefreshServiceStatusSwitch(dir string) (int, error) {
	n := 0
	err := appSwitches(dir, func(path string, raw []byte) error {
		if !bytes.Contains(raw, switchV2) || string(raw) == serviceStatusSwitch {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(serviceStatusSwitch), info.Mode().Perm()); err != nil {
			return err
		}
		n++
		return nil
	})
	return n, err
}
