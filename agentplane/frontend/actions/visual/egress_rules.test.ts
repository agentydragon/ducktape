import { EgressRulesService } from "../../../egress/api/egress_rules_pb";
import { presentations, rpcExample } from "./presentation_cases";

presentations("egress_rules", [
  rpcExample(EgressRulesService.method.getRules, {
    copy: {
      title: "Check available outbound access",
      description: "Read the acting Identity's effective egress rules.",
    },
    scopedRead: true,
    compact: ["for the acting Identity"],
    arguments: {},
    result: { identity: { uid: "92000000-0000-4000-8000-000000000001", name: "test-worker" } },
    resultText: "test-worker",
    compactCardExpands: false,
  }),
]);
