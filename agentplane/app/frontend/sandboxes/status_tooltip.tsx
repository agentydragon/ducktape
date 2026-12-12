import { Fragment, type JSX, useEffect, useRef, useState } from "react";
import { Popover } from "@mantine/core";
import { ResourcePercentages, ResourceWarningBadge, useResourceWarnings, warningPresentation } from "./resources";
import { MarkGlyph } from "../ui/mark_glyph";
import { SANDBOX_STATUS_MARKS } from "../ui/status_mark";
import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import { sandboxStatusRows, sandboxSummary } from "./sandbox_status";

/** The status glyph's hover card; condition ages share a column across both resources. */
export function SandboxStatusTooltip({ sandbox }: { sandbox: EnvironmentDescriptor }): JSX.Element {
  return (
    <table
      style={{
        maxWidth: "min(38rem, 84vw)",
        borderSpacing: "1em 0.2em",
        margin: "-0.2em -1em",
        whiteSpace: "normal",
        textAlign: "left",
      }}
    >
      <tbody>
        {sandboxStatusRows(sandbox).map(({ text, value, message, age, heading }, index) =>
          heading ? (
            <tr key={index}>
              <th colSpan={3} style={{ paddingTop: index ? "0.4em" : 0 }}>
                {text}
              </th>
            </tr>
          ) : (
            <Fragment key={index}>
              <tr>
                <td colSpan={!value && !age ? 3 : 1} style={{ overflowWrap: "anywhere" }}>
                  {text}
                </td>
                {(value || age) && <td style={{ overflowWrap: "anywhere" }}>{value}</td>}
                {(value || age) && (
                  <td style={{ textAlign: "right", fontVariantNumeric: "tabular-nums", whiteSpace: "nowrap" }}>
                    {age}
                  </td>
                )}
              </tr>
              {message && (
                <tr>
                  <td />
                  <td colSpan={2} style={{ opacity: 0.8, overflowWrap: "anywhere" }}>
                    {message}
                  </td>
                </tr>
              )}
            </Fragment>
          )
        )}
      </tbody>
    </table>
  );
}

/** Hover previews status; clicking keeps it open for selection and copying. */
export function SandboxStatusTrigger({
  sandbox,
  className,
}: {
  sandbox: EnvironmentDescriptor;
  className?: string;
}): JSX.Element {
  const [mode, setMode] = useState<"hover" | "activated" | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const summary = sandboxSummary(sandbox);
  const warnings = useResourceWarnings().get(sandbox.target?.uid ?? "") ?? [];
  const presentations = warnings.map(({ reason }) => warningPresentation(reason));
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
    <Popover opened={mode !== null} onDismiss={dismiss} position="bottom">
      <Popover.Target>
        <button
          type="button"
          className={className}
          data-status={summary.kind}
          aria-label={[`Sandbox status: ${summary.label}`, ...reasons].join(" · ")}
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
          <MarkGlyph mark={SANDBOX_STATUS_MARKS[summary.kind]} size="small" />
          {icons.size > 0 && (
            <span
              style={{
                display: "inline-flex",
                alignItems: "center",
                marginInlineStart: -5,
                marginTop: 9,
                padding: 1,
                borderRadius: 10,
                color: "var(--mantine-color-white)",
                backgroundColor: "var(--mantine-color-red-8)",
                boxShadow: "0 0 0 1px var(--mantine-color-body)",
                position: "relative",
              }}
            >
              {Array.from(icons, ([Icon, label]) => (
                <Icon key={label} size={11} role="img" aria-label={label} />
              ))}
            </span>
          )}
        </button>
      </Popover.Target>
      <Popover.Dropdown
        role="tooltip"
        onPointerEnter={() => window.clearTimeout(timer.current)}
        onPointerLeave={leave}
        style={{
          userSelect: "text",
        }}
      >
        {warnings.map((warning) => (
          <div key={warning.resourceId}>
            <ResourceWarningBadge warning={warning} scoped />
          </div>
        ))}
        {mode !== null && sandbox.target && <ResourcePercentages target={sandbox.target} />}
        <SandboxStatusTooltip sandbox={sandbox} />
      </Popover.Dropdown>
    </Popover>
  );
}
