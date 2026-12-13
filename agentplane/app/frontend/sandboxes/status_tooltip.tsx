import { type JSX, useEffect, useRef, useState } from "react";
import { Anchor, Popover, Stack, Text } from "@mantine/core";
import { ResourcePreview, useResourceWarnings, warningPresentation } from "./resources";
import { IconBadge, IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { SANDBOX_STATUS_MARKS } from "../ui/status_mark";
import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import { sandboxPreviewDetail, sandboxSummary } from "./sandbox_status";

/** Hover previews status; clicking keeps it open for selection and copying. */
export function SandboxStatusTrigger({
  sandbox,
  className,
  stale = false,
}: {
  sandbox: EnvironmentDescriptor;
  className?: string;
  stale?: boolean;
}): JSX.Element {
  const [mode, setMode] = useState<"hover" | "activated" | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const summary = sandboxSummary(sandbox);
  const detail = sandboxPreviewDetail(sandbox);
  const warnings = useResourceWarnings().get(sandbox.target?.uid ?? "") ?? [];
  const presentations = warnings.map(({ warning, stale }) => {
    const { Icon, text } = warningPresentation(warning.reason);
    return { Icon, text: stale ? "Last seen: " + text : text, stale };
  });
  const reasons = [...new Set(presentations.map(({ text }) => text))];
  const icons = new Map(presentations.map(({ Icon, text }) => [Icon, text]));
  const leave = () => {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setMode((current) => (current === "hover" ? null : current)), 250);
  };
  const dismiss = () => {
    window.clearTimeout(timer.current);
    setMode(null);
  };
  return (
    <Popover
      opened={mode !== null}
      onDismiss={dismiss}
      position="bottom"
      trapFocus={mode === "activated"}
      returnFocus={mode === "activated"}
      middlewares={{ flip: true, shift: { padding: 8 } }}
    >
      <Popover.Target>
        <button
          type="button"
          className={className}
          data-status={summary.kind}
          aria-label={[`Sandbox status: ${stale ? "Last seen: " : ""}${summary.label}`, ...reasons].join(" · ")}
          aria-expanded={mode !== null}
          onPointerEnter={(event) => {
            if (event.pointerType !== "mouse") return;
            window.clearTimeout(timer.current);
            setMode((current) => current ?? "hover");
          }}
          onPointerLeave={leave}
          onClick={(event) => {
            event.stopPropagation();
            window.clearTimeout(timer.current);
            setMode((current) => (current === "activated" ? null : "activated"));
          }}
          style={{
            display: "inline-flex",
            flexShrink: 0,
            alignItems: "flex-start",
            padding: 0,
            border: 0,
            background: "none",
            cursor: "pointer",
          }}
        >
          <IconWithBadges
            lowerEnd={
              icons.size > 0 && (
                <IconBadge
                  style={{
                    color: "var(--mantine-color-red-6)",
                    opacity: presentations.every((p) => p.stale) ? 0.55 : undefined,
                  }}
                >
                  {Array.from(icons, ([Icon, label]) => (
                    <Icon key={label} size={11} role="img" aria-label={label} />
                  ))}
                </IconBadge>
              )
            }
          >
            <span style={{ opacity: stale ? 0.5 : undefined, display: "inline-flex" }}>
              <MarkGlyph mark={SANDBOX_STATUS_MARKS[summary.kind]} size="small" />
            </span>
          </IconWithBadges>
        </button>
      </Popover.Target>
      <Popover.Dropdown
        role="dialog"
        aria-label="Sandbox status"
        onPointerEnter={() => window.clearTimeout(timer.current)}
        onPointerLeave={leave}
        style={{
          userSelect: "text",
          width: "min(19rem, calc(100vw - 16px))",
          maxHeight: "calc(100dvh - 16px)",
          overflowY: "auto",
          overflowWrap: "anywhere",
        }}
      >
        <Stack gap={4}>
          <Text fw={600} size="sm">
            Sandbox: {stale ? "Last seen: " : ""}
            {summary.label}
          </Text>
          {detail && (
            <Text size="xs" lineClamp={2}>
              {detail}
            </Text>
          )}
          {mode !== null && sandbox.target && (warnings.length > 0 || summary.kind === "ready") && (
            <ResourcePreview target={sandbox.target} warnings={warnings} />
          )}
          {mode === "activated" && sandbox.target && (
            <Anchor
              size="xs"
              href={`#/sandboxes/${encodeURIComponent(sandbox.target.name)}?tab=status`}
              onClick={dismiss}
            >
              Open Status →
            </Anchor>
          )}
        </Stack>
      </Popover.Dropdown>
    </Popover>
  );
}
