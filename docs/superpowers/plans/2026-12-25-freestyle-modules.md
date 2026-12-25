# Freestyle Modules Implementation Plan (Code Runner)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Code Runner takes an F-NN module, builds it as an app of its own, and gives it and the main app one tested way to let people in.

**Architecture:** The ingest queues an F on its own project; the job builds it normally the first time and edits its own repository after that. The entrance is two shipped helpers with the wiring in one reference. The release check drives the entrance of every F it verifies.

**Tech Stack:** Go (stdlib testing), plain ES modules with `node:test`, Markdown embedded with `go:embed`.

**Spec:** `docs/superpowers/specs/2026-12-25-freestyle-modules-design.md`

## Global Constraints

- B and C requests, plans, prompts and replies stay byte for byte as they are.
- Codes: `^[BCF]-\d{2}$`. A request lists an F only when it is that F's own request.
- Times: ticket 60 s; the F asks again after 5 minutes; no answer is retried after 30 s; stay without an answer at most 8 hours since the last yes; an entry is dead after 7 days.
- The main app says `id`, `name`, `email`, `admin` and nothing else.
- Cookies an F sets start with its code: `f01_`. `Secure` unless `ALLOW_INSECURE_COOKIES` is `true`. `SameSite=Lax`.
- `freestyle.json` = `{ "code", "name", "system" }`, written by CRN.
- An F's `crn.runtime.json` declares `SYSTEM_URL` with `"required": "no"`.
- `internal/buildstep/verify-delivery.mjs` and `cmd/server/skillassets/scripts/verify-delivery.mjs` stay identical.
- No customer names. Do not push. Do not touch the main checkout.

## Review Focus

1. A second person presses the tile while the first one's F session is still alive: they enter as themselves (Task 4, `start` ignores the session; the tile links to `start`).
2. The main app answers something that is not an answer (a 503 suspension page, a 423, a sign-in page with status 200): nobody is put out, and nobody new gets in (Task 4).
3. Two servers exchange the same ticket at the same moment: one gets in (Task 4).
4. SYSTEM_URL typed with a trailing slash, or the F opened under another host name than the saved address (Task 4).
5. A project that had built on its own becomes an F and is sent: an edit of its repository that keeps its data, not a fresh build (Task 2).

---

### Task 1: An F's request is queued on its own project

**Files:** Modify `internal/api/system.go`, `internal/api/api.go` (`handleIngest`). Test `internal/api/ingestsystem_test.go`.

**Interfaces:** Produces `func (m systemModule) freestyle() bool`; `validateSystem` returns the project the job is queued on (the base, or an F's own); an F's 202 carries `"module"`.

- [x] **Step 1: failing tests.** `TestIngestQueuesAnFOnItsOwnProject`: base unknown to CRN, `system(base, module, "F-01")` → 202, job on `module`, payload `mode` `system_module`, `name` the F's stored name, project created, reply `project_id` = the F's and `module` = `F-01`. `TestIngestRefusesAnFInAnotherModulesList`: a B-02 request, and an F-01 request, each listing F-02 → 400 naming F-02, nothing queued.
- [x] **Step 2:** `go test ./internal/api -run Ingest` → the new ones fail on the code pattern.
- [x] **Step 3: implement.** Pattern `^[BCF]-\d{2}$`; in the loop, `m.freestyle() && m.Code != s.Module.Code` is an error; return `projectID` for an F.
- [x] **Step 4:** `go test ./internal/api` passes. **Step 5:** commit.

### Task 2: The job builds an F as its own app

**Files:** Modify `internal/jobs/system.go`, `internal/jobs/jobs.go` (`harnessPrompt`). Test `internal/jobs/system_test.go`.

**Interfaces:** Produces `func (s *systemPayload) isFreestyle() bool`, `freestyleNote(sys) string`, `freestyleChange(sys, zip) string`, `const freestyleReference = "references/freestyle-apps.md"`.

- [x] **Step 1: failing tests.** `TestAnFsFirstBuildIsANormalBuildOfItsOwnApp`: `systemPlan(F-01, false)` → no error, mode `""`, zip at the root; the prompt holds `F-01`, the name, the system name, `references/freestyle-apps.md`, `freestyle.json`, and not `system-modules.md`. `TestAnFSentAgainEditsItsOwnRepository`: `systemPlan(F-01, true)` → mode `edit`, zip at `incoming/f-01/module.zip`, the change names the reference, says to keep data, accounts and migration history and to add the entrance if it has none, and stays one item to `SplitChange`. Pipeline test: an F sent again is committed on top of its branch with nothing of `incoming/`.
- [x] **Step 2:** they fail (refused for want of B-01; the module instruction). **Step 3: implement.** **Step 4:** `go test ./internal/jobs -run 'System|B01|AnF|Module|Incoming|EverBuilt'` passes. **Step 5:** commit.

### Task 3: `freestyle.json` is CRN's file

**Files:** Create `internal/buildstep/freestyle.go`, `internal/buildstep/freestyle_test.go`. Modify `internal/jobs/jobs.go`, `internal/jobs/system.go`. Test `internal/jobs/system_test.go`.

**Interfaces:** Produces `const FreestyleFile = "freestyle.json"`, `type Freestyle struct{ Code, Name, System string }`, `ReadFreestyle(dir) (*Freestyle, error)` (nil when there is no file; an error when it is not one), `WriteFreestyle(dir, Freestyle) error`.

- [x] **Step 1: failing tests.** Round trip; no file → nil; a broken file → error; a symlink is replaced, never written through. Pipeline: an F's build has the file when the agent starts, and the commit holds CRN's text whatever the agent left; a later plain edit of an F's repository puts it back after the agent deletes it; a B-02 build and a plain project commit no such file.
- [x] **Step 2:** fail. **Step 3: implement**: `freestyleFor(spec, workDir)` = the request's, else the repository's; write before the agent, and again beside `WriteAppVersion` after it. **Step 4:** pass. **Step 5:** commit.

### Task 4: The entrance, both sides

**Files:** Create `cmd/server/skillassets/assets/freestyle-main.mjs`, `cmd/server/skillassets/assets/freestyle-app.mjs`, `tests/freestyle.test.mjs`.

**Interfaces:**
```js
// main app
createFreestyleMain({ prisma, who, fetchImpl, now }) → {
  enter(request, person | null, signIn = '/login?next=') → Response,   // person: { userId, sessionId }
  exchange(request) → Response, check(request) → Response,
  signOut({ sessionId } | { userId }) → void,
  add(address), move(code, address) → { code, name, address },     // throw an Error with a Thai message
  appsFor(userId) → [{ code, name, href }] }
// who(userId, code) → { name, email, admin } | null    models: freestyleApp, freestyleEntry
// the F
createFreestyleApp({ code, name, system, signInPath = '/login', env, fetchImpl, now }) → {
  connected() → boolean, cookieName(what) → 'f01_what',
  wayIn(request) → path | null,              // null: a call of the app's own, answer it 401
  about() → Response, start(request) → Response,
  callback(request) → { response, user?, grant?, checkedAt? },
  stillIn({ grant, checkedAt }) → { active, checkedAt?, user? } }
localPath(value) → string    // both files
```

- [x] **Step 1: failing tests**, the two helpers on two real HTTP servers with a small cookie jar: the whole way in, and exactly `id, name, email, admin` in what the F learns; signed out at the main app → its sign-in page with the way back, then the F; no right → 403 and no entry; the ticket twice, late, for another F, with another verifier; twelve exchanges at once → one; `enter` goes to the saved address whatever the query says; `to` = `//x`, `/\x`, `https://x`, a control character → `/`; a lost cookie starts again once, then says why; a second person pressing the tile replaces the first; right taken away, signed out, account gone, app removed, administrator demoted → at the next check; no answer, 503, 423, HTML with status 200 → stays until 8 hours after the last yes and asks at most every 30 seconds; SYSTEM_URL unset, malformed, with a trailing slash; adding an app: code and name from the F, an address pasted with a path, no redirect followed, too large, not an F, not connected, in the menu at another address already; moving one; the main app down at the door → the F's own page; a request that is not the browser asking for a page → 406 from both, and no way in from the guard.
- [x] **Step 2:** `node --test tests/freestyle.test.mjs` fails: no such files. **Step 3: implement.** **Step 4:** passes. **Step 5:** commit.

### Task 5: The skill says how to wire it

**Files:** Create `cmd/server/skillassets/references/freestyle-apps.md`. Modify `cmd/server/skillassets/SKILL.md`, `cmd/server/skillassets/references/system-modules.md`, `cmd/server/builtin_skill.go`. Test `cmd/server/builtin_skill_test.go`.

- [x] **Step 1: failing test** `TestBuiltinSkillShipsTheFreestyleEntrance`: the reference is shipped and listed in SKILL.md; it covers `freestyle.json`, `SYSTEM_URL`, `f01_`, `systemUserId`, `never by e-mail`, `reserve administrator`, `SameSite=Lax`, `allowWrites`, `/api/freestyle/exchange`, `/api/freestyle/check`, `/api/freestyle/start`, `new tab`, `may enter`, `signOut`, `10 minutes`, `8 hours`, `never localhost`; `system-modules.md` names the Freestyle group, the reference, and that an F is never in the registry.
- [x] **Step 2:** fails. **Step 3:** write it; every code sample is one that ran in the rehearsal of Task 8. **Step 4:** `go test ./cmd/server` passes. **Step 5:** commit.

### Task 6: The release check tries the entrance

**Files:** Modify both `verify-delivery.mjs`. Test `tests/delivery.test.mjs`.

**Interfaces:** Produces `readFreestyle(cwd)`, `FAKE_SYSTEM_SERVER`, `walkEntrance({ app, system, fetchImpl })`, `freestyleVerdict(freestyle, seen) → string | null`, `hasFreestyleMain(cwd)`, `askFreestyleMain({ app, fetchImpl })`, `freestyleMainVerdict(seen) → string | null`, `appCodeHas(cwd, pattern)`.

- [x] **Step 1: failing tests.** The stand-in lets the shipped F helper in over real HTTP; the verdict refuses: `about` with another code, not connected, `/` served without the entrance, a second trip through the entrance, a cookie without the prefix, `SameSite=Strict`; for a main app: a 401, a redirect or a 423 from `check`, an `enter` that answers a signed-out person with anything but its sign-in page and the way back.
- [x] **Step 2:** fail. **Step 3: implement**; copy the file to its twin. **Step 4:** `node --test tests/delivery.test.mjs` and `go test ./internal/buildstep -run Verif` pass. **Step 5:** commit.

### Task 7: The written contract

**Files:** Modify `docs/crn-integration-contract.md` (the system section), `README.md` (regression checks).

- [x] Say what an F's request is, where it is queued, what the reply holds, what re-sending does, and the instruction that gives an already delivered main app its Freestyle part. Commit.

### Task 8: Rehearsal in two real Next.js apps

Not committed: two small apps in the scratchpad, wired exactly as the reference says, on one machine, in a real browser: every row of the spec's table, the reserve account with the main app stopped, and both sessions side by side.

- [x] Fix the helpers (test first) and the samples with what it shows. Then the full suites: `go test ./...`, `node --test tests/*.test.mjs`.
