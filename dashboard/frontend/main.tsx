import {
  Anchor,
  Badge,
  Button,
  Card,
  Container,
  Group,
  MantineProvider,
  Paper,
  SimpleGrid,
  Stack,
  Text,
  Title,
} from "@mantine/core";
import { useCallback, useEffect, useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, Link, useLocation, useNavigate } from "react-router";

import { App as QuotaPage } from "./quota/app";
import type { AllQuotasView, ProviderView } from "./quota/schema";
import { SpendApp, type SpendView } from "./spend/app";
import { SpendSummary } from "./spend/summary";
import {
  probeDashboardSession,
  restoreDashboardLocation,
  streamIsHealthyCurrent,
  streamStatusLabel,
  useEventStream,
  type EventStreamState,
} from "./event_stream";
import { dashboardRouteForPath, dashboardRoutes, spendTabs, type SpendTab } from "./routes";
import "@mantine/core/styles.css";
import "./quota/board.css";
import "./quota/page.css";
import "./spend/styles.css";
import "./main.css";

function SummaryCard<T>({
  route,
  stream,
  children,
}: {
  route: typeof dashboardRoutes.aiquota | typeof dashboardRoutes.spending;
  stream: EventStreamState<T>;
  children: ReactNode;
}) {
  const labelId = route.kind + "-summary";
  const observed = stream.health?.observed_at;
  return (
    <Card
      component="section"
      withBorder
      radius="lg"
      p="lg"
      className="dashboard-summary-card"
      aria-labelledby={labelId}
    >
      <Group justify="space-between" gap="xs">
        <Title id={labelId} order={2} size="h3">
          {route.label}
        </Title>
        <Badge color={streamIsHealthyCurrent(stream) ? "teal" : "gray"} variant="light" aria-live="polite">
          {streamStatusLabel(stream, route.streamLabel)}
        </Badge>
      </Group>
      <Stack gap="sm" className="dashboard-summary-rows">
        {stream.error && (
          <Text role="status" c="dimmed" size="sm">
            {stream.error}
          </Text>
        )}
        {stream.health?.detail && (
          <Text c="dimmed" size="sm">
            {stream.health.detail}
          </Text>
        )}
        {stream.view !== null ? (
          children
        ) : (
          <Text c="dimmed" size="sm">
            No {route.summaryName} data received yet.
          </Text>
        )}
      </Stack>
      <Group justify="space-between" gap="xs" mt="auto">
        <Anchor component={Link} to={route.path}>
          Open {route.summaryName}
        </Anchor>
        {observed && (
          <Text size="xs" c="dimmed">
            Oldest reading {new Date(observed).toLocaleString()}
          </Text>
        )}
      </Group>
    </Card>
  );
}

function QuotaRow({ provider }: { provider: ProviderView }) {
  const window = provider.display_windows?.[provider.summary_index ?? 0];
  const balances = provider.balances ?? [];
  const fallback = provider.error_summary || provider.status || "No reading available";
  return (
    <Group justify="space-between" align="baseline" gap="xs">
      <Title order={3} size="sm" fw={600}>
        {provider.label || provider.provider}
      </Title>
      <Text size="sm" c="dimmed">
        {window
          ? [
              window.label,
              window.used + "% used",
              window.reset_pending ? "awaiting updated usage" : "resets in " + window.reset,
            ].join(" · ")
          : balances.map((balance) => [balance.label, balance.value].filter(Boolean).join(" ")).join(" · ") || fallback}
        {provider.display.source === "last_success" && " · last successful reading"}
      </Text>
    </Group>
  );
}

function QuotaSummary({ view }: { view: AllQuotasView }) {
  if (!view.providers.length) return <Text c="dimmed">No quota accounts configured.</Text>;
  return view.providers.map((provider) => (
    <QuotaRow key={provider.provider + ":" + (provider.account_id ?? "")} provider={provider} />
  ));
}

function Dashboard() {
  const location = useLocation();
  const navigate = useNavigate();
  const currentRoute = dashboardRouteForPath(location.pathname) ?? dashboardRoutes.overview;
  const currentSpendTab: SpendTab | null = currentRoute.kind === "spending" ? currentRoute.tab : null;
  const [estimatePeriodId, setEstimatePeriodId] = useState<"rolling_7d" | "rolling_30d" | null>(null);
  const quotaStream = useEventStream<AllQuotasView>("/api/quota/v1/events");
  const spendStream = useEventStream<SpendView>(
    `/api/spend/v2/events${estimatePeriodId ? `?estimate_period_id=${estimatePeriodId}` : ""}`
  );

  useEffect(() => {
    void probeDashboardSession();
  }, []);

  const navigateToSpendTab = useCallback(
    (tab: SpendTab) => {
      const route = spendTabs.find((candidate) => candidate.value === tab);
      if (route) navigate(route.path);
    },
    [navigate]
  );

  const currentSection = currentRoute.kind === "spending" ? dashboardRoutes.spending.path : currentRoute.path;

  return (
    <MantineProvider defaultColorScheme="auto">
      <Paper component="header" radius={0} withBorder className="dashboard-header">
        <Container size="lg" py="sm" px={{ base: "xs", sm: "md" }}>
          <Group justify="space-between" gap="md" wrap="wrap">
            <Group gap="md" align="center">
              <Anchor className="dashboard-brand" component={Link} to={dashboardRoutes.overview.path}>
                Dashboard
              </Anchor>
              <Group component="nav" aria-label="Dashboard" gap={4} wrap="nowrap">
                {[dashboardRoutes.overview, dashboardRoutes.aiquota, dashboardRoutes.spending].map(
                  ({ path, label }) => {
                    return (
                      <Button
                        key={path}
                        component={Link}
                        to={path}
                        aria-current={path === currentSection ? "page" : undefined}
                        variant={path === currentSection ? "light" : "subtle"}
                        size="compact-sm"
                        px={{ base: 8, sm: 12 }}
                      >
                        {label}
                      </Button>
                    );
                  }
                )}
              </Group>
            </Group>
            <form action="/auth/logout" method="post">
              <Button variant="subtle" color="gray" size="compact-sm" type="submit">
                Sign out
              </Button>
            </form>
          </Group>
        </Container>
      </Paper>
      {currentRoute.kind === "overview" && (
        <Container component="main" size="lg" py="xl" className="dashboard-overview">
          <Stack gap="lg">
            <div>
              <Title order={1} mt={4}>
                Overview
              </Title>
            </div>
            <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg" className="dashboard-summary-grid">
              <SummaryCard route={dashboardRoutes.aiquota} stream={quotaStream}>
                {quotaStream.view && <QuotaSummary view={quotaStream.view} />}
              </SummaryCard>
              <SummaryCard route={dashboardRoutes.spending} stream={spendStream}>
                {spendStream.view && <SpendSummary view={spendStream.view} />}
              </SummaryCard>
            </SimpleGrid>
          </Stack>
        </Container>
      )}
      {currentRoute.kind === "aiquota" && <QuotaPage stream={quotaStream} />}
      <div hidden={currentRoute.kind !== "spending"}>
        <SpendApp
          stream={spendStream}
          activeTab={currentSpendTab}
          onTabNavigate={navigateToSpendTab}
          selectedEstimatePeriodId={estimatePeriodId}
          onEstimatePeriodChange={setEstimatePeriodId}
        />
      </div>
    </MantineProvider>
  );
}

restoreDashboardLocation();
createRoot(document.getElementById("root")!).render(
  <BrowserRouter>
    <Dashboard />
  </BrowserRouter>
);
