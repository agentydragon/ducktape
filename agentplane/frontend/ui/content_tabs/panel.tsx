import { Tabs } from "@mantine/core";
import type { JSX, ReactNode } from "react";

/** The body of a page or Settings tab, with the compact gap below the tab strip. */
export function ContentTabPanel({ value, children }: { value: string; children: ReactNode }): JSX.Element {
  return (
    <Tabs.Panel value={value} pt="xs">
      {children}
    </Tabs.Panel>
  );
}
