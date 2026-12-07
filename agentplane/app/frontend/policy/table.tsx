import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Box, Button, Group, Stack, Table, Text, Tooltip } from "@mantine/core";
import { type JSX, useEffect, useId, useRef, useState } from "react";

import type { Credential } from "../../../egress/api/rules/egress_rules_pb";
import type { PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import { MarkGlyph } from "../ui/mark_glyph";
import { BINDING_STATE_MARKS } from "../ui/status_mark";
import { TimeAgo } from "../ui/time_ago";
import { useCredentialMetadata } from "../egress/credential_watch";
import { IDENTITY_UID_LABEL } from "./metadata";
import { policyRuleTitle, PolicyRulePreview, PolicyRuleRenderer } from "./rule_renderer";
import { bindingState, matchesPolicySetVersion } from "./state";

export const BINDING_GRANT_HELP =
  "Valid sets can still grant access when another set is missing or invalid. Egress diagnostics describe catalog rules; check your proxy for actual access.";

export const POLICY_SET_BUTTON_STYLES = {
  root: { maxWidth: "100%", height: "auto", minHeight: "1.5rem" },
  label: { whiteSpace: "normal", overflowWrap: "anywhere", textAlign: "left" },
} as const;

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

export function PolicySetRules({
  policySet,
  credentials,
  egressLabel,
}: {
  policySet: PolicySet;
  credentials: ReadonlyMap<string, Credential> | null;
  egressLabel: (index: number) => string;
}): JSX.Element {
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600}>
        {policySet.identity?.name}{" "}
        <Text span size="xs" c="dimmed">
          generation {String(policySet.generation)}
        </Text>
      </Text>
      <Text size="xs" c="dimmed">
        Configured rules only; binding references and runtime policy determine which rules apply.
      </Text>
      {(policySet.spec?.rules ?? []).map((rule, index) => (
        <Stack key={index} gap={2} pl="sm">
          <Text size="xs" c="dimmed">
            rules[{index}] · {policyRuleTitle(rule)}
            {rule.type === "egress" && ` · ${egressLabel(index)}`}
          </Text>
          <PolicyRuleRenderer rule={rule} credentials={credentials} />
        </Stack>
      ))}
    </Stack>
  );
}

export function PolicySetPreview({
  policySet,
  egressLabel,
}: {
  policySet: PolicySet;
  egressLabel: (index: number) => string;
}): JSX.Element {
  const rules = policySet.spec?.rules ?? [];
  return (
    <Stack gap={2}>
      <Text size="sm" fw={600}>
        {policySet.identity?.name} · {rules.length} {rules.length === 1 ? "rule" : "rules"}
      </Text>
      {rules.slice(0, 2).map((rule, index) => (
        <PolicyRulePreview key={index} rule={rule} egressResolution={egressLabel(index)} />
      ))}
      {rules.length > 2 && (
        <Text size="xs" c="dimmed">
          and {rules.length - 2} more rules
        </Text>
      )}
      {rules.length === 0 && (
        <Text size="xs" c="dimmed">
          No rules are available in this PolicySet.
        </Text>
      )}
    </Stack>
  );
}

export function BindingsTable({
  bindings,
  policySets,
  onRevoke,
  subjectKind,
}: {
  bindings: PolicyBinding[];
  policySets: PolicySet[];
  onRevoke: ((binding: PolicyBinding) => void) | null;
  /** What the table's bindings name, for its empty state. */
  subjectKind: "ServiceAccount" | "identity";
}): JSX.Element {
  const tableId = useId();
  const tableRef = useRef<HTMLTableElement>(null);
  const [openSet, setOpenSet] = useState<{ bindingUid: string; policySetName: string } | null>(null);
  const credentials = useCredentialMetadata();
  useEffect(() => {
    if (!openSet) return;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && event.target instanceof Node && tableRef.current?.contains(event.target)) {
        setOpenSet(null);
      }
    };
    document.addEventListener("keydown", closeOnEscape, true);
    return () => document.removeEventListener("keydown", closeOnEscape, true);
  }, [openSet]);
  const sets = new Map(policySets.map((set) => [set.identity?.name ?? "", set]));
  function toggle(bindingUid: string, policySetName: string): void {
    setOpenSet((current) =>
      current?.bindingUid === bindingUid && current.policySetName === policySetName
        ? null
        : { bindingUid, policySetName }
    );
  }
  const columns = onRevoke === null ? 5 : 6;
  return (
    <Table ref={tableRef}>
      <Table.Thead>
        <Table.Tr>
          <Table.Th />
          <Table.Th>Binding</Table.Th>
          <Table.Th visibleFrom="sm">Provenance</Table.Th>
          <Table.Th visibleFrom="sm">Expires</Table.Th>
          <Table.Th visibleFrom="sm">Policy sets</Table.Th>
          {onRevoke && <Table.Th />}
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {bindings.length === 0 && (
          <Table.Tr>
            <Table.Td colSpan={columns}>
              <Text size="sm" c="dimmed">
                No binding names this {subjectKind}.
              </Text>
            </Table.Td>
          </Table.Tr>
        )}
        {bindings.flatMap((binding) => {
          const name = binding.identity?.name ?? "";
          const bindingUid = binding.identity?.uid ?? name;
          const source = provenance(binding);
          const state = bindingState(binding, sets);
          const diagnostics = binding.egressDiagnostics;
          const expires = binding.spec?.expiresAt;
          const expiresAt = expires ? timestampDate(expires) : null;
          const references = binding.spec?.policySets ?? [];
          const labels = (
            <Group gap={4} wrap="wrap">
              {references.map((reference) => {
                const set = sets.get(reference);
                const missingSet = !set && (diagnostics ? diagnostics.missingSets.includes(reference) : true);
                const invalidSet = diagnostics?.invalidSets.find(
                  (entry) => entry.identity?.name === reference && matchesPolicySetVersion(entry, set)
                );
                const resolvedSet = diagnostics?.resolvedSets.find(
                  (entry) => entry.identity?.name === reference && matchesPolicySetVersion(entry, set)
                );
                const egressLabel = (index: number) =>
                  invalidSet
                    ? "does not grant egress"
                    : resolvedSet
                      ? resolvedSet.ruleIndices.includes(index)
                        ? "resolves for egress"
                        : "does not grant egress"
                      : "resolution unavailable for this version";
                const selected = openSet?.bindingUid === bindingUid && openSet.policySetName === reference;
                const detailsId = `${tableId}-${encodeURIComponent(name)}-${encodeURIComponent(reference)}`;
                const unavailable = !missingSet && !invalidSet && !resolvedSet;
                const label = (
                  <>
                    {reference}
                    {missingSet
                      ? " · missing"
                      : invalidSet
                        ? " · invalid for egress"
                        : unavailable
                          ? " · resolution unavailable"
                          : ""}
                  </>
                );
                return (
                  <Tooltip
                    key={reference}
                    label={
                      set ? (
                        <PolicySetPreview policySet={set} egressLabel={egressLabel} />
                      ) : missingSet ? (
                        `${reference}: missing PolicySet`
                      ) : (
                        `${reference}: rule details unavailable in the current PolicySet view.`
                      )
                    }
                    withArrow
                    multiline
                    w={340}
                    disabled={selected}
                    events={{ hover: true, focus: true, touch: false }}
                  >
                    <Button
                      size="compact-xs"
                      px={6}
                      variant="light"
                      color={missingSet || invalidSet ? "red" : undefined}
                      styles={POLICY_SET_BUTTON_STYLES}
                      aria-expanded={selected}
                      aria-controls={selected ? detailsId : undefined}
                      onClick={() => toggle(bindingUid, reference)}
                    >
                      {label}
                    </Button>
                  </Tooltip>
                );
              })}
            </Group>
          );
          const subject = binding.spec?.subject;
          const rows = [
            <Table.Tr key={name}>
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
                <Stack gap="xs" hiddenFrom="sm" mt="xs">
                  <Text size="xs" c="dimmed">
                    {PROVENANCE[source]} · expires {expiresAt ? <TimeAgo value={expiresAt} /> : "never"}
                  </Text>
                  {labels}
                </Stack>
              </Table.Td>
              <Table.Td visibleFrom="sm">
                <Text size="sm">{PROVENANCE[source]}</Text>
              </Table.Td>
              <Table.Td visibleFrom="sm">
                <Text size="sm" c={expiresAt && expiresAt.getTime() < Date.now() ? "red" : undefined}>
                  {expiresAt ? <TimeAgo value={expiresAt} /> : "never"}
                </Text>
              </Table.Td>
              <Table.Td visibleFrom="sm">{labels}</Table.Td>
              {onRevoke && (
                <Table.Td>
                  {source === "operator" || source === "sandboxGrant" ? (
                    <Button
                      size="compact-xs"
                      color="red"
                      variant="light"
                      aria-label={`Revoke ${binding.identity?.name}`}
                      onClick={() => onRevoke(binding)}
                    >
                      Revoke
                    </Button>
                  ) : (
                    <Tooltip label={NOT_REVOCABLE[source]}>
                      <Button size="compact-xs" data-disabled onClick={(event) => event.preventDefault()}>
                        Revoke
                      </Button>
                    </Tooltip>
                  )}
                </Table.Td>
              )}
            </Table.Tr>,
          ];
          if (openSet?.bindingUid === bindingUid && references.includes(openSet.policySetName))
            rows.push(
              <Table.Tr key={`${name}-rules`}>
                <Table.Td colSpan={columns}>
                  {(() => {
                    const reference = openSet.policySetName;
                    const set = sets.get(reference);
                    const missingSet = !set && (diagnostics ? diagnostics.missingSets.includes(reference) : true);
                    const refusal = diagnostics?.invalidSets.find(
                      (entry) => entry.identity?.name === reference && matchesPolicySetVersion(entry, set)
                    );
                    const resolved = diagnostics?.resolvedSets.find(
                      (entry) => entry.identity?.name === reference && matchesPolicySetVersion(entry, set)
                    );
                    let egressLabel: (index: number) => string;
                    if (refusal) {
                      egressLabel = () => "does not grant egress";
                    } else if (resolved) {
                      egressLabel = (index) =>
                        resolved.ruleIndices.includes(index) ? "resolves for egress" : "does not grant egress";
                    } else {
                      egressLabel = () => "resolution unavailable for this version";
                    }
                    return (
                      <Stack
                        id={`${tableId}-${encodeURIComponent(name)}-${encodeURIComponent(reference)}`}
                        role="region"
                        aria-label={`Rules for ${reference}`}
                        gap="sm"
                        style={{ userSelect: "text" }}
                      >
                        {set?.spec?.rules.some((rule) => rule.type === "egress") && (
                          <Text size="xs" c="dimmed">
                            Egress catalog resolution does not verify credentials, proxy propagation, or access for a
                            particular request.
                          </Text>
                        )}
                        {missingSet && (
                          <Text size="sm" c="red">
                            {reference}: missing PolicySet
                          </Text>
                        )}
                        {refusal && (
                          <Text size="sm" c="red">
                            {reference}: no egress rules resolve. {refusal.reason}
                          </Text>
                        )}
                        {set && <PolicySetRules policySet={set} credentials={credentials} egressLabel={egressLabel} />}
                        {!set && !missingSet && (
                          <Text size="sm" c="dimmed">
                            {reference}: rule details unavailable in the current PolicySet view.
                          </Text>
                        )}
                        {set && !refusal && !resolved && (
                          <Text size="sm" c="dimmed">
                            {reference}: resolution unavailable for this PolicySet version.
                          </Text>
                        )}
                      </Stack>
                    );
                  })()}
                </Table.Td>
              </Table.Tr>
            );
          return rows;
        })}
      </Table.Tbody>
    </Table>
  );
}
