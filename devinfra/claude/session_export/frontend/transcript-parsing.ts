import type { Event } from "./schema";
import type {
  JsonObject,
  TranscriptContextUsage,
  TranscriptToolCall,
  TranscriptToolFilePreview,
  TranscriptToolImage,
  TranscriptToolStatus,
} from "./transcript-items";

export function object(value: unknown): JsonObject | null {
  return typeof value === "object" && value !== null && !Array.isArray(value) ? (value as JsonObject) : null;
}

export function string(value: unknown): string | null {
  return typeof value === "string" && value.trim() !== "" ? value : null;
}

export function safePeerLabel(value: unknown): string | null {
  const label = string(value);
  if (label === null) return null;
  const normalized = label.replace(/[\p{C}\p{Z}]+/gu, " ").trim();
  if (!/[\p{L}\p{N}\p{P}\p{S}]/u.test(normalized)) return null;
  const characters = Array.from(normalized);
  return characters.length > 64 ? `${characters.slice(0, 63).join("")}…` : normalized;
}

export type PeerHoldState = "held" | "released" | "dropped";

export type DecodedPeerHold = {
  messageUuid: string;
  from: string;
  name?: string;
  state: PeerHoldState;
  cause?: string;
  outcome?: string;
};

export function decodePeerHold(payload: JsonObject): DecodedPeerHold | null {
  if (payload.type !== "system" || payload.subtype !== "peer_message_hold") return null;
  const messageUuid = string(payload.message_uuid);
  const state = string(payload.state);
  if (messageUuid === null || (state !== "held" && state !== "released" && state !== "dropped")) return null;
  const from = safePeerLabel(payload.from);
  if (state === "held" && from === null) return null;
  const cause = string(payload.cause);
  const outcome = string(payload.outcome);
  const validCode = (code: string | null): string | undefined =>
    code !== null && /^[a-z][a-z-]{0,40}$/.test(code) ? code : undefined;
  const name = safePeerLabel(payload.from_name);
  const causeCode = validCode(cause);
  const outcomeCode = validCode(outcome);
  return {
    messageUuid,
    from: from ?? "",
    ...(name === null ? {} : { name }),
    state,
    ...(causeCode === undefined ? {} : { cause: causeCode }),
    ...(outcomeCode === undefined ? {} : { outcome: outcomeCode }),
  };
}

export function textFrom(value: unknown, depth = 0): string | null {
  if (typeof value === "string") return value.trim() === "" ? null : value;
  if (depth >= 5) return null;
  if (Array.isArray(value)) {
    const parts = value.map((part) => textFrom(part, depth + 1)).filter((part): part is string => part !== null);
    return parts.length === 0 ? null : parts.join("\n");
  }
  const record = object(value);
  if (record === null) return null;
  for (const key of ["text", "content", "message", "output", "summary", "description"]) {
    if (record[key] !== undefined) {
      const result = textFrom(record[key], depth + 1);
      if (result !== null) return result;
    }
  }
  return null;
}

export type TranscriptToolResultContent = {
  text: string | null;
  images: TranscriptToolImage[];
};

export function toolResultContent(value: unknown): TranscriptToolResultContent {
  if (typeof value === "string") return { text: string(value), images: [] };
  if (!Array.isArray(value)) return { text: null, images: [] };

  const text: string[] = [];
  const images: TranscriptToolImage[] = [];
  for (const part of value) {
    const block = object(part);
    if (block?.type === "text") {
      const blockText = string(block.text);
      if (blockText !== null) text.push(blockText);
    } else if (block?.type === "image") {
      const source = object(block.source);
      const data = string(source?.data) ?? string(block.data);
      const mimeType = string(source?.media_type) ?? string(block.mimeType) ?? "image/png";
      if (data !== null && /^image\/[a-z0-9.+-]+$/i.test(mimeType)) images.push({ data, mimeType });
    }
  }
  return { text: text.length === 0 ? null : text.join("\n"), images };
}

const READ_LINE_NUMBER_PREFIX = /^ *\d+(?:[:|] ?|\u2192|\t)/;

export function readFilePreview(
  tool: TranscriptToolCall,
  output: string | null,
  failed: boolean
): TranscriptToolFilePreview | null {
  if (tool.name !== "Read" || output === null || output === "" || failed) return null;
  const path = string(object(tool.input)?.file_path) ?? "file";
  const withoutReminder = output.replace(/\n<system-reminder>[\s\S]*$/, "");
  const withoutTrailingNewlines = withoutReminder.replace(/\n+$/, "");
  const lines = withoutTrailingNewlines.split("\n");
  const hasOnlyNumberedLines = lines.every((line) => line === "" || READ_LINE_NUMBER_PREFIX.test(line));
  const contents = hasOnlyNumberedLines
    ? lines.map((line) => line.replace(READ_LINE_NUMBER_PREFIX, "")).join("\n")
    : withoutTrailingNewlines;
  return { path, contents };
}

export function eventId(event: Event): string {
  return event.event_id || event.sequence_num;
}

export function sequenceOrder(left: Event, right: Event): number {
  try {
    const a = BigInt(left.sequence_num);
    const b = BigInt(right.sequence_num);
    return a < b ? -1 : a > b ? 1 : 0;
  } catch {
    return left.sequence_num.localeCompare(right.sequence_num);
  }
}

export function contentBlocks(payload: JsonObject): unknown[] {
  const message = object(payload.message);
  const content = message?.content ?? payload.content;
  if (Array.isArray(content)) return content;
  return typeof content === "string" ? [{ type: "text", text: content }] : [];
}

export function statusText(value: unknown, fallback: string): string {
  const status = string(value);
  if (status === null) return fallback;
  return status.replaceAll("_", " ");
}

export function usageDetails(payload: JsonObject): string[] {
  const usage = object(payload.usage) ?? {};
  const details: string[] = [];
  const totalTokens = usage.total_tokens ?? payload.total_tokens;
  if (typeof totalTokens === "number") details.push(`${totalTokens.toLocaleString()} tokens`);
  const cost = payload.total_cost_usd ?? payload.cost_usd;
  if (typeof cost === "number") details.push(`$${cost.toFixed(4)}`);
  const duration = payload.duration_ms;
  if (typeof duration === "number") details.push(`${(duration / 1000).toFixed(1)} seconds`);
  return details;
}

export function parseTokenCount(value: string | undefined): number | null {
  if (value === undefined) return null;
  const match = /^([\d.]+)\s*([km])?$/i.exec(value.trim());
  if (match === null) return null;
  const amount = Number.parseFloat(match[1] ?? "");
  const unit = match[2]?.toLowerCase();
  if (!Number.isFinite(amount)) return null;
  return Math.round(amount * (unit === "m" ? 1_000_000 : unit === "k" ? 1_000 : 1));
}

export function contextTable(text: string, heading: string): string[][] {
  const escapedHeading = heading.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const section = new RegExp(`### ${escapedHeading}\\s*([\\s\\S]*?)(?=\\n### |\\n## |$)`).exec(text)?.[1];
  if (section === undefined) return [];
  return section
    .split(/\r?\n/)
    .filter((line) => line.trimStart().startsWith("|") && !/^\|[-\s|:]+\|$/.test(line.trim()))
    .slice(1)
    .map((line) =>
      line
        .split("|")
        .slice(1, -1)
        .map((cell) => cell.trim())
    );
}

export function parseContextUsage(text: string): Omit<TranscriptContextUsage, "id" | "events" | "kind"> | null {
  if (!text.startsWith("## Context Usage")) return null;
  const model = /\*\*Model:\*\*\s*(.+?)\s*$/m.exec(text)?.[1]?.trim();
  const tokenMatch = /\*\*Tokens:\*\*\s*(\S+)\s*\/\s*(\S+)\s*\((\d+)%\)/.exec(text);
  const totalTokens = parseTokenCount(tokenMatch?.[1]);
  const rawMaxTokens = parseTokenCount(tokenMatch?.[2]);
  const percentage = Number.parseInt(tokenMatch?.[3] ?? "", 10);
  if (
    model === undefined ||
    totalTokens === null ||
    rawMaxTokens === null ||
    rawMaxTokens === 0 ||
    !Number.isFinite(percentage)
  )
    return null;

  const rows = (heading: string): Array<{ name: string; tokens: number }> =>
    contextTable(text, heading).flatMap((cells) => {
      const name = cells[0];
      const tokens = parseTokenCount(cells.at(-1));
      return name === undefined || tokens === null ? [] : [{ name, tokens }];
    });
  const mcpTools = contextTable(text, "MCP Tools").flatMap((cells) => {
    const [name, serverName] = cells;
    const tokens = parseTokenCount(cells.at(-1));
    return name === undefined || serverName === undefined || tokens === null ? [] : [{ name, serverName, tokens }];
  });
  const memoryFiles = contextTable(text, "Memory Files").flatMap((cells) => {
    const [type, path] = cells;
    const tokens = parseTokenCount(cells.at(-1));
    return type === undefined || path === undefined || tokens === null ? [] : [{ type, path, tokens }];
  });
  const agents = contextTable(text, "Custom Agents").flatMap((cells) => {
    const [agentType] = cells;
    const tokens = parseTokenCount(cells.at(-1));
    return agentType === undefined || tokens === null ? [] : [{ agentType, tokens }];
  });
  return {
    model,
    totalTokens,
    rawMaxTokens,
    percentage,
    categories: rows("Estimated usage by category"),
    mcpTools,
    memoryFiles,
    agents,
  };
}

export type ParsedCodeStats = { kind: "none" } | { kind: "loading" } | { kind: "data"; stats: JsonObject };

export function parseCodeStats(text: string): ParsedCodeStats {
  const raw = /<code-stats>([\s\S]*?)<\/code-stats>/.exec(text)?.[1]?.trim();
  if (raw === undefined) return { kind: "none" };
  if (raw === "") return { kind: "loading" };
  try {
    const stats = object(JSON.parse(raw));
    return stats === null || !Array.isArray(stats.dailyActivity) ? { kind: "none" } : { kind: "data", stats };
  } catch {
    return { kind: "none" };
  }
}

export function localCommandOutput(payload: JsonObject): string | null {
  const content = string(payload.content);
  if (content === null) return null;
  const stdout = /<local-command-stdout>([\s\S]*?)<\/local-command-stdout>/.exec(content)?.[1]?.trim() ?? "";
  const stderr = /<local-command-stderr>([\s\S]*?)<\/local-command-stderr>/.exec(content)?.[1]?.trim() ?? "";
  return stderr || stdout || null;
}

export const STANDALONE_TOOLS: Set<string> = new Set([
  "AskUserQuestion",
  "ExitPlanMode",
  "Workflow",
  "Artifact",
  "ReportFindings",
  "ClaudeDesign",
  "SendUserMessage",
  "SendUserFile",
]);

export function addEvent(events: Event[], event: Event): void {
  if (!events.some((previous) => previous.event_id === event.event_id)) events.push(event);
}

export function aggregateStatus(tools: TranscriptToolCall[]): TranscriptToolStatus {
  if (tools.some((tool) => tool.status === "running")) return "running";
  if (tools.some((tool) => tool.status === "error")) return "error";
  if (tools.some((tool) => tool.status === "denied")) return "denied";
  if (tools.some((tool) => tool.status === "interrupted")) return "interrupted";
  return "complete";
}

export function sendToolMessage(tool: TranscriptToolCall): string | null {
  if ((tool.name !== "SendUserMessage" && tool.name !== "SendUserFile") || tool.status !== "complete") return null;
  if (tool.failed || tool.policyDenied) return null;
  const input = object(tool.input) ?? {};
  return string(input.message) ?? string(input.caption) ?? null;
}

/**
 * Adapt Ducktape's lossless event envelope into transcript rows. Tool calls are
 * grouped when adjacent in one assistant content list; results, progress, task
 * updates and policy denials are correlated back to those calls. Peer-origin
 * messages and hold transitions are joined by message UUID. This follows the
 * extracted Claude Web fold boundary while keeping Ducktape's original events
 * attached for inspection.
 */
