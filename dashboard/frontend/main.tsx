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
import { useCallback, useEffect, useState, type MouseEvent, type ReactNode } from "react";
import { createRoot } from "react-dom/client";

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
import "@mantine/core/styles.css";
import "./quota/board.css";
import "./quota/page.css";
import "./spend/styles.css";
import "./main.css";

const sections = [
  { href: "/", label: "Overview" },
  { href: "/quotas", label: "Quotas" },
  { href: "/spending", label: "Spending" },
];

type RoutePath = "/" | "/quotas" | "/spending";

function routePath(pathname: string): RoutePath {
  if (pathname === "/quotas" || pathname === "/spending") return pathname;
  return "/";
}

function internalNavigation(path: RoutePath, onNavigate: (path: RoutePath) => void) {
  return (event: MouseEvent<HTMLAnchorElement>) => {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    event.preventDefault();
    onNavigate(path);
  };
}

function SummaryCard<T>({
  title,
  path,
  stream,
  onNavigate,
  children,
}: {
  title: "Quotas" | "Spending";
  path: RoutePath;
  stream: EventStreamState<T>;
  onNavigate: (path: RoutePath) => void;
  children: ReactNode;
}) {
  const labelId = title.toLowerCase() + "-summary";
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
          {title}
        </Title>
        <Badge color={streamIsHealthyCurrent(stream) ? "teal" : "gray"} variant="light" aria-live="polite">
          {streamStatusLabel(stream, title === "Quotas" ? "Quota" : "Spend")}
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
            No {title.toLowerCase()} data received yet.
          </Text>
        )}
      </Stack>
      <Group justify="space-between" gap="xs" mt="auto">
        <Anchor href={path} onClick={internalNavigation(path, onNavigate)}>
          Open {title.toLowerCase()}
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
  const [currentPath, setCurrentPath] = useState<RoutePath>(() => routePath(window.location.pathname));
  const [estimatePeriodId, setEstimatePeriodId] = useState<"rolling_7d" | "rolling_30d" | null>(null);
  const quotaStream = useEventStream<AllQuotasView>("/api/quota/v1/events");
  const spendStream = useEventStream<SpendView>(
    `/api/spend/v2/events${estimatePeriodId ? `?estimate_period_id=${estimatePeriodId}` : ""}`
  );

  useEffect(() => {
    const updatePath = () => setCurrentPath(routePath(window.location.pathname));
    window.addEventListener("popstate", updatePath);
    return () => window.removeEventListener("popstate", updatePath);
  }, []);

  useEffect(() => {
    void probeDashboardSession();
  }, []);

  const navigate = useCallback((path: RoutePath) => {
    const hash =
      path === "/spending"
        ? window.location.pathname === "/spending" && window.location.hash
          ? window.location.hash
          : "#/spending"
        : "";
    const next = `${path}${hash}`;
    if (`${window.location.pathname}${window.location.search}${window.location.hash}` !== next) {
      window.history.pushState(null, "", next);
      window.dispatchEvent(new PopStateEvent("popstate"));
    }
    setCurrentPath(path);
  }, []);

  return (
    <MantineProvider defaultColorScheme="auto">
      <Paper component="header" radius={0} withBorder className="dashboard-header">
        <Container size="lg" py="sm" px={{ base: "xs", sm: "md" }}>
          <Group justify="space-between" gap="md" wrap="wrap">
            <Group gap="md" align="center">
              <Anchor className="dashboard-brand" href="/" onClick={internalNavigation("/", navigate)}>
                Dashboard
              </Anchor>
              <Group component="nav" aria-label="Dashboard" gap={4} wrap="nowrap">
                {sections.map(({ href, label }) => {
                  const path = href as RoutePath;
                  return (
                    <Button
                      key={href}
                      component="a"
                      href={href}
                      onClick={internalNavigation(path, navigate)}
                      aria-current={href === currentPath ? "page" : undefined}
                      variant={href === currentPath ? "light" : "subtle"}
                      size="compact-sm"
                      px={{ base: 8, sm: 12 }}
                    >
                      {label}
                    </Button>
                  );
                })}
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
      {currentPath === "/" && (
        <Container component="main" size="lg" py="xl" className="dashboard-overview">
          <Stack gap="lg">
            <div>
              <Title order={1} mt={4}>
                Overview
              </Title>
            </div>
            <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg" className="dashboard-summary-grid">
              <SummaryCard title="Quotas" path="/quotas" stream={quotaStream} onNavigate={navigate}>
                {quotaStream.view && <QuotaSummary view={quotaStream.view} />}
              </SummaryCard>
              <SummaryCard title="Spending" path="/spending" stream={spendStream} onNavigate={navigate}>
                {spendStream.view && <SpendSummary view={spendStream.view} />}
              </SummaryCard>
            </SimpleGrid>
          </Stack>
        </Container>
      )}
      {currentPath === "/quotas" && <QuotaPage stream={quotaStream} />}
      {currentPath === "/spending" && (
        <SpendApp
          stream={spendStream}
          selectedEstimatePeriodId={estimatePeriodId}
          onEstimatePeriodChange={setEstimatePeriodId}
        />
      )}
    </MantineProvider>
  );
}

restoreDashboardLocation();
createRoot(document.getElementById("root")!).render(<Dashboard />);
