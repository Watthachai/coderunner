// Runs under Node's own test runner: node --test app/lib/lastBuild.test.ts
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildKind, deliveredLabel, imageTag, spanLabel, traceSteps, whenLabel } from "./lastBuild.ts";

const at = (hms: string) => `2026-12-20T${hms}Z`;

// NTC #18 (job 4b4cb5b6), as its trace holds it.
const build18 = {
  outcome: "done",
  mode: "edit",
  module_code: "B-02",
  image_ref: "172.168.1.234:5050/fitt/ftcdv-uat/crn-demo-ntc-film-job-efa0ff04:v18",
  commit_sha: "58d68f36be0000000000000000000000000000",
  started_at: at("10:01:15"),
  finished_at: at("11:28:35"),
  marks: [
    { phase: "building", at: at("10:01:15") },
    { phase: "repo", at: at("10:01:15") },
    { phase: "pull", at: at("10:01:17") },
    { phase: "materialize", at: at("10:01:19") },
    { phase: "verify", at: at("11:11:49") },
    { phase: "git", at: at("11:16:31") },
    { phase: "push", at: at("11:16:31") },
    { phase: "docker", at: at("11:16:37") },
    { phase: "push", at: at("11:18:07") },
    { phase: "accept", at: at("11:18:30") },
  ],
  ftc_status: "released",
  ftc_http: 200,
  ftc_sent_at: at("11:28:36"),
};

test("a released build: six steps, each as long as it took", () => {
  const steps = traceSteps(build18);
  assert.deepEqual(
    steps.map((s) => [s.label, s.state, s.detail]),
    [
      ["files", "ok", "4s"],
      ["claude", "ok", "1h 10m"],
      ["git push", "ok", "5m"],
      ["image v18", "ok", "2m"],
      ["acceptance", "ok", "10m"],
      ["FITTCORE", "ok", "released"],
    ],
  );
  assert.deepEqual(steps.map((s) => s.seconds), [4, 4230, 288, 113, 605, null]);
});

test("a build that failed its release check: verify in red, the rest not reached", () => {
  const steps = traceSteps({
    outcome: "failed",
    mode: "build",
    started_at: at("10:00:00"),
    finished_at: at("11:24:00"),
    marks: [
      { phase: "building", at: at("10:00:00") },
      { phase: "materialize", at: at("10:00:05") },
      { phase: "verify", at: at("11:17:00") },
    ],
    ftc_status: "failed",
    ftc_http: 200,
  });
  assert.deepEqual(
    steps.map((s) => [s.label, s.state, s.detail]),
    [
      ["files", "ok", "5s"],
      ["claude", "ok", "1h 16m"],
      ["verify", "failed", "7m"],
      ["image", "todo", "—"],
      ["acceptance", "todo", "—"],
      ["FITTCORE", "todo", "told: failed"],
    ],
  );
});

test("a build cancelled in the agent, and one FTC DV refused", () => {
  const cancelled = traceSteps({
    outcome: "cancelled",
    started_at: at("10:00:00"),
    finished_at: at("10:20:00"),
    marks: [{ phase: "pull", at: at("10:00:02") }],
  });
  assert.deepEqual(cancelled.map((s) => s.state), ["ok", "cancelled", "todo", "todo", "todo", "todo"]);
  assert.equal(cancelled[5].detail, "—");

  const refused = traceSteps({ ...build18, ftc_http: 409 });
  assert.deepEqual([refused[5].state, refused[5].detail], ["failed", "released: HTTP 409"]);
  const lost = traceSteps({ ...build18, ftc_http: 0 });
  assert.deepEqual([lost[5].state, lost[5].detail], ["failed", "released: not delivered"]);
});

test("a released build without an image or acceptance names those steps as not run", () => {
  const steps = traceSteps({
    outcome: "done",
    started_at: at("10:00:00"),
    finished_at: at("10:30:00"),
    marks: [
      { phase: "pull", at: at("10:00:02") },
      { phase: "verify", at: at("10:25:00") },
      { phase: "git", at: at("10:29:00") },
    ],
  });
  assert.deepEqual(
    steps.map((s) => [s.label, s.state, s.detail]),
    [
      ["files", "ok", "2s"],
      ["claude", "ok", "25m"],
      ["git push", "ok", "5m"],
      ["image", "skipped", "not run"],
      ["acceptance", "skipped", "not run"],
      ["FITTCORE", "skipped", "not told"],
    ],
  );
});

test("a trace with no steps recorded gives no timeline", () => {
  assert.deepEqual(traceSteps({ outcome: "done", marks: [] }), []);
  assert.deepEqual(traceSteps({ outcome: "done" }), []);
});

test("the kind of build, what it delivered and short times", () => {
  assert.deepEqual(buildKind(build18), { label: "Module B-02 added", tone: "module" });
  // An F module is an app of its own: nothing is added to the system's app.
  assert.deepEqual(buildKind({ mode: "build", module_code: "F-01" }), { label: "App F-01 built", tone: "module" });
  assert.deepEqual(buildKind({ mode: "edit", module_code: "F-01" }), { label: "App F-01 updated", tone: "module" });
  assert.deepEqual(buildKind({ mode: "edit" }), { label: "Edit", tone: "edit" });
  assert.deepEqual(buildKind({ mode: "build" }), { label: "Fresh build", tone: "fresh" });

  assert.equal(imageTag(build18.image_ref), "v18");
  assert.equal(imageTag("reg/fitt/warehouse:4d1c2e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d"), "4d1c2e9");
  assert.equal(imageTag("branch:crn/app-1234"), "");
  assert.equal(imageTag(""), "");

  assert.equal(deliveredLabel(build18), "image v18");
  assert.equal(deliveredLabel({ ...build18, outcome: "failed" }), "nothing");
  assert.equal(deliveredLabel({ outcome: "done", image_ref: "branch:crn/x", commit_sha: "58d68f36be" }), "commit 58d68f3");
  assert.equal(deliveredLabel({ outcome: "done" }), "nothing");

  assert.equal(spanLabel(4), "4s");
  assert.equal(spanLabel(59), "59s");
  assert.equal(spanLabel(60), "1m");
  assert.equal(spanLabel(288), "5m");
  assert.equal(spanLabel(4230), "1h 10m");

  const now = new Date("2026-12-21T09:30:00+07:00").getTime();
  assert.equal(whenLabel("2026-12-21T01:28:00Z", now), "08:28");
  assert.equal(whenLabel("2026-12-19T07:18:00Z", now), "19 Dec 14:18");
});
