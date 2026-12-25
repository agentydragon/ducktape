import { useEffect, useState } from "react";
import { Badge, Burger, Container, Group, Menu, Paper, Tabs, VisuallyHidden } from "@mantine/core";

import { ConfigurationPage } from "./configuration";
import { NetWorthPage } from "./net_worth";
import { SpendingPage } from "./spending";
import { SustainabilityPage } from "./sustainability";
import { TransactionsPage } from "./transactions";
import { useSpendData } from "./use_spend_data";
import { streamIsHealthyCurrent, type EventStreamState } from "../event_stream";
import type { SpendView } from "./schema";
import type { EstimatePeriodId, SpendTab, TransactionPeriodId } from "./types";

export type { SpendView } from "./schema";

const spendTabs: { value: SpendTab; label: string }[] = [
  { value: "spending", label: "Spending" },
  { value: "transactions", label: "Transactions" },
  { value: "configuration", label: "Configuration" },
  { value: "sustainability", label: "Sustainability" },
  { value: "net-worth", label: "Net Worth" },
];

function tabForHash(hash: string): SpendTab {
  const path = hash.split("?")[0];
  if (path === "#/transactions") return "transactions";
  if (path === "#/configuration") return "configuration";
  if (path === "#/sustainability") return "sustainability";
  if (path === "#/net-worth") return "net-worth";
  return "spending";
}

export function SpendApp({
  stream,
  selectedEstimatePeriodId,
  onEstimatePeriodChange,
}: {
  stream: EventStreamState<SpendView>;
  selectedEstimatePeriodId: EstimatePeriodId | null;
  onEstimatePeriodChange: (periodId: EstimatePeriodId | null) => void;
}) {
  const [activeTab, setActiveTab] = useState<SpendTab>(() => tabForHash(window.location.hash));
  const [navigationMenuOpened, setNavigationMenuOpened] = useState(false);
  const [purchase, setPurchase] = useState<number | string>("");
  const [transactionPeriodId, setTransactionPeriodId] = useState<TransactionPeriodId>("rolling_30d");

  useEffect(() => {
    if (window.location.pathname === "/spending" && !window.location.hash) {
      window.history.replaceState(null, "", "/spending#/spending");
    }
    const updateTab = () => setActiveTab(tabForHash(window.location.hash));
    window.addEventListener("hashchange", updateTab);
    window.addEventListener("popstate", updateTab);
    return () => {
      window.removeEventListener("hashchange", updateTab);
      window.removeEventListener("popstate", updateTab);
    };
  }, []);

  const spendData = useSpendData({ activeTab, selectedEstimatePeriodId, transactionPeriodId, stream });

  return (
    <Tabs
      value={activeTab}
      onChange={(tab) => {
        if (tab) window.location.hash = `/${tab}`;
      }}
      keepMounted={false}
      variant="pills"
      color="teal"
    >
      <Paper component="nav" aria-label="Spending navigation" radius={0} withBorder>
        <Container size="lg" py="xs">
          <Group justify="space-between" wrap="nowrap">
            <Tabs.List aria-label="Spend pages" visibleFrom="lg">
              {spendTabs.map((tab) => (
                <Tabs.Tab key={tab.value} value={tab.value}>
                  {tab.label}
                </Tabs.Tab>
              ))}
            </Tabs.List>
            <Menu
              position="bottom-start"
              opened={navigationMenuOpened}
              onChange={setNavigationMenuOpened}
              withinPortal={false}
            >
              <Menu.Target>
                <Burger
                  opened={navigationMenuOpened}
                  aria-label={navigationMenuOpened ? "Close page navigation" : "Open page navigation"}
                  size="sm"
                  hiddenFrom="lg"
                />
              </Menu.Target>
              <Menu.Dropdown hiddenFrom="lg">
                {spendTabs.map((tab) => (
                  <Menu.Item
                    key={tab.value}
                    aria-current={activeTab === tab.value ? "page" : undefined}
                    onClick={() => {
                      window.location.hash = `/${tab.value}`;
                    }}
                  >
                    {tab.label}
                  </Menu.Item>
                ))}
              </Menu.Dropdown>
            </Menu>
            {activeTab === "spending" && (
              <Badge color={streamIsHealthyCurrent(stream) ? "teal" : "gray"} variant="dot" aria-live="polite">
                {spendData.connectionState}
              </Badge>
            )}
          </Group>
        </Container>
      </Paper>
      <Container component="main" size="lg" py="xl">
        <VisuallyHidden component="h1">{spendTabs.find((tab) => tab.value === activeTab)?.label}</VisuallyHidden>
        <Tabs.Panel value="spending">
          <SpendingPage
            view={spendData.view}
            error={spendData.error ?? (stream.health?.detail || null)}
            estimatePeriodId={spendData.estimatePeriodId}
            estimatePending={spendData.estimatePending}
            purchase={purchase}
            onPurchaseChange={setPurchase}
            onEstimatePeriodChange={onEstimatePeriodChange}
          />
        </Tabs.Panel>
        <Tabs.Panel value="transactions">
          <TransactionsPage
            transactions={
              spendData.transactions?.requested_period_id === transactionPeriodId ? spendData.transactions : null
            }
            loading={spendData.transactionsLoading}
            error={spendData.transactionsError}
            periodId={transactionPeriodId}
            onPeriodChange={setTransactionPeriodId}
          />
        </Tabs.Panel>
        <Tabs.Panel value="configuration">
          <ConfigurationPage
            configuration={spendData.configuration}
            loading={spendData.configurationLoading}
            error={spendData.configurationError}
          />
        </Tabs.Panel>
        <Tabs.Panel value="sustainability">
          <SustainabilityPage />
        </Tabs.Panel>
        <Tabs.Panel value="net-worth">
          <NetWorthPage />
        </Tabs.Panel>
      </Container>
    </Tabs>
  );
}
