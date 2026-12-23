import { ActionIcon, Portal, useComputedColorScheme } from "@mantine/core";
import IconArrowsMaximize from "@tabler/icons-react/dist/esm/icons/IconArrowsMaximize.mjs";
import IconArrowsMinimize from "@tabler/icons-react/dist/esm/icons/IconArrowsMinimize.mjs";
import IconX from "@tabler/icons-react/dist/esm/icons/IconX.mjs";
import DOMPurify from "dompurify";
import { type CSSProperties, type JSX, useEffect, useId, useRef, useState } from "react";
import { TransformComponent, TransformWrapper } from "react-zoom-pan-pinch";

import { importChunk } from "./chunk_load";
import { CodeBlock } from "./code_block";

type Image = { url: string; width: number; height: number };
type Result = { text: string; theme: string; image?: Image; error?: true };

/** Display sanitized diagram output as an image rather than inserting the result as live SVG. */
export function MermaidDiagram({ text }: { text: string }): JSX.Element {
  const theme = useComputedColorScheme("light");
  const id = useId().replace(/[^a-zA-Z0-9_-]/gu, "");
  const [result, setResult] = useState<Result>();
  const [expanded, setExpanded] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const stage = useRef<HTMLDivElement>(null);
  const fullpage = useRef<HTMLDivElement>(null);
  const restoreFocus = useRef<HTMLButtonElement | null>(null);
  const current = result?.text === text && result.theme === theme ? result : undefined;
  const image = current?.image;

  useEffect(() => {
    let cancelled = false;
    async function render(): Promise<void> {
      try {
        // Agent text cannot change global Mermaid settings or request its interactive features.
        if (/^\s*---\s*$/mu.test(text) || /%%\s*\{/u.test(text)) throw new Error("Diagram configuration is disabled");
        const { default: mermaid } = await importChunk(() => import("mermaid"));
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

  // Esc or the browser's own fullscreen controls can end fullscreen without a click here.
  useEffect(() => {
    const onChange = (): void => setFullscreen(document.fullscreenElement === stage.current);
    document.addEventListener("fullscreenchange", onChange);
    return () => document.removeEventListener("fullscreenchange", onChange);
  }, []);

  // Move focus into the view on open; closing restores the entry button.
  useEffect(() => {
    if (expanded) fullpage.current?.focus();
  }, [expanded]);

  // Esc steps the view down one level: out of browser fullscreen first, closing the
  // full page view only from there. The handler exits fullscreen itself because the
  // UA keypress does not guarantee it (headless shells do not wire Esc at all).
  useEffect(() => {
    if (!expanded) return;
    const onKey = (event: KeyboardEvent): void => {
      if (event.key !== "Escape") return;
      if (document.fullscreenElement) {
        void document.exitFullscreen().catch(() => undefined);
        return;
      }
      setExpanded(false);
      restoreFocus.current?.focus();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [expanded]);

  const toggleFullscreen = (): void => {
    const element = stage.current;
    if (!element) return;
    if (document.fullscreenElement === element) {
      void document.exitFullscreen();
    } else {
      void element.requestFullscreen().catch(() => undefined);
    }
  };

  const img = image && (
    <img
      src={image.url}
      alt="Mermaid diagram; source follows"
      style={{ "--mermaid-width": image.width, "--mermaid-height": image.height } as CSSProperties}
    />
  );
  const fullscreenLabel = fullscreen ? "Exit diagram fullscreen" : "View diagram fullscreen";
  return (
    <div className="ui-mermaid">
      {image ? (
        <div className="ui-mermaid-stage">
          <ActionIcon
            className="ui-mermaid-expand"
            size="sm"
            variant="light"
            color="gray"
            aria-label="View diagram full page"
            title="View diagram full page"
            onClick={(event) => {
              restoreFocus.current = event.currentTarget;
              setExpanded(true);
            }}
          >
            <IconArrowsMaximize size={16} />
          </ActionIcon>
          <div className="ui-mermaid-image">{img}</div>
        </div>
      ) : (
        <div role={current?.error ? "status" : undefined}>
          {current?.error ? "Could not render diagram." : "Rendering diagram…"}
        </div>
      )}
      {expanded && image && (
        // The transcript viewport isolates its stacking context; an in-tree overlay
        // would paint beneath shell chrome regardless of its z-index.
        <Portal>
          <div
            ref={fullpage}
            tabIndex={-1}
            className="ui-mermaid-fullpage"
            role="dialog"
            aria-modal="true"
            aria-label="Diagram"
          >
            <div className="ui-mermaid-fullstage" ref={stage}>
              <div className="ui-mermaid-fulltoolbar">
                <ActionIcon
                  className="ui-mermaid-fullscreen-toggle"
                  size="sm"
                  variant="light"
                  color="gray"
                  aria-label={fullscreenLabel}
                  title={fullscreenLabel}
                  onClick={toggleFullscreen}
                >
                  {fullscreen ? <IconArrowsMinimize size={16} /> : <IconArrowsMaximize size={16} />}
                </ActionIcon>
                <ActionIcon
                  size="sm"
                  variant="light"
                  color="gray"
                  aria-label="Close diagram"
                  title="Close diagram"
                  onClick={() => {
                    setExpanded(false);
                    restoreFocus.current?.focus();
                  }}
                >
                  <IconX size={16} />
                </ActionIcon>
              </div>
              {/* fitOnInit scales the whole diagram into the stage; the default minScale of 1
                  would stop it from shrinking diagrams wider than the screen. */}
              <TransformWrapper fitOnInit minScale={0.05}>
                <TransformComponent wrapperStyle={{ width: "100%", height: "100%" }}>{img}</TransformComponent>
              </TransformWrapper>
            </div>
          </div>
        </Portal>
      )}
      <details open={!image}>
        <summary>Diagram source</summary>
        <CodeBlock text={text} />
      </details>
    </div>
  );
}
