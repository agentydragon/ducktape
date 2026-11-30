import type { Event } from "./schema";

export type JsonObject = Record<string, unknown>;

type TranscriptBase = {
  id: string;
  events: Event[];
};

export type TranscriptMessage = TranscriptBase & {
  kind: "message";
  role: "user" | "assistant";
  text: string;
  originToolUseId?: string;
  parentToolUseId?: string;
};

export type TranscriptPeerMessage = TranscriptBase & {
  kind: "peer-message";
  messageUuid: string;
  from: string;
  name?: string;
  handback?: boolean;
  handbackNote?: string;
  text: string;
};

export type TranscriptPeerHold = TranscriptBase & {
  kind: "peer-hold";
  messageUuid: string;
  from: string;
  name?: string;
  state: "held" | "dropped";
  cause?: string;
  outcome?: string;
};

export type TranscriptToolStatus = "running" | "complete" | "error" | "denied" | "interrupted";

export type TranscriptToolImage = {
  data: string;
  mimeType: string;
};

export type TranscriptToolFilePreview = {
  path: string;
  contents: string;
};

export type TranscriptSubagentActivity = {
  latestToolName: string;
  toolCallCount: number;
  model?: string;
};

export type TranscriptToolCall = {
  id: string;
  toolUseId: string;
  name: string;
  input: unknown;
  parentToolUseId?: string;
  subagentActivity?: TranscriptSubagentActivity;
  result?: string;
  filePreview?: TranscriptToolFilePreview;
  outputImages?: TranscriptToolImage[];
  toolUseResult?: JsonObject;
  progress?: string;
  summary?: string;
  failed?: boolean;
  policyDenied?: boolean;
  status: TranscriptToolStatus;
  tasks: TranscriptActivity[];
  events: Event[];
};

export type TranscriptToolRun = TranscriptBase & {
  kind: "tool-run";
  tools: TranscriptToolCall[];
  status: TranscriptToolStatus;
  standalone: boolean;
  parentToolUseId?: string;
};

export type TranscriptActivity = TranscriptBase & {
  kind: "activity";
  taskId: string;
  title: string;
  detail?: string;
  status: string;
};

export type TranscriptThinking = TranscriptBase & {
  kind: "thinking";
  text: string;
};

export type TranscriptNarration = TranscriptBase & {
  kind: "narration";
  text: string;
};

export type TranscriptSummary = TranscriptBase & {
  kind: "summary";
  title: string;
  details: string[];
};

export type TranscriptContextUsage = TranscriptBase & {
  kind: "context";
  model: string;
  totalTokens: number;
  rawMaxTokens: number;
  percentage: number;
  categories: Array<{ name: string; tokens: number }>;
  mcpTools: Array<{ name: string; serverName: string; tokens: number }>;
  memoryFiles: Array<{ type: string; path: string; tokens: number }>;
  agents: Array<{ agentType: string; tokens: number }>;
};

export type TranscriptCodeStats = TranscriptBase & {
  kind: "stats";
  stats: JsonObject | null;
};

export type TranscriptPlanUsage = TranscriptBase & { kind: "usage" };
export type TranscriptSessionStatus = TranscriptBase & { kind: "status" };

export type TranscriptNotice = TranscriptBase & {
  kind: "notice";
  title: string;
  detail?: string;
};

export type TranscriptItem =
  | TranscriptMessage
  | TranscriptPeerMessage
  | TranscriptPeerHold
  | TranscriptToolRun
  | TranscriptActivity
  | TranscriptThinking
  | TranscriptNarration
  | TranscriptSummary
  | TranscriptContextUsage
  | TranscriptCodeStats
  | TranscriptPlanUsage
  | TranscriptSessionStatus
  | TranscriptNotice;

/** Claude Web consumes message-shaped records; Ducktape persists an API envelope. */
export type AdaptedSessionEvent = {
  sourceEvent: Event;
  type: string;
  payload: JsonObject;
};
