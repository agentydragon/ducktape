import { Text } from "@mantine/core";
import { EgressAdminService } from "../../../egress/api/egress_admin_pb";
import { EgressRulesService } from "../../../egress/api/egress_rules_pb";
import { IdentityLink } from "../../references/links";
import { nativeRead } from "../rpc";
import { rpcPresentationGroup, rpcRead } from "./session_action_presentation";

const decisions = nativeRead(
  EgressAdminService.method.listDecisions,
  { filter: true },
  () => "Retained egress decisions"
);
const scopedDecisions: typeof decisions = {
  ...decisions,
  decidable(input) {
    const args = decisions.decidable(input);
    const scope = args?.filter?.scope;
    switch (scope?.case) {
      case "identityUid":
        return scope.value ? args : undefined;
      case "subject":
        return scope.value.namespace && scope.value.name ? args : undefined;
      case "unauthenticated":
        return args;
      default:
        return undefined;
    }
  },
};

export const egressAdminPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(
  EgressAdminService,
  [
    rpcRead(
      nativeRead(EgressAdminService.method.getHealth, {}, () => "Egress proxy readiness and its decision writer"),
      {
        label: "Read egress health",
        result: ({ result }) => <Text size="sm">{result.ready ? "Egress is ready." : "Egress is not ready."}</Text>,
      }
    ),
    rpcRead(scopedDecisions, {
      label: "List egress decisions",
      args: ({ args }) => {
        const scope = args.filter?.scope;
        switch (scope?.case) {
          case "identityUid":
            return (
              <Text size="sm">
                Retained decisions for <IdentityLink uid={scope.value} />.
              </Text>
            );
          case "subject":
            return (
              <Text size="sm">
                Retained decisions for ServiceAccount {scope.value.namespace}/{scope.value.name}.
              </Text>
            );
          case "unauthenticated":
            return <Text size="sm">Refusals of unauthenticated requests.</Text>;
          default:
            return <Text size="sm">No decision scope specified.</Text>;
        }
      },
      result: ({ result }) => <Text size="sm">Returned {result.decisions.length} decisions.</Text>,
    }),
  ]
);

export const egressRulesPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(
  EgressRulesService,
  [
    rpcRead(
      nativeRead(EgressRulesService.method.getRules, {}, () => "Egress rules for the acting Identity"),
      {
        label: "Read effective egress rules",
        result: ({ result }) => (
          <Text size="sm">
            {result.policies.length === 1 ? "One policy" : `${result.policies.length} policies`}
            {result.identity && (
              <>
                {" "}
                for <IdentityLink uid={result.identity.uid} recordedName={result.identity.name} />
              </>
            )}
            .
          </Text>
        ),
      }
    ),
  ]
);
