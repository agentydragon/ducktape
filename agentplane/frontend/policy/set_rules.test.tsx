// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { afterEach, expect, it } from "vitest";

import { GrantSchema, SessionAccess_Operation, type Grant } from "../../policy/api/policy_types_pb";
import { cleanupMounted, renderWithMantine } from "../../../util/frontend/testing/react";
import type { EgressRuleResolution } from "./metadata";
import { PolicySetRules } from "./set_rules";

afterEach(cleanupMounted);

const rules: Grant[] = [
  create(GrantSchema, {
    permission: {
      case: "session",
      value: { operations: [SessionAccess_Operation.CREATE], targetIdentity: { self: true } },
    },
  }),
  create(GrantSchema, { permission: { case: "http", value: { hosts: ["one.test.example"] } } }),
  create(GrantSchema, {
    permission: {
      case: "autoApprove",
      value: { evaluator: { case: "exactActions", value: {} }, actions: { test_group: { names: ["read"] } } },
    },
  }),
  create(GrantSchema, { permission: { case: "http", value: { hosts: ["two.test.example"] } } }),
  create(GrantSchema),
];

function marks(container: HTMLElement): (string | null)[] {
  return Array.from(container.querySelectorAll('[role="img"]'), (mark) => mark.getAttribute("aria-label"));
}

it("groups rules by kind, numbered by their place in the set", async () => {
  const container = await renderWithMantine(
    <PolicySetRules rules={rules} credentials={null} egressResolution={() => "resolves"} />
  );
  const sections = Array.from(container.querySelectorAll("section"), (section) => ({
    heading: section.querySelector("h3")?.textContent,
    indices: Array.from(section.querySelectorAll("[data-rule-index]"), (row) => row.getAttribute("data-rule-index")),
  }));
  expect(sections).toEqual([
    { heading: "Egress 2", indices: ["1", "3"] },
    { heading: "Auto-approved Actions", indices: ["2"] },
    { heading: "Sessions and Environments", indices: ["0"] },
    { heading: "Other rules", indices: ["4"] },
  ]);
  expect(marks(container)).toContain("How these rules match");
});

it("marks the egress heading when its rules resolve alike, and each rule when they differ", async () => {
  const uniform = await renderWithMantine(
    <PolicySetRules rules={rules} credentials={null} egressResolution={() => "resolves"} />
  );
  expect(marks(uniform).filter((label) => label !== "How these rules match")).toEqual(["All 2 egress rules resolve"]);

  const resolution = (index: number): EgressRuleResolution => (index === 1 ? "resolves" : "refused");
  const mixed = await renderWithMantine(
    <PolicySetRules rules={rules} credentials={null} egressResolution={resolution} />
  );
  expect(marks(mixed).filter((label) => label !== "How these rules match")).toEqual([
    "Resolves for egress",
    "Does not grant egress",
  ]);
});
