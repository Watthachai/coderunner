package buildstep

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// DV's version standard (18 Dec 2026): ปี.เดือน.feature.function, the year being the last
// digit of the year AD and the month 1-12.
func TestAnAppVersionIsYearMonthFeatureFunction(t *testing.T) {
	for _, v := range []string{"6.12.1.0", "6.12.2.1", "7.1.1.0", "0.1.1.0", "6.12.0.0", "6.12.15.120"} {
		if !ValidAppVersion(v) {
			t.Errorf("%q refused", v)
		}
	}
	for _, v := range []string{"", "1.0.0", "6.13.1.0", "6.0.1.0", "06.12.1.0", "6.12.01.0", "6.12.1.00",
		"6.12.1", "6.12.1.0.0", "v6.12.1.0", " 6.12.1.0", "6.12.1.0\n", "6.12.-1.0", "6.12.1.x", "6.12.12345.0"} {
		if ValidAppVersion(v) {
			t.Errorf("%q taken", v)
		}
	}
}

// A build nobody gave a version starts this month's, in Bangkok: 1 January 01:00 there is
// still 31 December in UTC.
func TestTheFirstVersionIsThisMonthsInBangkok(t *testing.T) {
	for _, tc := range []struct {
		at   string
		want string
	}{
		{"2026-12-18T03:00:00Z", "6.12.1.0"},
		{"2026-12-31T18:00:00Z", "7.1.1.0"},
		{"2030-05-02T00:00:00Z", "0.5.1.0"},
	} {
		at, _ := time.Parse(time.RFC3339, tc.at)
		if got := FirstAppVersion(at); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.at, got, tc.want)
		}
	}
}

func TestCRNWritesTheAppVersionFileAndReadsItBack(t *testing.T) {
	dir := t.TempDir()
	if got := ReadAppVersion(dir); got != "" {
		t.Fatalf("no file: %q", got)
	}
	at, _ := time.Parse(time.RFC3339, "2026-12-18T03:12:00Z")
	if err := WriteAppVersion(dir, AppVersion{Version: "6.12.1.0", Build: 43, BuiltAt: at}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, AppVersionFile))
	if want := "{\n  \"version\": \"6.12.1.0\",\n  \"build\": 43,\n  \"built_at\": \"2026-12-18T03:12:00Z\"\n}\n"; string(raw) != want {
		t.Errorf("file:\n%s\nwant:\n%s", raw, want)
	}
	if got := ReadAppVersion(dir); got != "6.12.1.0" {
		t.Errorf("read back %q", got)
	}
	for _, bad := range []string{`{"version":"1.0.0","build":3}`, `not json`, `{"build":3}`} {
		os.WriteFile(filepath.Join(dir, AppVersionFile), []byte(bad), 0o644)
		if got := ReadAppVersion(dir); got != "" {
			t.Errorf("%s: read %q, want none", bad, got)
		}
	}
}

// An app shows its version once one of its own source files reads app-version.json;
// copies under node_modules or a build output do not count.
func TestAnAppShowsItsVersionWhenItsSourceReadsTheFile(t *testing.T) {
	dir := t.TempDir()
	if ShowsAppVersion(dir) {
		t.Fatal("empty app")
	}
	for _, rel := range []string{"node_modules/x/index.js", ".next/server/page.js", "lib/notes.md"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755)
		os.WriteFile(filepath.Join(dir, rel), []byte(`import v from "../app-version.json";`), 0o644)
	}
	if ShowsAppVersion(dir) {
		t.Fatal("counted a file that is not the app's source")
	}
	os.MkdirAll(filepath.Join(dir, "src", "platform"), 0o755)
	os.WriteFile(filepath.Join(dir, "src", "platform", "version.ts"), []byte(`import stamp from "../../app-version.json";`), 0o644)
	if !ShowsAppVersion(dir) {
		t.Fatal("missed src/platform/version.ts")
	}
}

func TestTheImageIsLabelledWithTheAppVersion(t *testing.T) {
	if got := (ImageLabels{ProjectID: "p", AppVersion: "6.12.1.0"}).Map()["fitt.crn.app_version"]; got != "6.12.1.0" {
		t.Errorf("label %q", got)
	}
	if _, ok := (ImageLabels{ProjectID: "p"}).Map()["fitt.crn.app_version"]; ok {
		t.Error("no version must label nothing")
	}
}
