/**
 * The shared shell topbar (app.tsx): one toggle button plus two DOM slots the current route
 * portals its own title and trailing actions into, so each route's title and controls render in
 * the same row as the toggle without app.tsx needing to know about individual pages.
 */
import {
  createContext,
  type Context,
  type JSX,
  type ReactNode,
  useContext,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";

export interface TopbarSlots {
  title: HTMLElement | null;
  actions: HTMLElement | null;
}

/** All variants occupy the same grid cell. Measuring a hidden variant doesn't change
 * the space left by the name, links or actions, so switching labels can't cause a resize loop. */
function FittingDetails({ choices }: { choices: readonly ReactNode[] }): JSX.Element {
  const slot = useRef<HTMLSpanElement>(null);
  const [selected, setSelected] = useState(-1);
  useLayoutEffect(() => {
    const container = slot.current!;
    const labels = Array.from(container.children);
    const measure = () => {
      const width = container.getBoundingClientRect().width;
      setSelected(labels.findIndex((label) => label.getBoundingClientRect().width <= width));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(container);
    for (const label of labels) observer.observe(label);
    return () => observer.disconnect();
  }, [choices.length]);
  return (
    <span ref={slot} className="agentplane-page-title-options">
      {choices.map((label, index) => (
        <span
          key={index}
          className="agentplane-page-title-details"
          style={{ visibility: index === selected ? "visible" : "hidden" }}
        >
          {label}
        </span>
      ))}
    </span>
  );
}

/** The shared page-title layout. Keep related resources in the same trailing position on every
 * detail page; `parent` is the route back to a containing list or resource. */
export function PageTitleBar({
  status,
  parent,
  name,
  details,
  detailChoices,
  related,
}: {
  status?: ReactNode;
  parent?: ReactNode;
  name: ReactNode;
  details?: ReactNode;
  /** When More contains the full details, show the first label that fits beside the name. */
  detailChoices?: readonly ReactNode[];
  related?: ReactNode;
}): JSX.Element {
  return (
    <div className="agentplane-page-title-bar">
      {status && <span className="agentplane-page-title-status">{status}</span>}
      {parent && <span className="agentplane-page-title-parent">{parent}</span>}
      <span className="agentplane-page-title-text">
        <span className="agentplane-page-title-name" role="heading" aria-level={1}>
          {name}
        </span>
        {details && <span className="agentplane-page-title-details">{details}</span>}
      </span>
      {detailChoices && <FittingDetails choices={detailChoices} />}
      {related && <span className="agentplane-page-title-related">{related}</span>}
    </div>
  );
}

export const TopbarContext: Context<TopbarSlots> = createContext<TopbarSlots>({ title: null, actions: null });

/** Portals `children` into the shared topbar's title slot while mounted; renders nothing before
 * the slot's DOM node exists (one frame, on first mount) or outside a `TopbarContext` provider. */
export function TopbarTitle({ children }: { children: ReactNode }): JSX.Element | null {
  const { title } = useContext(TopbarContext);
  return title ? createPortal(children, title) : null;
}

/** Portals `children` into the shared topbar's trailing-actions slot -- see `TopbarTitle`. */
export function TopbarActions({ children }: { children: ReactNode }): JSX.Element | null {
  const { actions } = useContext(TopbarContext);
  return actions ? createPortal(children, actions) : null;
}
