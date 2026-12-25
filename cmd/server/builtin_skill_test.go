package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBuiltinSkillShipsEveryAsset guards the gap that shipped references/test-cases.md
// into the repo but never into a build.
//
// builtinSkillFiles is hand-maintained: a new file under skillassets/ needs a
// //go:embed directive AND a map entry. Miss the second and nothing complains —
// the build compiles, the skill seeds, and SKILL.md cites a reference the build
// agent never receives. This test is the thing that complains.
func TestBuiltinSkillShipsEveryAsset(t *testing.T) {
	root := "skillassets"

	var onDisk []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// SKILL.md is builtinSkillBody, not a Files entry.
		if rel == "SKILL.md" {
			return nil
		}
		// macOS drops .DS_Store into any browsed directory. It is gitignored and
		// must not be shipped; named explicitly rather than skipping all dotfiles,
		// because assets/.dockerignore IS shipped.
		if d.Name() == ".DS_Store" {
			return nil
		}
		onDisk = append(onDisk, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(onDisk) == 0 {
		t.Fatalf("no asset files found under %s — is the test running in the package dir?", root)
	}

	for _, rel := range onDisk {
		body, ok := builtinSkillFiles[rel]
		if !ok {
			t.Errorf("skillassets/%s is not in builtinSkillFiles — embed it and add the map entry, "+
				"or every build will be missing it", rel)
			continue
		}
		if strings.TrimSpace(body) == "" {
			t.Errorf("builtinSkillFiles[%q] is empty — the //go:embed directive is probably wrong", rel)
		}
	}

	// The other direction: a map entry pointing at a file that no longer exists
	// would ship an empty file into every build.
	for rel := range builtinSkillFiles {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("builtinSkillFiles has %q but %s/%s does not exist", rel, root, rel)
		}
	}
}

// TestBuiltinSkillReferencesAreShipped checks the other half of the same failure:
// SKILL.md naming a reference file that is not among the shipped files. The body
// cites them as bare names ("see test-cases.md"), so match on the base name.
func TestBuiltinSkillReferencesAreShipped(t *testing.T) {
	shipped := map[string]bool{}
	for rel := range builtinSkillFiles {
		shipped[filepath.Base(rel)] = true
	}

	entries, err := os.ReadDir(filepath.Join("skillassets", "references"))
	if err != nil {
		t.Fatalf("read references dir: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.Contains(builtinSkillBody, name) {
			continue // not cited by SKILL.md; nothing to check
		}
		if !shipped[name] {
			t.Errorf("SKILL.md cites %q but it is not shipped with the skill", name)
		}
	}
}

// TestBuiltinSkillShipsTheSystemLayout: a system build's prompt and a module
// edit's instruction (internal/jobs/system.go) both tell the agent to follow
// references/system-modules.md. The skill has to carry it, list it, and say the
// rules those prompts lean on.
func TestBuiltinSkillShipsTheSystemLayout(t *testing.T) {
	const rel = "references/system-modules.md"
	body, ok := builtinSkillFiles[rel]
	if !ok || strings.TrimSpace(body) == "" {
		t.Fatalf("%s is not shipped with fitt-build", rel)
	}
	if !strings.Contains(builtinSkillBody, "`"+rel+"`") {
		t.Errorf("SKILL.md does not list %s under Read what applies", rel)
	}
	for _, rule := range []string{"A-01", "A-02", "incoming/", "b02_", "modules/<code>/", "view, add, edit, delete", "BUILD_NOTES",
		// A module added later uses the data the system already keeps (2026-12-18 spec).
		"Data the system already keeps", "unprefixed", "side table", "one running number", "เป็นเจ้าของ", "kept separate", "Shared data",
		// Using the owner's server functions is the one import across modules; without
		// saying so, "does not import another module's folder" pushes a build to copy.
		"except the owner's server functions",
		// Shared data never skips A-02 (security review 2026-12-18).
		"owner module's right", "Rights checked",
		// Consult modules C-01, … are modules like B, listed in a Consult group (2026-12-19).
		"C-01", "c01_", "Consult",
		// Converting an app that already has its own sections (2026-12-19, FITT BSA).
		"already has sections of its own", "keeps the label"} {
		if !strings.Contains(body, rule) {
			t.Errorf("%s does not cover %q", rel, rule)
		}
	}
}

// TestBuiltinSkillShipsTheFreestyleEntrance: an F's prompt and a system's prompt
// (internal/jobs/system.go) send the agent to references/freestyle-apps.md, which has it
// copy the entrance's two files. The skill has to carry all three, list the reference, and
// say the rules the entrance leans on; system-modules.md has to say where an F shows and
// that it is no module of the registry.
func TestBuiltinSkillShipsTheFreestyleEntrance(t *testing.T) {
	const rel = "references/freestyle-apps.md"
	for _, file := range []string{rel, "assets/freestyle-main.mjs", "assets/freestyle-app.mjs"} {
		if strings.TrimSpace(builtinSkillFiles[file]) == "" {
			t.Errorf("%s is not shipped with fitt-build", file)
		}
	}
	if !strings.Contains(builtinSkillBody, "`"+rel+"`") {
		t.Errorf("SKILL.md does not list %s under Read what applies", rel)
	}
	for body, rules := range map[string][]string{
		rel: {"freestyle.json", "SYSTEM_URL", "never localhost", "never by e-mail", "systemUserId", "reserve administrator",
			// Two apps on one machine share cookies, and people arrive from another site.
			"f01_", "`SameSite=Lax`",
			// The modules' servers call the main app without a session, read-only or not.
			"/api/freestyle/exchange", "/api/freestyle/check", "/api/freestyle/start", "allowWrites",
			// What the rehearsal of 25 Dec 2026 found: only a browser asking for a page is sent
			// through the entrance, and never with a 307, which sends a form on as a POST.
			"wayIn", "303, never 307", "401", "location.reload()",
			"stillIn", "signOut", "localPath(next)",
			// What people were promised.
			"new tab", "may enter", "within 10 minutes", "up to 8 hours"},
		"references/system-modules.md": {`headed "Freestyle"`, "`" + "freestyle-apps.md" + "`", "An F is never in the registry"},
		// What the release check tries, so that a failure names something the agent has read.
		"references/delivery-checks.md": {"freestyle.json", "freestyle-main.mjs", "stand-in main app"},
	} {
		for _, rule := range rules {
			if !strings.Contains(builtinSkillFiles[body], rule) {
				t.Errorf("%s does not cover %q", body, rule)
			}
		}
	}
}
