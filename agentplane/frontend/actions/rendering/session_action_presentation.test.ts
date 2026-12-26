import { expect, it } from "vitest";

import { materializationLabel } from "./session_action_presentation";

it.each([
  ["SESSION_MATERIALIZATION_WAITING", "WAITING"],
  ["MATERIALIZATION_WAITING", "WAITING"],
])("labels stored materialization %s", (stored, label) => {
  expect(materializationLabel(stored)).toBe(label);
});
