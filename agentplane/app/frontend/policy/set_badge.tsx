import { Anchor, Badge, Modal, Stack, Text, Tooltip } from "@mantine/core";
import { type JSX, useId, useState } from "react";
import { Link } from "react-router";

import type { Credential } from "../../../egress/api/rules/egress_rules_pb";
import type { PolicySet } from "../../../policy/v1/policy_service_pb";
import { useCredentialMetadata } from "../egress/credential_watch";
import { TimeAgo } from "../ui/time_ago";
import { hasVisibleEgressResolution } from "./metadata";
import { policyRuleTitle, PolicyRulePreview, PolicyRuleRenderer } from "./rule_renderer";

export interface SetBinding {
  name: string;
  /** Null for a binding without an expiry. */
  expiry: number | null;
  href: string;
}

function PolicySetRules({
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
            {hasVisibleEgressResolution(rule.type) && ` · ${egressLabel(index)}`}
          </Text>
          <PolicyRuleRenderer rule={rule} credentials={credentials} />
        </Stack>
      ))}
    </Stack>
  );
}

function PolicySetPreview({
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

function ContributingBindings({ bindings, onFollow }: { bindings: SetBinding[]; onFollow?: () => void }): JSX.Element {
  return (
    <Stack gap={2}>
      <Text size="sm" fw={600}>
        Active bindings
      </Text>
      <ul style={{ margin: 0, paddingInlineStart: "1.2em", overflowWrap: "anywhere" }}>
        {bindings.map(({ name, expiry, href }) => (
          <li key={name}>
            {onFollow ? (
              <Anchor size="sm" component={Link} to={href} onClick={onFollow}>
                {name}
              </Anchor>
            ) : (
              <Text span size="xs">
                {name}
              </Text>
            )}
            <Text span size="xs" c={onFollow ? "dimmed" : undefined}>
              {" · "}
              {expiry === null ? (
                "No expiry"
              ) : (
                <>
                  expires <TimeAgo value={expiry} />
                </>
              )}
            </Text>
          </li>
        ))}
      </ul>
    </Stack>
  );
}

function SetDefinition({
  policySet,
  egressLabel,
}: {
  policySet: PolicySet;
  egressLabel: (index: number) => string;
}): JSX.Element {
  const credentials = useCredentialMetadata();
  return <PolicySetRules policySet={policySet} credentials={credentials} egressLabel={egressLabel} />;
}

export function PolicySetBadge({
  name,
  policySet,
  status,
  expiry,
  bindings,
  egressLabel,
  diagnostic,
}: {
  name: string;
  policySet: PolicySet | undefined;
  status?: "missing" | "stale" | "invalid for egress" | "resolution unavailable";
  egressLabel: (index: number) => string;
  diagnostic?: string;
  expiry?: number | null;
  bindings?: SetBinding[];
}): JSX.Element {
  const modalId = useId();
  const [opened, setOpened] = useState(false);
  const [mounted, setMounted] = useState(false);
  const unavailable =
    status === "missing"
      ? "Policy set is missing."
      : status === "stale"
        ? "The binding's PolicySet UID is missing or no longer matches this name."
        : "Rule details unavailable.";
  const close = () => setOpened(false);
  return (
    <>
      <Tooltip
        disabled={opened}
        label={
          <Stack gap={4}>
            {policySet ? (
              <PolicySetPreview policySet={policySet} egressLabel={egressLabel} />
            ) : (
              <Text size="xs">
                {name}: {unavailable}
              </Text>
            )}
            {diagnostic && <Text size="xs">{diagnostic}</Text>}
            {!!bindings?.length && (
              <>
                <ContributingBindings bindings={bindings.slice(0, 5)} />
                {bindings.length > 5 && <Text size="xs">Open details to see all {bindings.length} bindings.</Text>}
              </>
            )}
          </Stack>
        }
        events={{ hover: true, focus: true, touch: false }}
        multiline
        w="max-content"
        maw="min(22rem, calc(100vw - 2rem))"
        withArrow
      >
        <Badge
          component="button"
          type="button"
          variant="light"
          color={status === "missing" || status === "stale" || status === "invalid for egress" ? "red" : undefined}
          aria-haspopup="dialog"
          style={{ cursor: "pointer", height: "auto", minHeight: "1.25rem" }}
          styles={{
            label: { whiteSpace: "normal", overflowWrap: "anywhere", textAlign: "left" },
            section: { flexShrink: 0 },
          }}
          onClick={() => {
            setMounted(true);
            setOpened(true);
          }}
          rightSection={
            expiry != null ? (
              <Text span size="xs" fw={500} tt="none">
                · <TimeAgo value={expiry} showDirection={false} />
              </Text>
            ) : undefined
          }
        >
          {name}
          {status && ` · ${status}`}
        </Badge>
      </Tooltip>
      {mounted && (
        <Modal
          opened={opened}
          onExitTransitionEnd={() => setMounted(false)}
          stackId={modalId}
          closeButtonProps={{ "aria-label": "Close policy set details" }}
          onClose={close}
          title={`Policy set: ${name}`}
          size="lg"
          styles={{ title: { overflowWrap: "anywhere", minWidth: 0 } }}
        >
          <Stack gap="md">
            {policySet ? (
              <>
                {diagnostic && (
                  <Text size="sm" c={status === "invalid for egress" ? "red" : "dimmed"}>
                    {diagnostic}
                  </Text>
                )}
                {policySet.spec?.rules.some((rule) => hasVisibleEgressResolution(rule.type)) && (
                  <Text size="xs" c="dimmed">
                    Egress catalog diagnostics do not verify credentials, proxy propagation, or access for a particular
                    request.
                  </Text>
                )}
                <SetDefinition policySet={policySet} egressLabel={egressLabel} />
              </>
            ) : (
              <Stack gap="xs">
                {diagnostic && <Text size="sm">{diagnostic}</Text>}
                <Text size="sm" c="dimmed">
                  {unavailable}
                </Text>
              </Stack>
            )}
            {!!bindings?.length && <ContributingBindings bindings={bindings} onFollow={close} />}
          </Stack>
        </Modal>
      )}
    </>
  );
}
