import { useState, type JSX } from "react";
import { Button, Group, Modal, Stack, Tabs, Text, Title } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";

import { Connections } from "../connections/management";
import { McpServers } from "../actions/mcp/mcp_servers";
import { PushSettings } from "../actions/push/settings";

import { readHistoryCacheUsage, type HistoryCacheUsage } from "../storage/history_cache";
import { streamRegistry } from "../transport/stream_status";
import { Placeholder } from "../ui/placeholder";

export type SettingsTab = "oauth-clients" | "mcp-servers" | "notifications" | "storage";

const TABS: SettingsTab[] = ["oauth-clients", "mcp-servers", "notifications", "storage"];

export function isSettingsTab(value: string | null): value is SettingsTab {
  return TABS.includes(value as SettingsTab);
}

function bytes(value: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let index = 0;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index++;
  }
  return `${value.toLocaleString(undefined, { maximumFractionDigits: 1 })} ${units[index]}`;
}

type StorageUsage = { cache: HistoryCacheUsage | null | "error"; site?: StorageEstimate };

async function readStorageUsage(): Promise<StorageUsage> {
  const [cache, site] = await Promise.all([
    readHistoryCacheUsage().catch(() => "error" as const),
    navigator.storage?.estimate?.().catch(() => undefined),
  ]);
  return { cache, site };
}

function StorageSettings(): JSX.Element {
  // Read again on every visit and on Refresh, showing the last numbers meanwhile.
  const usage = useQuery({ queryKey: ["storage-usage"], queryFn: readStorageUsage, staleTime: 0 });
  const [since] = useState(() => streamRegistry.now());
  const snapshot = usage.data;
  return (
    <Stack gap="sm">
      <Group justify="space-between">
        <Title order={3}>Session history cache</Title>
        <Button size="xs" variant="default" loading={usage.isFetching} onClick={() => void usage.refetch()}>
          Refresh
        </Button>
      </Group>
      {!snapshot ? (
        <Placeholder waitingFor="storage usage" since={since} shape="lines" count={3} />
      ) : (
        <>
          {snapshot.cache === "error" ? (
            <Text role="alert">Could not read cache usage.</Text>
          ) : snapshot.cache === null ? (
            <Text>This browser keeps Session history in memory only.</Text>
          ) : (
            <div>
              <Text fw={600}>{bytes(snapshot.cache.bytes)} of saved history</Text>
              <Text size="sm">
                {snapshot.cache.sessions.toLocaleString()} {snapshot.cache.sessions === 1 ? "session" : "sessions"}
              </Text>
              <Text c="dimmed" size="sm">
                Cleared on sign-out.
              </Text>
            </div>
          )}
          <div>
            <Text fw={600}>Site storage</Text>
            <Text size="sm">
              {snapshot.site?.usage !== undefined && snapshot.site.quota !== undefined
                ? `${bytes(snapshot.site.usage)} of ${bytes(snapshot.site.quota)} used (estimated)`
                : "Estimate unavailable."}
            </Text>
          </div>
        </>
      )}
    </Stack>
  );
}

export function Settings({
  opened,
  tab,
  onTabChange,
  onClose,
}: {
  opened: boolean;
  tab: SettingsTab;
  onTabChange: (tab: SettingsTab) => void;
  onClose: () => void;
}): JSX.Element {
  return (
    <Modal.Stack>
      <Modal stackId="settings" opened={opened} onClose={onClose} title="Settings" size="xl">
        <Tabs
          styles={{
            list: { flexWrap: "nowrap", overflowX: "auto" },
            tab: { paddingInline: "clamp(4px, 1.5vw, 16px)", flexShrink: 0 },
          }}
          value={tab}
          onChange={(value) => isSettingsTab(value) && onTabChange(value)}
        >
          <Tabs.List>
            <Tabs.Tab value="oauth-clients">OAuth clients</Tabs.Tab>
            <Tabs.Tab value="mcp-servers">MCP servers</Tabs.Tab>
            <Tabs.Tab value="notifications">Notifications</Tabs.Tab>
            <Tabs.Tab value="storage">Storage</Tabs.Tab>
          </Tabs.List>
          <Tabs.Panel value="oauth-clients" pt="sm">
            <Connections />
          </Tabs.Panel>
          <Tabs.Panel value="mcp-servers" pt="sm">
            <McpServers />
          </Tabs.Panel>
          <Tabs.Panel value="notifications" pt="sm">
            <PushSettings />
          </Tabs.Panel>
          <Tabs.Panel value="storage" pt="sm">
            {opened && tab === "storage" && <StorageSettings />}
          </Tabs.Panel>
        </Tabs>
      </Modal>
    </Modal.Stack>
  );
}
