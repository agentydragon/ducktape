import { durationMs, timestampDate } from "@bufbuild/protobuf/wkt";

import type { AutosuspendBlocker } from "../../proto/environment_lifecycle_pb";
import {
  EnvironmentPhase,
  type EnvironmentDescriptor,
} from "../../controlplane/environments/api/environment_service_pb";

import { environmentReady, environmentStarting, environmentSuspended } from "../environments/environment_status";

export interface AutosuspendHint {
  text: string;
  deadline: string | null;
  blockers?: AutosuspendBlocker[];
}

const SECONDS_PER_MINUTE = 60;

export const AUTOSUSPEND_BLOCKER_LABELS: Record<string, string> = {
  ActiveTurn: "Turn running",
  PendingCommand: "Command pending",
  Setup: "Setup running",
  Activation: "Session starting",
  Admission: "Command being admitted",
  ExecutorRelay: "Executor connected",
};

function compactDuration(seconds: number): string {
  const minutes = Math.ceil(seconds / SECONDS_PER_MINUTE);
  const days = Math.floor(minutes / (24 * 60));
  const remainingHours = Math.floor((minutes % (24 * 60)) / 60);
  const hours = Math.floor(minutes / 60);
  const remainingMinutes = minutes % 60;
  if (days > 0) {
    const parts = [`${days}d`];
    if (remainingHours > 0) parts.push(`${remainingHours}h`);
    if (remainingMinutes > 0) parts.push(`${remainingMinutes}m`);
    return parts.join(" ");
  }
  if (hours === 0) return `${minutes}m`;
  return remainingMinutes === 0 ? `${hours}h` : `${hours}h ${remainingMinutes}m`;
}

/** The environment inventory is authoritative for this hint; stale snapshots cannot tell the reader when it will act. */
export function autosuspendHint(
  environment: EnvironmentDescriptor | undefined,
  fresh: boolean,
  now: number
): AutosuspendHint | null {
  if (!environment) return null;
  if (!fresh) return { text: "Autosuspend timing unavailable", deadline: null };

  if (environment.observedState?.phase === EnvironmentPhase.SUSPENDING) {
    return {
      text: `Environment ${environment.observedState?.suspendedBy === "Idle" ? "suspending (idle)" : "suspending"}`,
      deadline: null,
    };
  }
  if (environmentSuspended(environment)) {
    const reason =
      environment.observedState?.suspendedBy === "Idle"
        ? " (idle)"
        : environment.observedState?.suspendedBy === "Requested"
          ? " (on request)"
          : "";
    return { text: `Environment suspended${reason}`, deadline: null };
  }

  const duration = environment.configuration?.idleSuspendAfter;
  if (duration === undefined) return { text: "Autosuspend off", deadline: null };
  const suspendAfter = durationMs(duration) / 1000;
  if (!Number.isFinite(suspendAfter) || suspendAfter < 60) {
    return { text: "Autosuspend timing unavailable", deadline: null };
  }

  const timestamp = environment.observedState?.idleSuspendAt;
  if (environment.observedState?.phase === EnvironmentPhase.RUNNING) {
    const blockers = environment.observedState?.autosuspendBlockers ?? [];
    const first = blockers[0];
    if (first) {
      const more = blockers.length > 1 ? ` · +${blockers.length - 1}` : "";
      return {
        text: `Autosuspend waiting: ${AUTOSUSPEND_BLOCKER_LABELS[first.reason] ?? first.reason}${more}`,
        deadline: null,
        blockers,
      };
    }
  }

  if (environmentStarting(environment)) return { text: "Autosuspend waiting: Environment starting", deadline: null };
  if (environment.observedState?.phase !== EnvironmentPhase.RUNNING || !environmentReady(environment)) {
    return { text: "Autosuspend timing unavailable", deadline: null };
  }
  if (timestamp === undefined) {
    return { text: `Autosuspend after ${compactDuration(suspendAfter)} idle`, deadline: null };
  }

  const deadlineDate = timestampDate(timestamp);
  const deadlineMs = deadlineDate.getTime();
  if (!Number.isFinite(deadlineMs)) return { text: "Autosuspend timing unavailable", deadline: null };
  const deadline = deadlineDate.toISOString();
  if (deadlineMs <= now) return { text: "Autosuspend pending", deadline };

  return { text: `Environment autosuspends in ~${compactDuration((deadlineMs - now) / 1000)}`, deadline };
}
