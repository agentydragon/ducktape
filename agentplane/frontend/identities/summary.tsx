import { Badge, Text, Tooltip } from "@mantine/core";
import type { JSX } from "react";

import { PillGroup } from "../ui/pill_group/group";
import type { KubernetesAccounts } from "./accounts";
import type { IdentityOrigin } from "./origin";

const ORIGIN_HELP: Record<IdentityOrigin, string> = {
  git: "Applied by Flux from git, which recreates it: change it in the repository.",
  unknown: "Not from git. Whether the app or a Session created it is not recorded on the identity yet.",
};

export function OriginBadge({ origin }: { origin: IdentityOrigin }): JSX.Element {
  return (
    <Tooltip label={ORIGIN_HELP[origin]} withArrow multiline w={280}>
      <Badge variant="light" color={origin === "git" ? "blue" : "gray"} tabIndex={0}>
        {origin === "git" ? "from git" : "origin unknown"}
      </Badge>
    </Tooltip>
  );
}

export function AccountsReached({ reached }: { reached: KubernetesAccounts }): JSX.Element {
  return (
    <PillGroup>
      {reached.accounts.map((account) => (
        <Badge key={account} variant="outline" color="gray" style={{ textTransform: "none" }}>
          {account}
        </Badge>
      ))}
      {reached.accounts.length === 0 && reached.complete && (
        <Text size="sm" c="dimmed">
          none
        </Text>
      )}
      {!reached.complete && (
        <Text size="xs" c="dimmed">
          {reached.accounts.length ? "and possibly more: " : ""}a referenced set or credential is missing, changed, or
          not in view
        </Text>
      )}
    </PillGroup>
  );
}
