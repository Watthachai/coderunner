# System Shared Data Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** When CRN adds a module to a customer system, the build uses the data the system already keeps instead of creating a second copy.

**Architecture:** Two text changes that the build agent reads. One is the add-module instruction CRN writes (`moduleChange` in `internal/jobs/system.go`). The other is the fitt-build reference `system-modules.md`, which is embedded in the server binary. Each change is pinned by an existing Go test that gains assertions.

**Tech Stack:** Go (stdlib testing), Markdown reference embedded with `go:embed`.

**Spec:** `docs/superpowers/specs/2026-12-18-system-shared-data-design.md`

## Global Constraints

- Rule: "The module that came first owns its data. A module added later uses it; it creates tables only for things the system does not keep yet."
- The owner's tables, screens and migrations stay exactly as they are. Extra fields go in a side table of the new module, linked one-to-one to the owner's row (e.g. `b02_customer_terms`).
- One document series per kind (tax invoice, receipt, credit and debit note): one running number across the company.
- Ownership claimed in a module's PRD ("เป็นเจ้าของ …", "owns …") holds only for what the system does not keep yet.
- BUILD_NOTES gets a "Shared data" table. Before delivery, no two modules may keep the same thing; a duplicate is a failed check to repair.
- The module instruction stays ONE item to `buildstep.SplitChange`: no line starts with a number.
- Do not push. Do not touch the main checkout `~/fitt-coderunner`.

## Review Focus

1. A B-01 built before it joined a system has unprefixed tables. The agent must count them as data the system keeps (Task 2 asserts "unprefixed").
2. The PRD of a marketplace module says its ownership is a requirement. The rules must say the system's data wins (Task 2 asserts "เป็นเจ้าของ").
3. Two things with a similar name but a different meaning, such as a job order and a sales order, must not be merged (Task 2 asserts "kept separate").
4. Invoices issued by two modules must share one numbering (Task 2 asserts "one running number").
5. The old wording "its own route segment, folder and tables" must be gone from the instruction, or it contradicts the new bullet (Task 1 asserts its absence).

---

### Task 1: The add-module instruction says to use the system's data

**Files:**
- Modify: `internal/jobs/system.go` (`moduleChange`)
- Test: `internal/jobs/system_test.go` (`TestAModuleOfABuiltSystemIsAnEditWithItsPrototypeUnderIncoming`)

**Interfaces:**
- Consumes: nothing new.
- Produces: the instruction names the reference section **"Data the system already keeps"** (Task 2 creates that heading).

- [ ] **Step 1: Write the failing test.** In the existing test, add `"Data the system already keeps"`, `"use that table"`, `"side table"` and `"what the system does not keep yet"` to the `want` list. After the loop, add:

```go
if strings.Contains(out.Change, "folder and tables") {
	t.Errorf("the instruction still tells the module to make its own tables:\n%s", out.Change)
}
```

- [ ] **Step 2: Run it.** `go test ./internal/jobs/ -run TestAModuleOfABuiltSystem -v`. Expected: FAIL, lacking "Data the system already keeps" and still containing "folder and tables".

- [ ] **Step 3: Change `moduleChange(sys *systemPayload, zip string) string`.**
  - Replace the "Otherwise add module …" bullet with: `"- Otherwise add module " + code + " with its own route segment and folder, and tables only for what the system does not keep yet; give it its entry in the module menu (A-01) and in users and rights (A-02).\n"`
  - Insert this bullet before "Leave every other module's …": `"- Before you create any table, use the data the system already keeps: list what module " + code + " keeps (its PRD, its prototype's types and data) and what the system's Prisma schema already holds, and match them by what they are in the business. Where the system already keeps a thing (customers, products, staff, documents), use that table, with a side table of " + code + "'s own for fields it lacks. Ownership the module's PRD claims covers only what the system does not keep yet. The reference's \"Data the system already keeps\" section says how.\n"`

- [ ] **Step 4: Run it.** `go test ./internal/jobs/ -v -run 'System|Module|B01|Incoming|EverBuilt|Plain'`. Expected: PASS, and the one-item check still passes.

- [ ] **Step 5: Commit.** `git add internal/jobs/system.go internal/jobs/system_test.go && git commit -m "feat(system): an added module uses the data the system already keeps"` with the attribution lines.

### Task 2: The reference carries the rules

**Files:**
- Modify: `cmd/server/skillassets/references/system-modules.md`
- Test: `cmd/server/builtin_skill_test.go` (`TestBuiltinSkillShipsTheSystemLayout`)

**Interfaces:**
- Consumes: the section name "Data the system already keeps" from Task 1.
- Produces: nothing new.

- [ ] **Step 1: Write the failing test.** Add these to the `rule` list: `"Data the system already keeps"`, `"unprefixed"`, `"side table"`, `"one running number"`, `"เป็นเจ้าของ"`, `"kept separate"`, `"Shared data"`.

- [ ] **Step 2: Run it.** `go test ./cmd/server/ -run TestBuiltinSkillShipsTheSystemLayout -v`. Expected: FAIL, the reference does not cover those phrases.

- [ ] **Step 3: Edit the reference.**
  - Add a section `## Data the system already keeps` after `## Layout`. It holds spec rules 1–7, with the spec's examples: showroom list = customers, film catalogue = products, job order ≠ sales order, and `b02_customer_terms`. Rule 1 includes a converted B-01's unprefixed tables. Rule 6 quotes "เป็นเจ้าของ …".
  - Change step 2 of "Adding or updating a module" so it reads: tables only for what the system does not keep yet, per "Data the system already keeps".
  - Change the Data bullet under Layout so that "its tables" means the tables of things it is the first to keep.
  - In "Checks and notes", add the no-duplicate check (a duplicate is a failed check, repaired before delivery) and the BUILD_NOTES "Shared data" table: thing, owner module and table, how the new module uses it, side table, and things kept separate with the reason.

- [ ] **Step 4: Run it.** `go test ./cmd/server/ ./internal/jobs/`. Expected: PASS.

- [ ] **Step 5: Commit.** `git add cmd/server/skillassets/references/system-modules.md cmd/server/builtin_skill_test.go && git commit -m "docs(skill): system-modules says how a module uses the data the system already keeps"` with the attribution lines.

### Finish

- [ ] `go build ./... && go vet ./internal/jobs/ ./cmd/server/ && go test ./internal/jobs/ ./cmd/server/`. Expected: all pass.
- [ ] Self-review the branch against the spec (no subagents, by the owner's rule). Do not push. Hand off for push and deploy with the owner's OK.
