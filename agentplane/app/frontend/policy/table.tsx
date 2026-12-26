import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Badge, Box, Button, Group, Skeleton, Stack, Table, Text, Tooltip } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useEffect, useRef } from "react";
import { useSearchParams } from "react-router";

import type { PolicyBinding, PolicySet } from "../../../policy/api/policy_service_pb";
import { itemMutation, useMutationProgress } from "../transport/query";
import type { StreamStatus } from "../transport/stream_status";
import { ChangeFailure } from "../ui/change_failure";
import { MarkGlyph } from "../ui/mark_glyph";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { BINDING_STATE_MARKS } from "../ui/status_mark";
import { TimeAgo } from "../ui/time_ago";
import { IDENTITY_UID_LABEL, matchesPolicySetReference } from "./metadata";
import { PolicySetBadge } from "./set_badge";
import { bindingState, matchesPolicySetVersion } from "./state";

export const BINDING_GRANT_HELP =
  "Valid sets can still grant access when another set is missing or invalid. Egress diagnostics describe catalog rules; check your proxy for actual access.";

function provenance(binding: PolicyBinding): "git" | "sandbox" | "sandboxGrant" | "identity" | "operator" {
  if ("kustomize.toolkit.fluxcd.io/name" in binding.labels) return "git";
  if (binding.ownerReferences.some((owner) => owner.kind === "Sandbox")) {
    return binding.ownerReferences.some((owner) => owner.controller && owner.kind === "Sandbox")
      ? "sandbox"
      : "sandboxGrant";
  }
  return binding.labels[IDENTITY_UID_LABEL] ? "identity" : "operator";
}
const PROVENANCE = {
  git: "from git",
  sandbox: "Sandbox",
  sandboxGrant: "Sandbox grant",
  identity: "identity's own",
  operator: "operator",
} as const;
const NOT_REVOCABLE = {
  git: "Applied by Flux: remove it in the repository, or the next reconcile applies it again.",
  sandbox: "Kept equal to the Sandbox's policy sets by its controller, which would recreate it.",
  identity: "Owned by its identity, and deleted with it.",
} as const;

function BindingsTableHead({ revocable }: { revocable: boolean }): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th />
        <Table.Th>Binding</Table.Th>
        <Table.Th visibleFrom="sm">Provenance</Table.Th>
        <Table.Th visibleFrom="sm">Expires</Table.Th>
        <Table.Th visibleFrom="sm">Policy sets</Table.Th>
        {revocable && <Table.Th />}
      </Table.Tr>
    </Table.Thead>
  );
}

/** A read-only `BindingsTable` whose rows wait on `status`. */
export function BindingsPlaceholder({ status }: { status: StreamStatus }): JSX.Element {
  return (
    <Table>
      <BindingsTableHead revocable={false} />
      <Placeholder
        waitingFor={status.name}
        since={status.connection.since}
        shape="table"
        columns={5}
        count={2}
        row={(width) => {
          const policySet = (
            <SkeletonOf width="6rem">
              <Badge />
            </SkeletonOf>
          );
          return (
            <>
              <Table.Td>
                <Skeleton circle height="var(--agentplane-icon-size)" />
              </Table.Td>
              <Table.Td>
                <SkeletonText width={width} />
                <Stack gap="xs" hiddenFrom="sm" mt="xs">
                  <SkeletonText size="xs" width="70%" />
                  {policySet}
                </Stack>
              </Table.Td>
              <Table.Td visibleFrom="sm">
                <SkeletonText width="6rem" />
              </Table.Td>
              <Table.Td visibleFrom="sm">
                <SkeletonText width="4rem" />
              </Table.Td>
              <Table.Td visibleFrom="sm">{policySet}</Table.Td>
            </>
          );
        }}
      />
    </Table>
  );
}

export function BindingsTable({
  bindings,
  policySets,
  onRevoke,
  canRevoke,
  revokeHeld = false,
}: {
  bindings: PolicyBinding[];
  policySets: PolicySet[];
  onRevoke: ((binding: PolicyBinding) => Promise<void>) | null;
  canRevoke?: (binding: PolicyBinding) => boolean;
  /** Holds every Revoke, as while the bindings shown are not current. */
  revokeHeld?: boolean;
  /** What the table's bindings name, for its empty state. */
}): JSX.Element {
  const [params] = useSearchParams();
  const selected = params.get("binding");
  const selectedRow = useRef<HTMLTableRowElement>(null);
  const hasSelection = selected !== null && bindings.some((binding) => binding.identity?.name === selected);
  useEffect(() => {
    if (selected && hasSelection) selectedRow.current?.focus();
  }, [selected, hasSelection]);
  const sets = new Map(policySets.map((set) => [set.identity?.name ?? "", set]));
  const columns = onRevoke === null ? 5 : 6;
  return (
    <Table>
      <BindingsTableHead revocable={onRevoke !== null} />
      <Table.Tbody>
        {bindings.length === 0 && (
          <Table.Tr>
            <Table.Td colSpan={columns}>
              <Text size="sm" c="dimmed">
                No binding names this identity.
              </Text>
            </Table.Td>
          </Table.Tr>
        )}
        {bindings.map((binding) => {
          const name = binding.identity?.name ?? "";
          const source = provenance(binding);
          const sandboxName = binding.ownerReferences.find((owner) => owner.kind === "Sandbox")?.name;
          const sourceLabel =
            source === "sandboxGrant" && sandboxName ? `Sandbox-owned: ${sandboxName}` : PROVENANCE[source];
          const state = bindingState(binding, sets);
          const diagnostics = binding.egressDiagnostics;
          const expires = binding.spec?.expiresAt;
          const expiresAt = expires ? timestampDate(expires) : null;
          const references = binding.spec?.policySetRefs ?? [];
          const labels = (
            <Group gap={4} wrap="wrap">
              {references.length === 0 && (
                <Text size="xs" c="red">
                  No pinned PolicySet references
                </Text>
              )}
              {references.map((reference, index) => {
                const currentSet = sets.get(reference.name);
                const currentReference = matchesPolicySetReference(reference, currentSet);
                const set = currentReference ? currentSet : undefined;
                const missingSet = !currentSet;
                const staleReference = !!currentSet && !currentReference;
                const invalidSet = diagnostics?.invalidSets.find(
                  (entry) => entry.identity?.name === reference.name && matchesPolicySetVersion(entry, set)
                );
                const resolvedSet = diagnostics?.resolvedSets.find(
                  (entry) => entry.identity?.name === reference.name && matchesPolicySetVersion(entry, set)
                );
                const egressLabel = (index: number) =>
                  invalidSet
                    ? "does not grant egress"
                    : resolvedSet
                      ? resolvedSet.ruleIndices.includes(index)
                        ? "resolves for egress"
                        : "does not grant egress"
                      : "resolution unavailable for this version";
                const status = missingSet
                  ? "missing"
                  : staleReference
                    ? "stale"
                    : invalidSet
                      ? "invalid for egress"
                      : !resolvedSet
                        ? "resolution unavailable"
                        : undefined;
                return (
                  <PolicySetBadge
                    key={`${reference.name}-${reference.uid}-${index}`}
                    name={reference.name}
                    policySet={set}
                    status={status}
                    egressLabel={egressLabel}
                    diagnostic={
                      staleReference
                        ? `Binding references UID ${reference.uid || "(missing)"}; the current PolicySet has UID ${currentSet?.identity?.uid || "(missing)"}. Explicitly rebind the current UID to restore this grant.`
                        : invalidSet
                          ? `No egress rules resolve. ${invalidSet.reason}`
                          : set && !resolvedSet
                            ? "Egress resolution unavailable for this version."
                            : undefined
                    }
                  />
                );
              })}
            </Group>
          );
          const subject = binding.spec?.subject;
          return (
            <Table.Tr
              key={name}
              ref={name === selected ? selectedRow : undefined}
              tabIndex={name === selected ? -1 : undefined}
              bg={name === selected ? "var(--mantine-color-blue-light)" : undefined}
            >
              <Table.Td>
                <Tooltip
                  label={
                    <Stack gap={2}>
                      <Text size="sm" fw={600}>
                        {state.title}
                      </Text>
                      {state.reasons.map((reason) => (
                        <Text key={reason} size="xs">
                          {reason}
                        </Text>
                      ))}
                    </Stack>
                  }
                  withArrow
                  multiline
                  w={320}
                >
                  <Box component="span" role="img" aria-label={state.title} tabIndex={0}>
                    <MarkGlyph mark={BINDING_STATE_MARKS[state.kind]} size="small" />
                  </Box>
                </Tooltip>
              </Table.Td>
              <Table.Td>
                <Tooltip
                  label={
                    subject?.identity ? `identity ${subject.identity.name}` : `${subject?.namespace}/${subject?.name}`
                  }
                  withArrow
                >
                  <Text size="sm" fw={600}>
                    {name}
                  </Text>
                </Tooltip>
                {onRevoke && <RevokeFailure binding={binding} />}
                <Stack gap="xs" hiddenFrom="sm" mt="xs">
                  <Text size="xs" c="dimmed">
                    {sourceLabel} · expires {expiresAt ? <TimeAgo value={expiresAt} /> : "never"}
                  </Text>
                  {labels}
                </Stack>
              </Table.Td>
              <Table.Td visibleFrom="sm">
                <Text size="sm">{sourceLabel}</Text>
              </Table.Td>
              <Table.Td visibleFrom="sm">
                <Text size="sm" c={expiresAt && expiresAt.getTime() < Date.now() ? "red" : undefined}>
                  {expiresAt ? <TimeAgo value={expiresAt} /> : "never"}
                </Text>
              </Table.Td>
              <Table.Td visibleFrom="sm">{labels}</Table.Td>
              {onRevoke && (
                <Table.Td>
                  {(canRevoke ? canRevoke(binding) : source === "operator" || source === "sandboxGrant") ? (
                    <RevokeButton binding={binding} revoke={onRevoke} held={revokeHeld} />
                  ) : (
                    <Tooltip
                      label={
                        source in NOT_REVOCABLE
                          ? NOT_REVOCABLE[source as keyof typeof NOT_REVOCABLE]
                          : "This binding cannot be revoked here."
                      }
                    >
                      <Button size="compact-xs" data-disabled onClick={(event) => event.preventDefault()}>
                        Revoke
                      </Button>
                    </Tooltip>
                  )}
                </Table.Td>
              )}
            </Table.Tr>
          );
        })}
      </Table.Tbody>
    </Table>
  );
}

function revokeChange(binding: PolicyBinding): ReturnType<typeof itemMutation> {
  return itemMutation("policy-binding", binding.identity?.uid ?? "", "revoke", `Revoke ${binding.identity?.name}`);
}

/** Holds only this binding while its revoke is sent; the watch then drops the row. */
function RevokeButton({
  binding,
  revoke,
  held,
}: {
  binding: PolicyBinding;
  revoke: (binding: PolicyBinding) => Promise<void>;
  held: boolean;
}): JSX.Element {
  const change = revokeChange(binding);
  const { mutate } = useMutation({ ...change, mutationFn: () => revoke(binding) });
  const { pending, shownBy } = useMutationProgress(change.mutationKey);
  return (
    <Button
      ref={shownBy}
      size="compact-xs"
      color="red"
      variant="light"
      aria-label={`Revoke ${binding.identity?.name}`}
      loading={pending}
      disabled={held && !pending}
      onClick={() => mutate()}
    >
      Revoke
    </Button>
  );
}

function RevokeFailure({ binding }: { binding: PolicyBinding }): JSX.Element | null {
  return <ChangeFailure error={useMutationProgress(revokeChange(binding).mutationKey).error} size="xs" />;
}
