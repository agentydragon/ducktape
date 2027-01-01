import { ActionIcon, Badge, Box, Button, Group, Stack, Switch, Table, Text, Tooltip } from "@mantine/core";
import { ContentRow } from "../ui/content_row/row";
import { type JSX, useState } from "react";
import { useSearchParams } from "react-router";

import { HelpTooltip } from "../../../util/frontend/help_tooltip";
import type { Credential } from "../../egress/api/egress_rules_pb";
import type { Identity, PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";
import { useCredentialMetadata } from "../egress/credential_watch";
import { EffectivePolicySets } from "../policy/effective_sets";
import { policySetsByUid } from "../policy/metadata";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { IdentityLink } from "../references/links";
import { IconTrash } from "../ui/icons";
import { LastSeen } from "../ui/last_seen";
import { Placeholder, SkeletonOf, SkeletonText } from "../ui/placeholder";
import { kubernetesAccounts } from "./accounts";
import { ConfirmIdentityDelete } from "./delete";
import { identityOrigin } from "./origin";
import { identityBindings } from "./references";
import { AccountsReached, OriginBadge } from "./summary";

function IdentityRow({
  identity,
  bindings,
  sets,
  setsByUid,
  credentials,
  current,
  onOpen,
}: {
  identity: Identity;
  bindings: readonly PolicyBinding[];
  sets: PolicySet[];
  setsByUid: ReadonlyMap<string, PolicySet>;
  credentials: ReadonlyMap<string, Credential> | null;
  /** Whether the rows are current; a delete waits until they are. */
  current: boolean;
  onOpen: (name: string) => void;
}): JSX.Element {
  const name = identity.identity?.name ?? "";
  const split = identityBindings(identity, bindings);
  const naming = [...split.own, ...split.referencing];
  const reached = kubernetesAccounts(naming, setsByUid, credentials);
  const [confirming, setConfirming] = useState(false);
  const policySets = <EffectivePolicySets identityName={name} bindings={naming} sets={sets} />;
  const references =
    split.referencing.length === 0 ? (
      <Text size="sm" c="dimmed">
        No referring bindings
      </Text>
    ) : (
      <Text size="sm">
        {split.referencing.length} {split.referencing.length === 1 ? "binding" : "bindings"} it does not own
      </Text>
    );
  return (
    <Table.Tr>
      <Table.Td>
        <ContentRow
          title={
            identity.identity && (
              <IdentityLink
                uid={identity.identity.uid}
                recordedName={name}
                inactive={!current}
                size="sm"
                onClick={(event) => {
                  if (event.button || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
                  event.preventDefault();
                  onOpen(name);
                }}
              />
            )
          }
          actions={
            <Tooltip label={`Delete ${name}`} withArrow>
              <ActionIcon
                color="red"
                variant="subtle"
                aria-label={`Delete ${name}`}
                disabled={!current}
                onClick={() => setConfirming(true)}
              >
                <IconTrash />
              </ActionIcon>
            </Tooltip>
          }
        >
          <Text size="sm" px="xs">
            {identity.spec?.description}
          </Text>
          <Group gap="xs" px="xs">
            <OriginBadge origin={identityOrigin(identity)} />
          </Group>
          {/* On a phone the other columns fold under the name. */}
          <Stack gap="xs" px="xs" hiddenFrom="sm">
            <div>
              <Text size="xs" fw={600}>
                Policy sets
              </Text>
              {policySets}
            </div>
            <div>
              <Text size="xs" fw={600}>
                Kubernetes accounts
              </Text>
              <AccountsReached reached={reached} />
            </div>
            <div>
              <Text size="xs" fw={600}>
                Referenced by
              </Text>
              {references}
            </div>
          </Stack>
          {/* The identity watch drops the row once the delete lands. */}
          <ConfirmIdentityDelete
            identity={identity}
            opened={confirming}
            onClose={() => setConfirming(false)}
            onDeleted={() => {}}
          />
        </ContentRow>
      </Table.Td>

      <Table.Td visibleFrom="sm">{policySets}</Table.Td>
      <Table.Td visibleFrom="sm">
        <AccountsReached reached={reached} />
      </Table.Td>
      <Table.Td visibleFrom="sm">{references}</Table.Td>
    </Table.Tr>
  );
}

/** An Identity row's cells, with skeletons of its name, description, badges and summaries in place of them. */
function IdentityRowSkeleton({ width }: { width: string }): JSX.Element {
  const badge = (
    <SkeletonOf width="5rem">
      <Badge />
    </SkeletonOf>
  );
  return (
    <>
      <Table.Td>
        <ContentRow
          title={
            <SkeletonOf text="sm" width={width}>
              <Button variant="subtle" px="xs" />
            </SkeletonOf>
          }
          actions={
            <SkeletonOf>
              <ActionIcon variant="subtle" />
            </SkeletonOf>
          }
        >
          <Box px="xs">
            <SkeletonText width="80%" />
          </Box>
          <Group gap="xs" px="xs">
            {badge}
          </Group>
          <Stack gap="xs" px="xs" hiddenFrom="sm">
            {Array.from({ length: 3 }, (_, index) => (
              <div key={index}>
                <SkeletonText size="xs" width="30%" />
                <SkeletonText width={width} />
              </div>
            ))}
          </Stack>
        </ContentRow>
      </Table.Td>
      <Table.Td visibleFrom="sm">
        <Group gap="xs">
          {badge}
          {badge}
        </Group>
      </Table.Td>
      <Table.Td visibleFrom="sm">{badge}</Table.Td>
      <Table.Td visibleFrom="sm">
        <SkeletonText width={width} />
      </Table.Td>
    </>
  );
}

/** Every identity with the policy sets its bindings name, the accounts they reach, and what references it. */
function IdentityTableHead(): JSX.Element {
  return (
    <Table.Thead>
      <Table.Tr>
        <Table.Th>Identity</Table.Th>
        <Table.Th visibleFrom="sm">Policy sets</Table.Th>
        <Table.Th visibleFrom="sm">Kubernetes accounts</Table.Th>
        <Table.Th visibleFrom="sm">Referenced by</Table.Th>
      </Table.Tr>
    </Table.Thead>
  );
}

export function IdentityList({ onOpen }: { onOpen: (name: string) => void }): JSX.Element {
  const [params, setParams] = useSearchParams();
  const onlyUnreferenced = params.get("unreferenced") === "1";
  const { identities, current: identitiesCurrent, status: identityStatus } = useIdentities();
  const policy = usePolicyResources({ case: "everyIdentity", value: true }, undefined);
  const credentials = useCredentialMetadata();
  const resources = policy.resources;
  // The selector is fixed, so the policy watch always has a status.
  const policyStatus = policy.status!;
  const waiting = identities === null ? identityStatus : policyStatus;
  const setsByUid = policySetsByUid(resources?.sets ?? []);
  const rows =
    identities && resources
      ? [...identities]
          .sort((a, b) => (a.identity?.name ?? "").localeCompare(b.identity?.name ?? ""))
          .filter(
            (identity) => !onlyUnreferenced || identityBindings(identity, resources.bindings).referencing.length === 0
          )
      : null;
  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar name="Identities" />
      </TopbarTitle>
      <Text c="dimmed" size="sm">
        An identity carries grants independently of the Environments that use it.
      </Text>
      <Group gap="xs" wrap="nowrap">
        <Switch
          label="Only identities without referring bindings"
          checked={onlyUnreferenced}
          onChange={(event) => {
            const next = new URLSearchParams(params);
            if (event.currentTarget.checked) next.set("unreferenced", "1");
            else next.delete("unreferenced");
            setParams(next, { replace: true });
          }}
        />
        <HelpTooltip
          topic="referring bindings"
          description="Counts bindings the identity does not own. This filter does not count Environments, Sessions or Connections that use the identity."
        />
      </Group>
      {rows === null && (
        <Table aria-label="Identities">
          <IdentityTableHead />
          <Placeholder
            waitingFor={waiting.name}
            since={waiting.connection.since}
            shape="table"
            columns={4}
            count={3}
            row={(width) => <IdentityRowSkeleton width={width} />}
          />
        </Table>
      )}
      {rows && (
        <LastSeen status={identityStatus.standing === "current" ? policyStatus : identityStatus}>
          <Table aria-label="Identities">
            <IdentityTableHead />
            <Table.Tbody>
              {rows.length === 0 && (
                <Table.Tr>
                  <Table.Td colSpan={4}>
                    <Text size="sm" c="dimmed">
                      {onlyUnreferenced ? "Every identity has a referring binding." : "No identities."}
                    </Text>
                  </Table.Td>
                </Table.Tr>
              )}
              {rows.map((identity) => (
                <IdentityRow
                  key={identity.identity?.uid}
                  identity={identity}
                  bindings={resources?.bindings ?? []}
                  sets={resources?.sets ?? []}
                  setsByUid={setsByUid}
                  credentials={credentials}
                  current={identitiesCurrent && policy.current}
                  onOpen={onOpen}
                />
              ))}
            </Table.Tbody>
          </Table>
        </LastSeen>
      )}
    </Stack>
  );
}
