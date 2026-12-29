import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Group, Input, SegmentedControl, Stack, TextInput } from "@mantine/core";
import type { JSX } from "react";

import type { EnvironmentPreset } from "../../app/public_config_pb";
import {
  type EnvironmentSpecSchema,
  type KubernetesResources,
  KubernetesResourcesSchema,
} from "../../controlplane/environments/api/environment_service_pb";
import { VolumeLayout } from "../../proto/volume_pb";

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
  { key: "cpu", label: "CPU", placeholder: "250m" },
  { key: "memory", label: "Memory", placeholder: "8Gi" },
  { key: "ephemeralStorage", label: "Ephemeral storage", placeholder: "Unset" },
] as const;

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
      {value.kind === "pod" &&
        (["requests", "limits"] as const).map((bound) => (
          <Group key={bound} gap="xs" align="flex-start">
            {FIELDS.map(({ key, label, placeholder }) => (
              <TextInput
                key={key}
                label={`${label} ${bound === "requests" ? "request" : "limit"}`}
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
  );
}
