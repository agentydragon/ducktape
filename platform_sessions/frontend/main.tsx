import "@mantine/core/styles.css";
import {
  Alert,
  Button,
  Card,
  Container,
  Flex,
  Group,
  MantineProvider,
  NativeSelect,
  Stack,
  Text,
  Textarea,
  Title,
} from "@mantine/core";
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { createRoot } from "react-dom/client";
import {
  endpoint,
  identifyExport,
  integrationRefreshIntervalMs,
  integrationsFrom,
  object,
  protobufCandidate,
  protobufImportMessage,
  protobufStatus,
  signedOut,
  type ImportResult,
  type Integration,
  type ManualProbe,
  type SessionStatus,
} from "./session_model";
import { IntegrationCard } from "./integration_card";

function App() {
  const [integrations, setIntegrations] = useState<Integration[]>([]);
  const [statuses, setStatuses] = useState<Record<string, SessionStatus>>({});
  const [checking, setChecking] = useState<Record<string, boolean>>({});
  const [probeMessages, setProbeMessages] = useState<Record<string, ManualProbe>>({});
  const [integrationError, setIntegrationError] = useState<string | null>(null);
  const [sessionText, setSessionText] = useState("");
  const [selectedInstance, setSelectedInstance] = useState<string | null>(null);
  const [importing, setImporting] = useState(false);
  const [importResult, setImportResult] = useState<ImportResult | null>(null);
  const importingRef = useRef(false);
  const integrationRefreshSequence = useRef(0);
  const refreshSequence = useRef(new Map<string, number>());

  const refresh = useCallback(async (integration: Integration) => {
    const sequence = (refreshSequence.current.get(integration.id) ?? 0) + 1;
    refreshSequence.current.set(integration.id, sequence);
    try {
      const response = await fetch(`${endpoint(integration.id)}/session`, {
        credentials: "same-origin",
        cache: "no-store",
      });
      if (signedOut(response)) return;
      if (!response.ok) throw new Error("Status unavailable");
      const data: unknown = await response.json();
      if (sequence !== refreshSequence.current.get(integration.id) || importingRef.current) return;
      setStatuses((current) => ({ ...current, [integration.id]: protobufStatus(object(data)) }));
    } catch {
      if (sequence !== refreshSequence.current.get(integration.id) || importingRef.current) return;
      setStatuses((current) => ({
        ...current,
        [integration.id]: { state: "unavailable", message: "Status unavailable", details: [] },
      }));
    }
  }, []);

  const refreshAfterInteractive = (integration: Integration) => {
    setProbeMessages((current) => {
      const next = { ...current };
      delete next[integration.id];
      return next;
    });
    setStatuses((current) => ({
      ...current,
      [integration.id]: { state: "checking", message: "Checking session…", details: [] },
    }));
    void refresh(integration);
  };

  const refreshIntegrations = useCallback(async () => {
    const sequence = ++integrationRefreshSequence.current;
    const response = await fetch("/api/instances", {
      credentials: "same-origin",
      cache: "no-store",
    });
    if (signedOut(response)) return null;
    if (!response.ok) throw new Error("Integrations unavailable");
    const data: unknown = await response.json();
    const entries = integrationsFrom(data);
    if (sequence !== integrationRefreshSequence.current || importingRef.current) return null;
    setIntegrations(entries);
    setIntegrationError(null);
    return entries;
  }, []);

  useEffect(() => {
    let current = true;
    const initialize = async () => {
      try {
        const entries = await refreshIntegrations();
        if (!current || !entries) return;
        await Promise.all(entries.map(refresh));
      } catch {
        if (current) setIntegrationError("Could not load integrations. We'll retry automatically in 30 seconds.");
      }
    };
    void initialize();
    const timer = window.setInterval(() => {
      if (importingRef.current) return;
      void refreshIntegrations()
        .then((entries) => {
          if (!current || !entries || importingRef.current) return;
          return Promise.all(entries.map(refresh));
        })
        .catch(() => {
          // Keep the last good metadata and status visible until a later refresh succeeds.
        });
    }, integrationRefreshIntervalMs);
    return () => {
      current = false;
      window.clearInterval(timer);
      integrationRefreshSequence.current++;
    };
  }, [refresh, refreshIntegrations]);

  const identified = useMemo(() => identifyExport(sessionText.trim()), [sessionText]);
  const matches = useMemo(
    () => (identified ? integrations.filter((integration) => integration.type === identified.provider) : []),
    [identified, integrations]
  );
  const detectionMessage = !identified
    ? "Paste a JSON session export from the integration’s export instructions."
    : matches.length === 0
      ? `${identified.provider} is not enabled on this service.`
      : matches.length === 1
        ? `Detected ${matches[0].id} session`
        : `Choose which ${identified.provider} integration to replace.`;

  const verify = async (integration: Integration) => {
    if (importingRef.current) return;
    setChecking((current) => ({ ...current, [integration.id]: true }));
    try {
      const response = await fetch(`${endpoint(integration.id)}:probe`, {
        method: "POST",
        credentials: "same-origin",
        cache: "no-store",
      });
      if (signedOut(response)) return;
      if (!response.ok) throw new Error("Verification unavailable");
      const result = object(object(await response.json()).result);
      const messages: Record<string, string> = {
        verified: "Last check: verified.",
        reauthenticationRequired: "Last check: sign in again.",
        challengeRequired: "Last check: security challenge required.",
        upstreamUnavailable: "Last check: provider unavailable.",
        outcomeUnknown: "Last check: outcome unknown; credentials may have changed.",
        noSession: "Last check: no session configured.",
        failure: "Last check: failed.",
      };
      const outcome = Object.keys(messages).find((name) => Object.prototype.hasOwnProperty.call(result, name));
      setProbeMessages((current) => ({
        ...current,
        [integration.id]: {
          message: (outcome && messages[outcome]) ?? "Last check: outcome unknown.",
          outcome:
            !outcome || outcome === "outcomeUnknown"
              ? "unknown"
              : outcome.replace(/([a-z])([A-Z])/g, "$1 $2").toLowerCase(),
          completedAt: typeof result.completedAt === "string" ? result.completedAt : undefined,
        },
      }));
      await refresh(integration);
      if (outcome === "outcomeUnknown" || !outcome)
        setStatuses((current) => ({
          ...current,
          [integration.id]: {
            ...(current[integration.id] ?? { details: [] }),
            state: "outcome_unknown",
            message: "Check outcome unknown",
          },
        }));
    } catch {
      setProbeMessages((current) => ({
        ...current,
        [integration.id]: { message: "Last check: outcome unknown; credentials may have changed.", outcome: "unknown" },
      }));
      setStatuses((current) => ({
        ...current,
        [integration.id]: {
          ...(current[integration.id] ?? { state: "unavailable", details: [] }),
          state: "outcome_unknown",
          message: "Check outcome unknown",
        },
      }));
    } finally {
      setChecking((current) => ({ ...current, [integration.id]: false }));
    }
  };

  const finishInteractiveSignIn = async (integration: Integration) => {
    const response = await fetch(`${endpoint(integration.id)}:finishInteractiveSignIn`, {
      method: "POST",
      credentials: "same-origin",
      cache: "no-store",
    });
    if (signedOut(response)) throw new Error("signed out");
    if (!response.ok) throw new Error("Could not confirm sign-in. Check the session status before trying again.");
    const result = object(object(await response.json()).result);
    await refresh(integration);
    if (Object.prototype.hasOwnProperty.call(result, "challengeRequired"))
      throw new Error("The provider requires a security challenge. Complete it in the browser, then finish again.");
    if (Object.prototype.hasOwnProperty.call(result, "reauthenticationRequired"))
      throw new Error("Sign-in is incomplete. Continue in the browser, then finish again.");
    if (!Object.prototype.hasOwnProperty.call(result, "verified"))
      throw new Error("Sign-in could not be verified. Check the session status before trying again.");
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (importingRef.current) return;
    const payload = identifyExport(sessionText.trim());
    const matching = payload ? integrations.filter((integration) => integration.type === payload.provider) : [];
    if (!payload) {
      setImportResult({
        kind: "error",
        message: "Unrecognized session export. Copy a fresh JSON export using the integration’s instructions.",
      });
      return;
    }
    if (matching.length === 0) {
      setImportResult({
        kind: "error",
        message: `${payload.provider} is not enabled on this service. The session was not sent.`,
      });
      return;
    }
    const selected = matching.length === 1 ? matching[0] : matching.find((item) => item.id === selectedInstance);
    if (!selected) {
      setImportResult({ kind: "error", message: "Choose which integration to replace." });
      return;
    }
    importingRef.current = true;
    setImporting(true);
    setProbeMessages((current) => {
      const next = { ...current };
      delete next[selected.id];
      return next;
    });
    setSessionText("");
    setSelectedInstance(null);
    try {
      setImportResult({ kind: "pending", message: `Verifying the ${selected.id} session…` });
      const response = await fetch(`${endpoint(selected.id)}:importSession`, {
        method: "POST",
        credentials: "same-origin",
        cache: "no-store",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(protobufCandidate(payload)),
      });
      if (!response.ok) throw new Error("Import unavailable");
      const result = object(await response.json());
      const outcomes = [
        "installed",
        "rejected",
        "reauthenticationRequired",
        "challengeRequired",
        "upstreamUnavailable",
        "failure",
        "outcomeUnknown",
      ];
      const selectedOutcomes = outcomes.filter((field) => Object.prototype.hasOwnProperty.call(result, field));
      if (selectedOutcomes.length !== 1) throw new Error("Invalid import result");
      setImportResult(
        selectedOutcomes[0] === "installed"
          ? { kind: "success", message: `${selected.id} session imported.` }
          : { kind: "error", message: `${protobufImportMessage(result)} Obtain a fresh export before importing again.` }
      );
    } catch {
      setImportResult({
        kind: "error",
        message:
          "The import outcome is unknown. Obtain a fresh export before importing again; do not reuse the submitted export.",
      });
    } finally {
      importingRef.current = false;
      setImporting(false);
      await refresh(selected);
    }
  };

  return (
    <MantineProvider defaultColorScheme="auto" withCssVariables={false} withGlobalClasses={false}>
      <Container size="lg" py="xl">
        <Stack gap="xl">
          <Group component="header" justify="space-between" align="flex-start">
            <div>
              <Title order={1}>Platform sessions</Title>
              <Text c="dimmed">Browser sessions for your connected services.</Text>
            </div>
            <form action="/auth/logout" method="post">
              <Button type="submit" variant="default">
                Sign out
              </Button>
            </form>
          </Group>
          <Stack component="main" gap="lg">
            {integrationError ? (
              <Alert color="red" role="status">
                {integrationError}
              </Alert>
            ) : null}
            {integrations.length > 0 ? (
              <Flex gap="md" wrap="wrap">
                {integrations.map((integration) => (
                  <IntegrationCard
                    key={integration.id}
                    info={integration}
                    status={statuses[integration.id]}
                    checking={Boolean(checking[integration.id])}
                    importing={importing}
                    manualProbe={probeMessages[integration.id]}
                    onVerify={verify}
                    onFinish={finishInteractiveSignIn}
                    onBrowserStatusChange={refreshAfterInteractive}
                  />
                ))}
              </Flex>
            ) : integrationError ? null : (
              <Text c="dimmed" role="status">
                Loading integrations…
              </Text>
            )}
            <Card component="section" withBorder padding="lg" radius="md" aria-labelledby="import-heading">
              <Stack gap="md">
                <div>
                  <Title id="import-heading" order={2}>
                    Import a session
                  </Title>
                  <Text c="dimmed">
                    Open an integration’s export instructions above, copy its session, then paste it here. If the
                    response is interrupted, obtain a fresh export before importing again.
                  </Text>
                </div>
                <form onSubmit={(event) => void submit(event)}>
                  <Stack gap="sm">
                    <Textarea
                      label="Session export"
                      value={sessionText}
                      onChange={(event) => {
                        setSessionText(event.currentTarget.value);
                        setSelectedInstance(null);
                      }}
                      required
                      rows={6}
                      autoComplete="off"
                      spellCheck={false}
                    />
                    <Text c="dimmed" size="sm" aria-live="polite">
                      {detectionMessage}
                    </Text>
                    {matches.length > 1 ? (
                      <NativeSelect
                        label="Choose an integration"
                        value={selectedInstance ?? ""}
                        onChange={(event) => setSelectedInstance(event.currentTarget.value || null)}
                      >
                        <option value="">Choose which session to replace</option>
                        {matches.map((integration) => (
                          <option key={integration.id} value={integration.id}>
                            {integration.id}
                          </option>
                        ))}
                      </NativeSelect>
                    ) : null}
                    <Group>
                      <Button type="submit" loading={importing}>
                        Verify and import
                      </Button>
                    </Group>
                    {importResult ? (
                      <Alert
                        color={
                          importResult.kind === "success" ? "green" : importResult.kind === "pending" ? "blue" : "red"
                        }
                        role="status"
                        aria-live="polite"
                      >
                        {importResult.message}
                      </Alert>
                    ) : null}
                  </Stack>
                </form>
                <Text c="dimmed" size="sm">
                  Treat session exports like passwords. Clear the clipboard after importing.
                </Text>
              </Stack>
            </Card>
          </Stack>
        </Stack>
      </Container>
    </MantineProvider>
  );
}

const root = document.getElementById("root");
if (!root) throw new Error("Missing root element");
createRoot(root).render(<App />);
