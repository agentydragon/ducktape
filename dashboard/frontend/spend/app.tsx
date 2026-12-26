import { useState } from "react";
import { Badge, Burger, Container, Group, Menu, Paper, Tabs, VisuallyHidden } from "@mantine/core";

import { ConfigurationPage } from "./configuration";
import { NetWorthPage } from "./net_worth";
import { SpendingPage } from "./spending";
import { SustainabilityPage } from "./sustainability";
import { TransactionsPage } from "./transactions";
import { useSpendData } from "./use_spend_data";
import { streamIsHealthyCurrent, streamObservedAt, type EventStreamState } from "../event_stream";
import { spendTabs } from "../routes";
import type { SpendView } from "./schema";
import type { EstimatePeriodId, SpendTab, TransactionPeriodId } from "./types";

export type { SpendView } from "./schema";

export function SpendApp({
  stream,
  activeTab,
  onTabNavigate,
  selectedEstimatePeriodId,
  onEstimatePeriodChange,
}: {
  stream: EventStreamState<SpendView>;
  activeTab: SpendTab | null;
  onTabNavigate: (tab: SpendTab) => void;
  selectedEstimatePeriodId: EstimatePeriodId | null;
  onEstimatePeriodChange: (periodId: EstimatePeriodId | null) => void;
}) {
  const [navigationMenuOpened, setNavigationMenuOpened] = useState(false);
  const [purchase, setPurchase] = useState<number | string>("");
  const [transactionPeriodId, setTransactionPeriodId] = useState<TransactionPeriodId>("rolling_30d");

  const spendData = useSpendData({ activeTab, selectedEstimatePeriodId, transactionPeriodId, stream });

  return (
    <Tabs
      value={activeTab}
      onChange={(tab) => {
        if (tab) onTabNavigate(tab as SpendTab);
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
                      onTabNavigate(tab.value);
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
            observedAt={streamObservedAt(stream)}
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
