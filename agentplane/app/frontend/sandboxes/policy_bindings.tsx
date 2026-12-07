import { Button, Group, MultiSelect, Select, Stack, Text, Title } from "@mantine/core";
import { type JSX, useEffect, useState } from "react";

import type { PolicyBinding } from "../../../policy/v1/policy_service_pb";
import type { PolicyResources } from "../policy/watch";
import { BINDING_GRANT_HELP, BindingsTable } from "../policy/table";
import { displayableError, fetchText } from "../transport/client";
import { getSandboxForm } from "../app_config/client";
import { HelpTooltip } from "../../../../util/frontend/help_tooltip";
import type { EnvironmentTarget } from "../../../proto/identity_pb";

/** How long a grant lasts; the Policy Controller deletes the binding when it ends. */
const GRANT_DURATIONS = [
  { value: "1", label: "1 hour" },
  { value: "4", label: "4 hours" },
  { value: "24", label: "1 day" },
  { value: "168", label: "7 days" },
  { value: "forever", label: "Until revoked" },
];

async function mutatePolicy(method: "POST" | "DELETE", path: string, body?: unknown): Promise<void> {
  await fetchText(`/upstream/policy/v1${path}`, {
    method,
    ...(body === undefined ? {} : { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }),
  });
}

/** Grants to a sandbox that is already running; each grant is its own binding, revoked on its own. */
function GrantPolicySets({
  policySets,
  picked,
  onPick,
  duration,
  onDuration,
  onGrant,
}: {
  policySets: string[];
  picked: string[];
  onPick: (names: string[]) => void;
  duration: string;
  onDuration: (value: string) => void;
  onGrant: () => void;
}): JSX.Element {
  return (
    <Group align="flex-end">
      <MultiSelect
        label="Policy sets"
        description="Added as a binding of its own; what this sandbox already has is untouched"
        hidePickedOptions
        data={policySets}
        value={picked}
        onChange={onPick}
        style={{ flex: "1 1 12rem" }}
      />
      <Select
        label="For"
        allowDeselect={false}
        data={GRANT_DURATIONS}
        value={duration}
        onChange={(value) => onDuration(value ?? "forever")}
        w="8rem"
      />
      <Button onClick={onGrant} disabled={picked.length === 0}>
        Grant
      </Button>
    </Group>
  );
}

/** The bindings that name the sandbox's policy subject, where an operator adds one or revokes one. */
export function PolicyBindingsSection({
  target,
  resources,
  subjectKind,
}: {
  target: EnvironmentTarget;
  resources: PolicyResources | null;
  subjectKind: "ServiceAccount" | "identity";
}): JSX.Element {
  const [error, setError] = useState<string | null>(null);
  // The namespace's policy sets of any rule type, the ones picked to grant this sandbox next, and for how long.
  const [policySets, setPolicySets] = useState<string[]>([]);
  const [picked, setPicked] = useState<string[]>([]);
  const [duration, setDuration] = useState("forever");
  const [granting, setGranting] = useState(false);

  useEffect(() => {
    void getSandboxForm().then(
      (form) => {
        setError(null);
        setPolicySets(form.policySets);
      },
      (failure: unknown) => setError(displayableError(failure))
    );
  }, []);

  // What the API server now holds, granted or revoked, arrives on the page's stream; nothing to
  // re-read here.
  async function revoke(binding: PolicyBinding): Promise<void> {
    const name = binding.identity?.name;
    const uid = binding.identity?.uid;
    if (!name || !uid) {
      setError("PolicyBinding identity is unavailable; refresh the Sandbox policy view");
      return;
    }
    const path = `/sandboxes/${encodeURIComponent(target.namespace)}/${encodeURIComponent(target.name)}/policy-bindings/${encodeURIComponent(name)}`;
    const query = new URLSearchParams({ sandboxUid: target.uid, bindingUid: uid });
    try {
      await mutatePolicy("DELETE", `${path}?${query}`);
      setError(null);
    } catch (failure) {
      setError(displayableError(failure));
    }
  }

  async function grant(): Promise<void> {
    const path = `/sandboxes/${encodeURIComponent(target.namespace)}/${encodeURIComponent(target.name)}/policy-bindings`;
    const body = {
      sandboxUid: target.uid,
      policySets: picked,
      ...(duration === "forever"
        ? {}
        : { expiresAt: new Date(Date.now() + Number(duration) * 3_600_000).toISOString() }),
    };
    try {
      await mutatePolicy("POST", path, body);
      setError(null);
      setPicked([]);
      setGranting(false);
    } catch (failure) {
      setError(displayableError(failure));
    }
  }

  const sandboxGrants = resources?.bindings.filter(
    (binding) =>
      !("kustomize.toolkit.fluxcd.io/name" in binding.labels) &&
      binding.ownerReferences.some(
        (owner) =>
          owner.apiVersion === "agentplane.allegedly.works/v1alpha1" &&
          owner.kind === "Sandbox" &&
          !owner.controller &&
          owner.name === target.name &&
          owner.uid === target.uid
      )
  );
  return (
    <Stack gap="xs">
      <Group justify="space-between">
        <Group gap={4}>
          <Title order={5}>{subjectKind === "identity" ? "Grants from this Sandbox" : "Bindings"}</Title>
          {subjectKind === "ServiceAccount" && <HelpTooltip topic="Bindings" description={BINDING_GRANT_HELP} />}
        </Group>
        <Button
          size="compact-sm"
          variant={granting ? "light" : "default"}
          aria-expanded={granting}
          onClick={() => setGranting((open) => !open)}
        >
          Grant policy sets
        </Button>
      </Group>
      {error && <Text c="red">{error}</Text>}
      {granting && (
        <GrantPolicySets
          policySets={policySets}
          picked={picked}
          onPick={setPicked}
          duration={duration}
          onDuration={setDuration}
          onGrant={() => void grant()}
        />
      )}
      {subjectKind === "identity" && sandboxGrants?.length === 0 && (
        <Text size="sm" c="dimmed">
          No grants from this Sandbox.
        </Text>
      )}
      {subjectKind === "identity" &&
        sandboxGrants?.map((binding) => (
          <Group key={binding.identity?.uid} justify="space-between">
            <Stack gap={0}>
              <Text size="sm">{binding.spec?.policySets.join(", ")}</Text>
              <Text size="xs" c="dimmed">
                {binding.identity?.name}
              </Text>
            </Stack>
            <Button
              size="compact-xs"
              color="red"
              variant="light"
              aria-label={`Revoke ${binding.identity?.name}`}
              onClick={() => void revoke(binding)}
            >
              Revoke
            </Button>
          </Group>
        ))}
      {subjectKind === "ServiceAccount" && resources && (
        <BindingsTable
          bindings={resources.bindings}
          policySets={resources.sets}
          onRevoke={(binding) => void revoke(binding)}
          subjectKind={subjectKind}
        />
      )}
    </Stack>
  );
}
