import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ListModelsResponseSchema } from "../../app/api/app_service_pb";
import { Harness } from "../../proto/session_pb";
import { defaultReasoningEffort, effortSelectionForModel, modelPicker } from "./model_catalog";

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
    expect(defaultReasoningEffort({ defaultReasoningEffort: "", reasoningEfforts: ["low", "high"] })).toBe("low");
  });

  it("uses the first available effort when low is not offered", () => {
    expect(defaultReasoningEffort({ defaultReasoningEffort: "", reasoningEfforts: ["medium"] })).toBe("medium");
    expect(defaultReasoningEffort({ defaultReasoningEffort: "", reasoningEfforts: [] })).toBe("");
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
        { defaultReasoningEffort: "", reasoningEfforts: ["low", "high"] },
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

describe("modelPicker", () => {
  it("groups only offered routes without changing the default or confusing identical names", () => {
    const catalog = create(ListModelsResponseSchema, {
      models: ["a", "b", "c", "d"].map((model) => ({ model, displayName: "Sol" })),
      harnesses: [{ harness: Harness.CODEX, models: ["b", "a", "d"] }],
      grouping: {
        groups: [
          { id: "api", displayName: "API", models: ["a"] },
          { id: "hidden", displayName: "Hidden", models: ["c"] },
          { id: "sub", displayName: "Subscription", models: ["b"] },
        ],
      },
    });
    const picker = modelPicker(catalog, Harness.CODEX);
    expect(picker.models.map((option) => option.model)).toEqual(["b", "a", "d"]);
    expect(picker.data).toEqual([
      { group: "API", items: [{ value: "a", label: "API · Sol" }] },
      { group: "Subscription", items: [{ value: "b", label: "Subscription · Sol" }] },
      { value: "d", label: "Sol" },
    ]);
    expect(picker.labels.get("b")).toBe("Subscription · Sol");
    expect(picker.renderOption?.({ option: { value: "b", label: "Subscription · Sol" } })).toBe("Sol");
  });

  it("accepts the flat catalog from an older server", () => {
    const catalog = create(ListModelsResponseSchema, {
      models: [{ model: "a", displayName: "Sol — API" }],
      harnesses: [{ harness: Harness.CODEX, models: ["a"] }],
    });
    expect(modelPicker(catalog, Harness.CODEX).data).toEqual([{ value: "a", label: "Sol — API" }]);
  });
});
