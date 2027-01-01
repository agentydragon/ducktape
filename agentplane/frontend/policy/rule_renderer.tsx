import { toJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import { Anchor, Badge, Code, Stack, Text, Tooltip } from "@mantine/core";
import { Fragment, type JSX, type ReactNode, useState } from "react";

import { Target_Method, type Credential, type Target } from "../../egress/api/egress_rules_pb";
import {
  GrantSchema,
  GitPushRule_Operation,
  type GitHubStackRule,
  AdminAccess_Service,
  EnvironmentAccess_Operation,
  SessionAccess_Operation,
  VolumeAccess_Operation,
  type SessionAccess,
  type VolumeAccess,
  type EnvironmentAccess,
  type EnvironmentSelector,
  type ActionPolicy,
  type Grant,
} from "../../policy/api/policy_types_pb";
import { CodeBlock } from "../../../util/frontend/code_block";
import { poolLabel, useStoragePoolInventory } from "../environments/storage_pool_inventory";
import { EnvironmentLink, IdentityLink } from "../references/links";
import { IconKey } from "../ui/icons";
import { hasVisibleEgressResolution } from "./metadata";
import "./rule_renderer.css";

export function adminServiceLabel(service: AdminAccess_Service): string {
  switch (service) {
    case AdminAccess_Service.ENVIRONMENTS:
      return "Environments";
    case AdminAccess_Service.SESSIONS:
      return "Session Dispatcher";
    case AdminAccess_Service.HISTORY:
      return "History";
    case AdminAccess_Service.THREADS:
      return "ThreadService";
    case AdminAccess_Service.ACTIONS:
      return "Action Service";
    case AdminAccess_Service.POLICY:
      return "PolicyService";
    case AdminAccess_Service.EGRESS:
      return "Egress";
    default:
      return `Unknown service (${service})`;
  }
}

const DEFAULT_GITHUB_API_BASE_URL = "https://api.github.com";

function valueList(values: readonly string[], empty: string): string {
  return values.length ? values.join(", ") : empty;
}

/** "a", "a and b", "a, b and c". */
function spokenList(values: readonly ReactNode[]): ReactNode {
  return values.map((value, index) => (
    <Fragment key={index}>
      {index > 0 && (index === values.length - 1 ? " and " : ", ")}
      {value}
    </Fragment>
  ));
}

/** "a", "a and b", "a, b and c", as text. */
function spokenWords(values: readonly string[]): string {
  return values.length < 2 ? (values[0] ?? "") : `${values.slice(0, -1).join(", ")} and ${values.at(-1)}`;
}

/** A sentence about the binding's subject: clauses that each start with a lowercase verb, the first raised. */
type Clause = { verb: string; rest: ReactNode };

function sentence(clauses: readonly Clause[]): ReactNode {
  return spokenList(
    clauses.map(({ verb, rest }, index) => (
      <>
        {index === 0 ? verb.charAt(0).toUpperCase() + verb.slice(1) : verb}
        {rest}
      </>
    ))
  );
}

export function Mono({ children }: { children: ReactNode }): JSX.Element {
  return (
    <Text span inherit ff="monospace" className="policy-rule-mono">
      {children}
    </Text>
  );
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

function isCommonSchemaKeyword(key: string): boolean {
  return COMMON_SCHEMA_KEYWORDS.includes(key as (typeof COMMON_SCHEMA_KEYWORDS)[number]);
}

function schemaConstraints(schema: JsonObject): string[] {
  return COMMON_SCHEMA_KEYWORDS.flatMap((keyword) =>
    schema[keyword] === undefined ? [] : [`${keyword}: ${JSON.stringify(schema[keyword])}`]
  );
}

function OtherKeywords({ keywords }: { keywords: string[] }): ReactNode {
  return keywords.length > 0 && <Text span c="dimmed" inherit>{` · also ${keywords.sort().join(", ")}`}</Text>;
}

/** One line per property and one for the schema itself; Raw holds what the summary leaves out. */
export function JsonSchemaSummary({ schema }: { schema: JsonObject }): JSX.Element {
  const properties = isJsonObject(schema.properties)
    ? Object.entries(schema.properties).sort(([a], [b]) => a.localeCompare(b))
    : [];
  const topLevel = schemaConstraints(schema);
  const otherTopLevel = Object.keys(schema).filter((key) => key !== "properties" && !isCommonSchemaKeyword(key));
  return (
    <Stack gap={0} className="policy-rule-schema">
      {(topLevel.length > 0 || otherTopLevel.length > 0) && (
        <Text size="xs">
          <Mono>{topLevel.join(" · ")}</Mono>
          <OtherKeywords keywords={otherTopLevel} />
        </Text>
      )}
      {schema.properties !== undefined && !isJsonObject(schema.properties) && (
        <Text size="xs" c="dimmed">
          properties is not an object
        </Text>
      )}
      {properties.map(([name, value]) => (
        <Text key={name} size="xs">
          <Mono>{name}</Mono>{" "}
          {isJsonObject(value) ? (
            <>
              <Mono>{schemaConstraints(value).join(" · ")}</Mono>
              <OtherKeywords keywords={Object.keys(value).filter((key) => !isCommonSchemaKeyword(key))} />
            </>
          ) : (
            <Text span c="dimmed" inherit>
              is not an object
            </Text>
          )}
        </Text>
      ))}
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

function actionScope(actions: ActionPolicy["actions"]): LimitedText {
  let truncated = false;
  const groups = Object.entries(actions)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([group, { names }]) => {
      const limitedNames = limitList(names);
      truncated ||= limitedNames.truncated;
      return `${group}: ${limitedNames.value}`;
    });
  const limitedGroups = limitList(groups);
  return { value: limitedGroups.value, truncated: truncated || limitedGroups.truncated };
}

function BoundIdentity({ identity }: { identity: NonNullable<EnvironmentSelector["boundIdentity"]> }): ReactNode {
  if (identity.self) return "bound Identity of the binding subject";
  return identity.uid ? (
    <>
      bound Identity <IdentityLink uid={identity.uid} /> (pinned)
    </>
  ) : (
    <>bound Identity not configured (no UID pin)</>
  );
}

function SelectedEnvironment({
  environment,
}: {
  environment: NonNullable<EnvironmentSelector["environment"]>;
}): ReactNode {
  return environment.uid ? (
    <>
      Environment <EnvironmentLink uid={environment.uid} /> (pinned)
    </>
  ) : (
    "Environment not configured (no UID pin)"
  );
}

function SelectorSummary({ selector }: { selector: EnvironmentSelector }): ReactNode {
  if (!selector.environment && !selector.boundIdentity) return "selector has no fields";
  return (
    <>
      {selector.environment && <SelectedEnvironment environment={selector.environment} />}
      {selector.environment && selector.boundIdentity && " and "}
      {selector.boundIdentity && <BoundIdentity identity={selector.boundIdentity} />}
    </>
  );
}

function environmentOperation(op: EnvironmentAccess_Operation): string {
  return EnvironmentAccess_Operation[op] ?? String(op);
}

function sessionScope(session: SessionAccess): ReactNode {
  const operations = session.operations.map((op) => SessionAccess_Operation[op] ?? String(op));
  const target = session.targetIdentity;
  const identity = target?.self ? (
    "the binding subject's own Identity"
  ) : target?.uid ? (
    <>
      <IdentityLink uid={target.uid} /> (pinned)
    </>
  ) : (
    "unnamed (no UID pin)"
  );
  return (
    <>
      Operations {valueList(operations, "none configured")}; target Identity {identity}
    </>
  );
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

function volumeOperations(rule: VolumeAccess): string {
  return spokenWords(
    rule.operations.flatMap((operation) => {
      if (operation === VolumeAccess_Operation.CREATE) return ["create"];
      if (operation === VolumeAccess_Operation.DELETE) return ["delete"];
      return [];
    })
  );
}

function summarizeRule(
  rule: Grant,
  poolNames?: ReadonlyMap<string, string>
): { type: string; scope: ReactNode; truncated: boolean } {
  const p = rule.permission;
  switch (p.case) {
    case "http": {
      const hosts = limitList(p.value.hosts);
      const methods = limitList(p.value.methods);
      const paths = limitList(p.value.paths);
      const scope = limitSummary(
        [
          `Hosts ${hosts.value}`,
          p.value.methods.length > 0 && `methods ${methods.value}`,
          p.value.paths.length > 0 && `paths ${paths.value}`,
          p.value.clusterInternal && "private addresses allowed",
          p.value.credentialRef?.uid && `credential ${p.value.credentialRef.uid}`,
        ]
          .filter(Boolean)
          .join("; "),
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
        [
          `Host ${postgres.host}`,
          `port ${postgres.port}`,
          `role ${postgresIdentifierLabel(postgres.username)}`,
          `databases ${databases.value}`,
          postgres.clusterInternal && "private addresses allowed",
          `credential ${p.value.credentialRef?.uid ?? "not configured"}`,
        ]
          .filter(Boolean)
          .join("; "),
        databases.truncated
      );
      return { type: "PostgreSQL", scope: scope.value, truncated: scope.truncated };
    }
    case "autoApprove": {
      const policy = p.value;
      const actions = actionScope(policy.actions);
      const profileType = policy.executionProfileId ? ` · Execution profile · ${policy.executionProfileId}` : "";
      switch (policy.evaluator.case) {
        case "exactActions":
          return {
            type: `Action auto-approval · exact Actions${profileType}`,
            scope: `Actions ${actions.value}; exact names only, arguments do not narrow this policy`,
            truncated: actions.truncated,
          };
        case "argumentSchema":
          return {
            type: `Action auto-approval · argument schema${profileType}`,
            scope: `Actions ${actions.value}; argument JSON Schema is shown in expanded details`,
            truncated: actions.truncated,
          };
        case "githubRepository":
          return {
            type: `Action auto-approval · GitHub repository${profileType}`,
            scope: `Actions ${actions.value}; repository ${policy.evaluator.value.owner || "owner not configured"}/${policy.evaluator.value.repository || "repository not configured"}; GitHub repository matching rules apply`,
            truncated: actions.truncated,
          };
        case "githubPublicRepository":
          return {
            type: `Action auto-approval · GitHub public repository${profileType}`,
            scope: `Actions ${actions.value}; target must pass the unauthenticated public-repository lookup`,
            truncated: actions.truncated,
          };
        case "homeAssistantEntityControl": {
          const entities = Object.entries(policy.evaluator.value.entities)
            .sort(([left], [right]) => left.localeCompare(right))
            .map(([entity, { services }]) => `${entity}: ${valueList(services, "no services")}`);
          const limitedEntities = limitList(entities);
          return {
            type: `Action auto-approval · Home Assistant entities${profileType}`,
            scope: `Actions ${actions.value}; entities ${limitedEntities.value}; requires one configured entity and service, without retargeting data`,
            truncated: actions.truncated || limitedEntities.truncated,
          };
        }
        default:
          return {
            type: `Action auto-approval · unsupported policy type${profileType}`,
            scope: `Unknown evaluator; JSON fallback in expanded details.`,
            truncated: true,
          };
      }
    }
    case "environment": {
      const operations = limitList(p.value.operations.map(environmentOperation));
      const selectors = p.value.environments;
      const more = selectors.length - 2;
      return {
        type: "Environment access",
        scope: (
          <>
            Operations {operations.value}; any selector can match, with all its fields required:{" "}
            {selectors.length
              ? selectors.slice(0, 2).map((selector, i) => (
                  <Fragment key={i}>
                    {i > 0 && ", "}
                    <SelectorSummary selector={selector} />
                  </Fragment>
                ))
              : "none"}
            {more > 0 && ` (+${more} more)`}
          </>
        ),
        truncated: operations.truncated || more > 0,
      };
    }
    case "session":
      return { type: "Session access", scope: sessionScope(p.value), truncated: false };
    case "volume": {
      const pools = limitList(p.value.poolUids.map((uid) => poolLabel(uid, poolNames)));
      return {
        type: "Volume access",
        scope: `${volumeOperations(p.value)} own volumes in ${pools.value}`,
        truncated: pools.truncated,
      };
    }
    case "readStoragePoolInventory":
      return { type: "Storage pool inventory", scope: "Read inventory", truncated: false };
    case "admin": {
      const services = limitList(p.value.services.map(adminServiceLabel));
      return { type: "Admin", scope: services.value, truncated: services.truncated };
    }
    case "llmRoute": {
      const routes = limitList(p.value.names);
      return {
        type: "LLM routes",
        scope: `Call ${routes.value} through LLM ingress`,
        truncated: routes.truncated,
      };
    }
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

/** Where the proxy puts a credential, as a request would carry it. */
function targetText(target: Target): string {
  const header = target.header ?? "";
  switch (target.method) {
    case Target_Method.WHOLE_VALUE:
      return `${header}: ‹credential›`;
    case Target_Method.SCHEME_TOKEN:
      return `${header}: ${target.scheme ?? ""} ‹credential›`;
    case Target_Method.BASIC_USERNAME:
      return `${header}: Basic, as the username`;
    case Target_Method.BASIC_PASSWORD:
      return `${header}: Basic, as the password`;
    case Target_Method.BASIC_WHOLE:
      return `${header}: Basic ‹credential›`;
    case Target_Method.JSON_FIELD:
      return `JSON field ${target.field ?? ""}`;
    case Target_Method.POSTGRES_PASSWORD:
      return "PostgreSQL password";
    default:
      return Target_Method[target.method] ?? String(target.method);
  }
}

/** The credential a rule substitutes: its name, the rest on hover. */
function CredentialMark({
  uid,
  credentials,
}: {
  uid: string;
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element {
  const credential = credentials?.get(uid);
  const account = credential?.kubernetesServiceAccount;
  const detail = credential ? (
    <Stack gap={4}>
      {credential.description && <Text size="xs">{credential.description}</Text>}
      {credential.targets.map((target, index) => (
        <Text key={index} size="xs" ff="monospace">
          {targetText(target)}
        </Text>
      ))}
    </Stack>
  ) : credentials ? (
    `No egress credential has UID ${uid}.`
  ) : (
    `Credential ${uid}; its details are unavailable.`
  );
  return (
    <Tooltip
      label={detail}
      multiline
      maw="min(22rem, calc(100vw - 2rem))"
      withArrow
      events={{ hover: true, focus: true, touch: true }}
    >
      <Text span size="xs" className="policy-rule-credential" tabIndex={0}>
        <IconKey role="img" aria-label="Credential" />
        {credential ? credential.name : <Mono>{uid.slice(0, 8)}</Mono>}
        {account && (
          <Text span inherit c="dimmed">
            as {account.namespace}/{account.name}
          </Text>
        )}
      </Text>
    </Tooltip>
  );
}

function PrivateAddressNote(): JSX.Element {
  return (
    <Text size="xs" c="dimmed" className="policy-rule-note">
      Private addresses allowed; loopback and link-local stay refused
    </Text>
  );
}

function HttpRule({
  rule,
  credentials,
}: {
  rule: Extract<Grant["permission"], { case: "http" }>["value"];
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element {
  const hosts = useFold(rule.hosts, SHOWN_HOSTS);
  const paths = useFold(rule.paths, SHOWN_PATHS);
  return (
    <>
      <div className="policy-rule-hosts">
        {hosts.items.map((host) => (
          <Code key={host}>{host}</Code>
        ))}
        {hosts.toggle}
      </div>
      <div className="policy-rule-methods">
        {(rule.methods.length ? rule.methods : ["ANY"]).map((method) => (
          <Badge key={method} size="xs" variant="light" radius="sm">
            {method}
          </Badge>
        ))}
      </div>
      <div className="policy-rule-paths">
        {paths.items.map((path) => (
          <Text key={path} size="xs" ff="monospace" className="policy-rule-mono">
            {path}
          </Text>
        ))}
        {paths.toggle && <div>{paths.toggle}</div>}
        {rule.credentialRef?.uid && <CredentialMark uid={rule.credentialRef.uid} credentials={credentials} />}
      </div>
      {rule.clusterInternal && <PrivateAddressNote />}
    </>
  );
}

function PostgresRule({
  access,
  credentials,
}: {
  access: Extract<Grant["permission"], { case: "postgres" }>["value"];
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element | null {
  const endpoint = access.endpoint;
  if (!endpoint) return null;
  return (
    <>
      <div className="policy-rule-hosts">
        <Code>
          {endpoint.host}:{endpoint.port}
        </Code>
      </div>
      <div className="policy-rule-methods">
        <Badge size="xs" variant="light" radius="sm" color="gray">
          PostgreSQL
        </Badge>
      </div>
      <div className="policy-rule-paths">
        <Text size="xs">
          <Text span inherit c="dimmed">
            role{" "}
          </Text>
          <Mono>{postgresIdentifierLabel(endpoint.username)}</Mono>
        </Text>
        <Text size="xs">
          <Text span inherit c="dimmed">
            databases{" "}
          </Text>
          <Mono>{valueList(endpoint.databases.map(postgresIdentifierLabel), "none")}</Mono>
        </Text>
        {access.credentialRef?.uid && <CredentialMark uid={access.credentialRef.uid} credentials={credentials} />}
      </div>
      {endpoint.clusterInternal && <PrivateAddressNote />}
    </>
  );
}

/** What an Identity named by a Session or Environment rule is, in a sentence about the binding's subject. */
function TargetIdentity({ self, uid }: { self: boolean; uid: string }): ReactNode {
  if (self) return "its own Identity";
  return uid ? <IdentityLink uid={uid} /> : "an Identity with no UID pin";
}

const SESSION_VERBS: Partial<Record<SessionAccess_Operation, string>> = {
  [SessionAccess_Operation.READ]: "read",
  [SessionAccess_Operation.CONTROL]: "control",
  [SessionAccess_Operation.SEND_INBOX_MESSAGE]: "message",
};

function sessionSentence(session: SessionAccess): ReactNode {
  const target = (
    <TargetIdentity self={session.targetIdentity?.self ?? false} uid={session.targetIdentity?.uid ?? ""} />
  );
  const verbs = session.operations
    .filter((op) => op !== SessionAccess_Operation.CREATE)
    .map((op) => SESSION_VERBS[op] ?? SessionAccess_Operation[op] ?? String(op));
  const clauses: Clause[] = [];
  if (session.operations.includes(SessionAccess_Operation.CREATE))
    clauses.push({ verb: "create", rest: <> Sessions for {target}</> });
  if (verbs.length) clauses.push({ verb: spokenWords(verbs), rest: <> Sessions of {target}</> });
  if (clauses.length === 0) clauses.push({ verb: "no", rest: <> Session operations on {target}</> });
  return sentence(clauses);
}

const ENVIRONMENT_VERBS: Partial<Record<EnvironmentAccess_Operation, string>> = {
  [EnvironmentAccess_Operation.READ]: "read",
  [EnvironmentAccess_Operation.RESUME]: "resume",
  [EnvironmentAccess_Operation.SUSPEND]: "suspend",
  [EnvironmentAccess_Operation.CONFIGURE]: "configure",
  [EnvironmentAccess_Operation.CREATE]: "create",
  [EnvironmentAccess_Operation.DELETE]: "delete",
};

function SelectedEnvironments({ selector }: { selector: EnvironmentSelector }): ReactNode {
  const bound = selector.boundIdentity && (
    <TargetIdentity self={selector.boundIdentity.self} uid={selector.boundIdentity.uid} />
  );
  if (selector.environment) {
    const environment = selector.environment.uid ? (
      <EnvironmentLink uid={selector.environment.uid} />
    ) : (
      "an Environment with no UID pin"
    );
    return bound ? (
      <>
        {environment} while bound to {bound}
      </>
    ) : (
      environment
    );
  }
  return bound ? <>Environments bound to {bound}</> : "a selector with no fields";
}

function environmentSentence(environment: EnvironmentAccess): ReactNode {
  const targets = environment.environments.length
    ? environment.environments.map((selector, index) => (
        <Fragment key={index}>
          {index > 0 && " or "}
          <SelectedEnvironments selector={selector} />
        </Fragment>
      ))
    : "no Environments";
  const verbs = environment.operations
    .filter((op) => op !== EnvironmentAccess_Operation.BIND_SESSION)
    .map((op) => ENVIRONMENT_VERBS[op] ?? EnvironmentAccess_Operation[op] ?? String(op));
  const clauses: Clause[] = [];
  if (verbs.length) clauses.push({ verb: spokenWords(verbs), rest: <> {targets}</> });
  if (environment.operations.includes(EnvironmentAccess_Operation.BIND_SESSION))
    clauses.push({ verb: "bind", rest: <> its Sessions to {targets}</> });
  if (clauses.length === 0) clauses.push({ verb: "no", rest: <> Environment operations on {targets}</> });
  return sentence(clauses);
}

function Sentence({ children }: { children: ReactNode }): JSX.Element {
  return (
    <Text size="sm" className="policy-rule-sentence">
      {children}
    </Text>
  );
}

/** A list this long shows its first `shown` items and a count; the rest open on request. */
function useFold<T>(items: readonly T[], shown: number): { items: readonly T[]; toggle: ReactNode } {
  const [expanded, setExpanded] = useState(false);
  if (items.length <= shown + 2) return { items, toggle: null };
  return {
    items: expanded ? items : items.slice(0, shown),
    toggle: (
      <Anchor component="button" type="button" size="xs" onClick={() => setExpanded((open) => !open)}>
        {expanded ? "fewer" : `+${items.length - shown} more`}
      </Anchor>
    ),
  };
}

const SHOWN_ACTION_NAMES = 6;
const SHOWN_HOSTS = 4;
const SHOWN_PATHS = 4;

/** Action names of one group, folded when long. */
export function ActionNameList({ names }: { names: readonly string[] }): JSX.Element {
  const { items, toggle } = useFold(names, SHOWN_ACTION_NAMES);
  return (
    <>
      <Mono>{valueList(items, "no Actions")}</Mono>
      {toggle && <> {toggle}</>}
    </>
  );
}

function ActionNames({ group, names }: { group: string; names: readonly string[] }): JSX.Element {
  return (
    <Text size="sm" className="policy-rule-sentence">
      <Text span size="xs" c="dimmed">
        {group}
      </Text>{" "}
      <ActionNameList names={names} />
    </Text>
  );
}

function ActionRule({ policy }: { policy: ActionPolicy }): JSX.Element {
  const evaluator = policy.evaluator;
  let extra: ReactNode;
  switch (evaluator.case) {
    case "exactActions":
      extra = null;
      break;
    case "argumentSchema":
      extra = <JsonSchemaSummary schema={evaluator.value} />;
      break;
    case "githubRepository":
      extra = (
        <Text size="xs">
          <Text span inherit c="dimmed">
            in{" "}
          </Text>
          <Mono>
            {evaluator.value.owner || "‹no owner›"}/{evaluator.value.repository || "‹no repository›"}
          </Mono>
        </Text>
      );
      break;
    case "githubPublicRepository":
      extra = (
        <Text size="xs" c="dimmed">
          in public repositories
        </Text>
      );
      break;
    case "homeAssistantEntityControl":
      extra = Object.entries(evaluator.value.entities)
        .sort(([left], [right]) => left.localeCompare(right))
        .map(([entity, { services }]) => (
          <Text key={entity} size="xs">
            <Mono>{entity}</Mono>
            <Text span inherit c="dimmed">
              : {valueList(services, "no services")}
            </Text>
          </Text>
        ));
      break;
    case undefined:
      extra = null;
  }
  const groups = Object.entries(policy.actions).sort(([left], [right]) => left.localeCompare(right));
  return (
    <Stack gap={0}>
      {groups.length === 0 && (
        <Text size="xs" c="dimmed">
          no Actions
        </Text>
      )}
      {groups.map(([group, { names }]) => (
        <ActionNames key={group} group={group} names={names} />
      ))}
      {extra}
      {policy.executionProfileId !== undefined && (
        <Text size="xs">
          <Text span inherit c="dimmed">
            execution profile{" "}
          </Text>
          <Mono>{policy.executionProfileId}</Mono>
        </Text>
      )}
    </Stack>
  );
}

/** How an auto-approval rule of this kind matches a request, for the help beside its rules. */
export function actionMatchingHelp(kind: ActionPolicy["evaluator"]["case"]): string | null {
  switch (kind) {
    case "exactActions":
      return "Exact group and Action names; arguments do not narrow these rules.";
    case "argumentSchema":
      return "Arguments must satisfy the JSON Schema shown. Properties alone do not require a property; required does.";
    case "githubRepository":
      return "GitHub calls must target the repository shown. Pull request searches cannot add a repository qualifier; code searches need exactly one unquoted repository qualifier.";
    case "githubPublicRepository":
      return "An unauthenticated GitHub lookup must confirm the target repository is public. A failed or unavailable lookup does not match.";
    case "homeAssistantEntityControl":
      return "A call must target one entity shown and one of its services, with no unreviewed argument or data that retargets it.";
    default:
      return null;
  }
}

export const UNPROFILED_ACTION_HELP = "A rule without an execution profile matches only requests without one.";

function GitRule({
  access,
  credentials,
}: {
  access: Extract<Grant["permission"], { case: "git" }>["value"];
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element | null {
  const repository = access.repository;
  if (!repository) return null;
  return (
    <Stack gap={0}>
      <Text size="sm">
        <Code>{repository.repositoryUrl || "‹no repository URL›"}</Code>
      </Text>
      {repository.fetch && <Text size="xs">fetch</Text>}
      {repository.push.map((push) => (
        <Text key={push.refs} size="xs">
          push <Mono>{push.refs}</Mono>
          {push.operations.length > 0 && (
            <Text span inherit c="dimmed">
              {" "}
              {push.operations.map((op) => GitPushRule_Operation[op] ?? String(op)).join(", ")}
            </Text>
          )}
        </Text>
      ))}
      {access.credentialRef?.uid && <CredentialMark uid={access.credentialRef.uid} credentials={credentials} />}
    </Stack>
  );
}

function GitHubRule({
  access,
  credentials,
}: {
  access: Extract<Grant["permission"], { case: "github" }>["value"];
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element | null {
  const api = access.repository;
  if (!api) return null;
  const pullRequests = api.pullRequests;
  const pullRequestOperations: ReactNode[] = [
    pullRequests?.read && "read",
    pullRequests?.create && (
      <>
        create on <Mono>{valueList(pullRequests.create.headRefs, "no head refs")}</Mono>
      </>
    ),
    pullRequests?.editOwn && "edit own",
    pullRequests?.closeOwn && "close own",
  ].filter(Boolean);
  const stacks = api.stacks;
  const stackOperations: ReactNode[] = stacks
    ? [stacks.read && "read", stacks.create && "create", stacks.append && "append", stacks.unstack && "unstack"].filter(
        Boolean
      )
    : [];
  const stackWrites = stacks && (stacks.create || stacks.append || stacks.unstack);
  return (
    <Stack gap={0}>
      <Text size="sm">
        <Code>{api.repository || "‹no repository›"}</Code>
        {api.apiBaseUrl && api.apiBaseUrl !== DEFAULT_GITHUB_API_BASE_URL && (
          <Text span size="xs" c="dimmed">
            {" "}
            on {api.apiBaseUrl}
          </Text>
        )}
      </Text>
      {pullRequestOperations.length > 0 && (
        <Text size="xs">
          <Text span inherit c="dimmed">
            pull requests{" "}
          </Text>
          {spokenList(pullRequestOperations)}
        </Text>
      )}
      {stackOperations.length > 0 && (
        <Text size="xs">
          <Text span inherit c="dimmed">
            stacks{" "}
          </Text>
          {spokenList(stackOperations)}
          {stackWrites && (
            <>
              {" "}
              on <Mono>{valueList(stacks.memberHeadRefs, "no head refs")}</Mono>
            </>
          )}
        </Text>
      )}
      {api.credentialPrincipalId && (
        <Text size="xs">
          <Text span inherit c="dimmed">
            own means authored by{" "}
          </Text>
          <Mono>{api.credentialPrincipalId}</Mono>
        </Text>
      )}
      {access.credentialRef?.uid && <CredentialMark uid={access.credentialRef.uid} credentials={credentials} />}
    </Stack>
  );
}

function VolumeRuleDetails({ rule }: { rule: VolumeAccess }): JSX.Element {
  const { poolNames } = useStoragePoolInventory();
  return (
    <Stack gap={4}>
      <Sentence>Can {volumeOperations(rule)} its own volumes in these pools:</Sentence>
      <div className="policy-rule-hosts">
        {rule.poolUids.map((uid) => (
          <Code key={uid}>{poolLabel(uid, poolNames)}</Code>
        ))}
      </div>
    </Stack>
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
      return <HttpRule rule={p.value} credentials={credentials} />;
    case "postgres":
      return p.value.endpoint ? <PostgresRule access={p.value} credentials={credentials} /> : null;
    case "autoApprove":
      return p.value.evaluator.case === undefined ? null : <ActionRule policy={p.value} />;
    case "environment":
      return <Sentence>{environmentSentence(p.value)}</Sentence>;
    case "session":
      return <Sentence>{sessionSentence(p.value)}</Sentence>;
    case "volume":
      return <VolumeRuleDetails rule={p.value} />;
    case "readStoragePoolInventory":
      return <Sentence>Read the storage pool inventory</Sentence>;
    case "admin":
      return <Sentence>Administer {spokenWords(p.value.services.map(adminServiceLabel)) || "no services"}</Sentence>;
    case "llmRoute":
      return (
        <div className="policy-rule-hosts">
          {p.value.names.map((name) => (
            <Code key={name}>{name}</Code>
          ))}
          {p.value.names.length === 0 && (
            <Text size="xs" c="dimmed">
              no routes
            </Text>
          )}
        </div>
      );
    case "git":
      return p.value.repository ? <GitRule access={p.value} credentials={credentials} /> : null;
    case "github":
      return p.value.repository ? <GitHubRule access={p.value} credentials={credentials} /> : null;
    default:
      return null;
  }
}

/** One rule, compact: what it lets the binding's subject do. Shared defaults stay unsaid; Raw shows every field. */
export function PolicyRuleRenderer({
  rule,
  credentials,
}: {
  rule: Grant;
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element {
  const details = renderRuleDetails({ rule, credentials });
  const kind = rule.permission.case;
  return (
    <div
      className={`policy-rule${details && (kind === "http" || kind === "postgres") ? " policy-rule-egress" : ""}`}
      data-policy-rule={kind}
    >
      {details ?? (
        <Stack gap={2}>
          <Text size="xs" c="dimmed">
            Unsupported rule type or schema:
          </Text>
          <CodeBlock text={JSON.stringify(toJson(GrantSchema, rule), null, 2)} language="json" />
        </Stack>
      )}
    </div>
  );
}

type RulePreviewProps = {
  rule: Grant;
  /** A diagnostic computed by the caller for this exact PolicySet generation and UID. */
  egressResolution?: string;
};

export function PolicyRulePreview(props: RulePreviewProps): JSX.Element {
  return props.rule.permission.case === "volume" ? <VolumeRulePreview {...props} /> : <RulePreview {...props} />;
}

function VolumeRulePreview(props: RulePreviewProps): JSX.Element {
  const { poolNames } = useStoragePoolInventory();
  return <RulePreview {...props} poolNames={poolNames} />;
}

function RulePreview({
  rule,
  egressResolution,
  poolNames,
}: RulePreviewProps & { poolNames?: ReadonlyMap<string, string> | undefined }): JSX.Element {
  const summary = summarizeRule(rule, poolNames);
  const scope =
    typeof summary.scope === "string"
      ? limitSummary(summary.scope, summary.truncated)
      : { value: summary.scope, truncated: summary.truncated };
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
