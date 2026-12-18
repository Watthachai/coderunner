# A module added to a system uses the data the system already keeps

Status: proposed 2026-12-18 (FITT Builder session). Builds on the linked-systems change
(FITT Builder spec `docs/superpowers/specs/2026-12-09-linked-systems-design.md`,
CRN reference `cmd/server/skillassets/references/system-modules.md`).

## Why

A customer system is one app and one database. When a later module (B-02, B-03, …) is
added, it often needs things an earlier module already keeps: customers, products, staff,
invoices. Today nothing makes the build check for that. The add-module instruction says
"add module B-0n with its own route segment, folder and tables", and step 2 of the
reference says "its data … into prefixed tables". A marketplace module's PRD even says it
owns `contact`, `product`, `warehouse`, `tradeDocument` and that this ownership is a
requirement. So the build creates a second customer list, a second product list and a
second invoice series. They never connect, and splitting them later means merging data in
a live system.

The first real case is a film installer. Its B-01 (built in November, before systems
existed) keeps a showroom list (its customers), a film catalogue with stock in and out, and
invoices, receipts, credit and debit notes with monthly billing. Its B-02 (marketplace sales,
purchasing and stock) claims customers, products, warehouses and trade documents.

The owner does not want anyone to write "shared data" sections into PRDs by hand for every
module. The build must work it out.

## Approaches considered

- **ก. CRN matches the data while it adds the module (chosen).** The build agent has the
  real repository, so it sees what B-01 actually keeps today, including what was added at
  CRN after FITT Builder's copy. No person has to do anything, and it works for every module.
  The cost is that the mapping is only visible after the build.
- ข. FITT Builder writes a shared-data section into the PRD before sending. This is visible
  before the build, but FITT Builder only has its own copy of B-01, which is out of date.
- ค. Both. This is the most thorough and the most work. It can be added later if a
  pre-build view is wanted.

## The rule

**The module that came first owns its data.** A module added later uses it. It creates
tables only for things the system does not keep yet.

1. Before creating any table, list the things the incoming module keeps (from its PRD and
   its prototype's types and data files). Then list the things the system already keeps
   (every model in the Prisma schema, including a converted B-01's unprefixed tables).
2. Match them by what they are in the business, not by name. A showroom list that the
   company bills is its customer list. A film catalogue is its product list. An invoice is
   an invoice whichever screen issues it. Merge two things only when they are the same
   real-world thing: the same customer, the same item sold or stocked, the same legal
   document. A job order and a sales order are different things. When unsure, keep them
   separate and say so in BUILD_NOTES.
3. **When the system already keeps something, use it.** Read and write the owner's table
   through the owner module's server functions where they exist, or directly. Never keep
   a copy and never sync two tables.
4. **Extra fields go in a side table owned by the new module.** If the new module needs
   fields the owner's table lacks (a tax ID, credit terms, a unit of measure), it keeps them
   in its own prefixed table linked one-to-one to the owner's row (for example
   `b02_customer_terms`, keyed by the owner's id). The owner's tables, screens and
   migrations stay exactly as they are.
5. **There is one document series per kind.** Tax invoices, receipts, credit and debit
   notes carry one running number across the company. If an earlier module issues one of
   these, the new module issues it into the same table and the same numbering.
6. **Ownership claimed in a PRD only covers what the system does not keep yet.** Phrases
   like "เป็นเจ้าของ …", "owns …", or the marketplace line that ownership is a requirement,
   describe the module on its own. Inside a system, what earlier modules keep wins.
7. **Record what was matched and check it before delivery.** BUILD_NOTES gets a
   "Shared data" table with one row per thing: the owner module and table, how the new
   module uses it, and any side table. It also lists the things kept separate and why.
   Before delivery, list every module's models again and confirm that no two modules keep
   the same thing. A duplicate is a failed check and must be repaired, not shipped.

## What changes

- `internal/jobs/system.go`, `moduleChange`: the "Otherwise add module …" bullet stops
  saying "its own … tables". It gains one bullet: before creating any table, use the data
  the system already keeps (rule above), and create tables only for what is new. It stays
  one item to CRN's item split (no line starts with a number).
- `internal/jobs/system_test.go`: the module-instruction test also asks for the data-reuse
  bullet.
- `cmd/server/skillassets/references/system-modules.md`: a new section, "Data the system
  already keeps", with rules 1–7. Step 2 of "Adding or updating a module" points to that
  section. "Checks and notes" adds the no-duplicate check and the Shared data table.

FITT Builder does not change. The film installer's B-02 is sent as it is, with no PRD edit.

## Not in this change

- Showing the mapping in FITT Builder before or after the build (approach ค).
- Merging duplicates in systems already built. None are known: the test system's HR and
  BOM modules do not overlap.
- Changing an earlier module's tables to fit a later one.

## Anti-goals

- Any change to B-01's screens, routes, tables, accounts or migrations.
- Losing or rewriting data that already exists.
- A step where a person writes or confirms the mapping.

## Verification

- The Go test above (no build needed).
- One paid add-module rehearsal before the real customer. Add the marketplace sales,
  purchasing and stock module as B-03 to the test system (GCP - TEST, project 5d08af92:
  B-01 HR, B-02 BOM, whose PRD keeps materials, products, warehouses and stock). Check
  that B-03 reuses those (with side tables if needed), creates no second product or
  warehouse table, leaves B-01 and B-02 untouched, and writes
  the Shared data table. This costs about $30 and 70 minutes, and needs the owner's OK.
- Then the customer's B-02 is sent from FITT Builder as usual.

## Deploy

The CRN reference is embedded in the server binary. Deploy is a git pull and restart on
the CRN Mac mini (`docs/deployment-config.md`). Pushing to `dev` and deploying need the
owner's OK.
