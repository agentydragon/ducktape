import { Stack, Text } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { ActionRequests } from "./requests";

/** The Actions page: requests awaiting a decision above `history`, which the app loads in its own chunk. */
export function ActionsPage({ history }: { history: ReactNode }): JSX.Element {
  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar name="Actions" />
      </TopbarTitle>
      <Text c="dimmed" size="sm">
        Review requests awaiting a decision, then browse their decision and execution history.
      </Text>
      <ActionRequests />
      {history}
    </Stack>
  );
}
