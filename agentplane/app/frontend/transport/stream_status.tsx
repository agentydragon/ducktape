/**
 * Every live stream's connection in one place, and what the app shows of it.
 *
 * A stream that drops and comes back within seconds -- a network change, a server roll -- leaves its
 * page no worse off, and saying so on screen each time only teaches the reader to ignore it. So a
 * stream counts as degraded only once it has been off for `DEGRADED_AFTER_MS` without a break, and
 * the topbar shows a spinner for it; at `STALE_AFTER_MS` the spinner turns amber. A stream that is
 * connected but whose server-side source reports its watch unhealthy is stale at once, with the reason in
 * `stalled`. The spinner shows every such stream, with the details in its tooltip; content kept from one is
 * marked `LastSeen` (`ui/last_seen.tsx`) where it is shown. It also spins, dimmed, for changes in flight that
 * nothing on screen shows (`change_views.ts`), and lists them after the streams. The spinner is out of the topbar's
 * flow, so showing or hiding it never moves anything.
 */
import { Box, Loader, Tooltip } from "@mantine/core";
import { type JSX, useEffect, useState, useSyncExternalStore } from "react";

import { isoTime, timeAgo } from "../ui/format_time";
import type { StreamConnection } from "./stream_reader";
import { Listeners } from "./listeners";

export const DEGRADED_AFTER_MS = 5_000;
export const STALE_AFTER_MS = 60_000;

/** `current`: live, or off for less than `DEGRADED_AFTER_MS`. */
export type Standing = "current" | "degraded" | "stale";

export interface StreamStatus {
  /** What the indicator calls it: the page or panel the stream feeds. */
  name: string;
  connection: StreamConnection;
  /** Why the server says the stream's data is not moving though the connection is up, if it does. */
  stalled: string | null;
  standing: Standing;
}

function standingAt(connection: StreamConnection, stalled: string | null, now: number): Standing {
  if (stalled !== null) return "stale";
  if (connection.phase === "live") return "current";
  const off = now - connection.since;
  return off >= STALE_AFTER_MS ? "stale" : off >= DEGRADED_AFTER_MS ? "degraded" : "current";
}

export class StreamRegistry extends Listeners {
  /** The clock the thresholds are measured on, here and in `Placeholder` and `LastSeen`. The visual harness
   * sets it ahead of the frozen `Date` its captures run under, since a scene cannot wait out real seconds. */
  now: () => number = () => Date.now();
  readonly #streams = new Map<symbol, { name: string; connection: StreamConnection; stalled: string | null }>();
  #statuses: ReadonlyMap<symbol, StreamStatus> = new Map();
  #crossing: number | undefined;

  getStatuses = (): ReadonlyMap<symbol, StreamStatus> => this.#statuses;

  report(key: symbol, name: string, connection: StreamConnection, stalled: string | null): void {
    this.#streams.set(key, { name, connection, stalled });
    this.#derive();
  }

  remove(key: symbol): void {
    if (this.#streams.delete(key)) this.#derive();
  }

  /** Every stream's standing now, and a wake-up for the next threshold one of them crosses. A status
   * that has not changed stays the same object, so a reader of one stream renders only for it. */
  #derive(): void {
    window.clearTimeout(this.#crossing);
    const now = this.now();
    let next = Infinity;
    const statuses = new Map<symbol, StreamStatus>();
    for (const [key, { name, connection, stalled }] of this.#streams) {
      const standing = standingAt(connection, stalled, now);
      const previous = this.#statuses.get(key);
      statuses.set(
        key,
        previous?.name === name &&
          previous.connection === connection &&
          previous.stalled === stalled &&
          previous.standing === standing
          ? previous
          : { name, connection, stalled, standing }
      );
      if (connection.phase === "live") continue;
      for (const threshold of [DEGRADED_AFTER_MS, STALE_AFTER_MS]) {
        const until = connection.since + threshold - now;
        if (until > 0) next = Math.min(next, until);
      }
    }
    this.#statuses = statuses;
    if (next !== Infinity) this.#crossing = window.setTimeout(() => this.#derive(), next);
    this.notify();
  }
}

export const streamRegistry: StreamRegistry = new StreamRegistry();

/** Reports `connection` as the stream `name` for as long as the caller is mounted, or nothing while
 * it is null, and reads back what the registry has made of it. */
function useReported(
  name: string,
  connection: StreamConnection | null,
  stalled: string | null
): StreamStatus | undefined {
  const [key] = useState(() => Symbol(name));
  useEffect(() => {
    if (connection === null) streamRegistry.remove(key);
    else streamRegistry.report(key, name, connection, stalled);
  }, [key, name, connection, stalled]);
  useEffect(() => () => streamRegistry.remove(key), [key]);
  return useSyncExternalStore(streamRegistry.subscribe, () => streamRegistry.getStatuses().get(key));
}

/** What `reported` says of `connection`, or until the report lands, the connection as it stands now. */
function statusOf(
  reported: StreamStatus | undefined,
  name: string,
  connection: StreamConnection,
  stalled: string | null
): StreamStatus {
  return reported?.connection === connection && reported.stalled === stalled
    ? reported
    : { name, connection, stalled, standing: standingAt(connection, stalled, streamRegistry.now()) };
}

/** Reports `connection` as the stream `name` for as long as the caller is mounted, and reads back
 * how the stream stands. */
export function useStreamStatus(
  name: string,
  connection: StreamConnection,
  stalled: string | null = null
): StreamStatus {
  return statusOf(useReported(name, connection, stalled), name, connection, stalled);
}

/** As `useStreamStatus`, for a stream that may not exist: nothing while `connection` is null. */
export function useOptionalStreamStatus(name: string, connection: StreamConnection | null): StreamStatus | null {
  const reported = useReported(name, connection, null);
  return connection === null ? null : statusOf(reported, name, connection, null);
}

/** One line saying how a stream stands: its phase and since when, and why it is not current. */
export function streamDetail({ name, connection, stalled }: StreamStatus): string {
  const since = connection.since;
  const parts = [`${name}: ${connection.phase} since ${timeAgo(since, streamRegistry.now())} (${isoTime(since)})`];
  if (connection.phase === "reconnecting") {
    parts.push(`attempt ${connection.attempt}`);
    if (connection.lastError !== null) parts.push(connection.lastError);
  }
  if (stalled !== null) parts.push(`${stalled}; the server keeps retrying`);
  return parts.join(" · ");
}

/** A change the browser has sent and not yet heard back about: what it is (`label`), and since when (epoch
 * milliseconds). */
export interface ChangeInFlight {
  label: string;
  since: number;
}

/** Nothing while every stream is current and no change waits; otherwise a spinner, amber once a stream is stale,
 * whose tooltip names each stream that is not current, since when and why, then each change in `changes` and how long
 * it has run. Every stream retries by itself. */
export function ConnectionIndicator({ changes }: { changes: readonly ChangeInFlight[] }): JSX.Element | null {
  const statuses = useSyncExternalStore(streamRegistry.subscribe, streamRegistry.getStatuses);
  const affected = [...statuses.values()].filter((status) => status.standing !== "current");
  if (affected.length === 0 && changes.length === 0) return null;
  const standing = affected.some((status) => status.standing === "stale")
    ? "stale"
    : affected.length > 0
      ? "degraded"
      : "changing";
  const now = streamRegistry.now();
  const lines = [
    ...affected.map(streamDetail),
    ...changes.map(({ label, since }) => `${label} · ${timeAgo(since, now, { showDirection: false })}`),
  ];
  return (
    <Tooltip
      label={lines.map((line) => (
        <div key={line}>{line}</div>
      ))}
      multiline
      withArrow
      position="bottom"
      events={{ hover: true, focus: true, touch: true }}
    >
      <Box
        component="span"
        role="img"
        tabIndex={0}
        aria-label={lines.join("; ")}
        data-connection={standing}
        className="agentplane-connection-indicator"
      >
        <Loader size="xs" color={standing === "stale" ? "yellow" : "var(--mantine-color-dimmed)"} />
      </Box>
    </Tooltip>
  );
}
