import type { ComponentProps, JSX, ReactNode } from "react";
import "./icon_with_badges.css";

/** A fixed-width status slot keeps neighboring labels aligned as corner attachments change. */
export function IconWithBadges({
  children,
  upperStart,
  upperEnd,
  lowerStart,
  lowerEnd,
}: {
  children: ReactNode;
  upperStart?: ReactNode;
  upperEnd?: ReactNode;
  lowerStart?: ReactNode;
  lowerEnd?: ReactNode;
}): JSX.Element {
  return (
    <span className="agentplane-icon-with-badges">
      {upperStart && <span className="agentplane-icon-upper-start">{upperStart}</span>}
      {upperEnd && <span className="agentplane-icon-upper-end">{upperEnd}</span>}
      {lowerStart && <span className="agentplane-icon-lower-start">{lowerStart}</span>}
      {children}
      {lowerEnd && <span className="agentplane-icon-lower-end">{lowerEnd}</span>}
    </span>
  );
}

export function IconBadge({ className = "", ...props }: ComponentProps<"span">): JSX.Element {
  return <span className={`agentplane-icon-badge ${className}`} {...props} />;
}

export function IconCountBadge({
  count,
  error = false,
  stale = false,
  ...props
}: Pick<ComponentProps<"span">, "title" | "aria-label" | "className"> & {
  count: number;
  error?: boolean;
  stale?: boolean;
}): JSX.Element {
  return (
    <IconBadge
      {...props}
      style={{
        color: error ? "var(--mantine-color-red-6)" : "var(--mantine-color-dimmed)",
        opacity: stale ? 0.5 : undefined,
      }}
    >
      {error && count === 0 ? "!" : count > 999 ? "999+" : count}
    </IconBadge>
  );
}
