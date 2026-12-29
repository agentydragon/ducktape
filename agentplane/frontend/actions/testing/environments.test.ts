import { presentations } from "./presentation_cases";

presentations("environments", [
  {
    name: "list",
    scopedRead: true,
    compact: ["Up to 12 environments"],
    arguments: { limit: 12 },
    result: {
      items: [
        {
          name: "review-box",
          uid: "environment-1",
          configuration: { template: "python" },
          observed_state: { operating_mode: "OPERATING_MODE_RUNNING", readiness: { state: "READINESS_STATE_READY" } },
        },
      ],
    },
    resultText: "Template python",
    compactCardExpands: false,
  },
  {
    name: "get",
    scopedRead: true,
    compact: ["UID environment-1"],
    arguments: { environment_uid: "environment-1" },
    result: {
      environment: {
        name: "review-box",
        uid: "environment-1",
        configuration: { template: "python" },
        observed_state: { operating_mode: "OPERATING_MODE_RUNNING", readiness: { state: "READINESS_STATE_READY" } },
      },
    },
    resultText: "Template python",
    compactCardExpands: false,
  },
  {
    name: "resume",
    arguments: { environment_uid: "environment-1", resume_token: "recorded-token" },
    result: { environment_uid: "environment-1", outcome: "RESUME_OUTCOME_REQUESTED" },
    resultText: "Resume requested",
  },
]);
