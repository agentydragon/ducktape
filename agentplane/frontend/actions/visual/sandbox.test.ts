import { presentations } from "./presentation_cases";

presentations("sandbox", [
  {
    name: "exec",
    arguments: {
      name: "review-sandbox",
      script: "printf '%s\\n' 'ready for review'",
      timeout_seconds: 60,
      max_output_bytes: 4096,
      cwd: "/workspace",
    },
    result: { exit: { kind: "exited", exit_code: 0 }, stdout: "ready for review\n", stderr: "", duration_seconds: 0.1 },
    resultText: "ready for review",
  },
  {
    name: "create",
    arguments: { name: "review-sandbox", template: "python" },
    result: { name: "review-sandbox", template: "python", phase: "Running", conditions: [] },
    resultText: "Running",
    compactCardExpands: false,
  },
  {
    name: "get",
    arguments: { name: "review-sandbox" },
    result: { name: "review-sandbox", template: "python", phase: "Running", conditions: [] },
    resultText: "Running",
    compactCardExpands: false,
  },
  {
    name: "dispose",
    arguments: { name: "review-sandbox" },
    result: { name: "review-sandbox", existed: true },
    resultText: "disposed",
    compactCardExpands: false,
  },
  {
    name: "list",
    arguments: {},
    result: { sandboxes: [{ name: "review-sandbox", template: "python", phase: "Running", conditions: [] }] },
    resultText: "Running",
    compactCardExpands: false,
  },
  {
    name: "get_template",
    arguments: { template: "python" },
    result: {
      spec: {
        containers: [{ name: "workspace", image: "example.com/sandbox/python:3.13" }],
        volumes: [{ name: "work" }],
      },
    },
    resultText: "example.com/sandbox/python:3.13",
    compactCardExpands: false,
  },
]);
