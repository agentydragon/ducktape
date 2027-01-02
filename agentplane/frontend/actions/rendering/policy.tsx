import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { Alert, Box, Code, Paper, Stack, Text } from "@mantine/core";
import { type ReactNode, useState } from "react";

import { EnvironmentAccess_Operation, type Grant } from "../../../policy/api/policy_types_pb";
import { PolicyService, type PolicySet } from "../../../policy/api/policy_service_pb";
import { PolicySetLink } from "../../policy/set_badge";
import { bindingSubjectIdentityUid, policySetsByUid } from "../../policy/metadata";
import { adminServiceLabel, PolicyRulePreview, PolicyRuleRenderer } from "../../policy/rule_renderer";
import { usePolicyResources } from "../../policy/watch";
import { EgressCredentialLabel, IdentityLink, PolicyBindingLabel, ReferenceSelector } from "../../references/links";
import { IdentityIcon } from "../../ui/icons";
import { LastSeen } from "../../ui/last_seen";
import { TimeAgo } from "../../ui/time_ago";
import type { MethodInput, UnaryMethod } from "../rpc";
import { formatPolicyExpiry } from "../schemas/policy_expiry";
import { defineMessagePreview, type PreviewProps } from "./entry";
import type { ActionPresentation } from "./presentation";
import { rpcCall, rpcPresentationGroup, rpcRead, type RpcView } from "./session_action_presentation";
import {
  getEgressCredentialRead,
  getIdentityRead,
  getPolicyBindingRead,
  getPolicySetRead,
  listPolicyBindingsRead,
  listPolicySetNamesRead,
  resolvePolicySetReferencesRead,
} from "../reads/policy";

const { grantIdentityPolicyBinding: grant, revokeIdentityPolicyBinding: revoke } = PolicyService.method;

function Expiry({ expiresAt }: { expiresAt?: Timestamp }) {
  if (!expiresAt) return "until revoked";
  const date = timestampDate(expiresAt);
  return (
    <>
      until <time dateTime={date.toISOString()}>{formatPolicyExpiry(date)}</time> (<TimeAgo value={date} />)
    </>
  );
}

function GrantSummary({ args }: PreviewProps<MethodInput<typeof grant>>) {
  return (
    <Text size="sm">
      Give <IdentityLink uid={args.identityUid} recordedName={args.identityName} /> the PolicySets{" "}
      {args.policySets.join(", ")} <Expiry expiresAt={args.expiresAt} />.
    </Text>
  );
}

function RevokeSummary({ args }: PreviewProps<MethodInput<typeof revoke>>) {
  return (
    <Text size="sm">
      Remove binding <Code>{args.bindingName || args.bindingUid}</Code> from{" "}
      <IdentityLink uid={args.identityUid} recordedName={args.identityName} />.
    </Text>
  );
}

function PolicyReview({
  identityUid,
  requestId,
  children,
}: {
  identityUid: string;
  requestId?: string;
  children: (resources: NonNullable<ReturnType<typeof usePolicyResources>["resources"]>) => ReactNode;
}) {
  const { resources, current, status } = usePolicyResources(
    requestId ? { case: "identityUid", value: identityUid } : undefined,
    requestId
  );
  if (!requestId) return null;
  if (!resources)
    return (
      <Text size="sm" c="dimmed">
        Waiting for current policy details…
      </Text>
    );
  const content = (
    <Stack gap="xs">
      {!current && (
        <Text size="sm" c="dimmed">
          These policy details have not been confirmed by the current connection.
        </Text>
      )}
      {children(resources)}
    </Stack>
  );
  return status ? <LastSeen status={status}>{content}</LastSeen> : content;
}

function PolicyWarnings({ rules }: { rules: readonly Grant[] }) {
  const automatic = rules.some(({ permission }) => permission.case === "autoApprove");
  const adminRules = rules.filter(({ permission }) => permission.case === "admin");
  const adminServices = new Set(
    adminRules.flatMap(({ permission }) => (permission.case === "admin" ? permission.value.services : []))
  );
  const environmentCreate = rules.some(
    ({ permission }) =>
      permission.case === "environment" && permission.value.operations.includes(EnvironmentAccess_Operation.CREATE)
  );
  if (!automatic && adminRules.length === 0 && !environmentCreate) return null;
  return (
    <Alert color="orange" title="Sensitive permissions">
      {automatic && <Text size="sm">Matching Actions may be approved automatically for this Identity.</Text>}
      {environmentCreate && (
        <Text size="sm">This Identity can create Environments without a launch budget or a maximum lifetime.</Text>
      )}
      {adminRules.length > 0 && (
        <Text size="sm">
          Service-wide administrator access:{" "}
          {adminServices.size > 0 ? Array.from(adminServices, adminServiceLabel).join(", ") : "services unspecified"}.
        </Text>
      )}
    </Alert>
  );
}

function ReviewedRule({ rule }: { rule: Grant }) {
  const [open, setOpen] = useState(false);
  return (
    <Stack gap={4}>
      <PolicyRulePreview rule={rule} />
      <Box component="details" onToggle={(event) => setOpen(event.currentTarget.open)}>
        <Text component="summary" size="xs" style={{ cursor: "pointer" }}>
          All rule fields
        </Text>
        {open && <PolicyRuleRenderer rule={rule} credentials={null} />}
      </Box>
    </Stack>
  );
}

function ReviewedSet({ name, set }: { name: string; set?: PolicySet }) {
  const rules = set?.spec?.grants;
  return (
    <Paper withBorder p="xs">
      <Stack gap="xs">
        <Text size="sm" fw={600}>
          <PolicySetLink uid={set?.identity?.uid} name={name} policySet={set} />
        </Text>
        {rules ? (
          <>
            <PolicyWarnings rules={rules} />
            {rules.map((rule, index) => (
              <ReviewedRule key={index} rule={rule} />
            ))}
          </>
        ) : (
          <Text size="sm" c="dimmed">
            This PolicySet’s rules could not be loaded.
          </Text>
        )}
      </Stack>
    </Paper>
  );
}

function GrantReview(props: PreviewProps<MethodInput<typeof grant>>) {
  return (
    <Stack gap="xs">
      <GrantSummary {...props} />
      {props.requestId && (
        <>
          <Text size="sm" c="dimmed">
            PolicySet rules can change between review and execution. Later changes also affect active bindings.
          </Text>
          <PolicyReview identityUid={props.args.identityUid} requestId={props.requestId}>
            {({ sets }) =>
              [...new Set(props.args.policySets)].map((name) => (
                <ReviewedSet key={name} name={name} set={sets.find((set) => set.identity?.name === name)} />
              ))
            }
          </PolicyReview>
        </>
      )}
    </Stack>
  );
}

function RevokeReview(props: PreviewProps<MethodInput<typeof revoke>>) {
  const { args } = props;
  return (
    <Stack gap="xs">
      <RevokeSummary {...props} />
      {props.requestId && (
        <Text size="sm" c="dimmed">
          Other bindings can still give this Identity the same permissions.
        </Text>
      )}
      <PolicyReview identityUid={args.identityUid} requestId={props.requestId}>
        {({ bindings, sets }) => {
          const binding = bindings.find(
            (candidate) =>
              candidate.identity?.uid === args.bindingUid &&
              bindingSubjectIdentityUid(candidate) === args.identityUid &&
              (!args.bindingName || candidate.identity.name === args.bindingName)
          );
          if (!binding?.spec)
            return (
              <Text size="sm" c="dimmed">
                No matching binding found for UID <Code>{args.bindingUid}</Code>.
              </Text>
            );
          const setsByUid = policySetsByUid(sets);
          return (
            <>
              <Text size="sm">
                <Code>{binding.identity?.name || args.bindingUid}</Code> lasts{" "}
                <Expiry expiresAt={binding.spec.expiresAt} />. These are the binding’s current PolicySets. Their rules
                can change before execution.
              </Text>
              {binding.spec.policySetRefs.map(({ uid }) => {
                const set = setsByUid.get(uid);
                return <ReviewedSet key={uid} name={set?.identity?.name || uid} set={set} />;
              })}
            </>
          );
        }}
      </PolicyReview>
    </Stack>
  );
}

function policyCall<M extends UnaryMethod>(method: M, summary: RpcView<M>["args"], view: RpcView<M>) {
  const { presentation } = rpcCall(method, view);
  return {
    method,
    presentation: {
      ...presentation,
      pane: {
        ...presentation.pane,
        collapsed: defineMessagePreview<M["input"]>(method.input, summary),
        showRequestDescription: true,
      },
      details: { ...presentation.details, pendingPreviewOnly: true },
    },
  };
}

export const policyPresentationGroup: [string, ReadonlyMap<string, ActionPresentation>] = rpcPresentationGroup(
  PolicyService,
  [
    rpcRead(listPolicySetNamesRead, {
      label: "List PolicySets",
      result: ({ result }) => (
        <Stack gap={4}>
          {result.names.map((name) => (
            <PolicySetLink key={name} name={name} size="sm" />
          ))}
          {!result.names.length && <Text size="sm">No PolicySets returned.</Text>}
        </Stack>
      ),
    }),
    rpcRead(getPolicySetRead, {
      label: "Read PolicySet",
      args: ({ args }) => <PolicySetLink name={args.name} size="sm" />,
      result: ({ result }) =>
        result.policySet?.identity ? (
          <ReviewedSet name={result.policySet.identity.name} set={result.policySet} />
        ) : (
          <Text size="sm">No PolicySet returned.</Text>
        ),
    }),
    rpcRead(resolvePolicySetReferencesRead, {
      label: "Find PolicySet UIDs",
      args: ({ args }) => (
        <Text size="sm" lineClamp={2}>
          {args.names.map((name, index) => (
            <span key={index}>
              {index > 0 && ", "}
              <PolicySetLink name={name} />
            </span>
          ))}
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap={4}>
          {result.policySetIdentities.map(({ uid, name }, index) => (
            <PolicySetLink key={index} uid={uid} name={name} size="sm" />
          ))}
        </Stack>
      ),
    }),
    rpcRead(getPolicyBindingRead, {
      label: "Read PolicyBinding",
      args: ({ args }) => <PolicyBindingLabel name={args.name} size="sm" />,
      result: ({ result }) => {
        const binding = result.binding;
        if (!binding) return <Text size="sm">No PolicyBinding returned.</Text>;
        const uid = bindingSubjectIdentityUid(binding);
        return (
          <Text size="sm">
            {binding.identity && <PolicyBindingLabel uid={binding.identity.uid} name={binding.identity.name} />}
            {uid && (
              <>
                {" "}
                for <IdentityLink uid={uid} />
              </>
            )}
          </Text>
        );
      },
    }),
    rpcRead(listPolicyBindingsRead, {
      label: "List PolicyBindings",
      args: ({ args }) => (
        <Text size="sm">
          Unexpired bindings for <IdentityLink uid={args.identityUid} />.
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap={4}>
          {result.bindings.map((binding) => (
            <Text key={binding.identity?.uid} size="sm">
              {binding.identity && <PolicyBindingLabel uid={binding.identity.uid} name={binding.identity.name} />}
            </Text>
          ))}
          {result.bindings.length === 0 && <Text size="sm">No PolicyBindings returned.</Text>}
          {result.nextAfterName && (
            <Text size="sm" c="dimmed">
              More bindings available.
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(getEgressCredentialRead, {
      label: "Read egress credential definition",
      args: ({ args }) => (
        <Text size="sm">
          <EgressCredentialLabel name={args.name} />, without its secret value.
        </Text>
      ),
      result: ({ result }) => {
        const identity = result.record?.identity;
        return identity ? (
          <EgressCredentialLabel uid={identity.uid} name={identity.name} size="sm" />
        ) : (
          <Text size="sm">No definition returned.</Text>
        );
      },
    }),
    rpcRead(getIdentityRead, {
      label: "Read Identity",
      args: ({ args }) =>
        args.uid ? (
          <IdentityLink uid={args.uid} size="sm" />
        ) : (
          <ReferenceSelector icon={IdentityIcon} name={args.name} size="sm" />
        ),
      result: ({ result }) => {
        const identity = result.identity?.identity;
        return identity ? (
          <IdentityLink uid={identity.uid} recordedName={identity.name} size="sm" />
        ) : (
          <Text size="sm">No Identity returned.</Text>
        );
      },
    }),
    policyCall(grant, GrantSummary, {
      label: "Grant permissions",
      args: GrantReview,
      result: ({ result }) =>
        result.binding?.spec ? (
          <Text size="sm">
            Grant returned binding <Code>{result.binding.identity?.name || result.binding.identity?.uid}</Code>, lasting{" "}
            <Expiry expiresAt={result.binding.spec.expiresAt} />.
          </Text>
        ) : (
          <Text size="sm">No binding details returned.</Text>
        ),
    }),
    policyCall(revoke, RevokeSummary, {
      label: "Revoke permissions",
      args: RevokeReview,
      result: () => <Text size="sm">Binding revoked.</Text>,
    }),
  ]
);
