import { Code, Text } from "@mantine/core";
import type { JSX } from "react";

import { IdentityLink } from "../references/links";
import type { executionPrincipal } from "./presentation";

export function SelectedPrincipal({
  principal,
  showApprovalRequirement = false,
}: {
  principal: NonNullable<ReturnType<typeof executionPrincipal>>;
  showApprovalRequirement?: boolean;
}): JSX.Element {
  if (principal.runAsIdentityUid)
    return (
      <>
        <Text size="xs" style={{ overflowWrap: "anywhere" }}>
          Runs as <IdentityLink uid={principal.runAsIdentityUid} /> · UID <Code>{principal.runAsIdentityUid}</Code>
        </Text>
        {showApprovalRequirement && (
          <Text size="xs">Only a person signed in with this Identity’s login can approve.</Text>
        )}
      </>
    );
  return (
    <Text size="xs" style={{ overflowWrap: "anywhere" }}>
      Selected principal ·{" "}
      {principal.callingIdentity ? (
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
