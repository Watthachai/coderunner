# Freestyle modules (F-01, F-02, …)

Status: the owner approved the design document on 25 Dec 2026 (approach ก and its six
proposals). This spec is the Code Runner half of it. The FITT Builder half is that
repository's `docs/superpowers/specs/2026-12-25-freestyle-modules-design.md`.

## What it is

An F is an app of its own that the customer opens from the same menu as A, B and C. It has
its own repository, database, look and install. One thing joins it to the system: the main
app tells it who the person is and whether they may enter. B and C do not change.

Agreed with the owner:

1. An F opens in a new tab; the main app stays open.
2. A-02 sets only who may enter which F. Finer rights live in the F.
3. The main app's administrators are administrators of every F.
4. An administrator adds an F to the menu in A-02 by typing its address. The main app asks
   the F for its code and name. No rebuild of the main app.
5. Every F has one reserve administrator account, for when the main app is down.
6. Taking a right away, or signing out of the main app, reaches the F within 10 minutes.
   While the main app is down, people already in an F stay at most 8 hours.

| What happens | What the person sees |
|---|---|
| Opens the F's address directly | Signs in at the main app and comes back to the F |
| Has no right to F-01 | No tile, and the address does not let them in |
| The right is taken away while they work | Out of the F within 10 minutes |
| Signs out of the main app | Out of the F too, within 10 minutes |
| The main app is down | People in the F stay up to 8 hours, nobody new enters: they are told so on the F's own page, where the administrator goes in with the reserve account |

Not now: a system of F apps without B-01, people without an account in the main app, turning
a module already sent as B or C into an F, and an F exchanging data with other modules.

## Approaches to the sign-in

- **One-time ticket, exchanged server to server (chosen).** The browser carries a ticket that
  is good once, for a minute, for that F and that browser. The F's server exchanges it at the
  main app. Nothing secret has to be installed, only the main app's address, and the main app
  can end a person's access at any time because the F keeps asking.
- A token the main app signs with a shared secret. No call back, but every F needs the secret
  at install, a token cannot be taken back, and one leaked secret opens every F.
- A shared session cookie. Works only on one domain and hands each app the other's session.

## The entrance

Both sides are shipped files, tested against each other here. The app wires them.

```
F  GET  /api/freestyle/about     200 { code, name, connected }           connected: SYSTEM_URL is set
F  GET  /api/freestyle/start     303 main /api/freestyle/enter?app&state&challenge   (?to=/path to come back to)
M  GET  /api/freestyle/enter     303 F /api/freestyle/callback?ticket&state · sign-in page · 403 page
F  GET  /api/freestyle/callback  303 /path, signed in
M  POST /api/freestyle/exchange  { app, ticket, verifier } → 200 { user: { id, name, email, admin }, grant } · 403 { error: 'refused' }
M  POST /api/freestyle/check     { app, grant } → 200 { active: true, user } · 200 { active: false }
```

- **One way in.** The tile is a link to the F's `start` in a new tab, never to its home page:
  whoever presses it enters as themselves, even when the browser still holds somebody else's
  session in the F. The F's own guard sends a signed-out visitor to the same `start`.
- **The ticket** is random, stored hashed, good for 60 seconds, once, for that F, and for the
  browser that started: `start` keeps a random `state` and `verifier` in a short httpOnly
  cookie, sends only the verifier's hash, and the exchange needs the verifier.
- **Redirects.** `enter` goes only to the address saved in A-02. `callback` goes only to a path
  of the F itself. They are 303: a 307 would send a form on to the next address as a POST.
- **Only the browser itself is let through the entrance.** `start` and `enter` answer 406 to a
  request that does not ask for a page, and the F's guard asks `wayIn`, which sends only such a
  request to `start`; a call of the app's own gets 401 and its page reloads. Next.js fetches
  where a server action redirects to and shows what it found: without this rule, somebody who
  had just signed in at the main app was shown its sign-in page again.
- **The main app is asked before the person leaves the F.** `start` first calls `check`: with the
  main app down the person stays on a page of the F that says so, not on a dead address.
- **An address is changed on purpose.** Adding an F that is in the menu at another address is
  refused, or a site that claims to be F-01 would be told who people are. `move` does it, by code.
- **A lost cookie** (the F reached under another name than the saved one, a sign-in that took
  too long) starts again once, by itself; the second time the person sees why.
- **The grant** is what the F keeps in its session and shows to `check`. The F asks at most every
  5 minutes, before serving. A "no" ends the session. No answer, or anything that is not an
  answer, is not a "no": the person stays until 8 hours after the last "yes". The next question
  waits 30 seconds, for everybody when nothing answered at all, else for that person alone.
- **Signing out** of the main app ends the entries made from that session. A session that merely
  expires does not: a person working in an F does not touch the main app for hours.
- **People** are matched by the main app's user id only, never by e-mail: an e-mail match would
  hand the reserve administrator's account to whoever takes its address.
- **Cookies.** Browsers share cookies between ports of one machine, so every cookie an F sets
  starts with its code (`f01_`). Without that, entering an F signs the person out of the main app.
- **Without SYSTEM_URL** the F works with the reserve account alone, so the release check runs
  as it does for any app.

## Code Runner

- **Taking it in.** `F-NN` is a module code. An F's request is queued on the F's own project,
  whether or not B-01 was ever sent; the reply names the module, and `project_id` is the F's
  own. A request lists an F only when it is that F's own: anywhere else it is refused, so the
  main app's build is never told to build an F.
- **Building it.** The first build is a normal build with a note that it is an F. Sent again
  after it has built, it is an edit of its own repository with the new prototype under
  `incoming/f-01/`: an F holds the customer's data and accounts, and a normal build would
  start the repository and its migration history over. A project that built on its own before
  it became an F gets the entrance the same way.
- **`freestyle.json`** (code, name, system) at the F's repository root is CRN's file, written
  before the agent and put back after it, in every later build too. `about` answers from it,
  and its presence is what makes the release check try the entrance.
- **The skill** gets `references/freestyle-apps.md`, one section for each side, and the two
  helpers `assets/freestyle-app.mjs` and `assets/freestyle-main.mjs`. A new system has the
  Freestyle part of A-01 and A-02 from its first build; a system already delivered gets it
  when a change asks for it.
- **The release check** enters an F through a stand-in main app and refuses a build that does
  not let the person in, asks for a second sign-in, sends its own calls through the entrance,
  sets a cookie without its prefix, or never asks whether people may stay. For a main app that
  has the Freestyle part it checks that `exchange` and `check` answer without a session and
  while read-only: a guard in front of them would put everybody out of every F after 8 hours,
  and nothing else would show it.

## Left to the builder of each app

Where rights are stored, how the session is kept, how the pages look. The reference gives the
rules and a working example for the installed Next.js.
