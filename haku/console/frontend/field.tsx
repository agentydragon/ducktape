import type { JSX, ReactNode } from "react";

export function Field({ label, children }: { label: string; children: ReactNode }): JSX.Element {
  return (
    <div className="haku-shell-field">
      <span className="haku-shell-field-label">{label}</span>
      <div className="haku-shell-field-value">{children}</div>
    </div>
  );
}
