import { EgressAdminService } from "../../../egress/api/egress_admin_pb";
import { presentations, rpcExample } from "./presentation_cases";

presentations("egress_admin", [
  rpcExample(EgressAdminService.method.getHealth, {
    copy: { title: "Check why egress is unavailable", description: "Read readiness and the decision writer's health." },
    scopedRead: true,
    arguments: {},
    result: { ready: true },
    resultText: "Egress is ready.",
    compactCardExpands: false,
  }),
  rpcExample(EgressAdminService.method.listDecisions, {
    copy: {
      title: "Check the worker's outbound decisions",
      description: "Read the worker's retained egress decisions.",
    },
    scopedRead: true,
    arguments: { filter: { scope: { case: "identityUid", value: "92000000-0000-4000-8000-000000000001" } } },
    compact: ["Retained decisions for", "92000000"],
    result: { decisions: [] },
    resultText: "Returned 0 decisions.",
    compactCardExpands: false,
  }),
]);
