# Linked systems — CRN side Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** CRN builds several FITT Builder projects (modules B-01, B-02, …) of one customer system into ONE repo: B-01 first in the system layout, every later module added to B-01's repo, no module ever wiping another.

**Architecture:** The ingest body gains an optional `system` block. Every request that carries one is queued on the **base project** (B-01's), so the system's builds run one at a time in that project's queue, on its repo and branch. The job decides its path when it runs: a base project that has built successfully before gets a module edit (pull the repo, the module's prototype zip under `incoming/<code>/`, an add-or-update instruction); B-01's first build is a normal build with the system layout asked for; any other module before B-01 has built fails with a Thai reason. The rules for the layout live in a new fitt-build reference, embedded and re-applied by the server like the rest of fitt-build.

**Tech Stack:** Go 1.27, chi, existing `internal/api` + `internal/jobs` + `cmd/server/skillassets`.

**Spec:** FITT Builder repo `docs/superpowers/specs/2026-12-09-linked-systems-design.md` (section "The CRN side"), approved by the owner. Two rulings below change it.

## Rulings against the spec

- **Every system request goes through the base project, and the path is chosen when the job runs** (spec: only B-02+ routed to the base; mode fixed at intake). A B-01 re-send after B-02 joined would otherwise be a normal build — reset, fresh zip, `--force` push — and wipe B-02 from the branch. Choosing at run time also orders a B-02 sent right behind B-01 after B-01's build in the same queue. Cost if wrong: a B-01 re-send is an edit of the system repo rather than a fresh port of its prototype.
- **The layout rules are a fitt-build reference (`references/system-modules.md`), not a companion skill `crn-system-modules`.** Companion skills reach a build only after an operator uploads and enables them, and can be edited in the dashboard; the rules name paths CRN's code writes (`incoming/<code>/`), so they must ship with the code. Cost if wrong: changing the rules needs a CRN release instead of an upload.

## Global Constraints

- Ingest stays strictly decoded at the API boundary; `system` is optional and a body without it behaves exactly as today.
- Module code format `B-\d\d`. Thai error text for the people who send from FITT Builder.
- An edit instruction must not contain lines starting `1.`/`1)` (buildstep.SplitChange would split it into items).
- The module's prototype never stays in the repo: `incoming/` is removed before the release checks and the commit.

## Review Focus

1. A request whose `base_project_id` names a project of another org: refused (a crafted request must not build into someone else's repo).
2. B-01 re-sent after B-02 joined: edit path, never a normal build (no reset, no force push).
3. B-02 sent while B-01's first build is still queued: accepted, runs after it in the base's queue, takes the edit path.
4. B-02 sent when B-01 never built and nothing is queued: the job fails with "ต้องให้ B-01 build สำเร็จก่อน", nothing pushed.
5. A module's prototype left in the work dir by a failed earlier run: replaced, never mixed with the new one.

---

### Task 1: Ingest accepts and routes a system block

**Files:**
- Modify: `internal/api/api.go` (`ingestBody`, `handleIngest`)
- Create: `internal/api/system.go` (`systemSpec`, `validateSystem`)
- Test: `internal/api/ingestsystem_test.go`

**Interfaces:**
- Produces: `type systemSpec struct { ID, Name string; Module systemModule; BaseProjectID string \`json:"base_project_id"\`; Modules []systemModule }`, `systemModule { Code, Name string; ProjectID string \`json:"project_id"\` }` (module's own `project_id` omitted for `Module`). Job payload for a system request: the ingest body + `"mode":"system_module"`, `"name"` = the base project's stored name, queued on the base project.

- [ ] **Step 1: Write the failing tests** — `TestIngestWithoutSystemIsUnchanged` (no block → job on the project, payload has no mode); `TestIngestQueuesEveryModuleOnTheBaseProject` (B-02 with base B-01 existing → enqueue projectID == base, payload mode `system_module`, name == base's stored name); `TestIngestQueuesB01OnItself` (base == project, base new → project created, job on it, mode `system_module`); `TestIngestRefusesAModuleBeforeItsBaseExists` (409, body contains "ต้องส่ง B-01"); `TestIngestRefusesABaseOfAnotherOrg` (409); `TestIngestRefusesABadSystemBlock` (bad code, project not in modules, base not a uuid → 400).
- [ ] **Step 2: Run** `go test ./internal/api/ -run Ingest` — Expected: FAIL (unknown field "system").
- [ ] **Step 3: Implement** `validateSystem(s *systemSpec, projectID uuid.UUID) (base uuid.UUID, err error)` and the routing in `handleIngest`: a valid block makes the job's project the base; a base unknown to CRN is created only when it is this project, otherwise 409.
- [ ] **Step 4: Run** `go test ./internal/api/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(api): a module of a customer system is queued on the system's first module`

### Task 2: The job chooses the system path

**Files:**
- Create: `internal/jobs/system.go` (`systemPayload`, `systemPlan`, `moduleChange`, `systemLayoutNote`, `incomingDir`)
- Modify: `internal/jobs/jobs.go` (`ingestPayload.System`, `payloadSpec.System`, `parsePayload`)
- Test: `internal/jobs/system_test.go`

**Interfaces:**
- Consumes: Task 1's payload shape.
- Produces: `func systemPlan(spec payloadSpec, everBuilt bool) (payloadSpec, error)` — not a system job → unchanged; ever built → `Mode "edit"`, `Change = moduleChange(...)`, `Files` moved under `incoming/<code>/`; B-01 never built → normal build, `Prompt` gains `systemLayoutNote`; other module never built → error "ระบบนี้ยังไม่มี B-01 ที่ build สำเร็จ — ส่ง B-01 ให้สำเร็จก่อน แล้วส่งโมดูลนี้ใหม่". `func incomingDir(code string) string` = `incoming/<code lowercased>`.

- [ ] **Step 1: Write the failing tests** — the four `systemPlan` outcomes; the module change names the code, the system, every module in order, the incoming path, `references/system-modules.md`, and splits into one item (`buildstep.SplitChange`); `harnessPrompt` of B-01's first build names the system layout reference.
- [ ] **Step 2: Run** `go test ./internal/jobs/ -run System` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/jobs/ -run 'System|ParsePayload'` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(jobs): a system job chooses between the first build and a module edit`

### Task 3: runJob runs the system path

**Files:**
- Modify: `internal/jobs/jobs.go` (`runJob`)
- Modify: `internal/jobs/system.go` (`everBuilt`, `writeIncoming`, `dropIncoming`)
- Test: `internal/jobs/system_test.go`

**Interfaces:**
- Consumes: `systemPlan`, `domain.Store.ListBuildTraces`.
- Produces: `func (m *manager) everBuilt(ctx, projectID) (bool, error)` (a trace with outcome `done`); `writeIncoming(workDir string, files []buildstep.FileEntry) error` (removes `incoming/` first); `dropIncoming(workDir string) error`.

- [ ] **Step 1: Write the failing tests** — `everBuilt` false with only failed traces, true with a done one; `writeIncoming` replaces a stale module zip; `dropIncoming` leaves nothing under `incoming/`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** and wire: plan right after `parsePayload` (a refusal finishes the job failed before any git work); the edit path writes the incoming files after the pull; `dropIncoming` right after the agent, before the release checks.
- [ ] **Step 4: Run** `go test ./internal/jobs/` — Expected: PASS (whole package).
- [ ] **Step 5: Commit** `feat(jobs): a module is added to the system's repo, its prototype never committed`

### Task 4: The system layout reference

**Files:**
- Create: `cmd/server/skillassets/references/system-modules.md`
- Modify: `cmd/server/builtin_skill.go` (embed), `cmd/server/skillassets/SKILL.md` (one line under "Read what applies")
- Modify: `docs/crn-integration-contract.md` (the `system` block)
- Test: existing builtin skill tests + one asserting the reference ships

- [ ] **Step 1: Write the failing test** — the built-in skill's files include `references/system-modules.md` and SKILL.md lists it.
- [ ] **Step 2: Run** `go test ./cmd/server/` — Expected: FAIL.
- [ ] **Step 3: Write the reference** (Next.js App Router layout: A-01 home menu in code order, each module under its own route segment and `src/modules/<code>/`, tables prefixed `b0n_`, A-02 rights per module view/add/edit/delete enforced on the server, converting a single-app repo without changing its screens, adding vs updating a module, other modules untouched, `incoming/` deleted) and embed it.
- [ ] **Step 4: Run** `go test ./cmd/server/ ./internal/...` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(skill): fitt-build learns the system layout`
