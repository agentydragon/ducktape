import { Button, Group, MultiSelect, Select, Stack, Tabs, Text } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type JSX, useState } from "react";

import { useSearchParams } from "react-router";

import type { Identity, PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";
import { HelpTooltip } from "../../../util/frontend/help_tooltip";
import { environmentInventoryFresh, useRequiredEnvironmentsLive } from "../environments/live";
import { useCredentialMetadata } from "../egress/credential_watch";
import { ActionPolicyWatch } from "../actions/policy";
import { boundSets, EffectivePolicySets } from "../policy/effective_sets";
import { rulesInForce, RulesInForceList } from "../policy/rules_in_force";
import { sectionsOf } from "../policy/set_rules";
import { BINDING_GRANT_HELP, BindingsTable } from "../policy/table";
import { EnvironmentActions } from "../environments/environment_menu";
import { EnvironmentLink } from "../references/links";
import { BackButton } from "../ui/back_button";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { ConfirmIdentityDelete } from "./delete";
import { identityOrigin } from "./origin";
import { identityBindings, type IdentityBindings } from "./references";
import { OriginBadge } from "./summary";
import { grantIdentityPolicyBinding, revokeIdentityPolicyBinding } from "./client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { ContentSection } from "../ui/content_section/section";
import { ContentTabPanel } from "../ui/content_tabs/panel";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { useNow } from "../ui/time_ago";
import { IDENTITY_UID_LABEL } from "../policy/metadata";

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
  function revocable(binding: PolicyBinding): boolean {
    return (
      !("kustomize.toolkit.fluxcd.io/name" in binding.labels) &&
      !!id.uid &&
      binding.labels[IDENTITY_UID_LABEL] === id.uid
    );
  }
  async function revoke(binding: PolicyBinding): Promise<void> {
    if (revocable(binding) && binding.identity?.uid) await revokeIdentityPolicyBinding(id.uid, binding.identity.uid);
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
        canRevoke={revocable}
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
    <ContentSection title="Delete" label="Delete identity">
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
    </ContentSection>
  );
}

/** A tab of the Identity page: a kind of rule in force, the Action policy, or where the rules come from. */
interface PageTab {
  value: string;
  label: string;
  count: number | null;
}

function TabLabel({ tab }: { tab: PageTab }): JSX.Element {
  return (
    <>
      {tab.label}
      {tab.count !== null && (
        <Text span size="xs" c="dimmed">
          {" "}
          {tab.count}
        </Text>
      )}
    </>
  );
}

function IdentityEnvironments({ identityUid }: { identityUid: string | undefined }): JSX.Element {
  const inventory = useRequiredEnvironmentsLive();
  const fresh = environmentInventoryFresh(inventory);
  const environments = inventory.snapshot?.filter((box) => box.identityUid === identityUid) ?? [];
  return (
    <Group component="section" aria-label="Environments using this identity" gap={6} align="center">
      <Text size="sm" c="dimmed">
        Environments
      </Text>
      {environments.map((environment) => (
        <EnvironmentActions<HTMLSpanElement> key={environment.uid} environment={environment} fresh={fresh}>
          {(trigger) => (
            <span {...trigger}>
              <EnvironmentLink uid={environment.uid} size="sm" />
            </span>
          )}
        </EnvironmentActions>
      ))}
      {environments.length === 0 &&
        (fresh ? (
          <Text size="sm">none</Text>
        ) : (
          <Placeholder
            waitingFor={inventory.stream.name}
            since={inventory.stream.connection.since}
            shape="word"
            width="8em"
          />
        ))}
    </Group>
  );
}

/** One identity: what it is, the rules in force by kind, where they come from, and its delete. */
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
  const { identities, current: identitiesCurrent, status: identityStatus } = useIdentities();
  const identity = identities?.find((candidate) => candidate.identity?.name === name) ?? null;
  // Select the exact Identity incarnation so a same-name replacement starts a separate watch.
  const identityUID = identity?.identity?.uid;
  const policy = usePolicyResources(identityUID ? { case: "identityUid", value: identityUID } : undefined, identityUID);
  const credentials = useCredentialMetadata();
  const now = useNow();
  const resources = policy.resources;
  const current = identitiesCurrent && policy.current;
  const shown = identityStatus.standing !== "current" || !policy.status ? identityStatus : policy.status;
  const waiting = resources === null && policy.status ? policy.status : identityStatus;
  const split = identity && resources ? identityBindings(identity, resources.bindings) : null;
  const bound = resources ? boundSets(name, resources.bindings, resources.sets, now) : [];
  const sections = sectionsOf(rulesInForce(bound), ({ rule }) => rule.permission.case);
  const tabs: PageTab[] = [
    ...sections.map(({ section, rules }) =>
      section.key === "actions"
        ? { value: section.key, label: "Actions", count: null }
        : { value: section.key, label: section.title, count: rules.length }
    ),
    { value: "sets", label: "Policy sets", count: bound.length },
    { value: "bindings", label: "Bindings", count: resources?.bindings.length ?? null },
  ];
  const selected = params.get("tab");
  const tab = tabs.find(({ value }) => value === selected)?.value ?? tabs[0]!.value;
  return (
    <Stack>
      <TopbarTitle>
        <PageTitleBar parent={<BackButton label="Back to Identities" onClick={onBack} />} name={name} />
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
          <Stack gap="sm">
            <Stack gap={4}>
              <Group gap="xs">
                {identity.spec?.description && <Text size="sm">{identity.spec.description}</Text>}
                <OriginBadge origin={identityOrigin(identity)} />
              </Group>
              <IdentityEnvironments identityUid={identityUID} />
            </Stack>
            <Tabs
              value={tab}
              onChange={(value) => {
                if (!value) return;
                const next = new URLSearchParams(params);
                next.set("tab", value);
                setParams(next, { replace: true });
              }}
            >
              <Tabs.List>
                {tabs.map((item) => (
                  <Tabs.Tab key={item.value} value={item.value}>
                    <TabLabel tab={item} />
                  </Tabs.Tab>
                ))}
              </Tabs.List>
              {sections.map(({ section, rules }) => (
                <ContentTabPanel key={section.key} value={section.key}>
                  {section.key === "actions"
                    ? tab === "actions" &&
                      identity.identity?.uid && (
                        <ActionPolicyWatch subject={{ name, uid: identity.identity.uid }} sets={bound} />
                      )
                    : tab === section.key && (
                        <RulesInForceList rules={rules} section={section} credentials={credentials} />
                      )}
                </ContentTabPanel>
              ))}
              <ContentTabPanel value="sets">
                <EffectivePolicySets identityName={name} bindings={resources.bindings} sets={resources.sets} />
              </ContentTabPanel>
              <ContentTabPanel value="bindings">
                <ContentSection
                  title="Bindings"
                  label={`Bindings for ${name}`}
                  headingHelp={<HelpTooltip topic="Bindings" description={BINDING_GRANT_HELP} />}
                >
                  <ManageBindings
                    key={identity.identity?.uid}
                    identity={identity}
                    bindings={resources.bindings}
                    sets={resources.sets}
                    current={current}
                  />
                </ContentSection>
              </ContentTabPanel>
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
