import { Stack, Text, Title } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import { TopbarTitle } from "../shell/topbar";
import { ActionRequests } from "./requests";

/** The Actions page: requests awaiting a decision above `history`, which the app loads in its own chunk. */
export function ActionsPage({ history }: { history: ReactNode }): JSX.Element {
  return (
    <Stack>
      <TopbarTitle>
        <Title order={1} size="h4">
          Actions
        </Title>
      </TopbarTitle>
      <Text c="dimmed" size="sm">
        Review requests awaiting a decision, then browse their decision and execution history.
      </Text>
      <ActionRequests />
      {history}
    </Stack>
  );
}
