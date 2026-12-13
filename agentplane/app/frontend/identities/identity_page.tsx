import { Anchor, Alert, Button, Group, MultiSelect, Select, Stack, Tabs, Text, Title } from "@mantine/core";
import { type JSX, useState } from "react";

import { useSearchParams } from "react-router";

import type { Identity, PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import { HelpTooltip } from "../../../../util/frontend/help_tooltip";
import { sandboxInventoryFresh, useRequiredSandboxesLive } from "../sandboxes/live";
import { useCredentialMetadata } from "../egress/credential_watch";
import { ActionPolicyWatch } from "../actions/policy";
import { EffectivePolicySets } from "../policy/effective_sets";
import { BINDING_GRANT_HELP, BindingsTable } from "../policy/table";
import { IconArrowLeft } from "../ui/icons";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { TopbarTitle } from "../shell/topbar";
import { kubernetesAccounts } from "./accounts";
import { ConfirmIdentityDelete } from "./delete";
import { identityOrigin } from "./origin";
import { identityBindings, type IdentityBindings } from "./references";
import { AccountsReached, OriginBadge } from "./summary";
import { grantIdentityPolicyBinding } from "./client";
import { displayableError, fetchText } from "../transport/client";
import { IDENTITY_UID_LABEL } from "../policy/metadata";

function ManageBindings({
  identity,
  bindings,
  sets,
}: {
  identity: Identity;
  bindings: PolicyBinding[];
  sets: PolicySet[];
}): JSX.Element {
  const [picked, setPicked] = useState<string[]>([]);
  const [duration, setDuration] = useState("forever");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const id = identity.identity!;
  function sandboxOwner(binding: PolicyBinding) {
    return binding.ownerReferences.find(
      (owner) =>
        owner.kind === "Sandbox" &&
        owner.apiVersion === "agentplane.allegedly.works/v1alpha1" &&
        !owner.controller &&
        owner.name &&
        owner.uid
    );
  }
  function canRevoke(binding: PolicyBinding): boolean {
    if ("kustomize.toolkit.fluxcd.io/name" in binding.labels) return false;
    return Boolean(
      sandboxOwner(binding) || (binding.ownerReferences.length === 0 && binding.labels[IDENTITY_UID_LABEL] === id.uid)
    );
  }
  async function revoke(binding: PolicyBinding): Promise<void> {
    if (!binding.identity?.name || !binding.identity.uid || !id.name || !id.uid) return;
    const owner = sandboxOwner(binding);
    const path = owner
      ? `/sandboxes/${encodeURIComponent(binding.identity.namespace)}/${encodeURIComponent(owner.name)}/policy-bindings/${encodeURIComponent(binding.identity.name)}?${new URLSearchParams({ sandboxUid: owner.uid, bindingUid: binding.identity.uid })}`
      : `/identities/${encodeURIComponent(id.name)}/policy-bindings/${encodeURIComponent(binding.identity.name)}?${new URLSearchParams({ identityUid: id.uid, bindingUid: binding.identity.uid })}`;
    try {
      await fetchText(`/upstream/policy/v1${path}`, { method: "DELETE" });
      setError(null);
    } catch (failure) {
      setError(displayableError(failure));
    }
  }
  async function grant(): Promise<void> {
    setBusy(true);
    try {
      await grantIdentityPolicyBinding(
        identity,
        picked,
        duration === "forever" ? undefined : new Date(Date.now() + Number(duration) * 3_600_000).toISOString()
      );
      setPicked([]);
      setError(null);
    } catch (failure) {
      setError(displayableError(failure));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Stack gap="xs">
      <Text size="sm">Grants apply to every client and workload using this Identity.</Text>
      <Group align="flex-end">
        <MultiSelect
          label="Policy sets"
          data={sets.flatMap((set) => (set.identity?.name ? [set.identity.name] : []))}
          value={picked}
          onChange={setPicked}
          hidePickedOptions
          style={{ flex: "1 1 12rem" }}
        />
        <Select
          label="For"
          allowDeselect={false}
          value={duration}
          onChange={(value) => setDuration(value ?? "forever")}
          w="8rem"
          data={[
            { value: "1", label: "1 hour" },
            { value: "4", label: "4 hours" },
            { value: "24", label: "1 day" },
            { value: "168", label: "7 days" },
            { value: "forever", label: "Until revoked" },
          ]}
        />
        <Button onClick={() => void grant()} disabled={!picked.length || busy}>
          Grant policy sets
        </Button>
      </Group>
      {error && (
        <Text c="red" role="alert">
          {error}
        </Text>
      )}
      <BindingsTable
        bindings={bindings}
        policySets={sets}
        onRevoke={(binding) => void revoke(binding)}
        canRevoke={canRevoke}
        subjectKind="identity"
      />
    </Stack>
  );
}

function DeleteIdentity({
  identity,
  split,
  onDeleted,
}: {
  identity: Identity;
  split: IdentityBindings;
  onDeleted: () => void;
}): JSX.Element {
  const [confirming, setConfirming] = useState(false);
  return (
    <Stack component="section" aria-label="Delete identity" gap="xs">
      <Title order={5}>Delete</Title>
      <Text size="sm" c="dimmed">
        Deleting it also deletes what it owns: {split.own.length} {split.own.length === 1 ? "binding" : "bindings"}. The
        Policy Controller checks what still references it before you confirm.
      </Text>
      <Group>
        <Button color="red" variant="light" onClick={() => setConfirming(true)}>
          Delete identity
        </Button>
      </Group>
      <ConfirmIdentityDelete
        identity={identity}
        opened={confirming}
        onClose={() => setConfirming(false)}
        onDeleted={onDeleted}
      />
    </Stack>
  );
}

/** One identity: what it is, the Kubernetes accounts it reaches, its grants, and its delete. */
export function IdentityPage({
  name,
  onBack,
  onDeleted,
}: {
  name: string;
  onBack: () => void;
  onDeleted: () => void;
}): JSX.Element {
  const [params, setParams] = useSearchParams();
  const selected = params.get("tab");
  const tab = selected === "bindings" || selected === "actions" ? selected : "sets";
  const inventory = useRequiredSandboxesLive();
  const sandboxes = inventory.snapshot?.filter((box) => box.identityName === name);
  const { identities, error: identityError } = useIdentities();
  const identity = identities?.find((candidate) => candidate.identity?.name === name) ?? null;
  // Select the exact Identity incarnation so a same-name replacement starts a separate watch.
  const identityUID = identity?.identity?.uid;
  const policy = usePolicyResources(identityUID ? { case: "identityUid", value: identityUID } : undefined, identityUID);
  const credentials = useCredentialMetadata();
  const error = identityError ?? policy.error;
  const resources = policy.resources;
  const split = identity && resources ? identityBindings(identity, resources.bindings) : null;
  const sets = new Map((resources?.sets ?? []).map((set) => [set.identity?.name ?? "", set]));
  return (
    <Stack>
      <TopbarTitle>
        <Group gap="xs" wrap="nowrap">
          <Button variant="subtle" px={4} aria-label="All identities" onClick={onBack}>
            <IconArrowLeft size={16} />
          </Button>
          <Title order={1} size="h4">
            {name}
          </Title>
        </Group>
      </TopbarTitle>
      {error && (
        <Alert color="red" role="alert">
          Could not load the identity: {error}
        </Alert>
      )}
      {identities && !identity && <Text>No identity named {name}.</Text>}
      {(!identities || (identity && !resources)) && !error && <Text role="status">Loading identity…</Text>}
      {identity && resources && split && (
        <>
          <Stack gap={4}>
            <Text>{identity.spec?.description}</Text>
            <Group gap="xs">
              <OriginBadge origin={identityOrigin(identity)} />
            </Group>
          </Stack>
          <Stack component="section" aria-label="Sandboxes using this identity" gap={4}>
            <Title order={5}>Sandboxes using this identity</Title>
            {!sandboxInventoryFresh(inventory) && (
              <Text size="sm" c="dimmed">
                Waiting for current sandbox inventory…
              </Text>
            )}
            {sandboxInventoryFresh(inventory) && sandboxes?.length === 0 && <Text size="sm">None</Text>}
            {sandboxes?.map(
              ({ target }) =>
                target && (
                  <Anchor size="sm" key={target.uid} href={`/#/sandboxes/${encodeURIComponent(target.name)}`}>
                    {target.name}
                  </Anchor>
                )
            )}
          </Stack>
          <Stack component="section" aria-label="Kubernetes accounts" gap="xs">
            <Title order={5}>Kubernetes accounts</Title>
            <Text size="sm" c="dimmed">
              The ServiceAccounts this identity&apos;s bindings let it act as on the API server.
            </Text>
            <AccountsReached reached={kubernetesAccounts(resources.bindings, sets, credentials)} />
          </Stack>
          <Tabs
            value={tab}
            onChange={(value) => {
              if (!value) return;
              const next = new URLSearchParams(params);
              if (value !== "sets") next.set("tab", value);
              else next.delete("tab");
              setParams(next, { replace: true });
            }}
          >
            <Tabs.List>
              <Tabs.Tab value="sets">Policy sets</Tabs.Tab>
              <Tabs.Tab value="bindings">Bindings</Tabs.Tab>
              <Tabs.Tab value="actions">Action policy</Tabs.Tab>
            </Tabs.List>
            <Tabs.Panel value="sets" pt="sm">
              <Stack gap="xs">
                <Text size="sm" c="dimmed">
                  Policy sets named by current bindings. Each service decides which rules apply to a request.
                </Text>
                <EffectivePolicySets identityName={name} bindings={resources.bindings} sets={resources.sets} />
              </Stack>
            </Tabs.Panel>
            <Tabs.Panel value="bindings" pt="sm">
              <Stack component="section" aria-label={`Bindings for ${name}`} gap="xs">
                <Group gap={4}>
                  <Title order={5}>Bindings</Title>
                  <HelpTooltip topic="Bindings" description={BINDING_GRANT_HELP} />
                </Group>
                <ManageBindings
                  key={identity.identity?.uid}
                  identity={identity}
                  bindings={resources.bindings}
                  sets={resources.sets}
                />
              </Stack>
            </Tabs.Panel>
            <Tabs.Panel value="actions" pt="sm">
              {tab === "actions" && identity.identity?.uid && (
                <ActionPolicyWatch subject={{ name, uid: identity.identity.uid }} />
              )}
            </Tabs.Panel>
          </Tabs>
          <DeleteIdentity key={identity.identity?.uid} identity={identity} split={split} onDeleted={onDeleted} />
        </>
      )}
    </Stack>
  );
}
