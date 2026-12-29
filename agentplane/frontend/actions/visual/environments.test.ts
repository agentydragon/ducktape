import {
  EnvironmentService,
  OperatingMode,
  ReadinessState,
  ResumeOutcome,
} from "../../../controlplane/environments/api/environment_service_pb";
import { presentations, rpcExample } from "./presentation_cases";

const methods = EnvironmentService.method;
const readyPod = {
  name: "review-box",
  uid: "environment-1",
  configuration: { spec: { backend: { case: "kubernetesPod", value: {} } } },
  observedState: { operatingMode: OperatingMode.RUNNING, readiness: { state: ReadinessState.READY } },
} as const;

presentations("environments", [
  rpcExample(methods.listEnvironments, {
    scopedRead: true,
    compact: ["Up to 12 environments"],
    arguments: { limit: 12 },
    result: { items: [readyPod] },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.getEnvironment, {
    scopedRead: true,
    compact: ["Environment environm"],
    arguments: { environmentUid: "environment-1" },
    result: { environment: readyPod },
    resultText: "Pod",
    compactCardExpands: false,
  }),
  rpcExample(methods.resumeEnvironment, {
    arguments: { environmentUid: "environment-1", resumeToken: "recorded-token" },
    result: { environmentUid: "environment-1", outcome: ResumeOutcome.REQUESTED },
    resultText: "Resume requested",
  }),
]);
