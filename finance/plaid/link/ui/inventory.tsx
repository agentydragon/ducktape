import {
  ActionIcon,
  Badge,
  Button,
  Code,
  CopyButton,
  Divider,
  Grid,
  Group,
  Paper,
  SimpleGrid,
  Stack,
  Table,
  Text,
  Title,
  Tooltip,
  VisuallyHidden,
} from "@mantine/core";
import IconCheck from "@tabler/icons-react/dist/esm/icons/IconCheck.mjs";
import IconCopy from "@tabler/icons-react/dist/esm/icons/IconCopy.mjs";
import IconLinkOff from "@tabler/icons-react/dist/esm/icons/IconLinkOff.mjs";
import IconPlus from "@tabler/icons-react/dist/esm/icons/IconPlus.mjs";
import IconRefresh from "@tabler/icons-react/dist/esm/icons/IconRefresh.mjs";
import IconSettings from "@tabler/icons-react/dist/esm/icons/IconSettings.mjs";
import IconTrash from "@tabler/icons-react/dist/esm/icons/IconTrash.mjs";
import type { ReactNode } from "react";
import type { components } from "./schema";

type Schema = components["schemas"];
type Link = Schema["LinkSummary"];
type Item = Schema["ItemInventory"];
export type InventoryAccount = Item["accounts"][number];
export type UpdateReason = "select_accounts" | "add_scope";

function displayTime(value: string | null | undefined): string {
  return value ? new Date(value).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "Unknown";
}

export function CopyableId({ label, value }: { label: string; value: string }) {
  return (
    <Group gap={4} wrap="nowrap">
      <Text size="xs" c="dimmed">
        {label}
      </Text>
      <Code>{value.length > 12 ? `${value.slice(0, 10)}…` : value}</Code>
      <CopyButton value={value}>
        {({ copied, copy }) => (
          <Tooltip label={copied ? "Copied" : `Copy ${label}`}>
            <ActionIcon
              variant="subtle"
              color={copied ? "teal" : "gray"}
              size="sm"
              aria-label={copied ? `${label} copied` : `Copy ${label}`}
              onClick={copy}
            >
              {copied ? <IconCheck size={14} aria-hidden /> : <IconCopy size={14} aria-hidden />}
            </ActionIcon>
          </Tooltip>
        )}
      </CopyButton>
    </Group>
  );
}

function Detail({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <Text component="dt" size="xs" c="dimmed">
        {label}
      </Text>
      <Text component="dd" size="sm" m={0}>
        {children}
      </Text>
    </>
  );
}

function ProductAccess({ link }: { link: Link }) {
  const states = [
    { label: "Requested", products: link.products_requested },
    { label: "Authorized", products: link.products_authorized },
    { label: "Billed", products: link.products_billed },
  ];
  const products = [...new Set(states.flatMap((state) => state.products))];

  return (
    <Stack gap={4}>
      <Text component="h3" size="sm" fw={600} m={0}>
        Products
      </Text>
      {products.length ? (
        <Table fz="xs" horizontalSpacing={4} verticalSpacing={4}>
          <Table.Thead>
            <Table.Tr>
              <Table.Th scope="col">
                <VisuallyHidden>Product</VisuallyHidden>
              </Table.Th>
              {states.map(({ label }) => (
                <Table.Th key={label} scope="col" ta="center">
                  {label}
                </Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {products.map((product) => (
              <Table.Tr key={product}>
                <Table.Th scope="row" fw={400} className="identifier">
                  {product}
                </Table.Th>
                {states.map(({ label, products: inState }) => (
                  <Table.Td key={label} ta="center">
                    {inState.includes(product) ? (
                      <>
                        <IconCheck size={14} color="var(--mantine-color-teal-text)" aria-hidden />
                        <VisuallyHidden>Yes</VisuallyHidden>
                      </>
                    ) : (
                      <>
                        <Text span c="dimmed" aria-hidden inherit>
                          —
                        </Text>
                        <VisuallyHidden>No</VisuallyHidden>
                      </>
                    )}
                  </Table.Td>
                ))}
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      ) : (
        <Text size="sm" c="dimmed">
          No products recorded
        </Text>
      )}
    </Stack>
  );
}

function TransactionHistory({ link }: { link: Link }) {
  const requested =
    link.products_requested.includes("transactions") || link.products_authorized.includes("transactions");
  const { earliest_transaction_date: first, latest_transaction_date: last } = link;
  return (
    <Stack gap={4}>
      <Text component="h3" size="sm" fw={600} m={0}>
        Transaction history
      </Text>
      {requested ? (
        <dl className="details">
          <Detail label="Requested">
            {link.transaction_days_requested == null ? "Unknown" : `${link.transaction_days_requested} days`}
          </Detail>
          {link.observed_transaction_history_days != null ? (
            <>
              <Detail label="Observed">{link.observed_transaction_history_days} days</Detail>
              <Detail label="Transactions">{link.synced_transaction_count.toLocaleString()}</Detail>
              {first && last && (
                <Detail label="Date range">
                  {first} – {last}
                </Detail>
              )}
            </>
          ) : (
            <Detail label="Observed">No synced transactions yet</Detail>
          )}
        </dl>
      ) : (
        <Text size="sm" c="dimmed">
          No transaction history requested
        </Text>
      )}
    </Stack>
  );
}

function SyncDetails({ item, link }: { item?: Item; link?: Link }) {
  const latest = item?.latest_sync_status;
  const successful = item?.last_successful_sync_at ?? link?.last_synced_at;
  return (
    <Stack gap={4}>
      <Text component="h3" size="sm" fw={600} m={0}>
        Sync and account listing
      </Text>
      <dl className="details">
        {latest === "running" || link?.sync_running ? (
          <Detail label="In progress">{displayTime(item?.latest_sync_started_at)}</Detail>
        ) : latest === "failed" ? (
          <Detail label="Last failure">{displayTime(item?.latest_sync_finished_at)}</Detail>
        ) : null}
        <Detail label="Last success">{successful ? displayTime(successful) : "No successful sync recorded"}</Detail>
        {item && (
          <Detail label="Account listing">
            {item.accounts_observed_at ? displayTime(item.accounts_observed_at) : "Awaiting first complete listing"}
          </Detail>
        )}
      </dl>
    </Stack>
  );
}

function formatBalance(value: string | number, currency: string | null): string {
  if (currency && /^[A-Z]{3}$/.test(currency)) {
    return new Intl.NumberFormat(undefined, { style: "currency", currency }).format(Number(value));
  }
  return `${Number(value).toLocaleString()} ${currency || "currency unknown"}`;
}

function AccountBalance({ account }: { account: InventoryAccount }) {
  const currency = account.balance_iso_currency_code || account.iso_currency_code;
  const balances = [
    ["Current", account.balance_current],
    ["Available", account.balance_available],
    ["Limit", account.balance_limit],
  ] as const;
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600}>
        Balance snapshot
      </Text>
      {account.balance_captured_at ? (
        <>
          <Text size="xs" c="dimmed">
            {displayTime(account.balance_captured_at)}
          </Text>
          <dl className="details">
            {balances.map(
              ([label, value]) =>
                value != null && (
                  <Detail key={label} label={label}>
                    {formatBalance(value, currency)}
                  </Detail>
                )
            )}
          </dl>
        </>
      ) : (
        <Text size="sm" c="dimmed">
          No snapshot
        </Text>
      )}
    </Stack>
  );
}

function AccountHistory({ account }: { account: InventoryAccount }) {
  const { earliest_transaction_date: first, latest_transaction_date: last } = account;
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600}>
        Mirrored history
      </Text>
      {account.transaction_count || account.investment_transaction_count ? (
        <dl className="details">
          {account.transaction_count > 0 && (
            <Detail label="Transactions">{account.transaction_count.toLocaleString()}</Detail>
          )}
          {account.investment_transaction_count > 0 && (
            <Detail label="Investment transactions">{account.investment_transaction_count.toLocaleString()}</Detail>
          )}
          <Detail label="Date range">{first && last ? `${first} – ${last}` : "Unknown"}</Detail>
        </dl>
      ) : (
        <Text size="sm" c="dimmed">
          No synced transactions
        </Text>
      )}
    </Stack>
  );
}

function Account({
  account,
  item,
  disabled,
  onDelete,
}: {
  account: InventoryAccount;
  item: Item;
  disabled: boolean;
  onDelete: (item: Item, account: InventoryAccount) => void;
}) {
  const detached = Boolean(item.accounts_observed_at && account.detached_at);
  const membership = !item.accounts_observed_at ? "Membership unknown" : detached ? "Detached" : "Shared";
  return (
    <Paper component="section" withBorder p="sm" aria-label={account.name}>
      <Grid>
        <Grid.Col span={{ base: 12, sm: 4 }}>
          <Stack gap={4}>
            <Group gap="xs">
              <Title order={4} size="h5" className="identifier">
                {account.name}
                {account.mask && ` ···${account.mask}`}
              </Title>
              <Badge size="sm" variant="light" color={membership === "Shared" ? "teal" : "yellow"}>
                {membership}
              </Badge>
            </Group>
            {account.official_name && account.official_name !== account.name && (
              <Text size="xs" c="dimmed" className="identifier">
                {account.official_name}
              </Text>
            )}
            <Text size="xs" c="dimmed" tt="capitalize">
              {account.subtype || account.type}
            </Text>
            <CopyableId label="Account ID" value={account.account_id} />
            {(detached || !item.accounts_observed_at) && (
              <dl className="details">
                <Detail label="Last seen">{displayTime(account.last_seen_at)}</Detail>
                {detached && <Detail label="Detached since">{displayTime(account.detached_at)}</Detail>}
              </dl>
            )}
            {detached && (
              <Button
                size="xs"
                color="red"
                variant="subtle"
                w="fit-content"
                leftSection={<IconTrash size={14} aria-hidden />}
                disabled={disabled}
                onClick={() => onDelete(item, account)}
              >
                Delete local data
              </Button>
            )}
          </Stack>
        </Grid.Col>
        <Grid.Col span={{ base: 12, xs: 6, sm: 4 }}>
          <AccountBalance account={account} />
        </Grid.Col>
        <Grid.Col span={{ base: 12, xs: 6, sm: 4 }}>
          <AccountHistory account={account} />
        </Grid.Col>
      </Grid>
    </Paper>
  );
}

export function linkName(link: Pick<Item, "label" | "institution_name">): string {
  return link.label || link.institution_name || "Plaid Item";
}

interface LinkItemsProps {
  links: Link[];
  items: Item[];
  disabled: boolean;
  onUpdate: (link: Link, reason: UpdateReason) => void;
  onSync: (link: Link) => void;
  onRemove: (link: Link) => void;
  onDelete: (item: Item, account: InventoryAccount) => void;
}

export function LinkItems({ links, items, disabled, onUpdate, onSync, onRemove, onDelete }: LinkItemsProps) {
  const byId = new Map<string, { link?: Link; item?: Item }>(links.map((link) => [link.item_id, { link }]));
  for (const item of items) {
    byId.set(item.item_id, { ...byId.get(item.item_id), item });
  }

  return (
    <Stack component="section" aria-label="Plaid Items" gap="md">
      {byId.size === 0 && <Text c="dimmed">No linked Items.</Text>}
      {Array.from(byId, ([id, { link, item }]) => {
        const institution = link?.institution_name ?? item?.institution_name;
        const name = linkName({ label: link?.label ?? item?.label ?? null, institution_name: institution ?? null });
        const status = link?.status ?? item?.status;
        const syncing = link?.sync_running || item?.latest_sync_status === "running";
        return (
          <Paper key={id} component="article" aria-label={name} withBorder p="md">
            <Stack gap="md">
              <Group align="flex-start" justify="space-between">
                <Stack gap={4}>
                  <Group gap="xs">
                    <Title order={2} size="h3" className="identifier">
                      {name}
                    </Title>
                    <Badge variant="light" color={status === "active" ? "teal" : "yellow"}>
                      {status}
                    </Badge>
                  </Group>
                  {institution && institution !== name && (
                    <Text size="sm" c="dimmed">
                      {institution}
                    </Text>
                  )}
                  <Group gap="sm">
                    <CopyableId label="Item ID" value={id} />
                    {link && <CopyableId label="Secret name" value={link.access_token_secret} />}
                  </Group>
                </Stack>
                {link && (
                  <SimpleGrid
                    aria-label="Link actions"
                    cols={{ base: 2, xs: link.addable_products?.length ? 4 : 3 }}
                    spacing="xs"
                  >
                    <Button
                      variant="light"
                      size="xs"
                      leftSection={<IconSettings size={15} aria-hidden />}
                      disabled={disabled}
                      onClick={() => onUpdate(link, "select_accounts")}
                    >
                      Update link
                    </Button>
                    {Boolean(link.addable_products?.length) && (
                      <Tooltip label={`Request ${link.addable_products?.join(", ")}`}>
                        <Button
                          variant="default"
                          size="xs"
                          leftSection={<IconPlus size={15} aria-hidden />}
                          disabled={disabled}
                          onClick={() => onUpdate(link, "add_scope")}
                        >
                          Add products
                        </Button>
                      </Tooltip>
                    )}
                    <Button
                      variant="default"
                      size="xs"
                      leftSection={<IconRefresh size={15} aria-hidden />}
                      disabled={disabled || syncing}
                      onClick={() => onSync(link)}
                    >
                      {syncing ? "Syncing…" : "Sync data"}
                    </Button>
                    <Button
                      color="red"
                      variant="subtle"
                      size="xs"
                      leftSection={<IconLinkOff size={15} aria-hidden />}
                      disabled={disabled}
                      onClick={() => onRemove(link)}
                    >
                      Unlink
                    </Button>
                  </SimpleGrid>
                )}
              </Group>
              <Divider />
              <SimpleGrid cols={{ base: 1, sm: link ? 3 : 1 }} spacing="lg">
                {link && <ProductAccess link={link} />}
                {link && <TransactionHistory link={link} />}
                <SyncDetails item={item} link={link} />
              </SimpleGrid>
              <Stack gap="xs">
                <Title order={3} size="h4">
                  Accounts
                </Title>
                {item?.accounts.length ? (
                  item.accounts.map((account) => (
                    <Account
                      key={account.account_id}
                      account={account}
                      item={item}
                      disabled={disabled}
                      onDelete={onDelete}
                    />
                  ))
                ) : (
                  <Text size="sm" c="dimmed">
                    {item?.accounts_observed_at
                      ? "Plaid returned no accounts in the last complete listing."
                      : "No account inventory yet."}
                  </Text>
                )}
              </Stack>
            </Stack>
          </Paper>
        );
      })}
    </Stack>
  );
}
