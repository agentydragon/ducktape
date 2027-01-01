import { Alert, Button, Checkbox, Code, Group, NativeSelect, Paper, Stack, Text, TextInput } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useState } from "react";

import { IdentityLink } from "../references/links";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { required, timestampText } from "../transport/response_fields";
import { Verdict } from "../../action_service/api/action_service_pb";
import { type DecideConnectionEnrollmentResponse, GrantStatus } from "../../mcp_edge/api/connection_service_pb";
import { streamRegistry } from "../transport/stream_status";
import { Placeholder } from "../ui/placeholder";
import { TimeAgo } from "../ui/time_ago";
import { decideConsent, previewConsent, type ConsentDecision, type ConsentPreview } from "./connection_service_client";

function continueAuthorization(url: string): void {
  window.location.assign(url);
}

/** Only the authenticated BFF can supply the continuation; client metadata is display-only. */
export function ConnectionConsent({
  handle,
  navigate = continueAuthorization,
}: {
  handle: string;
  navigate?: (url: string) => void;
}): JSX.Element {
  const [preview, setPreview] = useState<ConsentPreview | null>(null);
  const [name, setName] = useState("");
  const [identityName, setIdentityName] = useState("");
  const [connectionId, setConnectionId] = useState("new");
  const [confirmed, setConfirmed] = useState(false);
  const [readError, setReadError] = useState<string | null>(null);
  const [completed, setCompleted] = useState<"allow" | "deny" | null>(null);
  const [readSince] = useState(() => streamRegistry.now());

  useEffect(() => {
    let active = true;
    void previewConsent(handle).then(
      (value) => {
        if (!active) return;
        setPreview(value);
        setName(value.enrollment.clientName ?? "");
      },
      (failure: unknown) => {
        if (active) setReadError(displayableError(failure));
      }
    );
    return () => {
      active = false;
    };
  }, [handle]);

  const client = preview?.enrollment.clientName ?? "Unnamed client";
  const denyChange = itemMutation("connection-request", handle, "deny", `Deny ${client}`);
  const authorizeChange = itemMutation("connection-request", handle, "authorize", `Authorize ${client}`);
  function finish(result: DecideConnectionEnrollmentResponse): void {
    const verdict = result.verdict === Verdict.ALLOW ? "allow" : "deny";
    setCompleted(verdict);
    if (verdict === "allow" && result.redirectUrl !== undefined) navigate(result.redirectUrl);
  }
  const denial = useMutation({
    ...denyChange,
    mutationFn: (decision: ConsentDecision) => decideConsent(handle, decision),
    onSuccess: finish,
  });
  const authorization = useMutation({
    ...authorizeChange,
    mutationFn: (decision: ConsentDecision) => decideConsent(handle, decision),
    onSuccess: finish,
  });
  const denyProgress = useMutationProgress(denyChange.mutationKey);
  const authorizeProgress = useMutationProgress(authorizeChange.mutationKey);
  const decision = useMutationProgress(["connection-request", handle]);

  const heading = (
    <TopbarTitle>
      <PageTitleBar
        name={
          completed === null
            ? "Connect to Agentplane Actions"
            : completed === "deny"
              ? "Connection denied"
              : "Continue authorization"
        }
      />
    </TopbarTitle>
  );
  if (completed !== null) {
    return (
      <>
        {heading}
        <Text>
          {completed === "deny"
            ? "No access was granted. You can close this tab."
            : "Continuing to the identity provider. Access is not active until OAuth authorization finishes."}
        </Text>
      </>
    );
  }

  const identities = preview?.identities ?? [];
  const selectedIdentity = identities.find((candidate) => candidate.name === identityName);
  const existing = preview?.connections.find((connection) => connection.id === connectionId);
  const form = (
    <Paper withBorder p="lg" maw={760} w="100%" mx="auto">
      <Stack>
        {readError && (
          <Text role="alert" c="red">
            {readError}
          </Text>
        )}
        {!preview && !readError && (
          <Placeholder waitingFor="authorization request" since={readSince} shape="lines" count={4} />
        )}
        {preview && (
          <>
            <Stack gap={4}>
              <Text fw={600}>Registered client (client-supplied name)</Text>
              <Text style={{ overflowWrap: "anywhere" }}>{client}</Text>
              <Text size="sm">Client ID</Text>
              <Code style={{ overflowWrap: "anywhere" }}>{preview.enrollment.clientId}</Code>
              <Text size="sm">Validated OAuth redirect</Text>
              <Code style={{ overflowWrap: "anywhere" }}>{preview.enrollment.redirectUri}</Code>
              <Text size="xs" c="dimmed">
                Expires <TimeAgo value={required(timestampText(preview.enrollment.expiresAt), "enrollment expiry")} />
              </Text>
            </Stack>
            <NativeSelect
              label="Connection"
              name="connection"
              data={[
                { value: "new", label: "Create a new Connection" },
                ...preview.connections.map((connection) => ({
                  value: connection.id,
                  label: `${connection.displayName} · ${connection.id}`,
                })),
              ]}
              value={connectionId}
              onChange={(event) => {
                setConnectionId(event.currentTarget.value);
                setConfirmed(false);
              }}
            />
            {connectionId === "new" ? (
              <TextInput
                label="Connection name"
                description="A name for this particular client connection, such as Claude on wyrm2."
                value={name}
                maxLength={200}
                onChange={(event) => setName(event.currentTarget.value)}
                required
              />
            ) : (
              existing && (
                <Alert
                  color="orange"
                  title={`Replace authorization for ${existing.displayName}?`}
                  data-reconnect-review
                >
                  <Stack gap="xs">
                    <Text size="sm" style={{ overflowWrap: "anywhere" }}>
                      Connection {existing.id} · reviewed version {existing.version.toString()}
                    </Text>
                    {existing.grants.map((grant) => (
                      <Text key={grant.id} size="sm" style={{ overflowWrap: "anywhere" }}>
                        Acts as{" "}
                        {grant.identity?.uid ? (
                          <IdentityLink uid={grant.identity.uid} recordedName={grant.identity.name} />
                        ) : (
                          grant.identity?.name || "an unrecorded Identity"
                        )}{" "}
                        · {grantStatusLabel(grant.status)} · client {grant.clientId} · issuer {grant.issuer}
                      </Text>
                    ))}
                    <Text size="sm">
                      Fresh OAuth replaces this Connection’s authority with{" "}
                      {selectedIdentity ? (
                        <IdentityLink uid={selectedIdentity.uid} recordedName={selectedIdentity.name} />
                      ) : (
                        "the Identity chosen below"
                      )}
                      . Old grants are revoked when token exchange reserves the replacement, even if issuance then
                      fails. History is preserved; already claimed work is not stopped.
                    </Text>
                    <Checkbox
                      label="I confirm replacing this Connection’s authority"
                      checked={confirmed}
                      onChange={(event) => setConfirmed(event.currentTarget.checked)}
                    />
                  </Stack>
                </Alert>
              )
            )}
            <NativeSelect
              label="Identity"
              name="identity"
              description="The live policy Identity this connection will act as."
              data={[
                { value: "", label: "Choose an Identity" },
                ...identities.map((candidate) => ({
                  value: candidate.name,
                  label: candidate.name,
                })),
              ]}
              value={identityName}
              onChange={(event) => {
                setIdentityName(event.currentTarget.value);
                setConfirmed(false);
              }}
              required
            />
            {identities.length === 0 && (
              <Text c="orange">No live Identities exist in this policy namespace. You can deny this request.</Text>
            )}
            <Text size="sm">
              The selected Identity and its current UID are recorded as this Connection’s authority. What it may do
              without an operator is whatever its PolicyBindings allow; everything else waits for human approval. Each
              submitted Action records the specific client connection.
            </Text>
            {decision.error && (
              <>
                <Text role="alert" c="red">
                  {decision.error}
                </Text>
                <Text size="sm">
                  If the decision was recorded, deciding again is refused: start a new authorization from your MCP
                  client.
                </Text>
              </>
            )}
            <Group justify="flex-end">
              <Button
                ref={denyProgress.shownBy}
                color="red"
                variant="light"
                disabled={authorizeProgress.pending}
                loading={denyProgress.pending}
                onClick={() => denial.mutate({ verdict: "deny", expectedVersion: preview.enrollment.version })}
              >
                Deny
              </Button>
              <Button
                ref={authorizeProgress.shownBy}
                disabled={
                  denyProgress.pending ||
                  !selectedIdentity ||
                  (connectionId === "new" ? !name.trim() : !existing || !confirmed)
                }
                loading={authorizeProgress.pending}
                onClick={() => {
                  if (!selectedIdentity) return;
                  authorization.mutate({
                    verdict: "allow",
                    expectedVersion: preview.enrollment.version,
                    connection: existing
                      ? {
                          kind: "reconnect",
                          connectionId: existing.id,
                          expectedVersion: existing.version,
                          authorityChangeConfirmed: true,
                        }
                      : { kind: "new", displayName: name.trim() },
                    identity: selectedIdentity,
                  });
                }}
              >
                Authorize
              </Button>
            </Group>
          </>
        )}
      </Stack>
    </Paper>
  );
  return (
    <>
      {heading}
      {form}
    </>
  );
}

function grantStatusLabel(status: GrantStatus): string {
  switch (status) {
    case GrantStatus.PENDING:
      return "pending";
    case GrantStatus.ACTIVE:
      return "active";
    case GrantStatus.REVOKED:
      return "revoked";
    case GrantStatus.UNSPECIFIED:
    default:
      throw new Error(`Unknown grant status ${status}`);
  }
}
