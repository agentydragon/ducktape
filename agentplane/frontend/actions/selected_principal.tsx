import { Code, Text } from "@mantine/core";
import type { JSX } from "react";

import { IdentityLink } from "../references/links";
import type { executionPrincipal } from "./presentation";

export function SelectedPrincipal({
  principal,
}: {
  principal: NonNullable<ReturnType<typeof executionPrincipal>>;
}): JSX.Element {
  return (
    <Text size="xs" style={{ overflowWrap: "anywhere" }}>
      Selected principal ·{" "}
      {principal.operatorIdentityUid ? (
        <>
          Operator Identity <IdentityLink uid={principal.operatorIdentityUid} /> · UID{" "}
          <Code>{principal.operatorIdentityUid}</Code>
        </>
      ) : principal.callingIdentity ? (
        <>
          Calling Identity{" "}
          <IdentityLink uid={principal.callingIdentity.uid} recordedName={principal.callingIdentity.name} />
        </>
      ) : (
        principal.label
      )}
    </Text>
  );
}

export function UnrecordedExecutionPrincipal(): JSX.Element {
  return (
    <Text size="xs" c="dimmed">
      Execution principal not recorded.
    </Text>
  );
}
