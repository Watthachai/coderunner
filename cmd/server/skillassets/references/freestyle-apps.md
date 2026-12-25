# Freestyle modules (F-01, F-02, …) and the main app that opens them

A Freestyle module is an app of its own that people open from the menu of their customer system. It has its own repository, database, look and install. The system's main app (the one holding A-01, A-02 and the B and C modules) tells it who the person is and whether they may enter. Nothing else joins the two: neither reads or writes the other's data, and B and C modules do not change.

- **`freestyle.json` at the root, or a prompt that says FREESTYLE MODULE:** this repository is an F. Follow "The F app".
- **The main app of a customer system** (the prompt says SYSTEM, or the change asks for the Freestyle part): follow "The main app".

The entrance is two shipped files, one for each side, tested against each other. Copy them unchanged. Never edit them, never write another entrance beside them, and never pass a person, a right or a session between the apps in any other way.

What people get, and what the checks below hold the apps to:

| What happens | What the person sees |
|---|---|
| Presses the tile F-01 | The app in a new tab, signed in as themselves; the main app stays open |
| Opens the F's address directly | Signs in at the main app and comes back to the same page of the F |
| Has no right to F-01 | No tile, and the address does not let them in |
| The right is taken away while they work | Out of the F within 10 minutes |
| Signs out of the main app | Out of the F too, within 10 minutes |
| The main app is down | People in the F go on for up to 8 hours, nobody new enters, the reserve administrator signs in at the F itself |

## The F app

Everything else in this skill applies to it as to any app: its own `BUILD_NOTES.md`, tests, runtime file, version line, service-status switch. It has no module menu, no A-02 and no module prefixes.

1. **`freestyle.json`** (`code`, `name`, `system`) is CRN's file, written at every build. Read it, never edit or delete it.
2. **Copy `assets/freestyle-app.mjs`** unchanged to `lib/freestyle-app.mjs`, or beside the app's other platform code. Declare what it reads in `crn.runtime.json`:

   ```json
   { "name": "SYSTEM_URL", "required": "no", "note": "address of the system's main app, one that browsers and this server can both open, never localhost" },
   { "name": "ALLOW_INSECURE_COOKIES", "required": "no", "note": "true only when served over plain http" }
   ```

   Without `SYSTEM_URL` the app works with its reserve administrator alone; that is how the smoke tests run.
3. **`lib/freestyle.ts`:**

   ```ts
   import about from "../freestyle.json";
   import { createFreestyleApp } from "./freestyle-app.mjs";

   export const freestyle = createFreestyleApp({ ...about, signInPath: "/login" });
   ```

4. **Three routes, outside the app's login guard.** `app/api/freestyle/about/route.ts`:

   ```ts
   import { freestyle } from "@/lib/freestyle";

   export const dynamic = "force-dynamic";
   export const GET = () => freestyle.about();
   ```

   `app/api/freestyle/start/route.ts`:

   ```ts
   import { freestyle } from "@/lib/freestyle";

   export const dynamic = "force-dynamic";
   export const GET = (request: Request) => freestyle.start(request);
   ```

   `app/api/freestyle/callback/route.ts`:

   ```ts
   import { accountOf, startSession } from "@/lib/auth";
   import { freestyle } from "@/lib/freestyle";

   export const dynamic = "force-dynamic";

   export async function GET(request: Request) {
     const { response, user, grant, checkedAt } = await freestyle.callback(request);
     if (user) await startSession(response, await accountOf(user), { grant, checkedAt });
     return response;
   }
   ```

5. **Accounts.** The account table gets `systemUserId` (text, unique, null for the reserve administrator) and `systemAdmin` (boolean, false).
   - `accountOf(user)` finds the account by `systemUserId`, or creates it on the person's first entry with the least role the app's PRD gives an ordinary user. It saves `name`, `email` and `systemAdmin = user.admin` each time. One upsert on `systemUserId` does all of it: a person can enter in two tabs at once.
   - Match people by `systemUserId` only, never by e-mail: an e-mail match would hand the reserve administrator's account to whoever has its address in the main app. So the e-mail of these accounts is not unique, and may be empty. Where the auth library insists on a unique one, give them `<systemUserId>@system.invalid` there and keep the real e-mail in a field of its own.
   - Whoever has `systemAdmin` is an administrator of the app, whatever their role in it. The app never changes `systemAdmin` itself.
   - The app's own users screen lists the people who have come in and sets their finer rights. It adds no people and sets no passwords: people are added in the main app.
6. **The reserve administrator** is the one account of `auth-and-bootstrap.md`: created once from `BOOTSTRAP_ADMIN_EMAIL` and `BOOTSTRAP_ADMIN_PASSWORD`, no `systemUserId`, administrator, cannot be removed. It is the only account that signs in with a password, looked up among accounts without a `systemUserId`.
7. **Sessions** keep two more columns, `grant` and `checkedAt`, both null for the reserve administrator. The session cookie is named `freestyle.cookieName("session")` (`f01_session`), and every other cookie the app sets goes through `cookieName` too: browsers share cookies between the ports of one machine, and a plain `session` would sign the person out of the main app. The session cookie is `SameSite=Lax`, never `Strict`: people arrive from another site, and with `Strict` they would be sent round for ever.
   - `startSession(response, account, { grant, checkedAt })` always starts a new session, ends the one the browser had, and appends its cookie to `response`. With an auth library, use its own server call that starts a session for a known account.
   - One function finds out who is signed in, `sessionOf(id)` here, and the request proxy, every page, server action and route handler go through it. Once it has found the session and seen that it has not run out, it asks the main app through `stillIn`:

   ```ts
   const still = await freestyle.stillIn(session);
   if (!still.active) {
     await endSession(session.id);
     return null;
   }
   if (still.checkedAt) await keepChecked(session.id, still.checkedAt);
   if (still.user) session.account = await accountOf(still.user); // name, e-mail and administrator as they are now
   return session;
   ```

8. **Nobody signed in.** `wayIn` tells the browser asking for a page, which goes through the entrance and comes back to that page, from a call of the app's own, which gets 401. In `proxy.ts`, after the service-status switch:

   ```ts
   const open = ["/login", "/api/health", "/api/service-status", "/api/freestyle/about", "/api/freestyle/start", "/api/freestyle/callback"]; // and the files the sign-in page shows

   export async function proxy(request: NextRequest) {
     const answer = await serviceStatusResponse(request, { allowWrites });
     if (answer) return answer;
     if (open.includes(request.nextUrl.pathname) || (await sessionOf(request.cookies.get(sessionCookie)?.value))) return NextResponse.next();
     const way = freestyle.wayIn(request);
     return way ? NextResponse.redirect(new URL(way, request.url), 303) : NextResponse.json({ error: "signed_out" }, { status: 401 });
   }
   ```

   Status 303, never 307, which would send a form's POST on as a POST. Never send people to the main app directly, or to the sign-in page first. After a 401 the page reloads (`location.reload()`), which takes the person through the entrance: in the one function the app's own `fetch` calls go through, and by the button of `app/error.tsx`, where a server action of somebody no longer signed in ends.
9. **The sign-in page** (`/login`) shows, when `freestyle.connected()`, one main way in, a plain `<a href="/api/freestyle/start">` (not `<Link>`: it leaves the app) saying เข้าใช้ด้วยบัญชีของ and the `system` name from `freestyle.json`. The reserve administrator's e-mail and password form stands under it as the lesser way, for when the main app is down. Not connected: the form alone.
10. **Signing out of the F** ends its session only and goes to `/login`, never to a page that would bring the person straight back in.

**An app that had accounts of its own before it became an F** keeps them and their data. The migration only adds the new columns. Its first administrator becomes the reserve one. Once `SYSTEM_URL` is set no other old account signs in with a password. People get an account on their first entry through the main app; the users screen lets an administrator give a person's new account their old one's place (move `systemUserId` to the old account and remove the empty new one), and nothing does it by itself.

**Test**, against a stand-in main app (a small server in the test that answers `enter` and the two POSTs): the first entry creates one account and the second none; a person whose e-mail is the reserve administrator's gets an account of their own; a person entering replaces the session the browser had; `{ "active": false }` ends the session at the next request after 5 minutes; a stand-in that stops answering does not; with the session ended, opening a page, a link inside the app, a form and a `fetch` each bring the person to the entrance, and write nothing; signing out does not bring the person back in; the reserve administrator signs in with the stand-in stopped. Serve the stand-in as `localhost` when the app is on `127.0.0.1`, or the other way round, so the browser takes them for two sites.

**BUILD_NOTES** says, for whoever installs it: set `SYSTEM_URL` to the main app's address as people open it (never `localhost` or a container's name: the F's server and people's browsers both use it), `ALLOW_INSECURE_COOKIES=true` when the F is served over plain http, and `NODE_EXTRA_CA_CERTS` when the main app's certificate comes from the company's own authority; then an administrator adds the F's address in the main app's A-02.

## The main app

Modules F are never in `modules/registry.ts` and have no segment, folder or tables here: an administrator adds each by its address, with no new build.

1. **Copy `assets/freestyle-main.mjs`** unchanged to `lib/freestyle-main.mjs`, or beside the app's other platform code.
2. **Two tables of the system's own**, in a new migration:

   ```prisma
   model FreestyleApp {
     code    String @id
     name    String
     address String

     @@map("freestyle_app")
   }

   model FreestyleEntry {
     id         String    @id @default(cuid())
     appCode    String
     userId     String
     sessionId  String?
     challenge  String
     ticketHash String    @unique
     grantHash  String?   @unique
     endedAt    DateTime?
     createdAt  DateTime

     @@index([userId])
     @@index([sessionId])
     @@map("freestyle_entry")
   }
   ```

3. **`lib/freestyle.ts`**, where `who` is the app's own answer to "may this person enter that module". The right is one, may enter, kept with the app's other rights as `view` on the code (`F-01`). Administrators may enter every F.

   ```ts
   import { db } from "@/lib/db";
   import { mayView } from "@/lib/rights";
   import { createFreestyleMain } from "./freestyle-main.mjs";

   export const freestyle = createFreestyleMain({
     prisma: db,
     async who(userId, code) {
       const user = await db.user.findUnique({ where: { id: userId } });
       if (!user?.active) return null;
       const admin = user.role === "admin";
       return admin || (await mayView(user.id, code)) ? { name: user.name, email: user.email, admin } : null;
     },
   });
   ```

4. **Three routes, outside the app's login guard.** `app/api/freestyle/enter/route.ts`, giving `null` also for somebody who still has to change a first password:

   ```ts
   import { currentSession } from "@/lib/auth";
   import { freestyle } from "@/lib/freestyle";

   export const dynamic = "force-dynamic";

   export async function GET(request: Request) {
     const session = await currentSession();
     return freestyle.enter(request, session && { userId: session.userId, sessionId: session.id }, "/login?next=");
   }
   ```

   `app/api/freestyle/exchange/route.ts`:

   ```ts
   import { freestyle } from "@/lib/freestyle";

   export const dynamic = "force-dynamic";
   export const POST = (request: Request) => freestyle.exchange(request);
   ```

   `app/api/freestyle/check/route.ts`:

   ```ts
   import { freestyle } from "@/lib/freestyle";

   export const dynamic = "force-dynamic";
   export const POST = (request: Request) => freestyle.check(request);
   ```

   The browser comes to the first one signed out or not, and it answers both. The modules' servers call the last two without a session, so nothing may stand before them: no login guard, no check of the `Origin`, and both paths go in `allowWrites` of the service-status switch. Behind a guard everybody would be put out of every F after 8 hours, and nothing else would show why.
5. **The sign-in page** keeps `next` through a failed attempt and sends the person on to `localPath(next)` from the shipped file, never to `next` itself. `next` can be `/api/freestyle/enter?…`, which leads to another site: try that one in a browser, with the page's scripts on.
6. **The session cookie** is `SameSite=Lax`. With `Strict` people would have to sign in again at every F on another site.
7. **Ending sessions on purpose** ends the entries made from them: call `freestyle.signOut({ sessionId })` where a person signs out, and `freestyle.signOut({ userId })` where a password changes, an account is closed or an administrator ends somebody's sessions. When sessions have no id (signed tokens), pass `sessionId: null` in `enter` and use `{ userId }` everywhere. A session that only runs out calls nothing: people working in an F do not touch the main app for hours.
8. **A-01** shows, after the B and C groups, a group headed "Freestyle" with a tile for each of `await freestyle.appsFor(userId)`: code, name and a sign that it opens in a new tab. The group is left out while the person has none. The tile is a plain `<a href={app.href} target="_blank" rel="noopener">`. Its `href` is the module's entrance, never its home page, so that whoever presses it enters as themselves.
9. **A-02** gets a Freestyle part, for administrators only: the modules with their code, name and address, a field for the address of a new one, and for each a way to change its address and to take it off the menu (delete its `FreestyleApp` row). Adding calls `freestyle.add(address)`, which asks the module for its code and name; changing calls `freestyle.move(code, address)`. Show the message of the error either throws. In the rights of people or roles each F has one box, เข้าใช้ได้, and none for view, add, edit or delete: those are set in the F.

**Test**, against a stand-in module (a small server in the test that answers `GET /api/freestyle/about` with `{ "code": "F-01", "name": "…", "connected": true }`): an administrator adds it by its address; a person without the right sees no tile and gets 403 from `enter`; with the right they are sent to the stand-in with a ticket; a signed-out person signs in on the way; the ticket exchanges once; `check` answers `{ "active": false }` after signing out and after the right is taken away; both POSTs answer without a session.

**BUILD_NOTES** says how an administrator adds an F in A-02, and that the main app's server must reach the F's address and the F's server the main app's.
