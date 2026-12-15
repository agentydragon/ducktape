import { describe, expect, it } from "vitest";

import { defaultReasoningEffort, effortSelectionForModel } from "./model_catalog";

describe("defaultReasoningEffort", () => {
  it("uses a configured default when it is supported", () => {
    expect(
      defaultReasoningEffort({
        defaultReasoningEffort: "high",
        reasoningEfforts: ["low", "high", "xhigh"],
      })
    ).toBe("high");
  });

  it("keeps the low fallback for models without a configured default", () => {
    expect(defaultReasoningEffort({ defaultReasoningEffort: undefined, reasoningEfforts: ["low", "high"] })).toBe(
      "low"
    );
  });

  it("uses the first available effort when low is not offered", () => {
    expect(defaultReasoningEffort({ defaultReasoningEffort: undefined, reasoningEfforts: ["medium"] })).toBe("medium");
    expect(defaultReasoningEffort({ defaultReasoningEffort: undefined, reasoningEfforts: [] })).toBe("");
  });

  it("uses a model's default when switching from another model", () => {
    expect(
      effortSelectionForModel(
        { defaultReasoningEffort: "high", reasoningEfforts: ["low", "high", "xhigh"] },
        "low",
        "other-model",
        "qwen4"
      )
    ).toEqual({ effort: "high", selectionModel: "qwen4" });
  });

  it("keeps an explicit effort on the same model and preserves choices for models without defaults", () => {
    const qwen4 = { defaultReasoningEffort: "high", reasoningEfforts: ["low", "high", "xhigh"] };
    expect(effortSelectionForModel(qwen4, "xhigh", "qwen4", "qwen4")).toEqual({
      effort: "xhigh",
      selectionModel: "qwen4",
    });
    expect(
      effortSelectionForModel(
        { defaultReasoningEffort: undefined, reasoningEfforts: ["low", "high"] },
        "high",
        "qwen4",
        "legacy-model"
      )
    ).toEqual({
      effort: "high",
      selectionModel: "qwen4",
    });
  });
});
