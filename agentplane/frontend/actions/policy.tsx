import { actions } from "../transport/actions_client";
import { Alert, Box, Stack, Text } from "@mantine/core";
import { Fragment, type JSX, type ReactNode, useMemo } from "react";

import type { CallerActionPolicy, EffectivePolicy, Policy } from "../../action_service/api/action_service_pb";
import type { BoundSet } from "../policy/effective_sets";
import {
  ActionNameList,
  actionMatchingHelp,
  JsonSchemaSummary,
  Mono,
  UNPROFILED_ACTION_HELP,
} from "../policy/rule_renderer";
import { RuleSources, type SourceEntry } from "../policy/rules_in_force";
import { SourcedRows } from "../policy/set_rules";
import { InfoHint } from "../ui/info_hint";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";
import { useWatchValue, type ValueWatchHandlers } from "../transport/watch_value";
import { useOptionalStreamStatus } from "../transport/stream_status";
import { followConnect } from "../transport/connect";

type Condition = Exclude<Policy["kind"], { case: "exactActions" } | { case: undefined }>;

/** The rules that auto-approve the same Actions of one group under the same execution profile, merged. */
interface ActionRow {
  names: readonly string[];
  profile: string | undefined;
  /** Set when one of the rules takes any arguments, which the others' conditions then cannot narrow. */
  anyArguments: boolean;
  conditions: Condition[];
  /** Each set's rule indices, in evaluation order. */
  sources: Map<string, number[]>;
}

/** A condition's identity, so the same condition from two sets shows once. */
function conditionKey(condition: Condition): string {
  switch (condition.case) {
    case "argumentSchema":
      return `schema ${JSON.stringify(condition.value.argumentSchema ?? {})}`;
    case "githubRepository":
      return `repository ${condition.value.owner}/${condition.value.repository}`;
    case "githubPublicRepository":
      return "public repositories";
    case "homeAssistantEntityControl":
      return `entities ${JSON.stringify(condition.value.entities.map(({ entityId, services }) => [entityId, services]))}`;
  }
}

function sameNames(left: readonly string[], right: readonly string[]): boolean {
  return left.length === right.length && left.every((name, index) => name === right[index]);
}

/** The policy's rules by Action group, in group order; rules for the same Actions and profile share a row. */
function actionGroups(policies: readonly EffectivePolicy[]): { group: string; rows: ActionRow[] }[] {
  const groups = new Map<string, ActionRow[]>();
  for (const { policy, policySet, index } of policies) {
    if (!policy?.kind.case) continue;
    const kind = policy.kind;
    for (const { group, names } of kind.value.actions) {
      const rows = groups.get(group) ?? [];
      groups.set(group, rows);
      let row = rows.find(
        (candidate) => candidate.profile === policy.executionProfileId && sameNames(candidate.names, names)
      );
      if (!row) {
        row = { names, profile: policy.executionProfileId, anyArguments: false, conditions: [], sources: new Map() };
        rows.push(row);
      }
      const indices = row.sources.get(policySet) ?? [];
      row.sources.set(policySet, indices);
      // The same set arrives once per binding that references it.
      if (indices.includes(index)) continue;
      indices.push(index);
      if (kind.case === "exactActions") row.anyArguments = true;
      else if (!row.conditions.some((condition) => conditionKey(condition) === conditionKey(kind)))
        row.conditions.push(kind);
    }
  }
  return [...groups].sort(([left], [right]) => left.localeCompare(right)).map(([group, rows]) => ({ group, rows }));
}

/** `0–3` for a run of three or more, else the indices listed. */
function indexRanges(indices: readonly number[]): string {
  const sorted = [...indices].sort((a, b) => a - b);
  const runs: number[][] = [];
  for (const index of sorted) {
    const run = runs.at(-1);
    if (run && run.at(-1) === index - 1) run.push(index);
    else runs.push([index]);
  }
  return runs.flatMap((run) => (run.length >= 3 ? [`${run[0]}–${run.at(-1)}`] : run.map(String))).join(", #");
}

function Or(): JSX.Element {
  return (
    <Text span inherit c="dimmed">
      {" or "}
    </Text>
  );
}

function Conditions({ row }: { row: ActionRow }): JSX.Element {
  if (row.anyArguments || row.conditions.length === 0)
    return (
      <Text size="xs" c="dimmed">
        any arguments
      </Text>
    );
  const repositories = row.conditions
    .flatMap((condition) =>
      condition.case === "githubPublicRepository"
        ? [{ key: "", label: <>public repositories</> }]
        : condition.case === "githubRepository"
          ? [
              {
                key: `${condition.value.owner}/${condition.value.repository}`,
                label: (
                  <Mono>
                    {condition.value.owner}/{condition.value.repository}
                  </Mono>
                ),
              },
            ]
          : []
    )
    .sort((left, right) => left.key.localeCompare(right.key));
  const blocks: ReactNode[] = [];
  if (repositories.length > 0)
    blocks.push(
      <Text key="repositories" size="xs">
        <Text span inherit c="dimmed">
          in{" "}
        </Text>
        {repositories.map(({ key, label }, position) => (
          <Fragment key={key}>
            {position > 0 && <Or />}
            {label}
          </Fragment>
        ))}
      </Text>
    );
  for (const condition of row.conditions) {
    if (condition.case === "argumentSchema")
      blocks.push(<JsonSchemaSummary key={conditionKey(condition)} schema={condition.value.argumentSchema ?? {}} />);
    if (condition.case === "homeAssistantEntityControl")
      blocks.push(
        <Stack key={conditionKey(condition)} gap={0}>
          {condition.value.entities.map(({ entityId, services }) => (
            <Text key={entityId} size="xs">
              <Mono>{entityId}</Mono>
              <Text span inherit c="dimmed">
                : {services.join(", ") || "no services"}
              </Text>
            </Text>
          ))}
        </Stack>
      );
  }
  return (
    <Stack gap={0}>
      {blocks.map((block, position) => (
        <Fragment key={position}>
          {position > 0 && (
            <Text size="xs" c="dimmed">
              or
            </Text>
          )}
          {block}
        </Fragment>
      ))}
    </Stack>
  );
}

function matchingHelp(policies: readonly EffectivePolicy[]): string[] {
  const help = new Set(["Requests these rules match are approved without review."]);
  for (const { policy } of policies) {
    const matching = actionMatchingHelp(policy?.kind.case);
    if (matching) help.add(matching);
    if (policy?.executionProfileId === undefined) help.add(UNPROFILED_ACTION_HELP);
  }
  return [...help];
}

/**
 * The Action Service's own auto-approval policy, by Action group. `sets` are the Identity's bound sets, so a row's
 * set name opens it.
 */
export function ActionPolicySection({
  policy,
  error = null,
  sets = [],
}: {
  policy: CallerActionPolicy | null;
  error?: string | null;
  sets?: readonly BoundSet[];
}): JSX.Element {
  if (error)
    return (
      <Alert color="red" role="alert" title="The Action Service could not be asked">
        {error}
      </Alert>
    );
  if (!policy) return <></>;
  if (!policy.synced)
    return (
      <Alert color="orange" role="alert" title="The Action Service's watch has not synced">
        Auto-approval is unavailable until the watch syncs.
      </Alert>
    );
  if (policy.autoApproveIf.length === 0)
    return (
      <Text size="sm" c="dimmed">
        No auto-approval rules for this Identity.
      </Text>
    );
  const setsByName = new Map(sets.map((set) => [set.name, set]));
  return (
    <Stack gap="sm" data-action-policy>
      <InfoHint label="How these rules match">
        <Stack gap={4}>
          {matchingHelp(policy.autoApproveIf).map((text) => (
            <Text key={text} size="xs">
              {text}
            </Text>
          ))}
        </Stack>
      </InfoHint>
      {actionGroups(policy.autoApproveIf).map(({ group, rows }) => {
        const names = new Set(rows.flatMap((row) => row.names)).size;
        return (
          <Box component="section" key={group} data-action-group={group}>
            <Text component="h3" size="sm" fw={600} m={0} mb={2}>
              {group}
              {names > 1 && (
                <Text span size="xs" c="dimmed" fw={400}>
                  {" "}
                  {names}
                </Text>
              )}
            </Text>
            <SourcedRows
              rows={rows.map((row) => ({
                key: [...row.sources].map(([set, indices]) => `${set}#${indices.join(",")}`).join(" "),
                content: (
                  <Stack gap={0}>
                    <Text size="sm">
                      <ActionNameList names={row.names} />
                    </Text>
                    <Conditions row={row} />
                    {row.profile !== undefined && (
                      <Text size="xs">
                        <Text span inherit c="dimmed">
                          execution profile{" "}
                        </Text>
                        <Mono>{row.profile}</Mono>
                      </Text>
                    )}
                  </Stack>
                ),
                source: (
                  <RuleSources
                    sources={[...row.sources].map(([name, indices]): SourceEntry => ({
                      name,
                      set: setsByName.get(name),
                      indices: indexRanges(indices),
                    }))}
                  />
                ),
              }))}
            />
          </Box>
        );
      })}
    </Stack>
  );
}

/** Watch the subject directly through Action Service's Connect handler. */
export function ActionPolicyWatch({
  subject,
  fence = "",
  sets,
}: {
  subject: { name: string; uid: string };
  fence?: string;
  /** The subject's bound sets, so a row's set name opens it. */
  sets?: readonly BoundSet[];
}): JSX.Element | null {
  const { name, uid } = subject;
  const key = name && uid ? JSON.stringify([fence, name, uid]) : null;
  const follow = useMemo(() => {
    if (!key) return null;
    return (handlers: ValueWatchHandlers<CallerActionPolicy>) =>
      followConnect((options) => actions.watchActionPolicy({ identityUid: uid }, options), {
        onOpen: handlers.onOpen,
        onFrame: ({ actionPolicy: policy }) => {
          if (!policy || policy.identity?.uid !== uid || (policy.identity.name && policy.identity.name !== name))
            throw new Error("Action Service returned a different subject");
          handlers.onValue(policy);
        },
        onConnection: handlers.onConnection,
      });
  }, [key, name, uid]);
  const { value: policy, connection } = useWatchValue(follow, false, key);
  const status = useOptionalStreamStatus(`Action policy for ${name}`, key ? connection : null);
  if (!key || !status) return null;
  if (!policy)
    return connection.phase === "reconnecting" ? (
      <ActionPolicySection policy={null} error={connection.lastError ?? "Action policy watch disconnected"} />
    ) : (
      <Placeholder waitingFor={status.name} since={connection.since} shape="lines" count={3} />
    );
  return (
    <LastSeen status={status}>
      <ActionPolicySection policy={policy} sets={sets} />
    </LastSeen>
  );
}
