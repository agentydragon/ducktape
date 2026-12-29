/**
 * What a status looks like, wherever it is drawn: a session's, an Environment's or a binding's indicator in the page, and
 * a session's mark in the tab favicon and title. This is the only place that decides a status's icon and
 * color; mark_glyph.tsx and session_favicon.ts only draw what these tables say.
 */
import type { ComponentType } from "react";
import {
  BoldQuestionMark,
  IconAlertTriangle,
  IconArchive,
  IconCircleCheck,
  IconCircleX,
  IconClock,
  IconPlayerPause,
  IconPlayerPlay,
  IconPower,
} from "./icons";

import { RunningChevrons, StatusDot } from "./custom_mark_icons";

/** Each kind's meaning is on its row of `SESSION_STATUS_MARKS`. */
export type SessionStatusKind =
  | "running"
  | "idle"
  | "turn_error"
  | "stopped"
  | "suspended"
  | "failed"
  | "archived"
  | "unobserved"
  | "unknown"
  | "environment_down"
  | "pending"
  | "setting_up"
  | "blocked";

/** Each kind's meaning is on its row of `ENVIRONMENT_STATUS_MARKS`. */
export type EnvironmentStatusKind = "ready" | "pending" | "suspended" | "failed" | "gone";

/** Each kind's meaning is on its row of `BINDING_STATE_MARKS`. */
export type BindingStateKind = "ready" | "pending" | "refused";

/** An icon the page draws: a library icon, or one of custom_mark_icons.tsx, sized by the CSS around it. */
export type MarkIcon = ComponentType;

export interface StatusMark {
  readonly icon: MarkIcon;
  readonly color: string;
}

/** What the favicon hand-draws for a session's status; session_favicon.ts owns the art. */
export type FaviconShape = "dot" | "chevrons" | "alert" | "power" | "pause" | "archive" | "question";

// Mantine default-palette shades. Blue means live and waiting, for a session and an Environment alike, and
// reads apart from both green (a turn running) and gray (switched off or gone).
const GREEN = "#40c057"; // green-6
const BLUE = "#4dabf7"; // blue-4
const YELLOW = "#fab005"; // yellow-6
const RED = "#fa5252"; // red-6
const GRAY = "#868e96"; // gray-6

/**
 * A session's mark, plus what the surfaces that cannot draw `icon` use instead: the favicon's shape,
 * and the glyph its browser tab title leads with, where there is no color to draw with. The glyph is
 * a plain text character: ones a platform may draw as emoji (▶, ✕) would not follow the tab's text
 * color. Filled means live and hollow means not live.
 */
export interface SessionStatusMark extends StatusMark {
  readonly favicon: FaviconShape;
  readonly glyph: string;
}

export const SESSION_STATUS_MARKS: Record<SessionStatusKind, SessionStatusMark> = {
  // A turn is in flight.
  running: { icon: RunningChevrons, color: GREEN, favicon: "chevrons", glyph: "»" },
  // The harness is live and waiting for input.
  idle: { icon: StatusDot, color: BLUE, favicon: "dot", glyph: "●" },
  // As `idle`, but the last turn to complete ended in an error; the next clean one makes it `idle`.
  // Red like `failed`, but a triangle where that is a dot: a failed runner feed is the infrastructure, this
  // is what the last turn did. "!" is plain text, where ⚠ may be drawn as emoji.
  turn_error: { icon: IconAlertTriangle, color: RED, favicon: "alert", glyph: "!" },
  // The harness is down (shut down or lost), whether its runner feed is still attached or has ended.
  stopped: { icon: IconPower, color: GRAY, favicon: "power", glyph: "⏻" },
  // The owning Environment is suspended; the native Session and its history remain available.
  suspended: { icon: IconPlayerPause, color: GRAY, favicon: "pause", glyph: "Ⅱ" },
  // Session setup or harness attachment failed.
  failed: { icon: StatusDot, color: RED, favicon: "dot", glyph: "×" },
  // Archived, whatever its retained history says. An arrow onto a bar reads as filing away at tab-title size; box shapes read as a missing-glyph box
  // there.
  archived: { icon: IconArchive, color: GRAY, favicon: "archive", glyph: "↧" },
  unobserved: { icon: StatusDot, color: GRAY, favicon: "dot", glyph: "·" },
  unknown: { icon: BoldQuestionMark, color: YELLOW, favicon: "question", glyph: "?" },
  environment_down: { icon: StatusDot, color: GRAY, favicon: "dot", glyph: "○" },
  pending: { icon: StatusDot, color: YELLOW, favicon: "dot", glyph: "◷" },
  setting_up: { icon: StatusDot, color: YELLOW, favicon: "dot", glyph: "◷" },
  blocked: { icon: StatusDot, color: RED, favicon: "dot", glyph: "!" },
};

export const ENVIRONMENT_STATUS_MARKS: Record<EnvironmentStatusKind, StatusMark> = {
  // The Pod is up and can take sessions.
  ready: { icon: IconPlayerPlay, color: BLUE },
  // On its way: grants applying, no Pod yet, or Pod not ready.
  pending: { icon: IconClock, color: YELLOW },
  // Deliberately off.
  suspended: { icon: IconPlayerPause, color: GRAY },
  // A grant error or a failed Pod.
  failed: { icon: IconCircleX, color: RED },
  // Deleted, deleting, or a Pod that has ended.
  gone: { icon: IconCircleX, color: GRAY },
};

export const BINDING_STATE_MARKS: Record<BindingStateKind, StatusMark> = {
  // Every reader that has judged the binding accepts its current spec.
  ready: { icon: IconCircleCheck, color: GREEN },
  // No reader has judged the binding yet, or its spec has changed since they did.
  pending: { icon: IconClock, color: YELLOW },
  // A reader refuses the binding, or it names a PolicySet that is missing or refused.
  refused: { icon: IconCircleX, color: RED },
};
