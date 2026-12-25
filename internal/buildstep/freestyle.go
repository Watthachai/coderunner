package buildstep

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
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

const maxFreestyleFile = 16 << 10

var freestyleCode = regexp.MustCompile(`^F-\d{2}$`)

// ReadFreestyle is dir's FreestyleFile, or nil when dir has none. A file that is there and
// does not say what it must is an error: read as "not an F", the app would ship without
// its entrance being checked.
//
// The entry is the repository's, so it can be anything: a link is not followed, a pipe is
// not waited for, no more than a small file is read, and an error does not repeat its words.
func ReadFreestyle(dir string) (*Freestyle, error) {
	file, err := os.OpenFile(filepath.Join(dir, FreestyleFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s cannot be opened as a plain file", FreestyleFile)
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a plain file", FreestyleFile)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxFreestyleFile+1))
	if err != nil {
		return nil, err
	}
	var f Freestyle
	if len(raw) > maxFreestyleFile || json.Unmarshal(raw, &f) != nil || !freestyleCode.MatchString(f.Code) || strings.TrimSpace(f.Name) == "" {
		return nil, fmt.Errorf(`%s does not hold {"code": "F-NN", "name", "system"}`, FreestyleFile)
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
