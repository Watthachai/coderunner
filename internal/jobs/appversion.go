package jobs

import (
	"fmt"
	"time"

	"github.com/Watthachai/fitt-coderunner/internal/buildstep"
)

// appVersionFor is this build's app version and where it came from (DV, 18 Dec 2026): the
// version the request names; else the one the app carries from its previous build; else, for
// an app that has none yet, this month's first.
func appVersionFor(requested, workDir string, now time.Time) (version, from string) {
	if requested != "" {
		return requested, "request"
	}
	if v := buildstep.ReadAppVersion(workDir); v != "" {
		return v, "previous"
	}
	return buildstep.FirstAppVersion(now), "first"
}

// appVersionNote is the line the build's record gives the version, for the build summary.
func appVersionNote(v buildstep.AppVersion, from string) string {
	line := fmt.Sprintf("เวอร์ชัน %s · build %d", v.Version, v.Build)
	switch from {
	case "previous":
		return line + ": คำขอไม่ได้ระบุเลขเวอร์ชัน จึงใช้เลขของ build ก่อนหน้า"
	case "first":
		return line + ": คำขอไม่ได้ระบุเลขเวอร์ชัน และแอปยังไม่มีเลขเดิม จึงเริ่มที่เลขแรกของเดือนนี้"
	}
	return line + ": ตามคำขอ"
}

// appVersionPrompt asks an edit of an app that does not show its version yet to show it.
const appVersionPrompt = "\n\nCRN wrote app-version.json for this build: the app's version, build number and build time. " +
	"This app does not show it yet, and the release check now refuses an app that does not. " +
	"Show it at the bottom of every page, the sign-in page too, as references/app-version.md says, " +
	"in place of any version the app showed before. Never edit app-version.json or package.json's version."
