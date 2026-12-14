import type { ComponentProps, JSX, ReactNode } from "react";
import "./icon_with_badges.css";

/** A fixed-width status slot keeps neighboring labels aligned as corner attachments change. */
export function IconWithBadges({
  children,
  upperEnd,
  lowerStart,
  lowerEnd,
}: {
  children: ReactNode;
  upperEnd?: ReactNode;
  lowerStart?: ReactNode;
  lowerEnd?: ReactNode;
}): JSX.Element {
  return (
    <span className="agentplane-icon-with-badges">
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
