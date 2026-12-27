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
