import { Badge, Button, Divider, Grid, Group, Paper, SimpleGrid, Stack, Text, Title } from "@mantine/core";
import type { components } from "./schema";

type Schema = components["schemas"];
type Link = Schema["LinkSummary"];
type Item = Schema["ItemInventory"];
export type InventoryAccount = Item["accounts"][number];
type UpdateReason = NonNullable<Schema["LinkUpdateTokenRequest"]["reason"]>;

export function displayTime(value: string | null | undefined): string {
  return value ? new Date(value).toLocaleString() : "unknown";
}

function ProductBadges({ label, products }: { label: string; products: string[] }) {
  return (
    <Stack gap={4}>
      <Text size="xs" c="dimmed">
        {label}
      </Text>
      <Group gap="xs">
        {products.length > 0 ? (
          products.map((product) => (
            <Badge key={product} variant="light">
              {product}
            </Badge>
          ))
        ) : (
          <Text size="sm" c="dimmed">
            None recorded
          </Text>
        )}
      </Group>
    </Stack>
  );
}

function HistorySummary({ link }: { link: Link }) {
  if (![...link.products_requested, ...link.products_authorized].includes("transactions")) {
    return (
      <Text size="xs" c="dimmed">
        No transaction history requested.
      </Text>
    );
  }
  const known = link.observed_transaction_history_days != null;
  const dates =
    link.earliest_transaction_date && link.latest_transaction_date
      ? `, ${link.earliest_transaction_date} to ${link.latest_transaction_date}`
      : "";
  return (
    <Text size="xs" c="dimmed">
      {link.transaction_days_requested == null
        ? "Requested history unknown"
        : `Requested ${link.transaction_days_requested} days`}
      <br />
      {known
        ? `Observed ${link.observed_transaction_history_days} days${dates} · ${link.synced_transaction_count.toLocaleString()} transactions`
        : "No synced transactions yet"}
    </Text>
  );
}

export function linkName(link: Link | Item): string {
  return link.label || link.institution_name || link.item_id;
}

interface LinksProps {
  links: Link[];
  disabled: boolean;
  onUpdate: (link: Link, reason: UpdateReason) => void;
  onSync: (link: Link) => void;
  onRemove: (link: Link) => void;
}

export function ActiveLinks({ links, disabled, onUpdate, onSync, onRemove }: LinksProps) {
  return (
    <Stack component="section" aria-labelledby="links-heading" gap="sm">
      <Title id="links-heading" order={2} size="h3">
        Active links
      </Title>
      {links.length === 0 && <Text c="dimmed">No active Plaid links.</Text>}
      {links.map((link) => (
        <Paper key={link.item_id} component="article" withBorder p="md">
          <Stack gap="sm">
            <Group justify="space-between" align="flex-start">
              <div>
                <Title order={3} size="h4" className="identifier">
                  {linkName(link)}
                </Title>
                {link.label && link.institution_name && (
                  <Text size="sm" c="dimmed">
                    {link.institution_name}
                  </Text>
                )}
                <Text size="xs" c="dimmed" className="identifier">
                  Item: {link.item_id}
                </Text>
              </div>
              <Badge variant="light" color={link.status === "active" ? "teal" : "yellow"}>
                {link.status}
              </Badge>
            </Group>
            <Divider />
            <Grid>
              <Grid.Col span={{ base: 12, xs: 6, sm: 4 }}>
                <Stack gap="xs">
                  <ProductBadges label="Requested products" products={link.products_requested} />
                  <HistorySummary link={link} />
                  <ProductBadges label="Authorized products" products={link.products_authorized} />
                  <ProductBadges label="Billed products" products={link.products_billed} />
                </Stack>
              </Grid.Col>
              <Grid.Col span={{ base: 12, xs: 6, sm: 4 }}>
                <Text size="xs" c="dimmed">
                  Sync
                </Text>
                <Text size="sm">
                  {link.sync_running
                    ? "Sync in progress"
                    : link.last_synced_at
                      ? displayTime(link.last_synced_at)
                      : "Not yet synced"}
                </Text>
                <Text size="xs" c="dimmed" className="identifier">
                  Secret: {link.access_token_secret}
                </Text>
              </Grid.Col>
              <Grid.Col span={{ base: 12, sm: 4 }}>
                <Stack gap="xs" aria-label="Link actions">
                  {Boolean(link.addable_products?.length) && (
                    <Button variant="default" disabled={disabled} onClick={() => onUpdate(link, "add_scope")}>
                      Add {link.addable_products?.join(" + ")}
                    </Button>
                  )}
                  <SimpleGrid cols={2} spacing="xs">
                    <Button variant="default" disabled={disabled} onClick={() => onUpdate(link, "repair")}>
                      Repair link
                    </Button>
                    <Button variant="light" disabled={disabled} onClick={() => onUpdate(link, "select_accounts")}>
                      Manage shared accounts
                    </Button>
                    <Button variant="default" disabled={disabled || link.sync_running} onClick={() => onSync(link)}>
                      {link.sync_running ? "Syncing…" : "Sync data"}
                    </Button>
                    <Button color="red" variant="light" disabled={disabled} onClick={() => onRemove(link)}>
                      Remove link
                    </Button>
                  </SimpleGrid>
                </Stack>
              </Grid.Col>
            </Grid>
          </Stack>
        </Paper>
      ))}
    </Stack>
  );
}

function formatBalance(value: string | number | null | undefined, currency: string | null): string {
  if (value == null) return "—";
  if (currency && /^[A-Z]{3}$/.test(currency)) {
    return new Intl.NumberFormat(undefined, { style: "currency", currency }).format(Number(value));
  }
  return `${Number(value).toLocaleString()} ${currency || "currency unknown"}`;
}

function BalanceSummary({ account, detached }: { account: InventoryAccount; detached: boolean }) {
  if (!account.balance_captured_at)
    return (
      <Text size="sm" c="dimmed">
        No balance snapshot
      </Text>
    );
  const currency = account.balance_iso_currency_code || account.iso_currency_code;
  return (
    <Stack gap={2}>
      <Text size="sm">Current: {formatBalance(account.balance_current, currency)}</Text>
      <Text size="xs" c="dimmed">
        Available: {formatBalance(account.balance_available, currency)} · Limit:{" "}
        {formatBalance(account.balance_limit, currency)}
      </Text>
      <Text size="xs" c="dimmed">
        {detached ? "Last stored snapshot" : "Captured from Plaid"} · {displayTime(account.balance_captured_at)}
      </Text>
    </Stack>
  );
}

function AccountHistory({ account }: { account: InventoryAccount }) {
  if (!account.transaction_count && !account.investment_transaction_count) {
    return (
      <Text size="sm" c="dimmed">
        No synced transaction history
      </Text>
    );
  }
  return (
    <Stack gap={2}>
      {account.transaction_count > 0 && (
        <Text size="sm">{account.transaction_count.toLocaleString()} transactions</Text>
      )}
      {account.investment_transaction_count > 0 && (
        <Text size="sm">{account.investment_transaction_count.toLocaleString()} investment transactions</Text>
      )}
      <Text size="xs" c="dimmed">
        {account.earliest_transaction_date && account.latest_transaction_date
          ? `${account.earliest_transaction_date} to ${account.latest_transaction_date}`
          : "Date span unavailable"}
      </Text>
    </Stack>
  );
}

function syncSummary(item: Item): string {
  const time = displayTime(item.latest_sync_finished_at || item.latest_sync_started_at);
  if (item.latest_sync_status === "running") return `Sync in progress since ${time}`;
  if (item.latest_sync_status === "failed") return `Latest sync failed at ${time}`;
  if (item.latest_sync_status === "succeeded") return `Latest sync succeeded at ${time}`;
  return "Latest sync status unknown";
}

interface InventoryProps {
  items: Item[];
  disabled: boolean;
  onDelete: (item: Item, account: InventoryAccount) => void;
}

export function AccountInventory({ items, disabled, onDelete }: InventoryProps) {
  return (
    <Stack component="section" aria-labelledby="inventory-heading" gap="sm">
      <Title id="inventory-heading" order={2} size="h3">
        Account inventory
      </Title>
      <Text size="sm" c="dimmed">
        Membership and balances reflect the last stored listing from Plaid.
      </Text>
      {items.length === 0 && <Text c="dimmed">No linked Items.</Text>}
      {items.map((item) => (
        <Paper key={item.item_id} component="article" withBorder p="md">
          <Stack gap="sm">
            <div>
              <Title order={3} size="h4" className="identifier">
                {linkName(item)}
              </Title>
              <Text size="xs" c="dimmed" className="identifier">
                {item.institution_name || "Institution unknown"} · Item: {item.item_id} · Link status: {item.status}
              </Text>
              <Text size="xs" c="dimmed">
                {item.accounts_observed_at
                  ? `Last complete listing: ${displayTime(item.accounts_observed_at)}`
                  : "Membership unknown · awaiting first complete listing"}{" "}
                · {syncSummary(item)} · Last successful sync: {displayTime(item.last_successful_sync_at)}
              </Text>
            </div>
            {item.accounts.length === 0 && (
              <Text size="sm" c="dimmed">
                {item.accounts_observed_at
                  ? "Plaid returned no accounts in the last complete listing."
                  : "No account inventory yet."}
              </Text>
            )}
            {item.accounts.map((account) => {
              const detached = Boolean(item.accounts_observed_at && account.detached_at);
              const membership = !item.accounts_observed_at ? "Unknown" : detached ? "Detached" : "Current";
              return (
                <Stack key={account.account_id} gap="sm">
                  <Divider />
                  <Group justify="space-between" align="flex-start">
                    <div>
                      <Title order={4} size="h5" className="identifier">
                        {account.name}
                        {account.mask ? ` ···${account.mask}` : ""}
                      </Title>
                      {account.official_name && (
                        <Text size="xs" c="dimmed">
                          {account.official_name}
                        </Text>
                      )}
                      <Text size="xs" c="dimmed">
                        {account.type}
                        {account.subtype ? ` / ${account.subtype}` : ""}
                      </Text>
                      <Text size="xs" c="dimmed" className="identifier">
                        Account: {account.account_id}
                      </Text>
                    </div>
                    <Badge variant="light" color={membership === "Current" ? "teal" : "yellow"}>
                      {membership}
                    </Badge>
                  </Group>
                  <SimpleGrid cols={{ base: 2, md: 4 }} spacing="sm">
                    <Stack gap={2}>
                      {detached && (
                        <Text size="xs" c="dimmed">
                          Detached at {displayTime(account.detached_at)}
                        </Text>
                      )}
                      <Text size="xs" c="dimmed">
                        Last seen: {displayTime(account.last_seen_at)}
                      </Text>
                    </Stack>
                    <BalanceSummary account={account} detached={detached} />
                    <AccountHistory account={account} />
                    {detached && (
                      <Button
                        size="xs"
                        color="red"
                        variant="light"
                        disabled={disabled}
                        onClick={() => onDelete(item, account)}
                      >
                        Delete local data
                      </Button>
                    )}
                  </SimpleGrid>
                </Stack>
              );
            })}
          </Stack>
        </Paper>
      ))}
    </Stack>
  );
}
