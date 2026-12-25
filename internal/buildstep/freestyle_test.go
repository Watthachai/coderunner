package buildstep

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestFreestyleFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Freestyle{Code: "F-01", Name: "จองห้องประชุม", System: "ระบบโรงงานตัวอย่าง"}
	if err := WriteFreestyle(dir, want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "freestyle.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The app imports it and people read it: Thai as Thai, one key a line, an end of line.
	if got := string(raw); got != "{\n  \"code\": \"F-01\",\n  \"name\": \"จองห้องประชุม\",\n  \"system\": \"ระบบโรงงานตัวอย่าง\"\n}\n" {
		t.Errorf("freestyle.json = %q", got)
	}
	got, err := ReadFreestyle(dir)
	if err != nil || got == nil || *got != want {
		t.Errorf("read back %+v err %v, want %+v", got, err, want)
	}
}

func TestAnAppWithoutAFreestyleFileIsNotAnF(t *testing.T) {
	if got, err := ReadFreestyle(t.TempDir()); got != nil || err != nil {
		t.Errorf("got %+v err %v, want nothing: any other app has no such file", got, err)
	}
}

// A file that is there and does not say what it must is no "not an F": the app would ship
// without its entrance being checked.
func TestABrokenFreestyleFileIsAnError(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":      "{",
		"no code":       `{"name":"จองห้องประชุม","system":"ระบบ"}`,
		"a B code":      `{"code":"B-01","name":"จองห้องประชุม","system":"ระบบ"}`,
		"a long number": `{"code":"F-001","name":"จองห้องประชุม","system":"ระบบ"}`,
		"no name":       `{"code":"F-01","name":" ","system":"ระบบ"}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, FreestyleFile), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if got, err := ReadFreestyle(dir); err == nil || !strings.Contains(err.Error(), FreestyleFile) {
				t.Errorf("got %+v err %v, want an error naming the file", got, err)
			}
		})
	}
}

// The repository's entry can be anything: a link to a file of the build machine, a pipe that
// never answers, a file without an end. None of it is read, and an error never repeats what
// the file holds.
func TestReadFreestyleReadsOnlyASmallRegularFile(t *testing.T) {
	const secret = "host-secret-1234"
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"code":"`+secret+`","name":"`+secret+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, make := range map[string]func(path string) error{
		"a link":      func(p string) error { return os.Symlink(outside, p) },
		"a dead link": func(p string) error { return os.Symlink(outside+".gone", p) },
		"a pipe":      func(p string) error { return syscall.Mkfifo(p, 0o644) },
		"a folder":    func(p string) error { return os.Mkdir(p, 0o755) },
		"a huge file": func(p string) error {
			return os.WriteFile(p, []byte(`{"code":"F-01","name":"`+strings.Repeat("ก", 1<<20)+`"}`), 0o644)
		},
		"another file's words": func(p string) error {
			return os.WriteFile(p, []byte(`{"code":"`+secret+`","name":"x"}`), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := make(filepath.Join(dir, FreestyleFile)); err != nil {
				t.Fatal(err)
			}
			got, err := ReadFreestyle(dir)
			if err == nil {
				t.Fatalf("read %.60v, want an error", got)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the error repeats what the file holds: %v", err)
			}
		})
	}
}

// A repository can hold the file as a symlink; the write must not go through it to whatever
// it points at on the build machine.
func TestWriteFreestyleReplacesASymlink(t *testing.T) {
	dir, outside := t.TempDir(), filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, FreestyleFile)); err != nil {
		t.Fatal(err)
	}
	if err := WriteFreestyle(dir, Freestyle{Code: "F-01", Name: "จองห้อง", System: "ระบบ"}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(outside); string(raw) != "keep" {
		t.Errorf("the write went through the symlink: %q", raw)
	}
	if info, err := os.Lstat(filepath.Join(dir, FreestyleFile)); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the file is not a regular file: %v %v", info, err)
	}
}
