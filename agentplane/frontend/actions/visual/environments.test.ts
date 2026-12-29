import { presentations } from "./presentation_cases";

presentations("environments", [
  {
    name: "ListEnvironments",
    scopedRead: true,
    compact: ["Up to 12 environments"],
    arguments: { limit: 12 },
    result: {
      items: [
        {
          name: "review-box",
          uid: "environment-1",
          configuration: { spec: { kubernetes_pod: {} } },
          observed_state: { operating_mode: "OPERATING_MODE_RUNNING", readiness: { state: "READINESS_STATE_READY" } },
        },
      ],
    },
    resultText: "Pod",
    compactCardExpands: false,
  },
  {
    name: "GetEnvironment",
    scopedRead: true,
    compact: ["UID environment-1"],
    arguments: { environment_uid: "environment-1" },
    result: {
      environment: {
        name: "review-box",
        uid: "environment-1",
        configuration: { spec: { kubernetes_pod: {} } },
        observed_state: { operating_mode: "OPERATING_MODE_RUNNING", readiness: { state: "READINESS_STATE_READY" } },
      },
    },
    resultText: "Pod",
    compactCardExpands: false,
  },
  {
    name: "ResumeEnvironment",
    arguments: { environment_uid: "environment-1", resume_token: "recorded-token" },
    result: { environment_uid: "environment-1", outcome: "RESUME_OUTCOME_REQUESTED" },
    resultText: "Resume requested",
  },
]);
