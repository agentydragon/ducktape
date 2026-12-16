import { Anchor } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { HeadlampIcon } from "../ui/brand_icons";

// The mark is ~1.25x taller than wide: 0.9em wide makes it a little over one line tall. `vertical-align` lowers it so the text
// keeps the surrounding baseline (a flex or inline-block wrapper would take the baseline from the image instead).
const ICON_STYLE = { verticalAlign: "-0.2em", marginRight: "0.35em" };

/** A link into Headlamp, led by Headlamp's icon. */
export function HeadlampLink({ url, children }: { url: string; children: ReactNode }): JSX.Element {
  return (
    <Anchor href={url} target="_blank" rel="noreferrer" inherit>
      <HeadlampIcon size="0.9em" style={ICON_STYLE} />
      {children}
    </Anchor>
  );
}
