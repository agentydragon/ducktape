import { Anchor } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { HeadlampIcon } from "../ui/brand_icons";

/** A link into Headlamp, led by Headlamp's icon. */
export function HeadlampLink({ url, children }: { url: string; children: ReactNode }): JSX.Element {
  return (
    <Anchor
      href={url}
      target="_blank"
      rel="noreferrer"
      inherit
      style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
    >
      <HeadlampIcon size={12} />
      {children}
    </Anchor>
  );
}
