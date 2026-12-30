import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Group, Input, SegmentedControl, Stack, Text, TextInput } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import type { EnvironmentPreset } from "../../app/public_config_pb";
import {
  type EnvironmentSpecSchema,
  type KubernetesResources,
  KubernetesResourcesSchema,
} from "../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout } from "../../proto/volume_pb";
import { SummarizedFields } from "./summarized_fields";

type Resources = Pick<KubernetesResources, "cpu" | "memory" | "ephemeralStorage">;
/** What a new Environment runs on. A Pod's sizes stay while the operator looks at a VM. */
export type BackendDraft = { kind: "pod" | "vm"; requests: Resources; limits: Resources };

export function backendDraft(preset?: EnvironmentPreset["backend"]): BackendDraft {
  const resources = preset?.case === "kubernetesPod" ? preset.value.resources : undefined;
  return {
    kind: preset?.case === "kubernetesVm" ? "vm" : "pod",
    requests: resources?.requests ?? create(KubernetesResourcesSchema),
    limits: resources?.limits ?? create(KubernetesResourcesSchema),
  };
}

/** The workspace layout each backend mounts; EnvironmentService refuses any other. */
export function workspaceLayout({ kind }: BackendDraft): VolumeLayout {
  return kind === "vm" ? VolumeLayout.BLOCK_FILESYSTEM : VolumeLayout.DIRECTORY_TREE;
}

/** Null until the Pod's sizes are filled in. EnvironmentService checks the quantities themselves. */
export function specBackend({
  kind,
  requests,
  limits,
}: BackendDraft): NonNullable<MessageInitShape<typeof EnvironmentSpecSchema>["backend"]> | null {
  if (kind === "vm") return { case: "kubernetesVm", value: {} };
  if (![requests, limits].every(({ cpu, memory }) => cpu && memory)) return null;
  return { case: "kubernetesPod", value: { resources: { requests, limits } } };
}

const FIELDS = [
  { key: "cpu", label: "CPU", noun: "CPU", placeholder: "250m" },
  { key: "memory", label: "Memory", noun: "memory", placeholder: "8Gi" },
  { key: "ephemeralStorage", label: "Ephemeral storage", noun: "ephemeral storage", placeholder: "Unset" },
] as const;
const BOUNDS = [
  { bound: "requests", label: "request", heading: "Requests" },
  { bound: "limits", label: "limit", heading: "Limits" },
] as const;

/** The sizes a Pod asks for, or the fields still empty that a launch needs. */
function resourcesSummary(draft: BackendDraft): ReactNode {
  // What specBackend requires: CPU and memory in both bounds.
  const missing = BOUNDS.flatMap(({ bound, label }) =>
    FIELDS.filter(({ key }) => key !== "ephemeralStorage" && !draft[bound][key]).map(
      (field) => `${field.label} ${label}`
    )
  );
  if (missing.length)
    return (
      <Text span inherit c="red">
        Fill in {missing.join(", ")}
      </Text>
    );
  return BOUNDS.map(({ bound, heading }) => {
    const sizes = FIELDS.filter(({ key }) => draft[bound][key]).map(({ key, noun }) => `${draft[bound][key]} ${noun}`);
    return `${heading} ${sizes.join(", ")}`;
  }).join(" · ");
}

export function BackendFields({
  value,
  onChange,
}: {
  value: BackendDraft;
  onChange: (value: BackendDraft) => void;
}): JSX.Element {
  return (
    <Stack gap="xs">
      <Input.Wrapper label="Runs on" labelElement="div">
        <div>
          <SegmentedControl
            aria-label="Runs on"
            data={[
              { value: "pod", label: "Pod" },
              { value: "vm", label: "VM" },
            ]}
            value={value.kind}
            onChange={(kind) => onChange({ ...value, kind: kind === "vm" ? "vm" : "pod" })}
          />
        </div>
      </Input.Wrapper>
      {value.kind === "pod" && (
        <SummarizedFields title="Pod resources" summary={resourcesSummary(value)}>
          <Stack gap="xs">
            {BOUNDS.map(({ bound, label: boundLabel }) => (
              <Group key={bound} gap="xs" align="flex-start">
                {FIELDS.map(({ key, label, placeholder }) => (
                  <TextInput
                    key={key}
                    label={`${label} ${boundLabel}`}
                    placeholder={placeholder}
                    value={value[bound][key]}
                    onChange={(event) =>
                      onChange({ ...value, [bound]: { ...value[bound], [key]: event.currentTarget.value.trim() } })
                    }
                    flex="1 1 8rem"
                  />
                ))}
              </Group>
            ))}
          </Stack>
        </SummarizedFields>
      )}
    </Stack>
  );
}
