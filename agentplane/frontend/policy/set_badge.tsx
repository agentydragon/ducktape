import { toJson } from "@bufbuild/protobuf";
import { Anchor, Badge, type MantineSize, Box, Group, Modal, Stack, Text, Tooltip } from "@mantine/core";
import { Fragment, type JSX, useId, useState } from "react";
import { Link } from "react-router";

import { PolicySetSchema, type PolicySet } from "../../policy/api/policy_service_pb";
import { CodeBlock } from "../../../util/frontend/code_block";
import { useCredentialMetadata } from "../egress/credential_watch";
import { PolicySetIcon } from "../ui/icons";
import { InfoHint } from "../ui/info_hint";
import { RawSwitch } from "../ui/raw_switch";
import { TimeAgo } from "../ui/time_ago";
import {
  egressResolutionText,
  hasVisibleEgressResolution,
  policySetsByUid,
  type EgressRuleResolution,
} from "./metadata";
import { PolicyRulePreview } from "./rule_renderer";
import { PolicySetRules } from "./set_rules";
import { usePolicyResources } from "./watch";

export interface SetBinding {
  name: string;
  /** Null for a binding without an expiry. */
  expiry: number | null;
  href: string;
}

function PolicySetPreview({
  policySet,
  egressResolution,
}: {
  policySet: PolicySet;
  egressResolution: (index: number) => EgressRuleResolution;
}): JSX.Element {
  const rules = policySet.spec?.grants ?? [];
  return (
    <Stack gap={2}>
      <Text size="sm" fw={600}>
        {policySet.identity?.name} · {rules.length} {rules.length === 1 ? "rule" : "rules"}
      </Text>
      {rules.slice(0, 2).map((rule, index) => (
        <PolicyRulePreview key={index} rule={rule} egressResolution={egressResolutionText(egressResolution(index))} />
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

function BindingExpiry({ expiry }: { expiry: number | null }): JSX.Element {
  return expiry === null ? (
    <>no expiry</>
  ) : (
    <>
      expires <TimeAgo value={expiry} />
    </>
  );
}

function ContributingBindings({ bindings }: { bindings: SetBinding[] }): JSX.Element {
  return (
    <Stack gap={2}>
      <Text size="sm" fw={600}>
        Active bindings
      </Text>
      <ul style={{ margin: 0, paddingInlineStart: "1.2em", overflowWrap: "anywhere" }}>
        {bindings.map(({ name, expiry }) => (
          <li key={name}>
            <Text span size="xs">
              {name} · <BindingExpiry expiry={expiry} />
            </Text>
          </li>
        ))}
      </ul>
    </Stack>
  );
}

/** The bindings that bring this set in, each with its expiry, on one line. */
function BoundBy({ bindings, onFollow }: { bindings: SetBinding[]; onFollow: () => void }): JSX.Element {
  return (
    <>
      Bound by{" "}
      {bindings.map(({ name, expiry, href }, index) => (
        <Fragment key={name}>
          {index > 0 && ", "}
          <Anchor size="xs" component={Link} to={href} onClick={onFollow}>
            {name}
          </Anchor>
          {expiry !== null && (
            <>
              {" "}
              · <BindingExpiry expiry={expiry} />
            </>
          )}
        </Fragment>
      ))}{" "}
    </>
  );
}

interface SetDefinitionProps {
  policySet: PolicySet;
  egressResolution: (index: number) => EgressRuleResolution;
}

function SetDefinition({ policySet, egressResolution }: SetDefinitionProps): JSX.Element {
  const rules = policySet.spec?.grants ?? [];
  return rules.some(hasVisibleEgressResolution) ? (
    <SetDefinitionWithCredentials policySet={policySet} egressResolution={egressResolution} />
  ) : (
    <PolicySetRules rules={rules} credentials={null} egressResolution={egressResolution} />
  );
}

function SetDefinitionWithCredentials({ policySet, egressResolution }: SetDefinitionProps): JSX.Element {
  const credentials = useCredentialMetadata();
  return (
    <PolicySetRules
      rules={policySet.spec?.grants ?? []}
      credentials={credentials}
      egressResolution={egressResolution}
    />
  );
}

export function PolicySetBadge({
  name,
  policySet,
  status,
  expiry,
  bindings,
  egressResolution,
  diagnostic,
  link = false,
  reference,
}: {
  name: string;
  policySet: PolicySet | undefined;
  status?: "missing" | "invalid for egress" | "resolution unavailable";
  egressResolution: (index: number) => EgressRuleResolution;
  /** A problem with the set's egress rules, shown above them. */
  diagnostic?: string;
  expiry?: number | null;
  bindings?: SetBinding[];
  /** Show the name as a quiet link, with no preview on hover, where a rule names the set it comes from. */
  link?: boolean;
  /** An Action reference names the set inline and checks its UID on lookup. */
  reference?: { uid: string; size?: MantineSize };
}): JSX.Element {
  const modalId = useId();
  const [opened, setOpened] = useState(false);
  const [mounted, setMounted] = useState(false);
  const lookupUid = mounted && !policySet ? reference?.uid : undefined;
  const live = usePolicyResources(lookupUid ? "setsOnly" : undefined, lookupUid);
  if (lookupUid && live.current && live.resources) policySet = policySetsByUid(live.resources.sets).get(lookupUid);
  const [raw, setRaw] = useState(false);
  const unavailable =
    status === "missing"
      ? "No current PolicySet has this UID, so it grants nothing. A set recreated under the same name needs a new binding."
      : "Rule details unavailable.";
  const close = () => setOpened(false);
  const open = () => {
    setMounted(true);
    setOpened(true);
  };
  const grantsEgress = (policySet?.spec?.grants ?? []).some(hasVisibleEgressResolution);
  return (
    <>
      {link || reference ? (
        <Anchor
          component="button"
          type="button"
          size={reference ? reference.size : "xs"}
          inherit={reference !== undefined && reference.size === undefined}
          c={reference ? undefined : "dimmed"}
          underline="always"
          aria-haspopup="dialog"
          style={{ textAlign: "left", overflowWrap: "anywhere" }}
          onClick={open}
        >
          {reference && <PolicySetIcon aria-hidden="true" style={{ marginInlineEnd: "0.25em" }} />}
          {name}
        </Anchor>
      ) : (
        <Tooltip
          disabled={opened}
          label={
            <Stack gap={4}>
              {policySet ? (
                <PolicySetPreview policySet={policySet} egressResolution={egressResolution} />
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
            color={status === "missing" || status === "invalid for egress" ? "red" : undefined}
            aria-haspopup="dialog"
            style={{ cursor: "pointer", height: "auto", minHeight: "1.25rem" }}
            styles={{
              label: { whiteSpace: "normal", overflowWrap: "anywhere", textAlign: "left" },
              section: { flexShrink: 0 },
            }}
            onClick={open}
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
      )}
      {mounted && (
        <Modal
          opened={opened}
          onExitTransitionEnd={() => setMounted(false)}
          stackId={modalId}
          closeButtonProps={{ "aria-label": "Close policy set details" }}
          onClose={close}
          title={`Policy set: ${name}`}
          size="xl"
          styles={{ title: { overflowWrap: "anywhere", minWidth: 0 } }}
        >
          {policySet ? (
            <Stack gap="sm">
              <Group gap={6} wrap="nowrap" align="center">
                <Text size="xs" c="dimmed" style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>
                  {!!bindings?.length && <BoundBy bindings={bindings} onFollow={close} />}
                  <InfoHint label="About these rules">
                    <Stack gap={4}>
                      <Text size="xs">Generation {String(policySet.generation)}.</Text>
                      <Text size="xs">
                        These are the set&apos;s configured rules; binding references and each service&apos;s own policy
                        decide what applies.
                      </Text>
                      {grantsEgress && (
                        <Text size="xs">
                          Egress resolution here does not verify credentials, proxy propagation or access for a
                          particular request.
                        </Text>
                      )}
                    </Stack>
                  </InfoHint>
                </Text>
                <Box style={{ flexShrink: 0 }}>
                  <RawSwitch raw={raw} onChange={setRaw} />
                </Box>
              </Group>
              {diagnostic && (
                <Text size="sm" c={status === "invalid for egress" ? "red" : "dimmed"}>
                  {diagnostic}
                </Text>
              )}
              {raw ? (
                <Box component="section" aria-label="Raw policy set">
                  <CodeBlock text={JSON.stringify(toJson(PolicySetSchema, policySet), null, 2)} language="json" />
                </Box>
              ) : (
                <SetDefinition policySet={policySet} egressResolution={egressResolution} />
              )}
            </Stack>
          ) : (
            <Stack gap="xs">
              {diagnostic && <Text size="sm">{diagnostic}</Text>}
              <Text size="sm" c="dimmed">
                {lookupUid && live.current
                  ? "No current PolicySet has this UID."
                  : lookupUid && live.status?.standing !== "stale"
                    ? "Loading rules…"
                    : unavailable}
              </Text>
            </Stack>
          )}
        </Modal>
      )}
    </>
  );
}

export function PolicySetLink({
  uid,
  name,
  size,
  policySet,
}: {
  uid?: string;
  name: string;
  size?: MantineSize;
  policySet?: PolicySet;
}): JSX.Element {
  if (!uid)
    return (
      <Text span size={size} inherit={size === undefined}>
        <PolicySetIcon aria-hidden="true" style={{ marginInlineEnd: "0.25em" }} />
        {name}
      </Text>
    );
  return (
    <PolicySetBadge
      name={name}
      policySet={policySet}
      reference={{ uid, size }}
      egressResolution={() => "unavailable"}
    />
  );
}
