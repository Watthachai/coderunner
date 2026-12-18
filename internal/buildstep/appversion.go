package buildstep

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AppVersionFile is the app's version, which CRN writes at the repository root at every
// build (DV's standard, 18 Dec 2026): the version DV names, ปี.เดือน.feature.function such as
// 6.12.1.0, the build number and when the build was made. The app shows it at the bottom of
// every page (references/app-version.md); package.json's version is never used for it.
const AppVersionFile = "app-version.json"

// AppVersion is what AppVersionFile holds.
type AppVersion struct {
	Version string    `json:"version"`
	Build   int       `json:"build"`
	BuiltAt time.Time `json:"built_at"`
}

// The year is the last digit of the year AD (2026 is 6; two digits are taken too), the month
// 1-12, feature and function plain numbers.
var appVersionPattern = regexp.MustCompile(`^(?:[0-9]|[1-9][0-9])\.(?:[1-9]|1[0-2])\.(?:0|[1-9][0-9]{0,3})\.(?:0|[1-9][0-9]{0,3})$`)

// ValidAppVersion reports whether v is ปี.เดือน.feature.function.
func ValidAppVersion(v string) bool { return appVersionPattern.MatchString(v) }

var bangkok = time.FixedZone("Asia/Bangkok", 7*60*60)

// FirstAppVersion is the version of an app nobody has given one: this month's first, as DV
// starts a new month (7.1.1.0), in Bangkok.
func FirstAppVersion(at time.Time) string {
	at = at.In(bangkok)
	return strconv.Itoa(at.Year()%10) + "." + strconv.Itoa(int(at.Month())) + ".1.0"
}

// ReadAppVersion is the version in dir's AppVersionFile, or "" when there is none or it is
// not ปี.เดือน.feature.function.
func ReadAppVersion(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, AppVersionFile))
	if err != nil {
		return ""
	}
	var v struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &v) != nil || !ValidAppVersion(v.Version) {
		return ""
	}
	return v.Version
}

// WriteAppVersion puts v in dir's AppVersionFile, the time in UTC to the second.
func WriteAppVersion(dir string, v AppVersion) error {
	v.BuiltAt = v.BuiltAt.UTC().Truncate(time.Second)
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, AppVersionFile), append(raw, '\n'), 0o644)
}

var appSourceExt = map[string]bool{".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true}

// ShowsAppVersion reports whether one of the app's own source files reads AppVersionFile.
func ShowsAppVersion(dir string) bool {
	found := false
	needle := []byte(AppVersionFile)
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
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
		if !d.Type().IsRegular() || !appSourceExt[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > 1<<20 {
			return nil
		}
		if raw, err := os.ReadFile(path); err == nil && bytes.Contains(raw, needle) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}
