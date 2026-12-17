import { Modal, useComputedColorScheme } from "@mantine/core";
import DOMPurify from "dompurify";
import { type CSSProperties, type JSX, useEffect, useId, useState } from "react";

import { CodeBlock } from "./code_block";

type Image = { url: string; width: number; height: number };
type Result = { text: string; theme: string; image?: Image; error?: true };

/** True while the image shows smaller than its natural size or its frame scrolls to show it. */
function useReduced(frame: HTMLElement | null, image: Image | undefined): boolean {
  const [reduced, setReduced] = useState(false);
  useEffect(() => {
    const img = frame?.querySelector("img");
    if (!frame || !img || !image) return;
    const measure = (): void =>
      setReduced(img.getBoundingClientRect().width < image.width - 0.5 || frame.scrollWidth > frame.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(frame);
    observer.observe(img);
    return () => observer.disconnect();
  }, [frame, image]);
  return reduced;
}

/** Display sanitized diagram output as an image rather than inserting the result as live SVG. */
export function MermaidDiagram({ text }: { text: string }): JSX.Element {
  const theme = useComputedColorScheme("light");
  const id = useId().replace(/[^a-zA-Z0-9_-]/gu, "");
  const [result, setResult] = useState<Result>();
  const [frame, setFrame] = useState<HTMLDivElement | null>(null);
  const [expanded, setExpanded] = useState(false);
  const current = result?.text === text && result.theme === theme ? result : undefined;
  const image = current?.image;
  const reduced = useReduced(frame, image);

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
          htmlLabels: false,
          flowchart: { htmlLabels: false },
        });
        const { svg } = await mermaid.render(`diagram-${id}`, text);
        const clean = DOMPurify.sanitize(svg, {
          USE_PROFILES: { svg: true, svgFilters: true },
          FORBID_TAGS: ["a", "foreignObject", "image", "script"],
        });
        // Mermaid emits width="100%", which stretches a narrow state diagram to the full message
        // width. Give the image its viewBox dimensions; markdown.css scales it down from there.
        const doc = new DOMParser().parseFromString(clean, "image/svg+xml");
        const root = doc.documentElement;
        const viewBox = root
          .getAttribute("viewBox")
          ?.trim()
          .split(/[\s,]+/u)
          .map(Number);
        if (root.localName !== "svg" || !viewBox || viewBox.length !== 4 || !(viewBox[2] > 0 && viewBox[3] > 0)) {
          throw new Error("Invalid diagram dimensions");
        }
        root.setAttribute("width", String(viewBox[2]));
        root.setAttribute("height", String(viewBox[3]));
        const url = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(new XMLSerializer().serializeToString(root))}`;
        if (!cancelled) setResult({ text, theme, image: { url, width: viewBox[2], height: viewBox[3] } });
      } catch {
        if (!cancelled) setResult({ text, theme, error: true });
      }
    }
    void render();
    return () => {
      cancelled = true;
    };
  }, [id, text, theme]);

  const img = image && (
    <img
      src={image.url}
      alt="Mermaid diagram; source follows"
      style={{ "--mermaid-width": image.width, "--mermaid-height": image.height } as CSSProperties}
    />
  );
  return (
    <div className="ui-mermaid">
      {image ? (
        <div className="ui-mermaid-image" ref={setFrame}>
          {reduced ? (
            <button
              type="button"
              className="ui-mermaid-open"
              aria-label="Open diagram at full size"
              onClick={() => setExpanded(true)}
            >
              {img}
            </button>
          ) : (
            img
          )}
          <Modal opened={expanded} onClose={() => setExpanded(false)} title="Diagram" fullScreen>
            <div className="ui-mermaid-full-frame">
              <img className="ui-mermaid-full" src={image.url} alt="Mermaid diagram at full size" />
            </div>
          </Modal>
        </div>
      ) : (
        <div role={current?.error ? "status" : undefined}>
          {current?.error ? "Could not render diagram." : "Rendering diagram…"}
        </div>
      )}
      <details open={!image}>
        <summary>Diagram source</summary>
        <CodeBlock text={text} />
      </details>
    </div>
  );
}
