import { Anchor, Button, Group, MultiSelect, Select, Stack, Tabs, Text, Title } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useState } from "react";

import { useSearchParams } from "react-router";

import type { Identity, PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";
import { HelpTooltip } from "../../../util/frontend/help_tooltip";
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
import { grantIdentityPolicyBinding, revokeIdentityPolicyBinding, revokeSandboxPolicyBinding } from "./client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { IDENTITY_UID_LABEL, policySetsByUid } from "../policy/metadata";

function ManageBindings({
  identity,
  bindings,
  sets,
  current,
}: {
  identity: Identity;
  bindings: PolicyBinding[];
  sets: PolicySet[];
  /** Whether the bindings shown are current; grants and revokes wait until they are. */
  current: boolean;
}): JSX.Element {
  const [picked, setPicked] = useState<string[]>([]);
  const [duration, setDuration] = useState("forever");
  const id = identity.identity!;
  const grantChange = itemMutation("identity", id.uid, "grant", `Grant policy sets to ${id.name}`);
  const grant = useMutation({
    ...grantChange,
    mutationFn: ({ sets, until }: { sets: string[]; until: string | undefined }) =>
      grantIdentityPolicyBinding(identity, sets, until),
    onSuccess: () => setPicked([]),
  });
  const granting = useMutationProgress(grantChange.mutationKey);
  function revokeTarget(binding: PolicyBinding) {
    if ("kustomize.toolkit.fluxcd.io/name" in binding.labels) return;
    const owner = binding.environmentOwner;
    if (owner) {
      if (owner.controllerManaged || !owner.uid || binding.ownerReferences.length) return;
      return { revoke: revokeSandboxPolicyBinding, uid: owner.uid };
    }
    if (binding.ownerReferences.length) {
      const legacy = binding.ownerReferences.find(
        (ref) =>
          ref.kind === "Sandbox" &&
          ref.apiVersion === "agentplane.allegedly.works/v1alpha1" &&
          !ref.controller &&
          ref.name &&
          ref.uid
      );
      if (legacy) return { revoke: revokeSandboxPolicyBinding, uid: legacy.uid };
      return;
    }
    if (id.uid && binding.labels[IDENTITY_UID_LABEL] === id.uid) {
      return { revoke: revokeIdentityPolicyBinding, uid: id.uid };
    }
  }
  async function revoke(binding: PolicyBinding): Promise<void> {
    const target = revokeTarget(binding);
    if (target && binding.identity?.uid) await target.revoke(target.uid, binding.identity.uid);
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
        <Button
          ref={granting.shownBy}
          loading={granting.pending}
          disabled={!granting.pending && (!current || !picked.length)}
          onClick={() =>
            grant.mutate({
              sets: picked,
              until:
                duration === "forever" ? undefined : new Date(Date.now() + Number(duration) * 3_600_000).toISOString(),
            })
          }
        >
          Grant policy sets
        </Button>
      </Group>
      <ChangeFailure error={granting.error} />
      <BindingsTable
        bindings={bindings}
        policySets={sets}
        onRevoke={revoke}
        canRevoke={(binding) => Boolean(revokeTarget(binding))}
        revokeHeld={!current}
      />
    </Stack>
  );
}

function DeleteIdentity({
  identity,
  split,
  current,
  onDeleted,
}: {
  identity: Identity;
  split: IdentityBindings;
  /** Whether `split` is current; a delete waits until it is. */
  current: boolean;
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
        <Button color="red" variant="light" disabled={!current} onClick={() => setConfirming(true)}>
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
  const { identities, current: identitiesCurrent, status: identityStatus } = useIdentities();
  const identity = identities?.find((candidate) => candidate.identity?.name === name) ?? null;
  // Select the exact Identity incarnation so a same-name replacement starts a separate watch.
  const identityUID = identity?.identity?.uid;
  const policy = usePolicyResources(identityUID ? { case: "identityUid", value: identityUID } : undefined, identityUID);
  const credentials = useCredentialMetadata();
  const resources = policy.resources;
  const current = identitiesCurrent && policy.current;
  const shown = identityStatus.standing !== "current" || !policy.status ? identityStatus : policy.status;
  const waiting = resources === null && policy.status ? policy.status : identityStatus;
  const split = identity && resources ? identityBindings(identity, resources.bindings) : null;
  const setsByUid = policySetsByUid(resources?.sets ?? []);
  return (
    <Stack>
      <TopbarTitle>
        <Group gap="xs" wrap="nowrap">
          <Button variant="subtle" px={4} aria-label="All identities" onClick={onBack}>
            <IconArrowLeft />
          </Button>
          <Title order={1} size="h4">
            {name}
          </Title>
        </Group>
      </TopbarTitle>
      {identities && !identity && (
        <LastSeen status={identityStatus}>
          <Text>No identity named {name}.</Text>
        </LastSeen>
      )}
      {(!identities || (identity && !resources)) && (
        <Placeholder waitingFor={waiting.name} since={waiting.connection.since} shape="lines" count={3} />
      )}
      {identity && resources && split && (
        <LastSeen status={shown}>
          <Stack>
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
                ({ name, uid }) =>
                  name && (
                    <Anchor size="sm" key={uid} href={`/#/sandboxes/${encodeURIComponent(name)}`}>
                      {name}
                    </Anchor>
                  )
              )}
            </Stack>
            <Stack component="section" aria-label="Kubernetes accounts" gap="xs">
              <Title order={5}>Kubernetes accounts</Title>
              <Text size="sm" c="dimmed">
                The ServiceAccounts this identity&apos;s bindings let it act as on the API server.
              </Text>
              <AccountsReached reached={kubernetesAccounts(resources.bindings, setsByUid, credentials)} />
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
                    current={current}
                  />
                </Stack>
              </Tabs.Panel>
              <Tabs.Panel value="actions" pt="sm">
                {tab === "actions" && identity.identity?.uid && (
                  <ActionPolicyWatch subject={{ name, uid: identity.identity.uid }} />
                )}
              </Tabs.Panel>
            </Tabs>
            <DeleteIdentity
              key={identity.identity?.uid}
              identity={identity}
              split={split}
              current={current}
              onDeleted={onDeleted}
            />
          </Stack>
        </LastSeen>
      )}
    </Stack>
  );
}
