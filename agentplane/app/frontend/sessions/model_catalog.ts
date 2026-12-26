import type { ListModelsResponse } from "../../api/app_service_pb";
import type { ModelOption } from "../../../controlplane/environments/runtimeconfig/catalog_pb";
import { Harness } from "../../../proto/session_pb";

/** An empty model list disables new-session selection, not the native harness. */
export function harnessOptions(
  catalog: ListModelsResponse | null
): { value: string; label: string; disabled: boolean }[] {
  const harnesses = [Harness.CLAUDE, Harness.CODEX];
  if (catalog?.harnesses.some((offer) => offer.harness === Harness.CENTRAL_SAMPLER))
    harnesses.push(Harness.CENTRAL_SAMPLER);
  return harnesses.map((harness) => {
    const label = harnessLabel(harness);
    const disabled = !catalog?.harnesses.find((offer) => offer.harness === harness)?.models.length;
    return { value: String(harness), label: disabled && catalog ? `${label} (no models offered)` : label, disabled };
  });
}

/** A harness as pages name it; absent metadata or an unknown enum has no display name. */
export function harnessLabel(harness: Harness | undefined): string {
  switch (harness) {
    case Harness.CLAUDE:
      return "Claude";
    case Harness.CODEX:
      return "Codex";
    case Harness.CENTRAL_SAMPLER:
      return "Central sampler";
    case Harness.UNSPECIFIED:
    case undefined:
    default:
      return "Unknown harness";
  }
}

type PickerItem = { value: string; label: string };
type PickerGroup = { group: string; items: PickerItem[] };

interface ModelPicker {
  models: ModelOption[];
  data: (PickerGroup | PickerItem)[];
  labels: Map<string, string>;
  renderOption?: (input: { option: PickerItem; checked?: boolean }) => string;
}

/** Keep harness order for defaults and effort selection. Group only the visible menu. */
export function modelPicker(catalog: ListModelsResponse | null, harness: Harness): ModelPicker {
  const byId = new Map(catalog?.models.map((option) => [option.model, option]));
  const models = (catalog?.harnesses.find((offer) => offer.harness === harness)?.models ?? []).flatMap((id) => {
    const option = byId.get(id);
    return option ? [option] : [];
  });
  const data: (PickerGroup | PickerItem)[] = [];
  const labels = new Map<string, string>();
  for (const group of catalog?.grouping?.groups ?? []) {
    const items: PickerItem[] = [];
    for (const option of models) {
      if (!group.models.includes(option.model)) continue;
      const label = `${group.displayName} · ${option.displayName}`;
      labels.set(option.model, label);
      items.push({ value: option.model, label });
    }
    if (items.length) data.push({ group: group.displayName, items });
  }
  const grouped = data.length > 0;
  for (const option of models) {
    if (labels.has(option.model)) continue;
    labels.set(option.model, option.displayName);
    data.push({ value: option.model, label: option.displayName });
  }
  // The closed input needs the group to distinguish identical model names.
  if (!grouped) return { models, data, labels };
  return {
    models,
    data,
    labels,
    renderOption: ({ option, checked }) => {
      const name = byId.get(option.value)?.displayName ?? option.label;
      return checked ? `✓ ${name}` : name;
    },
  };
}

/** Default a new form to the route's configured effort, preserving the historical low fallback. */
export function defaultReasoningEffort(
  option: Pick<ModelOption, "defaultReasoningEffort" | "reasoningEfforts">
): string {
  if (option.defaultReasoningEffort && option.reasoningEfforts.includes(option.defaultReasoningEffort)) {
    return option.defaultReasoningEffort;
  }
  return option.reasoningEfforts.includes("low") ? "low" : (option.reasoningEfforts[0] ?? "");
}

/** Choose an effort for a model, preserving existing choices unless its declared default applies. */
export function effortSelectionForModel(
  option: Pick<ModelOption, "defaultReasoningEffort" | "reasoningEfforts">,
  currentEffort: string,
  currentSelectionModel: string | null,
  targetModel: string
): { effort: string; selectionModel: string | null } {
  const canKeepEffort =
    option.reasoningEfforts.includes(currentEffort) &&
    (currentSelectionModel === targetModel || !option.defaultReasoningEffort);
  return canKeepEffort
    ? { effort: currentEffort, selectionModel: currentSelectionModel }
    : { effort: defaultReasoningEffort(option), selectionModel: targetModel };
}
