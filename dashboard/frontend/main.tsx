import { Anchor, Button, Card, Container, Group, MantineProvider, Paper, Stack, Title } from "@mantine/core";
import { createRoot } from "react-dom/client";

import { App as QuotaPage } from "../../aiquota/frontend/app";
import { SpendApp } from "../../finance/plaid/spend/ui/app";
import { SpendSummary } from "../../finance/plaid/spend/ui/summary";
import "@mantine/core/styles.css";
import "../../aiquota/frontend/board.css";
import "../../aiquota/frontend/page.css";
import "../../finance/plaid/spend/ui/styles.css";

const sections = [
  { href: "/", label: "Overview" },
  { href: "/quotas", label: "Quotas" },
  { href: "/spending", label: "Spending" },
];
const currentPath = window.location.pathname;

function Dashboard() {
  return (
    <MantineProvider defaultColorScheme="auto">
      <Paper component="header" radius={0} withBorder>
        <Container size="lg" py="xs" px={{ base: "xs", sm: "md" }}>
          <Group justify="space-between" gap={4} wrap="nowrap">
            <Group component="nav" aria-label="Dashboard" gap={4} wrap="nowrap">
              {sections.map(({ href, label }) => (
                <Button
                  key={href}
                  component="a"
                  href={href}
                  aria-current={href === currentPath ? "page" : undefined}
                  variant={href === currentPath ? "light" : "subtle"}
                  size="compact-sm"
                  px={6}
                >
                  {label}
                </Button>
              ))}
            </Group>
            <form action="/auth/logout" method="post">
              <Button variant="subtle" color="gray" size="compact-sm" px={6} type="submit">
                Sign out
              </Button>
            </form>
          </Group>
        </Container>
      </Paper>
      {currentPath === "/quotas" ? (
        <QuotaPage />
      ) : currentPath === "/spending" ? (
        <SpendApp />
      ) : (
        <Container component="main" size="lg" py="xl">
          <Stack gap="xl">
            <Title order={1}>Overview</Title>
            <SpendSummary />
            <Card component="section" withBorder radius="md" aria-label="Quota overview">
              <Stack gap="sm">
                <QuotaPage embedded />
                <Anchor href="/quotas">Open quotas</Anchor>
              </Stack>
            </Card>
          </Stack>
        </Container>
      )}
    </MantineProvider>
  );
}

createRoot(document.getElementById("root")!).render(<Dashboard />);
