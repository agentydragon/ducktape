import { expect, it } from "vitest";

import { placeholderEnvironmentName, environmentNameError } from "./environment_name";

it.each(["a", "box-1", "0x", "a".repeat(57)])("accepts %s", (name) => {
  expect(environmentNameError(name)).toBeNull();
});

it.each(["", "Upper", "-lead", "trail-", "under_score", "dot.ted", "a".repeat(58)])("refuses %j", (name) => {
  expect(environmentNameError(name)).not.toBeNull();
});

it("takes the lowest free suffix, filling gaps", () => {
  expect(placeholderEnvironmentName("dev", new Set())).toBe("dev-1");
  expect(placeholderEnvironmentName("dev", new Set(["dev-1", "dev-3"]))).toBe("dev-2");
});

it("shortens a long base so the placeholder stays a valid name", () => {
  const name = placeholderEnvironmentName(`${"a".repeat(56)}-b`, new Set());
  expect(environmentNameError(name)).toBeNull();
});
