/**
 * The shared shell topbar (app.tsx): one toggle button plus two DOM slots the current route
 * portals its own title and trailing actions into, so each route's title and controls render in
 * the same row as the toggle without app.tsx needing to know about individual pages.
 */
import { createContext, type Context, type JSX, type ReactNode, useContext } from "react";
import { createPortal } from "react-dom";

export interface TopbarSlots {
  title: HTMLElement | null;
  actions: HTMLElement | null;
}

/** The shared page-title layout. Keep related resources in the same trailing position on every
 * detail page; `parent` is the route back to a containing list or resource. */
export function PageTitleBar({
  status,
  parent,
  name,
  details,
  detailsInMenu = false,
  related,
}: {
  status?: ReactNode;
  parent?: ReactNode;
  name: ReactNode;
  details?: ReactNode;
  /** The mobile More menu already includes these details. */
  detailsInMenu?: boolean;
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
        {details && (
          <span className="agentplane-page-title-details" data-in-menu={detailsInMenu || undefined}>
            {details}
          </span>
        )}
      </span>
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
