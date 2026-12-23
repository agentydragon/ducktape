import { MantineProvider } from "@mantine/core";
import { createRoot } from "react-dom/client";

import { hakuTheme } from "../../theme";
import { approvalDisplayFields } from "../../tool_call_state";
import { ToolCallCard } from "../../tool_call_card";
import type { PreviewVariant } from "../vocabulary";
import "../../preview_styles.css";

const {
  __TITLE__: title,
  __TEXT__: text,
  __SESSION_URL__: sessionUrl,
  __VARIANT__: variant,
} = window as unknown as {
  __TITLE__: string;
  __TEXT__: string | null;
  __SESSION_URL__: string | null;
  __VARIANT__: PreviewVariant;
};

const serverId = "haku_routine";
const toolName = "launch_routine";
const args = text === null ? {} : { text };
const result = sessionUrl ? { session_url: sessionUrl } : null;
const storedResult = result && {
  content: [{ type: "text", text: JSON.stringify(result) }],
  isError: false,
  structuredContent: result,
};
const status = result ? "ok" : "pending_approval";
const fields = approvalDisplayFields({
  tool_call_id: `preview_${serverId}.${toolName}`,
  server_id: serverId,
  tool_name: toolName,
  caller: {
    kind: "agent",
    agent_id: "11111111-1111-4111-8111-111111111111",
    display_name: "Haku agent",
  },
  status,
  created_at: "2026-07-11T12:00:00Z",
  updated_at: "2026-07-11T12:00:00Z",
  arguments: args,
  rationale: "Sample rationale for the operator.",
  title,
  result: storedResult,
  error: null,
  decision_note: null,
  decision_operator_id: null,
});
const container = document.getElementById("app");
if (!container) throw new Error("missing #app");
const colorScheme = window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";

// Use the shell's drawer width and capture the card against its opaque page background.
createRoot(container).render(
  <MantineProvider forceColorScheme={colorScheme} theme={hakuTheme}>
    <div className="haku-page" style={{ position: "static" }}>
      <div className="haku-shell-panels">
        <div className="haku-preview-card" style={{ background: "var(--haku-page-bg)", padding: 12, borderRadius: 8 }}>
          <ToolCallCard
            fields={fields}
            args={args}
            variant={variant}
            onVariantChange={() => {}}
            status={status}
            result={storedResult ?? undefined}
          />
        </div>
      </div>
    </div>
  </MantineProvider>
);
