import { useComputedColorScheme } from "@mantine/core";
import DOMPurify from "dompurify";
import { type JSX, useEffect, useId, useState } from "react";

import { CodeBlock } from "./code_block";

type Result = { text: string; theme: string; url?: string; error?: true };

/** Render untrusted diagram output as an image, never as live SVG in the application document. */
export function MermaidDiagram({ text }: { text: string }): JSX.Element {
  const theme = useComputedColorScheme("light");
  const id = useId().replace(/[^a-zA-Z0-9_-]/gu, "");
  const [result, setResult] = useState<Result>();
  const current = result?.text === text && result.theme === theme ? result : undefined;

  useEffect(() => {
    let cancelled = false;
    async function render(): Promise<void> {
      try {
        // Agent text cannot change global Mermaid settings or request its interactive features.
        if (/^\s*---\s*$/mu.test(text) || /%%\s*\{/u.test(text)) throw new Error("Diagram configuration is disabled");
        const { default: mermaid } = await import("mermaid");
        mermaid.initialize({
          startOnLoad: false,
          securityLevel: "strict",
          suppressErrorRendering: true,
          maxTextSize: 20000,
          maxEdges: 200,
          theme: theme === "dark" ? "dark" : "default",
          flowchart: { htmlLabels: false },
        });
        const { svg } = await mermaid.render(`diagram-${id}`, text);
        const clean = DOMPurify.sanitize(svg, {
          USE_PROFILES: { svg: true, svgFilters: true },
          FORBID_TAGS: ["a", "foreignObject", "image", "script"],
        });
        if (!cancelled)
          setResult({ text, theme, url: `data:image/svg+xml;charset=utf-8,${encodeURIComponent(clean)}` });
      } catch {
        if (!cancelled) setResult({ text, theme, error: true });
      }
    }
    void render();
    return () => {
      cancelled = true;
    };
  }, [id, text, theme]);

  return (
    <div className="ui-mermaid">
      {current?.url ? (
        <div className="ui-mermaid-image">
          <img src={current.url} alt="Mermaid diagram; source follows" />
        </div>
      ) : (
        <div role={current?.error ? "status" : undefined}>
          {current?.error ? "Could not render diagram." : "Rendering diagram…"}
        </div>
      )}
      <details open={!current?.url}>
        <summary>Diagram source</summary>
        <CodeBlock text={text} />
      </details>
    </div>
  );
}
