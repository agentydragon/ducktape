import type { JSX, ReactNode } from "react";
import { Alert, Button, Container, Group, Stack, Title } from "@mantine/core";

import type { SyncStatusState } from "./use-sync-status";

type PageFrameProps = Pick<SyncStatusState, "status" | "error"> & { page: "sessions" | "sync"; children: ReactNode };

/** The header, the sync warnings and the layout around a page. The Sessions page fills the window. */
export function PageFrame({ page, status, error, children }: PageFrameProps): JSX.Element {
  const notice =
    error !== null ? (
      <Alert color="red" role="alert" title={error.title}>
        {error.message}
      </Alert>
    ) : status?.state === "unpaired" ? (
      <Alert color="yellow" role="alert" title="Claude is not paired">
        New sessions are not syncing. <a href="/sync">Pair with Claude</a> to start syncing.
      </Alert>
    ) : status?.last_failure != null ? (
      <Alert color="red" role="alert" title="Session sync is failing">
        New sessions may be out of date. <a href="/sync">Check sync status</a> for details.
      </Alert>
    ) : null;
  const header = (
    <Group component="header" justify="space-between" align="center" gap="md" wrap="wrap">
      <Title order={1} size={page === "sessions" ? "h4" : "h1"}>
        Claude session sync
      </Title>
      <Group component="nav" aria-label="Pages" gap="xs">
        <Button
          component="a"
          size={page === "sessions" ? "compact-xs" : "sm"}
          href="/sessions"
          variant={page === "sessions" ? "light" : "subtle"}
          aria-current={page === "sessions" ? "page" : undefined}
        >
          Sessions
        </Button>
        <Button
          component="a"
          size={page === "sessions" ? "compact-xs" : "sm"}
          href="/sync"
          variant={page === "sync" ? "light" : "subtle"}
          aria-current={page === "sync" ? "page" : undefined}
        >
          Sync status
        </Button>
      </Group>
    </Group>
  );

  if (page === "sync") {
    return (
      <Container size="xl" py="xl">
        <Stack gap="md">
          {header}
          {notice}
          <main>{children}</main>
        </Stack>
      </Container>
    );
  }

  return (
    <Container
      fluid
      px="md"
      py="xs"
      style={{ boxSizing: "border-box", display: "flex", flexDirection: "column", height: "100dvh" }}
    >
      <Stack gap="sm" style={{ flex: 1, minHeight: 0 }}>
        {header}
        {notice}
        <main style={{ display: "flex", flex: 1, minHeight: 0, minWidth: 0 }}>{children}</main>
      </Stack>
    </Container>
  );
}
