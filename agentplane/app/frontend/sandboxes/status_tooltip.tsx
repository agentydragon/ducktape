import { Fragment, type JSX } from "react";
import type { EnvironmentDescriptor } from "../../../environments/v1/environment_service_pb";
import { sandboxStatusRows } from "./sandbox_status";

/** The status glyph's hover card; condition ages share a column across both resources. */
export function SandboxStatusTooltip({ sandbox }: { sandbox: EnvironmentDescriptor }): JSX.Element {
  return (
    <div
      style={{
        display: "grid",
        gridTemplateColumns: "minmax(0, 1fr) minmax(0, 1fr) auto",
        gap: "0.2em 1em",
        width: "min(38rem, 84vw)",
        whiteSpace: "normal",
      }}
    >
      {sandboxStatusRows(sandbox).map(({ text, value, message, age, heading }, index) =>
        heading ? (
          <strong key={index} style={{ gridColumn: "1 / -1", marginTop: index ? "0.4em" : 0 }}>
            {text}
          </strong>
        ) : (
          <Fragment key={index}>
            <span style={{ overflowWrap: "anywhere", gridColumn: !value && !age ? "1 / -1" : undefined }}>{text}</span>
            {(value || age) && <span style={{ overflowWrap: "anywhere" }}>{value}</span>}
            {(value || age) && (
              <span style={{ textAlign: "right", fontVariantNumeric: "tabular-nums", whiteSpace: "nowrap" }}>
                {age}
              </span>
            )}
            {message && <span style={{ gridColumn: "2 / -1", opacity: 0.8, overflowWrap: "anywhere" }}>{message}</span>}
          </Fragment>
        )
      )}
    </div>
  );
}
