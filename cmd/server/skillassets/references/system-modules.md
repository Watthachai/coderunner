# Customer system: several FITT Builder modules in one app

Read this when the build prompt says SYSTEM (module B-01's first build) or the change asks to add or update a module (B-01, B-02, …) of a customer system. A customer system is ONE repository and ONE deployed app; each FITT Builder project is a module of it, coded `B-01`, `B-02`, … in the order they joined. A consult module — made by the consult team — is coded `C-01`, `C-02`, … numbered on its own; it is a module like any other and every rule below applies to it as to a B module (`app/c-01/`, `modules/c-01/`, tables `c01_…`, its own rights). The only difference is where the menu shows it. Codes never change and are never reused. `A-01` and `A-02` are the standard parts every system has.

## Layout

- **Module registry.** One file, `modules/registry.ts`, lists the modules the app contains: code, Thai name, href, icon, and group (`"B"` or `"C"`, from the code's letter). It is the single source for the menu and for the rights matrix; nothing else hard-codes the list.
- **A-01 module menu.** The home page (`app/page.tsx`) shows one tile per module in the registry with its code and name: the B modules in code order, then a group headed "Consult" with the C modules in code order (the group is left out while there are none). A signed-in user sees only the modules they may view. Keep the first module's look (theme, fonts, colours) for the whole system; a module's own screens keep the look of its prototype, which FITT Builder already built in the system's frame.
- **A module's place.** Each module has its own route segment `app/<code>/` (lowercase: `app/b-02/…`) and its own folder `modules/<code>/` (lowercase: `modules/b-02/`) for its components and server code, beside the shared `components/`. If the repository keeps its code under `src/`, use `src/app/<code>/` and `src/modules/<code>/`. Shared pieces (layout, the system bar, UI kit, auth) stay shared; module code does not import another module's folder, except the owner's server functions for data the system already keeps (see "Data the system already keeps") — never its screens or components.
- **Data.** A module keeps tables only for the things it is the first in the system to keep (see "Data the system already keeps"), prefixed with its code: `b02_…` (Prisma `@@map("b02_purchase_order")`, models named as the app likes). The system's own tables (users, roles, rights, audit, bootstrap) carry no module prefix. A module that needs another module's data reads it through that module's server functions or the owning table, never a copy of it. Each module brings its own migrations; earlier migrations are never edited, reordered or renamed.
- **A-02 users and rights.** Rights are per module and per action — view, add, edit, delete — stored in the database (for example a `module_rights` table: role or user × module code × action). They are enforced on the server: every server action and route handler of a module checks the session user's right for that module and action before reading or writing, and answers 403 otherwise; the UI hiding a button is a convenience, never the guard. A direct URL into a module the user may not view shows a 403 page, not the module. The first administrator has every right on every module. When a module is added, administrators get every right on it and everyone else none until granted. Rights are managed on an admin screen (A-02) that lists the registry's modules.

## Data the system already keeps

A system is one database. The module that came first owns what it keeps; a module added later uses it and creates tables only for things the system does not keep yet. Two tables for one thing — two customer lists, two product lists, two invoice series — never connect, and merging them later means moving data in a live system.

1. **List both sides before creating any table.** What the incoming module keeps: read its `docs/PRD.md` and its prototype's types and data files. What the system already keeps: every model in the Prisma schema, the unprefixed tables of a B-01 that was converted into the layout included.
2. **Match by what a thing is in the business, not by its name.** A showroom list the company bills is its customer list; a film catalogue with stock in and out is its product list; an invoice is an invoice whichever screen issues it. Merge two things only when they are the same real-world thing: the same customer, the same item sold or stocked, the same legal document. A job order and a sales order are different things. When unsure, they are kept separate, and BUILD_NOTES says so and why.
3. **Use what the system keeps.** The new module reads and writes the owner's table through the owner module's server functions where they exist, otherwise directly. Never a copy, never two tables kept in step. Rights stay in force on shared data: the new module's server actions check its own A-02 rights as always, it reads only the owner's records its screens need, and editing or deleting a record another module owns also needs the acting user's owner module's right for that action. Going to the owner's table directly never skips these checks.
4. **Extra fields go in a side table of the new module.** When the new module needs fields the owner's table lacks (a tax ID, credit terms, a unit of measure), it keeps them in its own prefixed side table linked one-to-one to the owner's row (for example `b02_customer_terms`, keyed by the owner's id). The owner's tables, screens and migrations stay exactly as they are.
5. **One document series per kind.** Tax invoices, receipts, credit notes and debit notes carry one running number across the company. When an earlier module already issues one of them, the new module issues it into the same table and the same numbering.
6. **What a PRD claims to own covers only what the system does not keep yet.** A module's PRD may say it owns things (`เป็นเจ้าของ \`contact\`, \`product\``, "owns …"), and a marketplace module's PRD says that ownership is a requirement. That describes the module on its own; inside a system, what earlier modules keep wins.
7. **Record and check.** BUILD_NOTES gets a "Shared data" table (below), and the delivery check confirms no two modules keep the same thing.

## The first build of B-01 (prompt says SYSTEM)

Build the prototype as a normal fitt-build conversion, but in this layout from the start: A-01 as the home page, A-02 users and rights, the prototype's screens as module B-01 under `app/b-01/` and `modules/b-01/`, its tables prefixed `b01_`. The registry and the menu list only the modules the app contains — B-01 alone for now; later builds add the others.

## Adding or updating a module (an edit of the system repository)

The module's FITT Builder prototype is a zip under `incoming/<code>/`. Extract it there and read its `docs/BRD.md` and `docs/PRD.md`.

1. **Not in the layout yet** (one app, no module menu — B-01 built before it joined a system): convert first. The existing app becomes module B-01 without changing any existing screen, route, table, account or migration: its routes and table names stay exactly as they are (customers have bookmarks and data), and the registry points B-01 at them. Add A-01, A-02 and the registry around it; give existing roles B-01 rights that match what they could do before, so nobody loses access.
2. **Add a module that is not there:** first work out which of its data the system already keeps ("Data the system already keeps"). Port its screens per `nextjs-conversion.md` into its segment and folder, wired to the tables the system already has for those things; put only what is new, and its side tables, per `prisma-setup.md` into prefixed tables with a new migration; add its registry entry, and its rows in A-02.
3. **Update a module that is there:** compare the prototype with the module and change only what differs. Keep its data, its migration history and its rights.

Leave every other module's screens, routes, tables and migrations as they are; the registry and A-02 are the only shared places an edit touches. Delete `incoming/` when the module is in place; CRN removes it before committing in any case, so nothing in it may be imported.

## Checks and notes

The delivery checks (`delivery-checks.md`) cover the system as a whole: the menu lists every module in the registry; a user without a module's view right cannot open it (403); a user without add on a module is refused its create action on the server; each module's existing tests still pass; and no two modules keep a table for the same thing — list every module's models again after the change, and treat a duplicate as a failed check to repair before delivery, never something to ship. Record in BUILD_NOTES the system name, the modules the app contains with their codes, and for a conversion how the old routes and tables map to B-01.

When a module was added, BUILD_NOTES also gets a "Shared data" table, one row per thing the new module uses that the system already kept:

| Thing | Owner module and table | How the new module uses it | Side table | Rights checked |
|---|---|---|---|---|

Under it, list the things kept separate though they looked alike, each with the reason.
