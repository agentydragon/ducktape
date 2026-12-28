import { type JSX, useEffect, useRef, useState } from "react";
import { Anchor, Popover, Stack, Text } from "@mantine/core";
import { ResourcePreview, useResourceWarnings, warningPresentation } from "./resources";
import { IconBadge, IconWithBadges } from "../ui/icon_with_badges";
import { MarkGlyph } from "../ui/mark_glyph";
import { ENVIRONMENT_STATUS_MARKS } from "../ui/status_mark";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { environmentPreviewDetail, environmentSummary } from "./environment_status";

/** Hover previews status; clicking keeps it open for selection and copying. */
export function EnvironmentStatusTrigger({
  environment,
  className,
  stale = false,
}: {
  environment: EnvironmentDescriptor;
  className?: string;
  stale?: boolean;
}): JSX.Element {
  const [mode, setMode] = useState<"hover" | "activated" | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const summary = environmentSummary(environment);
  const detail = environmentPreviewDetail(environment);
  const warnings = useResourceWarnings().get(environment.uid) ?? [];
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
          aria-label={[`Environment status: ${stale ? "Last seen: " : ""}${summary.label}`, ...reasons].join(" · ")}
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
                    <Icon key={label} role="img" aria-label={label} />
                  ))}
                </IconBadge>
              )
            }
          >
            <span style={{ opacity: stale ? 0.5 : undefined, display: "inline-flex" }}>
              <MarkGlyph mark={ENVIRONMENT_STATUS_MARKS[summary.kind]} size="small" />
            </span>
          </IconWithBadges>
        </button>
      </Popover.Target>
      <Popover.Dropdown
        role="dialog"
        aria-label="Environment status"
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
            Environment: {stale ? "Last seen: " : ""}
            {summary.label}
          </Text>
          {detail && (
            <Text size="xs" lineClamp={2}>
              {detail}
            </Text>
          )}
          {mode !== null && environment.uid && (warnings.length > 0 || summary.kind === "ready") && (
            <ResourcePreview target={environment} warnings={warnings} />
          )}
          {mode === "activated" && environment.name && (
            <Anchor
              size="xs"
              href={`#/environments/${encodeURIComponent(environment.name)}?tab=status`}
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
