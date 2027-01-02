import {
  Checkbox,
  Button,
  Divider,
  Group,
  Paper,
  Select,
  Stack,
  Text,
  Textarea,
  TextInput,
  Title,
  Tooltip,
} from "@mantine/core";
import { type JSX, type ReactNode, useEffect, useEffectEvent, useMemo, useRef, useState } from "react";

import { create } from "@bufbuild/protobuf";

import { listModels, listEnvironmentPresets } from "../app_config/client";
import type { ListModelsResponse } from "../../app/api/app_service_pb";
import type { SessionPreset } from "../../app/public_config_pb";
import { effortSelectionForModel, harnessOptions, modelPicker } from "./model_catalog";
import { displayableError } from "../transport/client";
import type { StreamStatus } from "../transport/stream_status";
import { Disclosure, DisclosureBody } from "../../../util/frontend/disclosure";
import { Harness, SessionSpecSchema, type SessionSpec } from "../../proto/session_pb";
import type { EnvironmentRef } from "../environments/client";
import { EnvironmentIdentity } from "./environment_identity";
import type { SessionOptions } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { parseSessionOptions, sessionOptionsText, SessionOptionsDisclosure } from "./session_options";

/**
 * What a new Session is created with. It starts from the Environment's preset and the operator edits it
 * for this one Session, so its state outlives the panel it is shown in being closed.
 */
export function NewSessionForm({
  target,
  identityUid,
  environmentStream,
  showIdentity,
  presetName,
  unavailableReason,
  creating,
  offerAuthored,
  launch,
  onCreate,
  onClose,
  onError,
}: {
  target: EnvironmentRef | null;
  /** Undefined while the Environment observation is unavailable; null for an Environment with no Identity. */
  identityUid: string | null | undefined;
  /** The stream the Environment's descriptor comes from. */
  environmentStream: StreamStatus;
  showIdentity: boolean;
  /** Undefined while the Environment observation is unavailable; null for an Environment with no preset. */
  presetName: string | null | undefined;
  unavailableReason: ReactNode;
  creating: boolean;
  offerAuthored?: boolean;
  launch?: string | null;
  onCreate: (spec: SessionSpec, setupScript: string, authored: boolean, options: SessionOptions) => void;
  onClose: () => void;
  onError: (message: string) => void;
}): JSX.Element {
  const [effort, setEffort] = useState("");
  const [effortSelectionModel, setEffortSelectionModel] = useState<string | null>(null);
  const [authored, setAuthored] = useState(launch !== "session");
  const [instructions, setInstructions] = useState("");
  const [cwdTemplate, setCwdTemplate] = useState("/state/workspaces/{session_id}");
  const [setupScript, setSetupScript] = useState("");
  const [optionsText, setOptionsText] = useState(() => sessionOptionsText());
  const parsedOptions = parseSessionOptions(optionsText);
  const [inheritsDefaults, setInheritsDefaults] = useState(false);
  const appliedPreset = useRef<string | null | undefined>(undefined);
  // Create-form offerings; existing Sessions retain their harness and model.
  const [harness, setHarness] = useState<Harness>(Harness.CLAUDE);
  useEffect(() => {
    if (launch === "thread") setHarness(Harness.CENTRAL_SAMPLER);
    if (launch) setAuthored(launch === "thread");
  }, [launch]);
  const [modelCatalog, setModelCatalog] = useState<ListModelsResponse | null>(null);
  const { models, data, labels, renderOption } = useMemo(
    () => modelPicker(modelCatalog, harness),
    [modelCatalog, harness]
  );
  const [model, setModel] = useState<string | null>(null);
  const reportError = useEffectEvent(onError);

  useEffect(() => {
    void (async () => {
      try {
        setModelCatalog(await listModels());
      } catch (failure) {
        reportError(displayableError(failure));
      }
    })();
  }, []);

  const applyPresetDefaults = useEffectEvent((preset: string | null, defaults: Partial<SessionPreset>) => {
    appliedPreset.current = preset;
    setInheritsDefaults(preset !== null);
    setHarness(launch === "thread" ? Harness.CENTRAL_SAMPLER : (defaults.harness ?? Harness.CLAUDE));
    setModel(defaults.model ?? null);
    setEffort(defaults.reasoningEffort ?? "");
    setEffortSelectionModel(defaults.reasoningEffort ? (defaults.model ?? null) : null);
    setInstructions(defaults.instructions ?? "");
    setCwdTemplate(defaults.cwd ?? "/state/workspaces/{session_id}");
    setSetupScript(defaults.setupScript ?? "");
    setOptionsText(sessionOptionsText(defaults.options));
  });

  useEffect(() => {
    // Mantine pauses tab effects while hidden and restarts them on reveal. Keep the draft
    // when the same preset is observed again, including after a temporary watch outage.
    if (presetName === undefined || appliedPreset.current === presetName) return;
    if (presetName === null) {
      applyPresetDefaults(null, {});
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const data = await listEnvironmentPresets();
        if (cancelled) return;
        const preset = data.presets.find((candidate) => candidate.name === presetName);
        if (!preset) {
          reportError(`Environment preset ${presetName} is missing from the app configuration.`);
          return;
        }
        applyPresetDefaults(presetName, data.sessionPresets[preset.sessionPreset]);
      } catch (failure) {
        if (!cancelled) reportError(displayableError(failure));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [presetName]);

  useEffect(() => {
    const offered = harnessOptions(modelCatalog).filter((option) => !option.disabled);
    if (offered.length && !offered.some((option) => option.value === String(harness))) {
      setHarness(Number(offered[0].value) as Harness);
    }
    // The Environment can arrive after the catalog and reset the model without changing the harness.
    if (modelCatalog && !models.some((option) => option.model === model)) {
      setModel(models[0]?.model ?? null);
    }
  }, [modelCatalog, harness, models, model]);

  useEffect(() => {
    const option = models.find((entry) => entry.model === model);
    // An Environment binding can arrive before the model catalog; do not erase its default
    // while the selected model is not yet known to this catalog.
    if (!option) return;
    const selection = effortSelectionForModel(option, effort, effortSelectionModel, option.model);
    if (effort !== selection.effort) setEffort(selection.effort);
    if (effortSelectionModel !== selection.selectionModel) setEffortSelectionModel(selection.selectionModel);
  }, [effort, effortSelectionModel, model, models]);

  const efforts = models.find((option) => option.model === model)?.reasoningEfforts ?? [];
  const disabledReason = creating
    ? "A session is being created. Wait for this attempt to finish."
    : (unavailableReason ??
      (parsedOptions.error ? "Correct the Session options before creating a session." : null) ??
      (!model
        ? modelCatalog === null
          ? "Waiting for the model catalog to load."
          : models.length === 0
            ? "No models are available for the selected harness."
            : "Select a model before creating a session."
        : null));

  return (
    <Paper withBorder p="md" radius="md" role="group" aria-label="New session">
      <Stack>
        <Stack component="section" aria-label="Session settings">
          <Title order={5}>Session settings</Title>
          <Group align="flex-end">
            <Select
              label="Harness"
              data={harnessOptions(modelCatalog)}
              value={String(harness)}
              onChange={(value) => value && setHarness(Number(value) as Harness)}
            />
            <Select
              label="Model"
              w={renderOption ? 280 : undefined}
              maw="100%"
              title={model ? labels.get(model) : undefined}
              data={data}
              renderOption={renderOption}
              value={model}
              onChange={setModel}
            />
            {efforts.length > 0 && (
              <Select
                label="Reasoning effort"
                data={efforts}
                value={effort}
                onChange={(value) => {
                  if (value) {
                    setEffort(value);
                    setEffortSelectionModel(model);
                  }
                }}
              />
            )}
          </Group>
          {offerAuthored && harness === Harness.CENTRAL_SAMPLER && (
            <Checkbox
              label="Also create a Thread (experimental)"
              description="Only messages you and the agent post appear here. Inspect Session shows the agent’s work."
              checked={authored}
              onChange={(event) => setAuthored(event.currentTarget.checked)}
            />
          )}
          <Disclosure summary="Standing instructions" keepMounted>
            <DisclosureBody>
              <Textarea
                aria-label="Standing instructions"
                description={
                  inheritsDefaults ? "From this Environment's configured preset; editable for this Session" : undefined
                }
                autosize
                minRows={2}
                value={instructions}
                onChange={(event) => setInstructions(event.currentTarget.value)}
              />
            </DisclosureBody>
          </Disclosure>
          <TextInput
            label="Working directory"
            description="{session_id} is replaced with this Session's ID"
            value={cwdTemplate}
            onChange={(event) => setCwdTemplate(event.currentTarget.value)}
          />
          <SessionOptionsDisclosure
            text={optionsText}
            onChange={setOptionsText}
            parsed={parsedOptions}
            disabled={creating}
          />
          <Disclosure summary="Session setup script" keepMounted>
            <DisclosureBody>
              <Textarea
                aria-label="Session setup script"
                description="Runs once in the resolved working directory before the harness starts"
                autosize
                minRows={2}
                value={setupScript}
                onChange={(event) => setSetupScript(event.currentTarget.value)}
              />
            </DisclosureBody>
          </Disclosure>
        </Stack>
        {showIdentity && (
          <>
            <Divider />
            <EnvironmentIdentity identityUid={identityUid} environmentStream={environmentStream} />
          </>
        )}
        {disabledReason && (
          <Text component="div" role="status" hiddenFrom="sm" size="sm">
            {disabledReason}
          </Text>
        )}
        <Group justify="flex-end">
          <Button variant="default" onClick={onClose}>
            Close
          </Button>
          <Tooltip
            visibleFrom="sm"
            label={disabledReason}
            disabled={disabledReason === null}
            events={{ hover: true, focus: true, touch: true }}
            multiline
            maw="calc(100vw - 32px)"
            w={340}
            style={{ whiteSpace: "pre-line" }}
            withArrow
          >
            {/* Disabled buttons do not receive pointer events; the wrapper owns hover and focus. */}
            <span style={{ display: "inline-flex" }} tabIndex={disabledReason ? 0 : undefined}>
              <Button
                loading={creating}
                disabled={disabledReason !== null}
                onClick={() =>
                  model &&
                  target &&
                  parsedOptions.value &&
                  onCreate(
                    create(SessionSpecSchema, {
                      placement: {
                        kind:
                          harness === Harness.CENTRAL_SAMPLER
                            ? {
                                case: "centralSamplerV1",
                                value: { executorEnvironmentUid: target.uid },
                              }
                            : {
                                case: "environmentHosted",
                                value: { environmentUid: target.uid, harness },
                              },
                      },
                      cwd: cwdTemplate, // The app resolves {session_id} before it creates the Session.
                      model,
                      reasoningEffort: effort,
                      instructions,
                    }),
                    setupScript,
                    Boolean(offerAuthored && harness === Harness.CENTRAL_SAMPLER && authored),
                    parsedOptions.value
                  )
                }
              >
                {creating ? "Creating session…" : "Create session"}
              </Button>
            </span>
          </Tooltip>
        </Group>
      </Stack>
    </Paper>
  );
}
