"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import type { BuildingJob, BuildTrace, FeedEvent, ProjectRow } from "../lib/types";
import { crnFetch, jobCancelUrl } from "../lib/config";
import { useJobStream } from "../lib/useJobStream";
import { useTick } from "../lib/useTick";
import { formatElapsed, formatDuration, formatRelative } from "../lib/format";
import { claudeLabel } from "../lib/modelLabel";
import { PhasePipeline, phaseRank } from "./PhaseTrack";
import { BuildConsole } from "./BuildConsole";
import { buildKind, deliveredLabel, traceSteps, whenLabel } from "../lib/lastBuild";

// Derived readouts for the telemetry HUD, computed once per event batch.
interface Telemetry {
  rank: number; // furthest phase reached (PhaseTrack index)
  tools: number; // tool_call count
  files: number; // distinct file paths touched
  current: string; // latest tool_call, formatted (mono, one line)
  sessionId: string | null;
}

function oneLine(s: string): string {
  return s.replace(/\s+/g, " ").trim();
}

// Format the latest tool call for the "CURRENT" readout — the single action
// the agent is on right now, in shell/file vocabulary.
function currentAction(e: FeedEvent): string {
  const tool = e.tool ?? "tool";
  if (e.tool === "Bash") {
    // Traces saved before 13 Nov carry the command in file.
    const cmd = oneLine(e.text || e.file || "");
    return cmd ? `$ ${cmd}` : "bash";
  }
  if (e.file) return `${tool} ${e.file}`;
  const t = oneLine(e.text ?? "");
  return t ? `${tool} ${t}` : tool;
}

function readTelemetry(events: FeedEvent[]): Telemetry {
  let rank = 0;
  let tools = 0;
  let current = "";
  let sessionId: string | null = null;
  const files = new Set<string>();

  for (const e of events) {
    if (e.event === "build_phase" && e.phase) {
      rank = Math.max(rank, phaseRank(e.phase));
    } else if (e.event === "tool_call") {
      rank = Math.max(rank, 1); // Claude is working
      tools += 1;
      if (e.file && e.tool !== "Bash") files.add(e.file);
      current = currentAction(e);
    } else if (e.event === "assistant_text") {
      rank = Math.max(rank, 1);
    }
    if (e.session_id && !sessionId) sessionId = e.session_id;
  }

  return { rank, tools, files: files.size, current, sessionId };
}

function BuildingCard({ job, nowMs }: { job: BuildingJob; nowMs: number }) {
  const stream = useJobStream(job.project_id, job.build_no, { enabled: true });

  const tel = useMemo(() => readTelemetry(stream.events), [stream.events]);
  const terminal = stream.result !== null || stream.status === "closed";

  const streamPhase =
    terminal || stream.result !== null
      ? "done"
      : stream.status === "open"
        ? "live"
        : "connecting";

  const live = streamPhase === "live";

  // Cancel: two-click confirm (a build is expensive, so guard against misclicks).
  // First click arms; second POSTs the cancel. The dashboard poll drops this
  // card once the job's status flips away from 'building'.
  const [armed, setArmed] = useState(false);
  const [cancelling, setCancelling] = useState(false);

  async function onCancel() {
    if (cancelling) return;
    if (!armed) {
      setArmed(true);
      return;
    }
    setCancelling(true);
    try {
      const res = await crnFetch(jobCancelUrl(job.job_id), { method: "POST" });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
    } catch {
      // Reset so the operator can retry; the card stays until the poll updates.
      setCancelling(false);
      setArmed(false);
    }
  }

  return (
    <article className={`bc ${live ? "bc--live" : ""}`}>
      <div className="bc-scan" aria-hidden="true" />

      <header className="bc-head">
        <div className="bc-id">
          <span className="bc-eyebrow">now building</span>
          <span className="bc-proj">
            {job.project_name || job.project_id.slice(0, 8)}
          </span>
          <span className="bc-org">{job.org_name || "—"}</span>
        </div>
        <div className="bc-head-right">
          {job.claude_model ? (
            <span className="bc-build" title="Claude model · effort this build runs with">
              {claudeLabel(job.claude_model, job.claude_effort)}
            </span>
          ) : null}
          <span className="bc-build">build #{job.build_no}</span>
          <button
            type="button"
            className={`bc-cancel ${armed ? "bc-cancel--armed" : ""}`}
            onClick={onCancel}
            onBlur={() => !cancelling && setArmed(false)}
            disabled={cancelling || terminal}
            title="Cancel this build"
          >
            {cancelling ? "cancelling…" : armed ? "confirm?" : "cancel"}
          </button>
        </div>
      </header>

      {/* TELEMETRY HUD — live mission readouts. */}
      <div className="hud">
        <div className="hud-cell hud-cell--clock">
          <span className="hud-label">elapsed</span>
          <span className="hud-clock">
            {formatElapsed(job.started_at, nowMs)}
          </span>
        </div>
        <div className="hud-cell">
          <span className="hud-label">tools</span>
          <span className="hud-num">{tel.tools}</span>
        </div>
        <div className="hud-cell">
          <span className="hud-label">files</span>
          <span className="hud-num">{tel.files}</span>
        </div>
        <div className="hud-cell hud-cell--now">
          <span className="hud-label">current</span>
          <span className="hud-current" title={tel.current}>
            {tel.current || (live ? "thinking…" : "awaiting link")}
          </span>
        </div>
      </div>

      {/* Signature: the illuminated phase pipeline. */}
      <PhasePipeline current={tel.rank} done={terminal} />

      {/* Hero: the live Claude stream as a real terminal. */}
      <BuildConsole
        events={stream.events}
        sessionId={tel.sessionId}
        phase={streamPhase}
      />
    </article>
  );
}

// The idle console (fitt-builder, 21 Dec 2026): one line says the runner is idle, and the
// last finished build is what the panel shows — what it was, where its time went, what it
// cost and delivered — with the three before it underneath.
const PILL_TONE: Record<string, string> = {
  done: "var(--done)",
  failed: "var(--error)",
  cancelled: "var(--fg-dim)",
};

function OutcomePill({ outcome }: { outcome: string }) {
  const tone = PILL_TONE[outcome] ?? "var(--fg-dim)";
  return (
    <span className="lb-pill" style={{ color: tone }}>
      <i aria-hidden />
      {outcome}
    </span>
  );
}

function firstLine(s: string): string {
  return s.split("\n").find((l) => l.trim() !== "")?.trim() ?? "";
}

function LastBuildCard({ trace, name, nowMs }: { trace: BuildTrace; name: string; nowMs: number }) {
  const steps = traceSteps(trace);
  const kind = buildKind(trace);
  const done = trace.outcome === "done";
  const ended = trace.finished_at ?? trace.created_at;
  const model = claudeLabel(trace.claude_model, trace.claude_effort);
  const error = firstLine(trace.error_msg);
  const projectHref = `/projects/${trace.project_id}`;

  return (
    <article className={`lb${done ? "" : ` lb--${trace.outcome === "cancelled" ? "cancelled" : "failed"}`}`}>
      <div className="lb-row1">
        <span className="lb-eyebrow">last build</span>
        <OutcomePill outcome={trace.outcome} />
      </div>
      <div className="lb-proj">
        <span className="lb-name">{name}</span>
        <span className="lb-no">#{trace.build_no}</span>
      </div>
      <div className="lb-what">
        <span className={`lb-chip lb-chip--${kind.tone}`}>{kind.label}</span>
        <span>
          {done ? "finished" : "stopped"} {whenLabel(ended, nowMs)} · {formatRelative(ended, nowMs)}
        </span>
        <code>{trace.project_id.slice(0, 8)}</code>
      </div>

      {steps.length > 0 ? (
        <div className="lb-tl">
          <div className="lb-bar" aria-hidden>
            {steps.map((s) => (
              <span
                key={s.key}
                className={`lb-seg lb-seg--${s.state}`}
                style={s.seconds != null && s.seconds > 0 ? { flex: `${s.seconds} 1 8px` } : { flex: "0 0 8px" }}
              />
            ))}
          </div>
          <ol className="lb-steps">
            {steps.map((s, i) => (
              <li key={s.key} className={`lb-step lb-step--${s.state}`}>
                <i className="lb-n">{i + 1}</i>
                <b>{s.label}</b>
                <span>{s.detail}</span>
              </li>
            ))}
          </ol>
        </div>
      ) : null}

      {!done && error ? (
        <div className="lb-err">
          {error}
          <em>first line of the error · full output under Open log</em>
        </div>
      ) : null}

      <div className="lb-hud">
        <div>
          <span className="lb-hud-label">duration</span>
          <strong>{formatDuration(trace.started_at, trace.finished_at)}</strong>
        </div>
        <div>
          <span className="lb-hud-label">cost</span>
          <strong>${trace.cost_usd.toFixed(2)}</strong>
        </div>
        <div>
          <span className="lb-hud-label">model</span>
          <strong>{model || "—"}</strong>
        </div>
        <div>
          <span className="lb-hud-label">delivered</span>
          <strong>{deliveredLabel(trace)}</strong>
        </div>
      </div>

      <div className="lb-foot">
        <code>
          {trace.commit_sha
            ? `commit ${trace.commit_sha.slice(0, 7)}${trace.branch ? ` → ${trace.branch}` : ""}`
            : "no commit"}
        </code>
        {done ? (
          <Link className="lb-btn lb-btn--go" href={projectHref}>
            open project
          </Link>
        ) : (
          <Link className="lb-btn lb-btn--log" href={`${projectHref}#build-history`}>
            open log
          </Link>
        )}
      </div>
    </article>
  );
}

function IdleConsole({
  queued,
  traces,
  names,
  nowMs,
}: {
  queued: number;
  traces: BuildTrace[];
  names: Map<string, string>;
  nowMs: number;
}) {
  const [last, ...earlier] = traces;
  const nameOf = (t: BuildTrace) => names.get(t.project_id) || t.project_id.slice(0, 8);

  return (
    <div className="lb-idle">
      <p className="lb-status">
        <span className="lb-status-dot" aria-hidden />
        <b>Idle</b>
        <span>
          {queued > 0
            ? `— ${queued} ${queued === 1 ? "build" : "builds"} waiting in the queue`
            : "— queue empty, ready for the next build or edit request"}
        </span>
      </p>

      {last ? <LastBuildCard trace={last} name={nameOf(last)} nowMs={nowMs} /> : null}

      {earlier.length > 0 ? (
        <div className="lb-earlier">
          <span className="lb-eyebrow">earlier</span>
          {earlier.map((t) => (
            <Link key={t.job_id} className="lb-er" href={`/projects/${t.project_id}#build-history`}>
              <span className="lb-er-name">
                {nameOf(t)}
                <small>#{t.build_no}</small>
              </span>
              <span>
                <OutcomePill outcome={t.outcome} />
              </span>
              <span className="lb-er-when">{whenLabel(t.finished_at ?? t.created_at, nowMs)}</span>
              <span className="lb-er-cost">${t.cost_usd.toFixed(2)}</span>
            </Link>
          ))}
        </div>
      ) : null}
    </div>
  );
}

export function NowBuilding({
  building,
  queued,
  traces = [],
  projects = [],
}: {
  building: BuildingJob[];
  queued: number;
  // The latest finished builds, newest first: the first is the idle console's card.
  traces?: BuildTrace[];
  projects?: ProjectRow[];
}) {
  const nowMs = useTick(1000);
  const names = useMemo(() => new Map(projects.map((p) => [p.id, p.name])), [projects]);

  return (
    <section className="panel panel--hero">
      <header className="panel-head">
        <h2>Now building</h2>
        <span className="panel-meta">{building.length} active</span>
      </header>

      {building.length === 0 ? (
        <IdleConsole queued={queued} traces={traces} names={names} nowMs={nowMs} />
      ) : (
        <div className="bc-list">
          {building.map((j) => (
            <BuildingCard key={j.job_id} job={j} nowMs={nowMs} />
          ))}
        </div>
      )}
    </section>
  );
}
