import { useCallback, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  Alert,
  Box,
  Button,
  Container,
  Group,
  Loader,
  MantineProvider,
  Modal,
  Stack,
  Text,
  Title,
  createTheme,
} from "@mantine/core";
import "@mantine/core/styles.css";
import "./styles.css";
import {
  accountPath,
  clearPendingLink,
  errorMessage,
  finishPlaid,
  get,
  linkPath,
  openPlaid,
  pendingRedirect,
  post,
} from "./api";
import type { PendingLink } from "./api";
import { ConnectInstitution } from "./connect";
import { CopyableId, LinkItems, linkName } from "./inventory";
import type { InventoryAccount, UpdateReason } from "./inventory";
import type { components, paths } from "./schema";

type Schema = components["schemas"];
type Link = Schema["LinkSummary"];
type Item = Schema["ItemInventory"];
type DeletePreview =
  paths["/api/links/{item_id}/accounts/{account_id}/deletion-preview"]["get"]["responses"][200]["content"]["application/json"];
type Confirmation = { type: "remove"; link: Link } | { type: "delete"; preview: DeletePreview };

const theme = createTheme({
  components: {
    Button: Button.extend({
      classNames: { root: "action-button", label: "action-button-label" },
    }),
  },
});

function DeletionDetails({ preview }: { preview: DeletePreview }) {
  const account = preview.account;
  const history =
    preview.earliest_history_date && preview.latest_history_date
      ? `${preview.earliest_history_date} to ${preview.latest_history_date}`
      : "No dated history";
  const counts = [
    [preview.transaction_records, "transaction records, including removed records"],
    [preview.investment_transaction_records, "investment transaction records"],
    [preview.balance_snapshot_records, "balance snapshots"],
    [preview.holding_snapshot_records, "holding snapshots"],
    [preview.liability_snapshot_records, "liability snapshots"],
  ] as const;
  return (
    <Stack gap="xs">
      <Text size="sm" fw={600}>
        {account.name}
        {account.mask ? ` ···${account.mask}` : ""}
      </Text>
      <Group gap="sm">
        <CopyableId label="Account ID" value={account.account_id} />
        <CopyableId label="Item ID" value={preview.item_id} />
      </Group>
      <Text size="sm">History: {history}</Text>
      <Stack component="ul" gap={2} my={0} pl="lg">
        {counts.map(([count, label]) => (
          <Text component="li" size="sm" key={label}>
            {count.toLocaleString()} {label}
          </Text>
        ))}
      </Stack>
      <Text size="sm">
        The Item and audit records remain. Plaid can import this account again if it returns it in a later sync.
      </Text>
    </Stack>
  );
}

function App() {
  const [config, setConfig] = useState<Schema["WebConfigResponse"] | null>(null);
  const [links, setLinks] = useState<Link[]>([]);
  const [inventory, setInventory] = useState<Item[]>([]);
  const [busy, setBusy] = useState(false);
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);
  const [status, setStatus] = useState<{ text: string; error?: boolean; runId?: string } | null>(null);

  const refresh = useCallback(async () => {
    const [active, accounts] = await Promise.all([get<Link[]>("/api/links"), get<Item[]>("/api/account-inventory")]);
    setLinks(active);
    setInventory(accounts);
  }, []);

  const showError = useCallback((error: unknown) => setStatus({ text: errorMessage(error), error: true }), []);

  const startPlaid = useCallback(
    (pending: PendingLink, redirectUri?: string) => {
      setBusy(true);
      try {
        openPlaid(
          pending,
          (token, metadata) => {
            void (async () => {
              try {
                setStatus({ text: await finishPlaid(pending, token, metadata) });
              } catch (error) {
                showError(error);
              } finally {
                clearPendingLink();
                try {
                  await refresh();
                } catch (error) {
                  // Keep a mutation failure when the refresh also fails.
                  setStatus((previous) => (previous?.error ? previous : { text: errorMessage(error), error: true }));
                }
                setBusy(false);
              }
            })();
          },
          (error) => {
            clearPendingLink();
            setBusy(false);
            setStatus(
              error
                ? {
                    text: error.display_message || error.error_message || "Plaid Link exited with an error.",
                    error: true,
                  }
                : null
            );
          },
          redirectUri
        );
      } catch (error) {
        clearPendingLink();
        setBusy(false);
        showError(error);
      }
    },
    [refresh, showError]
  );

  useEffect(() => {
    void (async () => {
      try {
        const [settings] = await Promise.all([get<Schema["WebConfigResponse"]>("/api/config"), refresh()]);
        setConfig(settings);
        const pending = pendingRedirect();
        if (pending) {
          setStatus({ text: "Completing Plaid redirect…" });
          startPlaid(pending, window.location.href);
        }
      } catch (error) {
        showError(error);
      }
    })();
  }, [refresh, showError, startPlaid]);

  async function preparePlaid(text: string, prepare: () => Promise<PendingLink>) {
    setBusy(true);
    setStatus({ text });
    try {
      startPlaid(await prepare());
    } catch (error) {
      setBusy(false);
      showError(error);
    }
  }

  function connect(
    institution: Schema["InstitutionProductsResponse"],
    label: string,
    request: Schema["LinkTokenRequest"]
  ) {
    void preparePlaid("Creating Plaid Link session…", async () => {
      const token = await post<Schema["LinkTokenResponse"]>("/api/link-token", request);
      return {
        ...token,
        mode: "new",
        label: label || null,
        institution_id: institution.institution_id,
        institution_name: institution.name,
      };
    });
  }

  function update(link: Link, reason: UpdateReason) {
    const messages = {
      add_scope: "Opening Plaid consent for the new products…",
      select_accounts: "In Plaid, select every account you want to share. Unselected accounts will stop syncing.",
    };
    const request: Schema["LinkUpdateTokenRequest"] = {
      reason,
      products: reason === "add_scope" ? link.addable_products : undefined,
    };
    void preparePlaid(messages[reason], async () => {
      const { link_token, products } = await post<Schema["LinkUpdateTokenResponse"]>(
        `${linkPath(link.item_id)}/update-link-token`,
        request
      );
      return { mode: "update", item_id: link.item_id, link_token, products };
    });
  }

  async function runAction(text: string, action: () => Promise<void>) {
    setBusy(true);
    setStatus({ text });
    try {
      await action();
    } catch (error) {
      showError(error);
    } finally {
      setBusy(false);
    }
  }

  function sync(link: Link) {
    void runAction("Syncing link…", async () => {
      try {
        const { run_id } = await post<Schema["SyncResponse"]>(`${linkPath(link.item_id)}/sync`);
        setStatus({ text: "Sync completed.", runId: run_id });
      } finally {
        await refresh();
      }
    });
  }

  function previewDelete(item: Item, account: InventoryAccount) {
    void runAction("Preparing account deletion preview…", async () => {
      const preview = await get<DeletePreview>(`${accountPath(item.item_id, account.account_id)}/deletion-preview`);
      setConfirmation({ type: "delete", preview });
      setStatus(null);
    });
  }

  function confirmAction() {
    if (!confirmation) return;
    setConfirmation(null);
    if (confirmation.type === "remove") {
      void runAction("Removing link…", async () => {
        await post(`${linkPath(confirmation.link.item_id)}/remove`);
        await refresh();
        setStatus({ text: "Link removed." });
      });
    } else {
      const { preview } = confirmation;
      void runAction("Deleting local account data…", async () => {
        try {
          await post(`${accountPath(preview.item_id, preview.account.account_id)}/delete-local-data`, preview);
          setStatus({ text: `Deleted locally mirrored data for ${preview.account.name}.` });
        } finally {
          await refresh();
        }
      });
    }
  }

  return (
    <Container component="main" size="lg" py="xl">
      <Stack gap="xl">
        <Group component="header" justify="space-between">
          <Title order={1}>Plaid Links</Title>
          <Box component="form" action="/auth/logout" method="post">
            <Button variant="default" type="submit">
              Sign out
            </Button>
          </Box>
        </Group>
        {status && (
          <Alert color={status.error ? "red" : "blue"} role={status.error ? "alert" : "status"} className="identifier">
            {status.text}
            {status.runId && <CopyableId label="Sync run ID" value={status.runId} />}
          </Alert>
        )}
        {config ? (
          <>
            <ConnectInstitution config={config} disabled={busy} onConnect={connect} />
            <LinkItems
              links={links}
              items={inventory}
              disabled={busy}
              onUpdate={update}
              onSync={sync}
              onRemove={(link) => setConfirmation({ type: "remove", link })}
              onDelete={previewDelete}
            />
          </>
        ) : (
          !status?.error && (
            <Group role="status">
              <Loader size="sm" />
              Loading Plaid links…
            </Group>
          )
        )}
      </Stack>
      <Modal
        opened={confirmation !== null}
        onClose={() => setConfirmation(null)}
        title={confirmation?.type === "remove" ? "Unlink Plaid Item?" : "Delete local account data?"}
        centered
      >
        <Stack>
          {confirmation?.type === "remove" && (
            <Text size="sm">
              Remove {linkName(confirmation.link)} and delete its access-token Secret and locally mirrored data,
              including transaction history?
            </Text>
          )}
          {confirmation?.type === "delete" && <DeletionDetails preview={confirmation.preview} />}
          <Group justify="flex-end">
            <Button variant="default" data-autofocus onClick={() => setConfirmation(null)}>
              Cancel
            </Button>
            <Button color="red" onClick={confirmAction}>
              {confirmation?.type === "remove" ? "Unlink" : "Delete local data"}
            </Button>
          </Group>
        </Stack>
      </Modal>
    </Container>
  );
}

const root = document.getElementById("root");
if (root)
  createRoot(root).render(
    <MantineProvider theme={theme} defaultColorScheme="auto">
      <App />
    </MantineProvider>
  );
