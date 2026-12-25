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
import { useCallback, useEffect, useState, type MouseEvent } from "react";
import { createRoot } from "react-dom/client";

import { App as QuotaPage } from "../../aiquota/frontend/app";
import { effectiveQuota } from "../../aiquota/frontend/quotas";
import type { AllQuotasView, ProviderView } from "../../aiquota/frontend/schema";
import { SpendApp, type SpendView } from "../../finance/plaid/spend/ui/app";
import { SpendSummary } from "../../finance/plaid/spend/ui/summary";
import {
  probeDashboardSession,
  restoreDashboardLocation,
  streamIsHealthyCurrent,
  streamStatusLabel,
  useEventStream,
  type EventStreamState,
} from "./event_stream";
import "@mantine/core/styles.css";
import "../../aiquota/frontend/board.css";
import "../../aiquota/frontend/page.css";
import "../../finance/plaid/spend/ui/styles.css";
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

function providerLabel(provider: ProviderView): string {
  const names: Record<string, string> = {
    claude: "Claude",
    codex: "Codex",
    openai_platform: "OpenAI API",
    anthropic_platform: "Anthropic API",
    zai: "z.ai",
  };
  return provider.label || names[provider.provider] || provider.provider;
}

function QuotaSummary({
  stream,
  onNavigate,
}: {
  stream: EventStreamState<AllQuotasView>;
  onNavigate: (path: RoutePath) => void;
}) {
  const providers = (stream.view?.providers ?? []).filter(
    (provider) => provider.provider !== "openai_platform" && provider.provider !== "anthropic_platform"
  );
  const apiProviders = (stream.view?.providers ?? []).filter(
    (provider) => provider.provider === "openai_platform" || provider.provider === "anthropic_platform"
  );
  const status = streamStatusLabel(stream, "Quota");
  return (
    <Card
      component="section"
      withBorder
      radius="lg"
      p="lg"
      className="dashboard-summary-card"
      aria-labelledby="quota-summary-title"
    >
      <Stack gap="md">
        <Group justify="space-between" align="start" gap="xs">
          <div>
            <Text size="xs" c="dimmed" fw={700} tt="uppercase" lts="0.08em">
              AI subscriptions
            </Text>
            <Title id="quota-summary-title" order={2} size="h3" mt={4}>
              Quota outlook
            </Title>
          </div>
          <Badge color={streamIsHealthyCurrent(stream) ? "teal" : "gray"} variant="light">
            {status}
          </Badge>
        </Group>
        {stream.error && (
          <Text role="status" c="red" size="sm">
            {stream.error}
          </Text>
        )}
        {stream.health?.status !== "healthy" && stream.health?.detail && (
          <Text c="dimmed" size="sm">
            {stream.health.detail}
          </Text>
        )}
        {providers.length || apiProviders.length ? (
          <Stack gap="xs" className="dashboard-summary-rows">
            {providers.slice(0, 3).map((provider) => {
              const window = effectiveQuota(provider).windows[0];
              const detail = window
                ? `${window.label} · ${window.used}% used · ${window.reset_pending ? "awaiting updated usage" : `resets in ${window.reset}`}`
                : provider.status || "No quota window available";
              return (
                <Group
                  key={`${provider.provider}:${provider.account_id ?? ""}`}
                  justify="space-between"
                  gap="md"
                  wrap="wrap"
                >
                  <Text fw={600}>{providerLabel(provider)}</Text>
                  <Text size="sm" c="dimmed">
                    {detail}
                  </Text>
                </Group>
              );
            })}
            {apiProviders.flatMap((provider) =>
              (provider.balances ?? []).slice(0, 2).map((balance) => (
                <Group
                  key={`${provider.provider}:${provider.account_id ?? ""}:${balance.label}`}
                  justify="space-between"
                  gap="md"
                  wrap="wrap"
                >
                  <Text fw={600}>
                    {providerLabel(provider)} · {balance.label}
                  </Text>
                  <Text size="sm" c="dimmed">
                    {balance.value}
                  </Text>
                </Group>
              ))
            )}
            {apiProviders.some((provider) => (provider.balances ?? []).length === 0) && (
              <Text size="sm" c="dimmed">
                Configured API billing balance is not available in the latest view.
              </Text>
            )}
            {providers.length > 3 && (
              <Text size="xs" c="dimmed">
                And {providers.length - 3} more subscription accounts
              </Text>
            )}
          </Stack>
        ) : (
          <Text c="dimmed" size="sm">
            {stream.view ? "No subscription quota windows are available." : "Waiting for a quota snapshot."}
          </Text>
        )}
        {stream.health?.observed_at && (
          <Text size="xs" c="dimmed">
            Source checked {new Date(stream.health.observed_at).toLocaleString()}
          </Text>
        )}
        <Anchor href="/quotas" onClick={internalNavigation("/quotas", onNavigate)}>
          Open quotas
        </Anchor>
      </Stack>
    </Card>
  );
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
      <div hidden={currentPath !== "/"}>
        <Container component="main" size="lg" py="xl" className="dashboard-overview">
          <Stack gap="lg">
            <div>
              <Title order={1} mt={4}>
                Overview
              </Title>
            </div>
            <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg" className="dashboard-summary-grid">
              <QuotaSummary stream={quotaStream} onNavigate={navigate} />
              <SpendSummary stream={spendStream} onNavigate={() => navigate("/spending")} />
            </SimpleGrid>
          </Stack>
        </Container>
      </div>
      <div hidden={currentPath !== "/quotas"}>
        <QuotaPage stream={quotaStream} />
      </div>
      <div hidden={currentPath !== "/spending"}>
        <SpendApp
          active={currentPath === "/spending"}
          stream={spendStream}
          onEstimatePeriodChange={setEstimatePeriodId}
        />
      </div>
    </MantineProvider>
  );
}

restoreDashboardLocation();
createRoot(document.getElementById("root")!).render(<Dashboard />);
