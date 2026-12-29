import { Alert, Anchor, Stack, Text, Title } from "@mantine/core";
import type { JSX } from "react";
import { Link } from "react-router";

import { EffectivePolicySets, identityBindingsPath } from "../policy/effective_sets";
import { useIdentities, usePolicyResources } from "../policy/watch";
import type { StreamStatus } from "../transport/stream_status";
import { IdentityLink } from "../references/links";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";

/** Read-only identity and grants attached to the selected Environment. */
export function EnvironmentIdentity({
  identityUid,
  environmentStream,
}: {
  /** Undefined while the environment is unavailable, null when its descriptor says it has no identity. */
  identityUid: string | null | undefined;
  /** The stream the descriptor comes from, named while the environment is unavailable. */
  environmentStream: StreamStatus;
}): JSX.Element {
  if (identityUid === undefined)
    return (
      <Placeholder
        waitingFor={environmentStream.name}
        since={environmentStream.connection.since}
        shape="lines"
        count={2}
      />
    );
  if (identityUid === null) {
    return (
      <Stack component="section" aria-label="Environment identity" gap="xs">
        <Title order={5}>Environment identity</Title>
        <Text size="sm" c="dimmed">
          No identity is assigned to this environment.
        </Text>
      </Stack>
    );
  }
  return <BoundEnvironmentIdentity identityUid={identityUid} />;
}

function BoundEnvironmentIdentity({ identityUid }: { identityUid: string }): JSX.Element {
  const identityState = useIdentities();
  const identity = identityState.identities?.find((item) => item.identity?.uid === identityUid);
  const policyState = usePolicyResources({ case: "identityUid", value: identityUid }, identityUid);

  return (
    <Stack component="section" aria-label="Environment identity" gap="xs">
      <Title order={5}>Environment identity</Title>
      {!identityState.identities ? (
        <Placeholder
          waitingFor={identityState.status.name}
          since={identityState.status.connection.since}
          shape="lines"
          count={2}
        />
      ) : !identity?.identity ? (
        <Alert color="red" role="alert" title="Environment identity is missing">
          Identity <IdentityLink uid={identityUid} /> is no longer available.
        </Alert>
      ) : !policyState.resources || !policyState.status ? (
        <Placeholder
          waitingFor={policyState.status?.name ?? identityState.status.name}
          since={(policyState.status ?? identityState.status).connection.since}
          shape="lines"
          count={2}
        />
      ) : (
        <LastSeen status={identityState.status.standing === "current" ? policyState.status : identityState.status}>
          <Stack gap="xs">
            <Text size="sm">
              <IdentityLink uid={identityUid} />
              {identity.spec?.description ? ` · ${identity.spec.description}` : ""}
            </Text>
            <EffectivePolicySets
              identityName={identity.identity.name}
              bindings={policyState.resources.bindings}
              sets={policyState.resources.sets}
            />
            <Anchor component={Link} to={identityBindingsPath(identity.identity.name)} size="sm">
              View full bindings
            </Anchor>
          </Stack>
        </LastSeen>
      )}
    </Stack>
  );
}
