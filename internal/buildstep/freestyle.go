package buildstep

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FreestyleFile says that a repository is a Freestyle module: an app of its own that the
// customer opens from their system's menu. CRN writes it at the repository root at every
// build. The app answers the system's main app from it (GET /api/freestyle/about), and the
// release check tries the entrance of every app that has it.
const FreestyleFile = "freestyle.json"

// Freestyle is what FreestyleFile holds: the module's code (F-01), its name and the name of
// the system it is opened from.
type Freestyle struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	System string `json:"system"`
}

var freestyleCode = regexp.MustCompile(`^F-\d{2}$`)

// ReadFreestyle is dir's FreestyleFile, or nil when dir has none. A file that is there and
// does not say what it must is an error: read as "not an F", the app would ship without
// its entrance being checked.
func ReadFreestyle(dir string) (*Freestyle, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FreestyleFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f Freestyle
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", FreestyleFile, err)
	}
	if !freestyleCode.MatchString(f.Code) || strings.TrimSpace(f.Name) == "" {
		return nil, fmt.Errorf("%s: code %q, name %q: want an F-NN code and a name", FreestyleFile, f.Code, f.Name)
	}
	return &f, nil
}

// WriteFreestyle puts f in dir's FreestyleFile. The repository's entry goes first: a link is
// replaced, never written through.
func WriteFreestyle(dir string, f Freestyle) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, FreestyleFile)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}
