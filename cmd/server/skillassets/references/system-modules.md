# Customer system: several FITT Builder modules in one app

Read this when the build prompt says SYSTEM (module B-01's first build) or the change asks to add or update a module (B-01, B-02, …) of a customer system. A customer system is ONE repository and ONE deployed app; each FITT Builder project is a module of it, coded `B-01`, `B-02`, … in the order they joined. Codes never change and are never reused. `A-01` and `A-02` are the standard parts every system has.

## Layout

- **Module registry.** One file, `modules/registry.ts`, lists the modules the app contains: code, Thai name, href, icon. It is the single source for the menu and for the rights matrix; nothing else hard-codes the list.
- **A-01 module menu.** The home page (`app/page.tsx`) shows one tile per module in the registry, in code order, with its code and name. A signed-in user sees only the modules they may view. Keep the first module's look (theme, fonts, colours) for the whole system; a module's own screens keep the look of its prototype, which FITT Builder already built in the system's frame.
- **A module's place.** Each module has its own route segment `app/<code>/` (lowercase: `app/b-02/…`) and its own folder `modules/<code>/` (lowercase: `modules/b-02/`) for its components and server code, beside the shared `components/`. If the repository keeps its code under `src/`, use `src/app/<code>/` and `src/modules/<code>/`. Shared pieces (layout, the system bar, UI kit, auth) stay shared; module code does not import another module's folder.
- **Data.** A module's tables are prefixed with its code: `b02_…` (Prisma `@@map("b02_purchase_order")`, models named as the app likes). The system's own tables (users, roles, rights, audit, bootstrap) carry no module prefix. A module that needs another module's data reads it through that module's server functions or the owning table, never a copy of it. Each module brings its own migrations; earlier migrations are never edited, reordered or renamed.
- **A-02 users and rights.** Rights are per module and per action — view, add, edit, delete — stored in the database (for example a `module_rights` table: role or user × module code × action). They are enforced on the server: every server action and route handler of a module checks the session user's right for that module and action before reading or writing, and answers 403 otherwise; the UI hiding a button is a convenience, never the guard. A direct URL into a module the user may not view shows a 403 page, not the module. The first administrator has every right on every module. When a module is added, administrators get every right on it and everyone else none until granted. Rights are managed on an admin screen (A-02) that lists the registry's modules.

## The first build of B-01 (prompt says SYSTEM)

Build the prototype as a normal fitt-build conversion, but in this layout from the start: A-01 as the home page, A-02 users and rights, the prototype's screens as module B-01 under `app/b-01/` and `modules/b-01/`, its tables prefixed `b01_`. The registry and the menu list only the modules the app contains — B-01 alone for now; later builds add the others.

## Adding or updating a module (an edit of the system repository)

The module's FITT Builder prototype is a zip under `incoming/<code>/`. Extract it there and read its `docs/BRD.md` and `docs/PRD.md`.

1. **Not in the layout yet** (one app, no module menu — B-01 built before it joined a system): convert first. The existing app becomes module B-01 without changing any existing screen, route, table, account or migration: its routes and table names stay exactly as they are (customers have bookmarks and data), and the registry points B-01 at them. Add A-01, A-02 and the registry around it; give existing roles B-01 rights that match what they could do before, so nobody loses access.
2. **Add a module that is not there:** port its screens per `nextjs-conversion.md` into its segment and folder, its data per `prisma-setup.md` into prefixed tables with a new migration, add its registry entry, and its rows in A-02.
3. **Update a module that is there:** compare the prototype with the module and change only what differs. Keep its data, its migration history and its rights.

Leave every other module's screens, routes, tables and migrations as they are; the registry and A-02 are the only shared places an edit touches. Delete `incoming/` when the module is in place; CRN removes it before committing in any case, so nothing in it may be imported.

## Checks and notes

The delivery checks (`delivery-checks.md`) cover the system as a whole: the menu lists every module in the registry; a user without a module's view right cannot open it (403); a user without add on a module is refused its create action on the server; each module's existing tests still pass. Record in BUILD_NOTES the system name, the modules the app contains with their codes, and for a conversion how the old routes and tables map to B-01.
