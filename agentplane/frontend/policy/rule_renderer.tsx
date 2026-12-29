import { toJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import { ListValueSchema, type ListValue } from "@bufbuild/protobuf/wkt";
import { Box, Button, Group, Stack, Text } from "@mantine/core";
import { type JSX, type ReactNode, useState } from "react";

import { TargetSchema, type Credential, type Target } from "../../egress/api/egress_rules_pb";
import {
  GrantSchema,
  GitPushRule_Operation,
  type GitHubStackRule,
  EnvironmentAccess_Operation,
  SessionAccess_Operation,
  type SessionAccess,
  type EnvironmentSelector,
  type ActionPolicy,
  type ActionPolicy_EntityControl,
  type Grant,
} from "../../policy/api/policy_types_pb";
import { CodeBlock } from "../../../util/frontend/code_block";
import { hasVisibleEgressResolution } from "./metadata";

const DEFAULT_GITHUB_API_BASE_URL = "https://api.github.com";

function Detail({ label, children }: { label: string; children: ReactNode }): JSX.Element {
  return (
    <Stack gap={0}>
      <Text size="xs" c="dimmed">
        {label}
      </Text>
      <Box style={{ minWidth: 0, overflowWrap: "anywhere" }}>{children}</Box>
    </Stack>
  );
}

function valueList(values: readonly string[], empty: string): string {
  return values.length ? values.join(", ") : empty;
}

function policyListItems(values: ListValue): string[] {
  const json = toJson(ListValueSchema, values);
  if (!Array.isArray(json)) return [JSON.stringify(json)];
  return json.map((value) => (typeof value === "string" ? value : JSON.stringify(value)));
}

// Pick one complete map. Combining representations could display broader access.
function scopeLists<T>(
  typed: Record<string, T>,
  items: (list: T) => string[],
  legacy: Record<string, ListValue>
): Record<string, string[]> {
  return Object.keys(typed).length
    ? Object.fromEntries(Object.entries(typed).map(([key, list]) => [key, items(list)]))
    : Object.fromEntries(Object.entries(legacy).map(([key, list]) => [key, policyListItems(list)]));
}

function actionLists(policy: ActionPolicy) {
  return scopeLists(policy.actionsV2, (list) => list.names, policy.actions);
}

function entityLists(control: ActionPolicy_EntityControl) {
  return scopeLists(control.entitiesV2, (list) => list.services, control.entities);
}

function isJsonObject(value: JsonValue | undefined): value is JsonObject {
  return value !== undefined && value !== null && typeof value === "object" && !Array.isArray(value);
}

const COMMON_SCHEMA_KEYWORDS = [
  "type",
  "const",
  "enum",
  "minimum",
  "maximum",
  "exclusiveMinimum",
  "exclusiveMaximum",
  "minLength",
  "maxLength",
  "pattern",
  "format",
  "minItems",
  "maxItems",
  "uniqueItems",
  "required",
] as const;

function schemaConstraints(schema: JsonObject): string[] {
  return COMMON_SCHEMA_KEYWORDS.flatMap((keyword) =>
    schema[keyword] === undefined ? [] : [`${keyword}: ${JSON.stringify(schema[keyword])}`]
  );
}

function actionExecutionProfileScope(policy: ActionPolicy): string {
  if (policy.evaluator.case === "callerIdentity") return "Any profile that runs as the caller";
  const id = policy.executionProfileId;
  if (id) return `Execution profile · ${id}`;
  return "Unprofiled requests only";
}

function JsonSchemaSummary({ schema }: { schema: JsonObject | null }): JSX.Element {
  if (!schema) {
    return <Text size="sm">Schema shape is unavailable in this view; inspect the full rule JSON.</Text>;
  }
  const recognizedTopLevel = schemaConstraints(schema);
  const properties = isJsonObject(schema.properties)
    ? Object.entries(schema.properties).sort(([a], [b]) => a.localeCompare(b))
    : null;
  const additionalTopLevel = Object.keys(schema).filter(
    (key) => key !== "properties" && !COMMON_SCHEMA_KEYWORDS.includes(key as (typeof COMMON_SCHEMA_KEYWORDS)[number])
  );
  const propertyRows = properties?.map(([name, value]) => {
    if (!isJsonObject(value)) {
      return { name, constraints: ["schema value is not an object"], additional: [] };
    }
    return {
      name,
      constraints: schemaConstraints(value),
      additional: Object.keys(value).filter(
        (key) => !COMMON_SCHEMA_KEYWORDS.includes(key as (typeof COMMON_SCHEMA_KEYWORDS)[number])
      ),
    };
  });
  return (
    <Stack gap="xs">
      {recognizedTopLevel.map((constraint) => (
        <Text key={constraint} size="sm" style={{ overflowWrap: "anywhere" }}>
          {constraint}
        </Text>
      ))}
      {properties && (
        <Stack gap="xs">
          {propertyRows?.map(({ name, constraints, additional }) => (
            <Detail key={name} label={`Property ${name}`}>
              <Stack gap={2}>
                {constraints.length ? (
                  constraints.map((constraint) => (
                    <Text key={constraint} size="sm">
                      {constraint}
                    </Text>
                  ))
                ) : (
                  <Text size="sm">No common constraints summarized.</Text>
                )}
                {additional.length > 0 && (
                  <Text size="xs" c="dimmed">
                    Configured keywords not summarized here: {additional.sort().join(", ")}. Full rule JSON retains
                    their values; this summary does not interpret them.
                  </Text>
                )}
              </Stack>
            </Detail>
          ))}
        </Stack>
      )}
      {!properties && schema.properties !== undefined && (
        <Text size="sm">The properties value is not an object; inspect the full rule JSON.</Text>
      )}
      {additionalTopLevel.length > 0 && (
        <Text size="xs" c="dimmed" style={{ overflowWrap: "anywhere" }}>
          Configured schema keywords not summarized here: {additionalTopLevel.sort().join(", ")}. Full rule JSON retains
          their values; this summary does not interpret them.
        </Text>
      )}
      {recognizedTopLevel.length === 0 && !properties?.length && additionalTopLevel.length === 0 && (
        <Text size="sm">No common constraints summarized.</Text>
      )}
    </Stack>
  );
}

type LimitedText = { value: string; truncated: boolean };

function limitList(values: readonly string[], max = 2): LimitedText {
  if (values.length <= max) return { value: valueList(values, "none"), truncated: false };
  return { value: `${values.slice(0, max).join(", ")}, +${values.length - max} more`, truncated: true };
}

function limitSummary(value: string, truncated: boolean): LimitedText {
  const maxLength = 220;
  if (value.length <= maxLength) return { value, truncated };
  return { value: `${value.slice(0, maxLength - 1)}…`, truncated: true };
}

function postgresIdentifierLabel(value: string): string {
  return value === "" || /\s/.test(value) ? (JSON.stringify(value) ?? '""') : value;
}

function actionScope(actions: Record<string, string[]>): LimitedText {
  let truncated = false;
  const groups = Object.entries(actions)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([group, names]) => {
      const limitedNames = limitList(names);
      truncated ||= limitedNames.truncated;
      return `${group}: ${limitedNames.value}`;
    });
  const limitedGroups = limitList(groups);
  return { value: limitedGroups.value, truncated: truncated || limitedGroups.truncated };
}

function boundIdentitySummary(identity: NonNullable<EnvironmentSelector["boundIdentity"]>): string {
  if (identity.self) return "bound Identity of the binding subject";
  return `bound Identity ${identity.name || "not configured"}${identity.uid ? ` (UID ${identity.uid})` : " (no UID pin)"}`;
}

function selectorSummary(selector: EnvironmentSelector): string {
  const fields: string[] = [];
  if (selector.sandbox) {
    fields.push(
      `Environment ${selector.sandbox.name}${selector.sandbox.uid ? ` (UID ${selector.sandbox.uid})` : " (no UID pin)"}`
    );
  }
  if (selector.boundIdentity) {
    fields.push(boundIdentitySummary(selector.boundIdentity));
  }
  return fields.length ? fields.join(" and ") : "selector has no fields";
}

function environmentOperation(op: EnvironmentAccess_Operation): string {
  return EnvironmentAccess_Operation[op]?.replace(/^OPERATION_/, "").toLowerCase() ?? String(op);
}

function sessionScope(session: SessionAccess): string {
  const operations = session.operations.map(
    (op) => SessionAccess_Operation[op]?.replace(/^OPERATION_/, "").toLowerCase() ?? String(op)
  );
  return `Operations ${valueList(operations, "none configured")}; target Identity ${session.targetIdentity?.name || "unnamed"} (UID ${session.targetIdentity?.uid || "not configured"})`;
}

function stackAccess(stacks: GitHubStackRule | undefined): string {
  if (!stacks) return "none configured";
  const operations = [
    stacks.read && "read",
    stacks.create && "create",
    stacks.append && "append",
    stacks.unstack && "unstack",
  ]
    .filter(Boolean)
    .join(", ");
  return stacks.create || stacks.append || stacks.unstack
    ? `${operations}; writes require PRs authored by the credential principal on ${valueList(stacks.memberHeadRefs, "no configured heads")}`
    : operations;
}

function summarizeRule(rule: Grant): { type: string; scope: string; truncated: boolean } {
  const p = rule.permission;
  switch (p.case) {
    case "http": {
      const hosts = limitList(p.value.hosts);
      const methods = limitList(p.value.methods);
      const paths = limitList(p.value.paths);
      const scope = limitSummary(
        `Hosts ${hosts.value}; methods ${methods.value === "none" ? "any method" : methods.value}; paths ${paths.value === "none" ? "any path" : paths.value}; private-address checks ${p.value.clusterInternal ? "lifted for these hosts" : "remain in force"}; credential ${p.value.credentialRef?.uid ?? "none"}`,
        hosts.truncated || methods.truncated || paths.truncated
      );
      return { type: "Egress", scope: scope.value, truncated: scope.truncated };
    }
    case "postgres": {
      const postgres = p.value.endpoint;
      if (!postgres) {
        return {
          type: "PostgreSQL",
          scope: "Unsupported schema; JSON fallback in expanded details.",
          truncated: true,
        };
      }
      const databases = limitList(postgres.databases.map(postgresIdentifierLabel));
      const scope = limitSummary(
        `Host ${postgres.host}; port ${postgres.port}; role ${postgresIdentifierLabel(postgres.username)}; databases ${databases.value}; private-address checks ${postgres.clusterInternal ? "lifted for this host" : "remain in force"}; credential ${p.value.credentialRef?.uid ?? "not configured"}`,
        databases.truncated
      );
      return { type: "PostgreSQL", scope: scope.value, truncated: scope.truncated };
    }
    case "autoApprove": {
      const policy = p.value;
      const actions = actionScope(actionLists(policy));
      const executionProfile = actionExecutionProfileScope(p.value);
      const profileType = policy.executionProfileId ? ` · ${executionProfile}` : "";
      const withProfile = (scope: string) => `${executionProfile}; ${scope}`;
      switch (policy.evaluator.case) {
        case "callerIdentity":
          return {
            type: "Action auto-approval · caller identity",
            scope: "All Actions running under the caller’s own authority, including writes.",
            truncated: false,
          };
        case "exactActions":
          return {
            type: `Action auto-approval · exact Actions${profileType}`,
            scope: withProfile(`Actions ${actions.value}; exact names only, arguments do not narrow this policy`),
            truncated: actions.truncated,
          };
        case "argumentSchema":
          return {
            type: `Action auto-approval · argument schema${profileType}`,
            scope: withProfile(`Actions ${actions.value}; argument JSON Schema is shown in expanded details`),
            truncated: actions.truncated,
          };
        case "githubRepository":
          return {
            type: `Action auto-approval · GitHub repository${profileType}`,
            scope: withProfile(
              `Actions ${actions.value}; repository ${policy.evaluator.value.owner || "owner not configured"}/${policy.evaluator.value.repository || "repository not configured"}; GitHub repository matching rules apply`
            ),
            truncated: actions.truncated,
          };
        case "githubPublicRepository":
          return {
            type: `Action auto-approval · GitHub public repository${profileType}`,
            scope: withProfile(
              `Actions ${actions.value}; target must pass the unauthenticated public-repository lookup`
            ),
            truncated: actions.truncated,
          };
        case "homeAssistantEntityControl": {
          const entities = Object.entries(entityLists(policy.evaluator.value))
            .sort(([left], [right]) => left.localeCompare(right))
            .map(([entity, services]) => `${entity}: ${valueList(services, "no services")}`);
          const limitedEntities = limitList(entities);
          return {
            type: `Action auto-approval · Home Assistant entities${profileType}`,
            scope: withProfile(
              `Actions ${actions.value}; entities ${limitedEntities.value}; requires one configured entity and service, without retargeting data`
            ),
            truncated: actions.truncated || limitedEntities.truncated,
          };
        }
        default:
          return {
            type: `Action auto-approval · unsupported policy type${profileType}`,
            scope: withProfile(`Unknown evaluator; JSON fallback in expanded details.`),
            truncated: true,
          };
      }
    }
    case "sendMessage": {
      const targets = p.value;
      const targetValues = [
        ...(targets?.allSandboxes ? ["all current and future Environments"] : []),
        ...(targets?.sandboxes.map(
          (environment) =>
            `Environment ${environment.name}${environment.uid ? ` (UID ${environment.uid})` : " (name can include a recreated Environment)"}`
        ) ?? []),
        ...(targets?.inboxTags.map((tag) => `inbox tag ${tag}`) ?? []),
      ];
      const limitedTargets = limitList(targetValues);
      return {
        type: "Session inbox access",
        scope: `Operations send_message; additive targets in PolicySet namespace: ${limitedTargets.value}`,
        truncated: limitedTargets.truncated,
      };
    }
    case "environment": {
      const operations = limitList(p.value.operations.map(environmentOperation));
      const selectors = limitList(p.value.environments.map(selectorSummary));
      return {
        type: "Environment access",
        scope: `Operations ${operations.value}; any selector can match, with all its fields required: ${selectors.value}`,
        truncated: operations.truncated || selectors.truncated,
      };
    }
    case "session":
      return { type: "Session access", scope: sessionScope(p.value), truncated: false };
    case "readStoragePoolInventory":
      return { type: "Storage pool inventory", scope: "Read inventory", truncated: false };
    case "git": {
      if (!p.value.repository)
        return {
          type: "Git Smart HTTP",
          scope: "Unsupported schema; JSON fallback in expanded details.",
          truncated: true,
        };
      const pushes = limitList(
        p.value.repository.push.map(
          (push) =>
            `${push.refs}: ${valueList(
              push.operations.map((op) => GitPushRule_Operation[op] ?? String(op)),
              "no operations"
            )}`
        )
      );
      return {
        type: "Git Smart HTTP",
        scope: `Repository ${p.value.repository.repositoryUrl}; fetch ${p.value.repository.fetch ? "included" : "not included"}; push ${pushes.value}; credential ${p.value.credentialRef?.uid ?? "not configured"}`,
        truncated: pushes.truncated,
      };
    }
    case "github": {
      const api = p.value.repository;
      if (!api)
        return { type: "GitHub API", scope: "Unsupported schema; JSON fallback in expanded details.", truncated: true };
      const pullRequests = api.pullRequests;
      const headRefs = limitList(pullRequests?.create?.headRefs ?? []);
      const operations = [
        pullRequests?.read ? "read" : undefined,
        pullRequests?.create ? `create on ${headRefs.value}` : undefined,
        pullRequests?.editOwn ? "edit own" : undefined,
        pullRequests?.closeOwn ? "close own" : undefined,
      ].filter((operation): operation is string => operation !== undefined);
      return {
        type: "GitHub API",
        scope: `API ${api.apiBaseUrl || DEFAULT_GITHUB_API_BASE_URL}; repository ${api.repository}; pull requests ${valueList(operations, "none configured")}; stacks ${stackAccess(api.stacks)}; credential principal ${api.credentialPrincipalId || "not configured"}; credential ${p.value.credentialRef?.uid ?? "not configured"}`,
        truncated: headRefs.truncated,
      };
    }
    default:
      return {
        type: `Unsupported permission`,
        scope: "JSON fallback in expanded details.",
        truncated: true,
      };
  }
}

export function policyRuleTitle(rule: Grant): string {
  return summarizeRule(rule).type;
}

function targetLabel(target: Target): string {
  const value = toJson(TargetSchema, target);
  if (value === null || typeof value !== "object" || Array.isArray(value)) return "unknown target";
  const method =
    typeof value.method === "string"
      ? value.method
          .replace(/^METHOD_/, "")
          .toLowerCase()
          .replaceAll("_", " ")
      : "unknown method";
  return [method, value.header, value.field, value.scheme]
    .filter((part) => typeof part === "string" && part)
    .join(" · ");
}

function CredentialDetails({
  uid,
  credentials,
}: {
  uid: string | undefined;
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element {
  if (!uid) {
    return <Detail label="Credential reference">none</Detail>;
  }
  const credential = credentials?.get(uid);
  return (
    <Stack gap="xs">
      <Detail label="Credential reference">{uid}</Detail>
      <Detail label="Credential details">
        {credential
          ? `${credential.name}: ${credential.description}`
          : credentials
            ? "not found"
            : "details unavailable"}
      </Detail>
      {credential && (
        <Detail label="Credential targets">{valueList(credential.targets.map(targetLabel), "none configured")}</Detail>
      )}
    </Stack>
  );
}

function ActionNames({ actions }: { actions: Record<string, string[]> }): JSX.Element {
  const groups = Object.entries(actions);
  return groups.length ? (
    <Stack gap={2}>
      {groups.map(([group, names]) => (
        <Text key={group} size="sm" style={{ overflowWrap: "anywhere" }}>
          {group}: {valueList(names, "no actions configured")}
        </Text>
      ))}
    </Stack>
  ) : (
    <Text size="sm">no actions configured</Text>
  );
}

function renderActionPolicyDetails(policy: ActionPolicy): JSX.Element | null {
  const actionNames = <ActionNames actions={actionLists(policy)} />;
  switch (policy.evaluator.case) {
    case "callerIdentity":
      return (
        <Detail label="Matching behavior">
          Matches the resolved execution mode regardless of profile ID. Service and unprofiled requests are excluded.
          The receiving service still checks the caller’s permissions.
        </Detail>
      );
    case "exactActions":
      return (
        <Stack gap="xs">
          <Detail label="Configured action scope">{actionNames}</Detail>
          <Detail label="Matching behavior">Exact group and Action names; arguments do not narrow this rule.</Detail>
        </Stack>
      );
    case "argumentSchema":
      return (
        <Stack gap="xs">
          <Detail label="Configured action scope">{actionNames}</Detail>
          <Detail label="Matching behavior">
            Arguments must satisfy this JSON Schema. Properties alone do not require a property; use required.
          </Detail>
          <Detail label="Argument JSON Schema">
            <JsonSchemaSummary schema={policy.evaluator.value} />
          </Detail>
        </Stack>
      );
    case "githubRepository":
      return (
        <Stack gap="xs">
          <Detail label="Configured action scope">{actionNames}</Detail>
          <Detail label="Repository">{`${policy.evaluator.value.owner || "owner not configured"}/${policy.evaluator.value.repository || "repository not configured"}`}</Detail>
          <Detail label="Matching behavior">
            GitHub calls must target this repository. Pull request searches cannot add a repository qualifier; code
            searches require exactly one unquoted repository qualifier.
          </Detail>
        </Stack>
      );
    case "githubPublicRepository":
      return (
        <Stack gap="xs">
          <Detail label="Configured action scope">{actionNames}</Detail>
          <Detail label="Matching behavior">
            The target repository must be confirmed public by an unauthenticated GitHub lookup. A failed or unavailable
            lookup does not match this rule.
          </Detail>
        </Stack>
      );
    case "homeAssistantEntityControl": {
      const entities = Object.entries(entityLists(policy.evaluator.value));
      return (
        <Stack gap="xs">
          <Detail label="Configured action scope">{actionNames}</Detail>
          <Detail label="Entity services">
            {entities.length ? (
              <Stack gap={2}>
                {entities.map(([entity, services]) => (
                  <Text key={entity} size="sm" style={{ overflowWrap: "anywhere" }}>
                    {entity}: {valueList(services, "no services configured")}
                  </Text>
                ))}
              </Stack>
            ) : (
              <Text size="sm">no entities configured</Text>
            )}
          </Detail>
          <Detail label="Matching behavior">
            A call must target one configured entity and one of its services, with no unreviewed argument or data that
            retargets the call.
          </Detail>
        </Stack>
      );
    }
    default:
      return null;
  }
}

function PrivateAddressDetail({
  clusterInternal,
  hostScope,
}: {
  clusterInternal: boolean;
  hostScope: "this host" | "these hosts";
}): JSX.Element {
  return (
    <Detail label="Private-address handling">
      {clusterInternal
        ? `Private-address refusal is lifted for ${hostScope}; loopback and link-local remain refused.`
        : "Private-address refusal remains in force."}
    </Detail>
  );
}

function renderRuleDetails({
  rule,
  credentials,
}: {
  rule: Grant;
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element | null {
  const p = rule.permission;
  switch (p.case) {
    case "http":
      return (
        <Stack gap="xs">
          <Detail label="Hosts">{valueList(p.value.hosts, "none configured")}</Detail>
          <Detail label="HTTP methods">{valueList(p.value.methods, "any method")}</Detail>
          <Detail label="Paths">{valueList(p.value.paths, "any path")}</Detail>
          <PrivateAddressDetail clusterInternal={p.value.clusterInternal} hostScope="these hosts" />
          <CredentialDetails uid={p.value.credentialRef?.uid} credentials={credentials} />
        </Stack>
      );
    case "postgres": {
      const postgres = p.value.endpoint;
      if (!postgres) return null;
      return (
        <Stack gap="xs">
          <Detail label="PostgreSQL host">{postgres.host}</Detail>
          <Detail label="Port">{postgres.port}</Detail>
          <Detail label="Login role">{postgresIdentifierLabel(postgres.username)}</Detail>
          <Detail label="Databases">
            {valueList(postgres.databases.map(postgresIdentifierLabel), "none configured")}
          </Detail>
          <PrivateAddressDetail clusterInternal={postgres.clusterInternal} hostScope="this host" />
          <CredentialDetails uid={p.value.credentialRef?.uid} credentials={credentials} />
        </Stack>
      );
    }
    case "autoApprove": {
      const details = renderActionPolicyDetails(p.value);
      return details === null ? null : (
        <Stack gap="xs">
          <Detail label="Execution profile match">{actionExecutionProfileScope(p.value)}</Detail>
          {details}
        </Stack>
      );
    }
    case "sendMessage": {
      const targets = p.value;
      return (
        <Stack gap="xs">
          <Detail label="Configured operations">send_message</Detail>
          <Detail label="Environment targets">
            {targets ? (
              <Stack gap={2}>
                {targets.allSandboxes && (
                  <Text size="sm">every Environment in the PolicySet namespace, including future Environments</Text>
                )}
                {targets.sandboxes.map((environment) => (
                  <Text key={`${environment.name}:${environment.uid}`} size="sm" style={{ overflowWrap: "anywhere" }}>
                    Environment {environment.name}
                    {environment.uid
                      ? `, pinned to UID ${environment.uid}`
                      : ", including a recreated Environment with the same name"}
                  </Text>
                ))}
                {targets.inboxTags.map((tag) => (
                  <Text key={tag} size="sm" style={{ overflowWrap: "anywhere" }}>
                    inbox tag {tag}
                  </Text>
                ))}
                {!targets.allSandboxes && !targets.sandboxes.length && !targets.inboxTags.length && (
                  <Text size="sm">no targets configured</Text>
                )}
              </Stack>
            ) : (
              <Text size="sm">no targets configured</Text>
            )}
          </Detail>
          <Detail label="Target matching">Configured targets combine additively within the PolicySet namespace.</Detail>
        </Stack>
      );
    }
    case "environment":
      return (
        <Stack gap="xs">
          <Detail label="Configured operations">
            {valueList(p.value.operations.map(environmentOperation), "none configured")}
          </Detail>
          <Detail label="Environment selectors">
            {p.value.environments.length ? (
              <Stack gap="sm">
                <Text size="sm">Any selector can match; all populated fields in a selector must match.</Text>
                {p.value.environments.map((selector, index) => (
                  <Stack key={index} gap={2}>
                    <Text size="xs" c="dimmed">
                      Selector {index + 1}
                    </Text>
                    {selector.sandbox && (
                      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
                        Environment {selector.sandbox.name}
                        {selector.sandbox.uid
                          ? `, pinned to UID ${selector.sandbox.uid}`
                          : ", including a recreated Environment with the same name"}
                      </Text>
                    )}
                    {selector.boundIdentity && (
                      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
                        {boundIdentitySummary(selector.boundIdentity)}
                      </Text>
                    )}
                    {!selector.sandbox && !selector.boundIdentity && (
                      <Text size="sm">no selector fields configured</Text>
                    )}
                  </Stack>
                ))}
              </Stack>
            ) : (
              <Text size="sm">no selectors configured</Text>
            )}
          </Detail>
        </Stack>
      );
    case "session":
      return <Detail label="Session access">{sessionScope(p.value)}</Detail>;
    case "readStoragePoolInventory":
      return <Detail label="Storage pool inventory">Read inventory</Detail>;
    case "git":
      return p.value.repository ? (
        <Stack gap="xs">
          <Detail label="Repository URL">{p.value.repository.repositoryUrl || "not configured"}</Detail>
          <Detail label="Fetch">{p.value.repository.fetch ? "included" : "not included"}</Detail>
          <Detail label="Push rules">
            {p.value.repository.push.length ? (
              <Stack gap={2}>
                {p.value.repository.push.map((push) => (
                  <Text key={push.refs} size="sm" style={{ overflowWrap: "anywhere" }}>
                    {push.refs}:{" "}
                    {valueList(
                      push.operations.map((op) => GitPushRule_Operation[op] ?? String(op)),
                      "no operations configured"
                    )}
                  </Text>
                ))}
              </Stack>
            ) : (
              <Text size="sm">none configured</Text>
            )}
          </Detail>
          <CredentialDetails uid={p.value.credentialRef?.uid} credentials={credentials} />
        </Stack>
      ) : null;
    case "github":
      return p.value.repository ? (
        <Stack gap="xs">
          <Detail label="API base URL">{p.value.repository.apiBaseUrl || DEFAULT_GITHUB_API_BASE_URL}</Detail>
          <Detail label="Repository">{p.value.repository.repository || "not configured"}</Detail>
          <Detail label="Pull request reads">
            {p.value.repository.pullRequests?.read ? "included" : "not included"}
          </Detail>
          <Detail label="Pull request creation">
            {p.value.repository.pullRequests?.create
              ? valueList(p.value.repository.pullRequests.create.headRefs, "no head refs configured")
              : "not configured"}
          </Detail>
          <Detail label="Pull request edits">
            {p.value.repository.pullRequests?.editOwn ? "PRs authored by the credential principal" : "not configured"}
          </Detail>
          <Detail label="Pull request closing">
            {p.value.repository.pullRequests?.closeOwn ? "PRs authored by the credential principal" : "not configured"}
          </Detail>
          <Detail label="Stacks">{stackAccess(p.value.repository.stacks)}</Detail>
          <Detail label="Credential principal ID">
            {p.value.repository.credentialPrincipalId || "not configured"}
          </Detail>
          <CredentialDetails uid={p.value.credentialRef?.uid} credentials={credentials} />
        </Stack>
      ) : null;
    default:
      return null;
  }
}

export function PolicyRuleRenderer({
  rule,
  credentials,
}: {
  rule: Grant;
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element {
  const [showJson, setShowJson] = useState(false);
  const ruleJson = JSON.stringify(toJson(GrantSchema, rule), null, 2);
  const details = renderRuleDetails({ rule, credentials });
  const unsupported = details === null;
  return (
    <Stack gap="xs" data-policy-rule={rule.permission.case}>
      {unsupported ? (
        <Stack gap="xs">
          <Text size="sm">Unsupported rule type or schema. JSON configuration fallback:</Text>
          <CodeBlock text={ruleJson} language="json" />
        </Stack>
      ) : (
        details
      )}
      {!unsupported && (
        <Group>
          <Button size="compact-xs" variant="subtle" onClick={() => setShowJson((visible) => !visible)}>
            {showJson ? "Hide JSON" : "Show JSON"}
          </Button>
        </Group>
      )}
      {showJson && !unsupported && <CodeBlock text={ruleJson} language="json" />}
    </Stack>
  );
}

export function PolicyRulePreview({
  rule,
  egressResolution,
}: {
  rule: Grant;
  /** A diagnostic computed by the caller for this exact PolicySet generation and UID. */
  egressResolution?: string;
}): JSX.Element {
  const summary = summarizeRule(rule);
  const scope = limitSummary(summary.scope, summary.truncated);
  return (
    <Stack gap={2} data-policy-rule-preview={rule.permission.case}>
      <Stack gap={0}>
        <Text size="xs" fw={600} style={{ overflowWrap: "anywhere" }}>
          {summary.type}
        </Text>
        <Text size="sm" style={{ minWidth: 0, overflowWrap: "anywhere" }}>
          {scope.value}
        </Text>
      </Stack>
      {scope.truncated && (
        <Text size="xs" c="dimmed">
          Scope shortened; expand the PolicySet for all configured fields.
        </Text>
      )}
      {hasVisibleEgressResolution(rule) && egressResolution !== undefined && (
        <Text size="xs" c="dimmed">
          {egressResolution}
        </Text>
      )}
    </Stack>
  );
}
