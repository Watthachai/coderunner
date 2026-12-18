# App version (DV standard)

Required on every build and edit. CRN writes `app-version.json` at the repository root at every build:

```json
{
  "version": "6.12.1.0",
  "build": 43,
  "built_at": "2026-12-18T03:12:00Z"
}
```

- `version` is year.month.feature.function: the last digit of the year AD (2026 is 6), the month 1-12, then the feature and function numbers. DV names it in the build request; without one CRN keeps the previous build's.
- `build` is CRN's build number. `built_at` is when this build was made, in UTC.
- The file is CRN's. Never write or edit it, and never change `version` in package.json for it: DV checks package.json at every installation, and a four-part number is not semver.

Show it at the bottom of every page, the sign-in page too, small and unobtrusive, exactly in this form:

```
เวอร์ชัน 6.12.1.0 · build 43 · 18 ธ.ค. 69 10:12
```

The date is `built_at` in Asia/Bangkok: day, Thai short month, two-digit Buddhist year and 24-hour time, e.g. `new Intl.DateTimeFormat("th-TH", { timeZone: "Asia/Bangkok", day: "numeric", month: "short", year: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23" })`. Compute it on the server, so the page holds the line when it is served.

1. Import the file once, at build time, in one small module (for example `lib/app-version.ts`, or beside the app's other platform code such as `src/platform/`), using a relative path or the app's `@/` alias. Next.js reads JSON imports into the build, so the image needs nothing at run time.
2. Render the line from the root layout, so every page and every role has it. Keep it out of printed documents.
3. If the app showed a version before (package.json's version, a hard-coded build number, a build number read from the image tag or docker-compose, the time `next build` ran), replace it with this line so the screen shows one version, and update the app's tests of it.

The release check loads the page a visitor lands on (after any sign-in redirect) and refuses the build unless its text shows `เวอร์ชัน <version> · build <build>` from app-version.json.
