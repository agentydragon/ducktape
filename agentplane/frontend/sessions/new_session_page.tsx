import { create, isFieldSet } from "@bufbuild/protobuf";
import {
  Alert,
  Anchor,
  Button,
  Checkbox,
  Group,
  MultiSelect,
  Select,
  Stack,
  Text,
  Textarea,
  TextInput,
} from "@mantine/core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { type JSX, useEffect, useEffectEvent, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { Disclosure, DisclosureBody } from "../../../util/frontend/disclosure";
import { type SessionPreset, SessionPresetSchema } from "../../app/public_config_pb";
import {
  type Session,
  SessionStatus_Materialization,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import type { Identity } from "../../policy/api/policy_service_pb";
import { Harness, SessionSpecSchema } from "../../proto/session_pb";
import { getEnvironmentForm, listEnvironmentPresets, listModels } from "../app_config/client";
import { useFrontendConfig } from "../app_config/frontend_config";
import {
  containerStatuses,
  environmentReady,
  environmentSummary,
  environmentSuspended,
} from "../environments/environment_status";
import { environmentInventoryFresh, useEnvironmentWatch, useRequiredEnvironmentsLive } from "../environments/live";
import { createIdentity, grantIdentityPolicyBinding } from "../identities/client";
import { beginSessionCreate, finishSessionCreate, withinSessionCreate } from "../observability/tracing";
import { EffectivePolicySets } from "../policy/effective_sets";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { EnvironmentLink, IdentityLink, SessionLink } from "../references/links";
import { sessionPath, threadPath } from "../references/paths";
import { PageTitleBar, TopbarTitle } from "../shell/topbar";
import { pendingThread } from "../thread_sessions/attachments";
import { displayableError } from "../transport/client";
import { LastSeen } from "../ui/last_seen";
import { createSession, sessionCreateRejected } from "./app_client";
import { getSession, sessionNotVisible } from "./dispatcher_client";
import { useSessionInventory } from "./live";
import { materializationLabel } from "./materialization";
import { effortSelectionForModel, harnessOptions, modelPicker } from "./model_catalog";
import { parseSessionOptions, SessionOptionsDisclosure, sessionOptionsText } from "./session_options";

const HOSTED_CWD = "/state/workspaces/{session_id}";
// Only the caller-minted ID survives reload. Do not store launch text or credentials.
const PENDING_SESSION = "agentplane:pending-new-session";

interface Draft {
  harness: Harness;
  model: string | null;
  effort: string;
  effortModel: string | null;
  instructions: string;
  cwd: string;
  setup: string;
  options: string;
}

function defaults(preset: SessionPreset | undefined, authored: boolean, hasEnvironment: boolean): Draft {
  return {
    harness: authored
      ? Harness.CENTRAL_SAMPLER
      : (preset?.harness ?? (hasEnvironment ? Harness.CODEX : Harness.CENTRAL_SAMPLER)),
    model: preset?.model || null,
    effort: preset?.reasoningEffort ?? "",
    effortModel: preset?.reasoningEffort ? preset.model : null,
    instructions: preset?.instructions ?? "",
    cwd: preset?.cwd ?? HOSTED_CWD,
    setup: preset?.setupScript ?? "",
    options: sessionOptionsText(preset?.options),
  };
}

export function NewSessionPage(): JSX.Element {
  const [parameters] = useSearchParams();
  return <SessionLaunch key={parameters.toString()} parameters={parameters} />;
}

function SessionLaunch({ parameters }: { parameters: URLSearchParams }): JSX.Element {
  const navigate = useNavigate();
  const environmentFromLink = parameters.get("environment");
  const offerThread = useFrontendConfig()?.authoredThreads === true;
  const threadFromLink = parameters.get("thread") === "1";
  const inventory = useRequiredEnvironmentsLive();
  const environments = inventory.snapshot;
  const initialEnvironment = environments?.find(({ uid }) => uid === environmentFromLink);
  const { identities, current: identityInventoryCurrent } = useIdentities();
  const presets = useQuery({ queryKey: ["environment-presets"], queryFn: listEnvironmentPresets });
  const models = useQuery({ queryKey: ["session-launch-models"], queryFn: listModels });
  const environmentForm = useQuery({ queryKey: ["environment-form"], queryFn: getEnvironmentForm });
  const sessionPresets = presets.data?.sessionPresets;
  const [selectedPreset, setSelectedPreset] = useState<string | null>(null);
  const [environmentUid, setEnvironmentUid] = useState<string | null>(environmentFromLink);
  const [draft, setDraft] = useState(() => defaults(undefined, threadFromLink, environmentFromLink !== null));
  const [thread, setThread] = useState(threadFromLink);
  const [mode, setMode] = useState<string | null>("existing");
  const [identityUid, setIdentityUid] = useState<string | null>(null);
  const [identityName, setIdentityName] = useState("");
  const [policySets, setPolicySets] = useState<string[]>([]);
  const [kept, setKept] = useState<{ identity: Identity; bound: boolean } | null>(null);
  const keptRef = useRef(kept);
  const identityKeys = useRef(new Map<string, string>());
  const starting = useRef(false);
  const initialized = useRef(false);
  const selected = selectedPreset ? sessionPresets?.[selectedPreset] : undefined;
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(() => sessionStorage.getItem(PENDING_SESSION));
  const [observation, setObservation] = useState<Session>();
  const sessions = useSessionInventory()?.sessions;
  const sampler = draft.harness === Harness.CENTRAL_SAMPLER;
  const listedTarget = environments?.find(({ uid }) => uid === environmentUid);
  const { environment: observedTarget } = useEnvironmentWatch(
    listedTarget && !environmentReady(listedTarget) ? listedTarget : undefined
  );
  const target = observedTarget?.uid === listedTarget?.uid ? (observedTarget ?? listedTarget) : listedTarget;
  const usingOwnIdentity = sampler && environmentUid === null;
  const existing = identities?.find(({ identity }) => identity?.uid === identityUid)?.identity;
  const policy = usePolicyResources(
    usingOwnIdentity && mode === "existing" && identityUid ? { case: "identityUid", value: identityUid } : undefined,
    undefined
  );
  const { data, labels, renderOption, models: offered } = modelPicker(models.data ?? null, draft.harness);
  const model = offered.find((option) => option.model === draft.model) ?? offered[0];
  const effort = model ? effortSelectionForModel(model, draft.effort, draft.effortModel, model.model).effort : "";
  const parsed = parseSessionOptions(draft.options);
  const liveAttempt = sessions?.find(({ sessionId }) => sessionId === attempt);
  const observed = observation?.sessionId === attempt ? observation : undefined;
  const pending = liveAttempt?.status?.materialization ? liveAttempt : (observed ?? liveAttempt);
  const targetReady =
    target && (environmentReady(target) || (environmentSuspended(target) && target.configuration?.wakeOnSend));
  const creatingThread = offerThread && sampler && thread;
  const presetNeedsEnvironment =
    selected &&
    (isFieldSet(selected, SessionPresetSchema.field.cwd) ||
      isFieldSet(selected, SessionPresetSchema.field.setupScript));
  const requiresEnvironment = !sampler || !!presetNeedsEnvironment;
  const selectingEnvironment = requiresEnvironment || environmentUid !== null;
  const selectedIdentity = usingOwnIdentity ? (kept?.identity.identity?.uid ?? existing?.uid) : target?.identityUid;
  const waitingImage = containerStatuses(target?.kubernetesDiagnostics?.pod?.status).find(
    ({ state, reason }) => state === "waiting" && (reason === "ImagePullBackOff" || reason === "ErrImagePull")
  );

  function pickPreset(key: string | null, authored = false): void {
    setSelectedPreset(key);
    const preset = key ? sessionPresets?.[key] : undefined;
    const next = defaults(preset, authored, environmentUid !== null);
    if (!preset && !authored) {
      const available = harnessOptions(models.data ?? null).filter((option) => !option.disabled);
      if (!available.some(({ value }) => Number(value) === next.harness)) {
        const fallback = available.find(({ value }) => !environmentUid || Number(value) !== Harness.CENTRAL_SAMPLER);
        if (fallback) next.harness = Number(fallback.value) as Harness;
      }
    }
    setDraft(next);
    if (preset?.identity.case === "existingIdentity") {
      setMode("existing");
      const name = preset.identity.value;
      setIdentityUid(identities?.find(({ identity }) => identity?.name === name)?.identity?.uid ?? null);
    } else if (preset?.identity.case === "newIdentity") {
      setMode("new");
      setIdentityUid(null);
      setIdentityName("");
      setPolicySets(preset.identity.value.policySets);
    }
  }

  const initialize = useEffectEvent(() => {
    const inherited = presets.data?.presets.find(
      ({ name }) => name === initialEnvironment?.configuration?.preset
    )?.sessionPreset;
    const wanted = parameters.get("preset") ?? inherited ?? null;
    if (wanted && !sessionPresets?.[wanted]) setError("The selected Session preset is unavailable.");
    pickPreset(wanted && sessionPresets?.[wanted] ? wanted : null, threadFromLink);
    setThread(threadFromLink);
  });
  const inventoryCurrent = environmentInventoryFresh(inventory);
  useEffect(() => {
    if (initialized.current || !sessionPresets || !models.data || !identityInventoryCurrent) return;
    if (environmentFromLink !== null && !inventoryCurrent) return;
    initialized.current = true;
    initialize();
  }, [environmentFromLink, identityInventoryCurrent, inventoryCurrent, models.data, sessionPresets]);

  function rememberIdentity(identity: Identity, bound: boolean): void {
    keptRef.current = { identity, bound };
    setKept(keptRef.current);
  }

  const launch = useMutation({
    mutationFn: async () => {
      if (!model || !parsed.value) return;
      let uid = selectedIdentity;
      if (usingOwnIdentity && mode === "new") {
        const name = identityName.trim();
        let identityKey = identityKeys.current.get(name);
        if (!identityKey) {
          identityKey = crypto.randomUUID();
          identityKeys.current.set(name, identityKey);
        }
        const created =
          keptRef.current?.identity ?? (await createIdentity(name, "Created for a Sampler Session.", identityKey));
        if (!keptRef.current) rememberIdentity(created, false);
        uid = created.identity?.uid;
        if (!keptRef.current?.bound) {
          if (policySets.length) await grantIdentityPolicyBinding(created, policySets, undefined, identityKey);
          rememberIdentity(created, true);
        }
      }
      if (!uid || (selectingEnvironment && !target)) return;
      const id = crypto.randomUUID();
      const threadId = creatingThread ? crypto.randomUUID() : undefined;
      if (threadId) sessionStorage.setItem(pendingThread(id), threadId);
      setAttempt(id);
      sessionStorage.setItem(PENDING_SESSION, id);
      setObservation(undefined);
      beginSessionCreate(id, target);
      try {
        const result = await withinSessionCreate(id, () =>
          createSession(
            target,
            uid,
            id,
            create(SessionSpecSchema, {
              placement: {
                kind: sampler
                  ? { case: "centralSamplerV1", value: { executorEnvironmentUid: target?.uid } }
                  : { case: "environmentHosted", value: { environmentUid: target!.uid, harness: draft.harness } },
              },
              cwd: target ? draft.cwd : "",
              model: model.model,
              reasoningEffort: effort,
              instructions: threadId ? threadInstructions(draft.instructions, threadId) : draft.instructions,
            }),
            target ? draft.setup : undefined,
            parsed.value,
            selectedPreset ?? undefined
          )
        );
        if (result.sessionId !== id) throw new Error("The Create response did not confirm this Session ID.");
        setObservation(result);
      } catch (failure) {
        if (sessionCreateRejected(failure)) {
          finishSessionCreate(id, "rejected");
          sessionStorage.removeItem(PENDING_SESSION);
          sessionStorage.removeItem(pendingThread(id));
          setAttempt(null);
        }
        throw failure;
      }
    },
    onError: (failure) => setError(displayableError(failure)),
    onSettled: () => {
      starting.current = false;
    },
  });
  const check = useMutation({
    mutationFn: (id: string) => withinSessionCreate(id, () => getSession(id)),
    onSuccess: (session) => {
      setError(null);
      setObservation(session);
    },
    onError: (failure) =>
      setError(
        sessionNotVisible(failure)
          ? "The Session isn’t visible yet. Check later; this attempt is never retried."
          : displayableError(failure)
      ),
  });

  useEffect(() => {
    if (!attempt || pending?.sessionId !== attempt) return;
    const state = pending.status?.materialization;
    if (state === SessionStatus_Materialization.FAILED) {
      finishSessionCreate(attempt, "failed");
      return;
    }
    if (state !== SessionStatus_Materialization.ACCEPTED) return;
    sessionStorage.removeItem(PENDING_SESSION);
    const threadId = sessionStorage.getItem(pendingThread(attempt));
    void navigate(threadId ? threadPath(threadId) : sessionPath(attempt), { replace: true });
  }, [attempt, pending, navigate]);

  const presetChoices = Object.entries(sessionPresets ?? {})
    .map(([value, preset]) => ({
      value,
      label: preset.title || value,
    }))
    .sort((a, b) => a.label.localeCompare(b.label));
  const identityChoices = (identities ?? []).flatMap(({ identity }) =>
    identity?.uid && identity.name ? [{ value: identity.uid, label: identity.name }] : []
  );
  const environmentChoices = (environments ?? []).map((environment) => ({
    value: environment.uid,
    label: environment.name,
    status: environmentSummary(environment).label,
  }));
  function launchUnavailable(): string | null {
    if (attempt) return "Check the earlier attempt before creating another Session.";
    if (!models.data) return "Waiting for the model catalog.";
    if (presets.isPending) return "Waiting for the Session presets.";
    if (!model) return "No models are available for the selected harness.";
    if (!parsed.value) return "Correct the Session options before creating a Session.";
    if (!identityInventoryCurrent) return "Waiting for the Identity inventory.";
    if (selectingEnvironment) {
      if (!inventoryCurrent || !target) {
        return sampler && presetNeedsEnvironment
          ? "This preset requires an Environment for its working directory or setup script."
          : "Choose an existing Environment.";
      }
      if (!targetReady) {
        return waitingImage
          ? `Waiting for the ${waitingImage.name} image.`
          : "Choose a ready Environment or enable wake on send.";
      }
      if (!selectedIdentity) return "Choose an Environment with an Identity.";
    } else if (mode === "existing" && !selectedIdentity) {
      return "Choose an existing Identity.";
    } else if (mode === "new" && !kept && !identityName.trim()) {
      return "Enter a name for the new Identity.";
    }
    return null;
  }

  const disabledReason = launchUnavailable();
  const disabled = launch.isPending || disabledReason !== null;

  return (
    <Stack maw="48rem" mx="auto" w="100%" component="section" aria-label="New session">
      <TopbarTitle>
        <PageTitleBar name="New session" />
      </TopbarTitle>
      {(error || presets.error || models.error || environmentForm.error) && (
        <Alert role="alert" color="red">
          {error ?? displayableError(presets.error ?? models.error ?? environmentForm.error)}
        </Alert>
      )}
      {attempt && (
        <Alert color="yellow" role="status" title="Session creation">
          <Stack gap="xs">
            <Text size="sm">
              <SessionLink id={attempt} />: {materializationLabel(pending?.status?.materialization)}
              {pending?.status?.reason && ` — ${pending.status.reason}`}
            </Text>
            <Group>
              <Button
                variant="light"
                loading={check.isPending}
                disabled={launch.isPending}
                onClick={() => check.mutate(attempt)}
              >
                Check Session status
              </Button>
              <Button
                variant="subtle"
                color="red"
                disabled={launch.isPending}
                onClick={() => {
                  finishSessionCreate(attempt, "unknown");
                  sessionStorage.removeItem(PENDING_SESSION);
                  setAttempt(null);
                  setObservation(undefined);
                  setError(null);
                }}
              >
                Forget attempt; creation may still complete
              </Button>
            </Group>
          </Stack>
        </Alert>
      )}
      <Select
        label="Session preset"
        placeholder="No preset"
        clearable
        data={presetChoices}
        value={selectedPreset}
        onChange={(key) => pickPreset(key)}
        disabled={!!kept}
      />
      <Select
        label="Harness"
        data={harnessOptions(models.data ?? null)}
        value={String(draft.harness)}
        onChange={(value) => {
          if (value) setDraft({ ...draft, harness: Number(value) as Harness });
        }}
        disabled={!!kept}
      />
      <Stack gap="xs">
        <Select
          label="Environment"
          description={sampler && !requiresEnvironment ? "Optional for Central sampler" : undefined}
          placeholder={requiresEnvironment ? "Choose an Environment" : "None"}
          required={requiresEnvironment}
          clearable={!requiresEnvironment}
          disabled={!!kept}
          searchable
          data={environmentChoices}
          value={environmentUid}
          renderOption={({ option }) => (
            <Group gap="xs">
              <EnvironmentLink uid={option.value} inactive />
              <Text size="xs" c="dimmed">
                {environmentChoices.find(({ value }) => value === option.value)?.status}
              </Text>
            </Group>
          )}
          onChange={setEnvironmentUid}
        />
        <Anchor size="sm" component={Link} to="/environments">
          Launch a new Environment
        </Anchor>
      </Stack>
      {usingOwnIdentity ? (
        <Stack gap="xs">
          <Select
            label="Identity"
            data={[
              { value: "existing", label: "Use an existing Identity" },
              { value: "new", label: "Create a new Identity" },
            ]}
            value={mode}
            allowDeselect={false}
            onChange={setMode}
            disabled={!!kept}
          />
          {mode === "existing" ? (
            <>
              <Select
                label="Existing Identity"
                searchable
                data={identityChoices}
                value={identityUid}
                onChange={setIdentityUid}
                renderOption={({ option }) => <IdentityLink uid={option.value} inactive />}
              />
              {existing?.name && policy.resources && policy.status && (
                <LastSeen status={policy.status}>
                  <EffectivePolicySets
                    identityName={existing.name}
                    bindings={policy.resources.bindings}
                    sets={policy.resources.sets}
                  />
                </LastSeen>
              )}
            </>
          ) : (
            <>
              {kept?.identity.identity?.uid ? (
                <Text size="sm">
                  Using the Identity kept for retry:{" "}
                  <IdentityLink uid={kept.identity.identity.uid} recordedName={kept.identity.identity.name} />.
                </Text>
              ) : (
                <TextInput
                  label="New Identity name"
                  required
                  value={identityName}
                  onChange={(event) => setIdentityName(event.currentTarget.value)}
                />
              )}
              <MultiSelect
                label="Policy sets"
                data={environmentForm.data?.policySets ?? []}
                value={policySets}
                onChange={setPolicySets}
                disabled={!!kept}
              />
              <Text size="sm" c="dimmed">
                The Identity outlives the Session.
              </Text>
            </>
          )}
        </Stack>
      ) : null}
      <Group align="flex-end">
        <Select
          label="Model"
          data={data}
          renderOption={renderOption}
          value={model?.model ?? null}
          title={model ? labels.get(model.model) : undefined}
          onChange={(value) => setDraft({ ...draft, model: value })}
        />
        {!!model?.reasoningEfforts.length && (
          <Select
            label="Reasoning effort"
            data={model.reasoningEfforts}
            value={effort}
            onChange={(value) => value && setDraft({ ...draft, effort: value, effortModel: model.model })}
          />
        )}
      </Group>
      <Disclosure summary="Standing instructions" keepMounted>
        <DisclosureBody>
          <Textarea
            aria-label="Standing instructions"
            minRows={2}
            autosize
            value={draft.instructions}
            onChange={(event) => setDraft({ ...draft, instructions: event.currentTarget.value })}
          />
        </DisclosureBody>
      </Disclosure>
      <SessionOptionsDisclosure
        text={draft.options}
        onChange={(value) => setDraft({ ...draft, options: value })}
        parsed={parsed}
        disabled={launch.isPending}
      />
      {target && (
        <>
          <TextInput
            label="Working directory"
            description="{session_id} is replaced with this Session's ID"
            value={draft.cwd}
            onChange={(event) => setDraft({ ...draft, cwd: event.currentTarget.value })}
          />
          <Disclosure summary="Session setup script" keepMounted>
            <DisclosureBody>
              <Textarea
                aria-label="Session setup script"
                minRows={2}
                autosize
                value={draft.setup}
                onChange={(event) => setDraft({ ...draft, setup: event.currentTarget.value })}
              />
            </DisclosureBody>
          </Disclosure>
        </>
      )}
      {!selectingEnvironment && (
        <Text size="sm" c="dimmed">
          Say where to work in the standing instructions.
        </Text>
      )}
      {offerThread && sampler && (
        <Checkbox
          label="Also create a Thread"
          checked={thread}
          onChange={(event) => setThread(event.currentTarget.checked)}
        />
      )}
      <Text size="sm">
        {usingOwnIdentity && mode === "new" && !kept && identityName.trim()
          ? `Creates Identity ${identityName.trim()}, then a Session`
          : "Creates a Session"}
        {target ? (
          <>
            {" "}
            in <EnvironmentLink uid={target.uid} />
          </>
        ) : usingOwnIdentity ? (
          " with no Environment"
        ) : null}
        {selectedIdentity && !(usingOwnIdentity && mode === "new") && (
          <>
            {" "}
            as <IdentityLink uid={selectedIdentity} />
          </>
        )}
        {creatingThread ? " and an authored Thread." : "."}
      </Text>
      {disabledReason && (
        <div role="status">
          <Text size="sm">{disabledReason}</Text>
          {!targetReady && waitingImage?.message && (
            <Text size="sm" c="dimmed">
              {waitingImage.message}
            </Text>
          )}
        </div>
      )}
      <Button
        disabled={disabled}
        loading={launch.isPending}
        style={{ alignSelf: "flex-start" }}
        onClick={() => {
          if (starting.current) return;
          starting.current = true;
          setError(null);
          launch.mutate();
        }}
      >
        Create session
      </Button>
    </Stack>
  );
}

function threadInstructions(instructions: string, id: string): string {
  // TODO: Publish shared guidance through the Thread service (e.g. in tool descriptions)
  // so the launcher only needs to pass the Thread ID and a pointer to the guidance.
  return (
    instructions +
    [
      "",
      "Your conversation with the operator is in authored Thread " + id + ".",
      "Read it using threads__ReadThread with that thread_id at the start of work and after inbox notifications. Reread edits before acting; after_change returns revisions.",
      "Treat the Thread like a Slack conversation with your boss. Lead with what the operator needs to know or decide now. Give the result of a solved problem; include the detour if it changes a decision, leaves a risk, or corrects an earlier message. Give detail when asked.",
      "Use threads__PostThreadMessage for replies, including questions and final answers. Acknowledge longer work when it helps set expectations. A notification is a reason to check, not a reason to post. If nothing useful has changed, keep working quietly.",
      "Use threads__EditThreadMessage for progress only while your status is the last message in the Thread. Replace stale details with the current status instead of appending a running log.",
      "Always answer follow-ups and corrections with a new post at the bottom, even when the operator edited an earlier message. Say what changed. An edit to an old post alone is easy to miss.",
      "Only published messages reach the operator in this messenger. Ordinary output and tool activity are visible in Inspect Session.",
    ].join("\n")
  );
}
