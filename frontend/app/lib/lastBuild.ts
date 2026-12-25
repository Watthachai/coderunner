// What the idle console shows of a finished build (fitt-builder, 21 Dec 2026): its steps
// with the time each took, the kind of build, what it delivered. Worked out from the
// trace's summary (marks: when each step started), never its event stream.
//
// No runtime imports, so it runs under `node --test` without a bundler.
import type { TraceMark } from "./types";

export type StepState = "ok" | "failed" | "cancelled" | "todo" | "skipped";

export interface TraceStep {
  key: "files" | "claude" | "git" | "image" | "accept" | "ftc";
  label: string;
  state: StepState;
  detail: string;
  // How long the step took; null for one not reached and for FITTCORE (a moment).
  seconds: number | null;
}

// Only the trace fields these helpers read, so a test can pass a plain object.
export interface TraceSummary {
  outcome?: string;
  mode?: string;
  module_code?: string;
  image_ref?: string;
  commit_sha?: string;
  started_at?: string | null;
  finished_at?: string | null;
  marks?: TraceMark[];
  ftc_status?: string;
  ftc_http?: number;
}

const SETUP = new Set(["building", "repo", "pull", "materialize"]);

const ms = (iso?: string | null) => (iso ? new Date(iso).getTime() : NaN);

/** "4s", "5m", "1h 10m": a step's length, to the minute past one minute. */
export function spanLabel(seconds: number): string {
  if (seconds < 60) return `${Math.max(0, Math.round(seconds))}s`;
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`;
  const h = Math.floor(seconds / 3600);
  return `${h}h ${Math.floor((seconds - h * 3600) / 60)}m`;
}

/** The image's tag: "v18", a commit tag cut to 7, "" for no image. */
export function imageTag(ref?: string): string {
  if (!ref || ref.startsWith("branch:")) return "";
  const tag = ref.slice(ref.lastIndexOf(":") + 1);
  if (!tag || tag.includes("/")) return "";
  return /^[0-9a-f]{40}$/.test(tag) ? tag.slice(0, 7) : tag;
}

/** What a build left for the customer: its image, else its commit, else nothing. */
export function deliveredLabel(t: TraceSummary): string {
  if (t.outcome !== "done") return "nothing";
  const tag = imageTag(t.image_ref);
  if (tag) return `image ${tag}`;
  if (t.commit_sha) return `commit ${t.commit_sha.slice(0, 7)}`;
  return "nothing";
}

/** The chip naming what kind of build it was. */
export function buildKind(t: TraceSummary): { label: string; tone: "module" | "edit" | "fresh" } {
  if (t.module_code?.startsWith("F-")) return { label: `App ${t.module_code} ${t.mode === "edit" ? "updated" : "built"}`, tone: "module" };
  if (t.module_code) return { label: `Module ${t.module_code} added`, tone: "module" };
  if (t.mode === "edit") return { label: "Edit", tone: "edit" };
  return { label: "Fresh build", tone: "fresh" };
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const pad = (n: number) => String(n).padStart(2, "0");

/** "18:28" for today, "19 Dec 14:18" before, in the viewer's time. */
export function whenLabel(iso: string | null | undefined, nowMs: number): string {
  const t = ms(iso);
  if (Number.isNaN(t)) return "—";
  const d = new Date(t);
  const now = new Date(nowMs);
  const clock = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  const today = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
  return today ? clock : `${d.getDate()} ${MONTHS[d.getMonth()]} ${clock}`;
}

/**
 * The six steps of a finished build. Each step starts at a mark (files at the start,
 * claude after the last setup mark, git push at verify or git, image at docker,
 * acceptance at accept) and ends where the next reached step starts, the last at the
 * finish. A failed or cancelled build stops at its last reached step; the steps after it
 * were not reached. A released build that had no image or acceptance did not run them.
 */
export function traceSteps(t: TraceSummary): TraceStep[] {
  const marks = t.marks ?? [];
  if (marks.length === 0) return [];
  const first = (phases: string[]) => {
    const m = marks.find((mk) => phases.includes(mk.phase));
    return m ? ms(m.at) : NaN;
  };
  const setup = marks.filter((mk) => SETUP.has(mk.phase)).map((mk) => ms(mk.at));
  const startMs = Number.isNaN(ms(t.started_at)) ? ms(marks[0].at) : ms(t.started_at);
  const finishMs = Number.isNaN(ms(t.finished_at)) ? ms(marks[marks.length - 1].at) : ms(t.finished_at);
  const verifiedOnly = !Number.isNaN(first(["verify"])) && Number.isNaN(first(["git"]));

  const imgTag = imageTag(t.image_ref);
  const slots: { key: TraceStep["key"]; label: string; begin: number }[] = [
    { key: "files", label: "files", begin: startMs },
    { key: "claude", label: "claude", begin: setup.length ? Math.max(...setup) : startMs },
    { key: "git", label: "git push", begin: first(["verify", "git"]) },
    { key: "image", label: imgTag ? `image ${imgTag}` : "image", begin: first(["docker"]) },
    { key: "accept", label: "acceptance", begin: first(["accept"]) },
  ];
  const reached = slots.map((s) => !Number.isNaN(s.begin));
  const last = reached.lastIndexOf(true);
  const done = t.outcome === "done";

  const steps: TraceStep[] = slots.map((s, i) => {
    if (!reached[i]) {
      return done
        ? { key: s.key, label: s.label, state: "skipped", detail: "not run", seconds: null }
        : { key: s.key, label: s.label, state: "todo", detail: "—", seconds: null };
    }
    const next = slots.slice(i + 1).find((n, j) => reached[i + 1 + j]);
    const seconds = Math.max(0, Math.round(((next ? next.begin : finishMs) - s.begin) / 1000));
    let state: StepState = "ok";
    let label = s.label;
    if (i === last && !done) {
      state = t.outcome === "cancelled" ? "cancelled" : "failed";
      if (s.key === "git" && verifiedOnly) label = "verify";
    }
    return { key: s.key, label, state, detail: spanLabel(seconds), seconds };
  });

  steps.push(ftcStep(t, done));
  return steps;
}

function ftcStep(t: TraceSummary, done: boolean): TraceStep {
  const step = (state: StepState, detail: string): TraceStep => ({ key: "ftc", label: "FITTCORE", state, detail, seconds: null });
  if (!t.ftc_status) return done ? step("skipped", "not told") : step("todo", "—");
  const http = t.ftc_http ?? 0;
  if (http < 200 || http >= 300) return step("failed", `${t.ftc_status}: ${http ? `HTTP ${http}` : "not delivered"}`);
  if (t.ftc_status === "released") return step("ok", "released");
  return step(done ? "ok" : "todo", `told: ${t.ftc_status}`);
}
