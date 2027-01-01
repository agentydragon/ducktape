import { type JSX, useEffect, useRef, useState } from "react";
/**
 * The lifecycle controls the environment list and the environment page share: the suspend/resume button,
 * and deletion, which the API takes only from a suspended environment
 * (`agentplane/controlplane/environments/internal/service/management/access.go`). The rule is restated here so the UI offers the
 * action when it will be accepted, not so it enforces anything.
 */
import { ActionIcon, Alert, Button, Checkbox, Group, List, Modal, Stack, Text, Tooltip } from "@mantine/core";
import { type MutationKey, useMutation } from "@tanstack/react-query";
import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import type { Identity } from "../../policy/api/policy_service_pb";
import {
  type Session,
  SessionStatus_Admission as Admission,
} from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { displayableError } from "../transport/client";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { SuspensePlaceholder } from "../ui/placeholder";
import { EnvironmentLink, IdentityLink, SessionLink, VolumeLink } from "../references/links";
import { checkIdentityDelete, deleteIdentity, type DeleteOutcome } from "../identities/client";
import { sessionEnvironmentUid } from "../sessions/placement";
import { listIdentitySessions } from "../sessions/dispatcher_client";
import { identityOrigin } from "../identities/origin";
import { remainingIdentityReferences, type IdentityReference } from "../identities/references";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { environmentInventoryFresh, useRequiredEnvironmentsLive, useVolumeInventory } from "./live";
import { deleteEnvironment, type EnvironmentRef, resumeEnvironment, suspendEnvironment } from "./client";
import { environmentOperatingMode, environmentPhase } from "./environment_status";
import { IconPlayerPause, IconPlayerPlay } from "../ui/icons";

export const DELETE_NEEDS_SUSPENDED = "Suspend the Environment before deleting it";

/** Whether the API will accept a deletion: only a suspended environment may go. */
export function deletable(environment: EnvironmentDescriptor): boolean {
  return environmentPhase(environment) === "Suspended";
}

/** Deletion was asked for: it takes no new work and cannot be suspended or resumed. */
export function deleting(environment: EnvironmentDescriptor): boolean {
  const phase = environmentPhase(environment);
  return phase === "Quiescing" || phase === "Tearing down";
}

/** Suspend and resume of one Environment incarnation are one kind of change: they run in order, and the latest one's
 * failure is the one that stands. */
function lifecycleChange(environment: EnvironmentRef, action: "suspend" | "resume"): ReturnType<typeof itemMutation> {
  return itemMutation(
    "environment",
    environment.uid,
    "lifecycle",
    `${action === "resume" ? "Resume" : "Suspend"} ${environment.name}`
  );
}

/** The key that this Environment's suspends and resumes are read back by. */
export function lifecycleKey(environment: EnvironmentRef): MutationKey {
  return lifecycleChange(environment, "suspend").mutationKey;
}

/** Sends this Environment's suspend or resume, from whichever view offers it, and reads back its progress. What follows
 * shows in its watched status; its failure shows wherever the view puts `LifecycleFailure`. */
function useLifecycleChange(environment: EnvironmentDescriptor): {
  send: (action: "suspend" | "resume") => void;
  progress: ReturnType<typeof useMutationProgress>;
} {
  const suspend = useMutation({
    ...lifecycleChange(environment, "suspend"),
    mutationFn: () => suspendEnvironment(environment),
  });
  const resume = useMutation({
    ...lifecycleChange(environment, "resume"),
    mutationFn: () => resumeEnvironment(environment),
  });
  return {
    send: (action) => (action === "resume" ? resume : suspend).mutate(),
    progress: useMutationProgress(lifecycleKey(environment)),
  };
}

/** Holds only this Environment while its suspend or resume is sent. */
export function SuspendResume({
  stale = false,
  environment,
}: {
  environment: EnvironmentDescriptor;
  stale?: boolean;
}): JSX.Element {
  const { send, progress } = useLifecycleChange(environment);
  const pending = progress.pending;
  const mode = environmentOperatingMode(environment);
  const resume = mode === "Suspended";
  const modeUnknown = mode === null;
  const disabled = stale || deleting(environment) || modeUnknown;
  const label = deleting(environment)
    ? "Environment deleting"
    : modeUnknown
      ? "Waiting for controller status"
      : resume
        ? "Resume"
        : "Suspend";
  return (
    <Tooltip label={label} withArrow>
      <ActionIcon
        ref={progress.shownBy}
        variant="light"
        aria-label={modeUnknown ? "Environment mode unavailable" : resume ? "Resume" : "Suspend"}
        loading={pending}
        disabled={!pending && disabled}
        onClick={() => send(resume ? "resume" : "suspend")}
      >
        {resume ? <IconPlayerPlay /> : <IconPlayerPause />}
      </ActionIcon>
    </Tooltip>
  );
}

/** Resumes a suspended Environment where a view offers nothing else, such as the composer in place of Send. */
export function ResumeEnvironmentButton({ environment }: { environment: EnvironmentDescriptor }): JSX.Element {
  const { send, progress } = useLifecycleChange(environment);
  return (
    <Button ref={progress.shownBy} size="xs" variant="light" loading={progress.pending} onClick={() => send("resume")}>
      Resume Environment
    </Button>
  );
}

/** Why this Environment's latest suspend or resume failed, until its next one. */
export function LifecycleFailure({ environment }: { environment: EnvironmentRef }): JSX.Element | null {
  return <ChangeFailure error={useMutationProgress(lifecycleKey(environment)).error} />;
}

function CleanupReference({ reference }: { reference: IdentityReference }): JSX.Element {
  switch (reference.kind) {
    case "binding":
      return <>PolicyBinding {reference.name}</>;
    case "environment":
      return <EnvironmentLink uid={reference.uid} recordedName={reference.name} />;
    case "session":
      return (
        <>
          <SessionLink id={reference.id} />
          {reference.unknownIdentity && " (unknown Identity UID)"}
        </>
      );
    case "incomplete":
      return <>{reference.description}</>;
  }
}

/** What deleting asks before it happens; rendered only while the question stands. */
const RELEASE_PREVIEW_LIMIT = 3;

function ReleasedVolumes({ uid }: { uid: string }): JSX.Element | null {
  const { items, current, status } = useVolumeInventory();
  const attached = items?.filter((volume) => volume.environmentUid === uid) ?? [];
  if (current && attached.length === 0) return null;
  return (
    <Text size="sm">
      Retained Volumes released for reuse:{" "}
      {!current ? (
        <SuspensePlaceholder waitingFor={status.name} shape="word" width="6em" />
      ) : (
        <>
          {attached.slice(0, RELEASE_PREVIEW_LIMIT).map((volume, index) => (
            <span key={volume.uid}>
              {index > 0 && ", "}
              <VolumeLink uid={volume.uid} purpose={volume.purpose} />
            </span>
          ))}
          {attached.length > RELEASE_PREVIEW_LIMIT && (
            <>
              {" "}
              <span>+{attached.length - RELEASE_PREVIEW_LIMIT} more</span>
            </>
          )}
        </>
      )}
    </Text>
  );
}

export function ConfirmDelete({
  target,
  identityUid,
  onCancel,
  onDeleted,
}: {
  target: EnvironmentRef;
  identityUid?: string;
  onCancel: () => void;
  onDeleted: () => void;
}): JSX.Element {
  const change = itemMutation("environment", target.uid, "delete", `Delete ${target.name}`);
  // Each step reports its own refusal or failure in the dialog; the mutations only say that one is running.
  const removal = useMutation({ ...change, mutationFn: confirm });
  const retry = useMutation({ ...change, mutationFn: retryIdentityDelete });
  const { pending, shownBy } = useMutationProgress(change.mutationKey);
  const [environmentDeleted, setEnvironmentDeleted] = useState(false);
  const [selected, setSelected] = useState(false);
  // No Identity currently carries the agreed app-minted origin marker, so cleanup starts off.
  const [failure, setFailure] = useState<string | null>(null);
  const [outcome, setOutcome] = useState<DeleteOutcome | null>(null);
  const [deletingIdentity, setDeletingIdentity] = useState<Identity | null>(null);
  const [sessions, setSessions] = useState<Session[] | null>(null);
  const [sessionError, setSessionError] = useState<string | null>(null);
  const inventory = useRequiredEnvironmentsLive();
  const { identities, current: identitiesCurrent } = useIdentities();
  const identity = identityUid ? (identities?.find((item) => item.identity?.uid === identityUid) ?? null) : null;
  const identityUID = identity?.identity?.uid;
  const policy = usePolicyResources(identityUID ? { case: "identityUid", value: identityUID } : undefined, identityUID);
  const current = inventory.snapshot?.find((item) => item.name === target.name && item.uid === target.uid);
  const inventoryReady = environmentInventoryFresh(inventory) && current?.identityUid === identityUid;
  const references =
    identity && identitiesCurrent && policy.current && policy.resources && sessions && inventoryReady
      ? remainingIdentityReferences(identity, policy.resources.bindings, inventory.snapshot ?? [], sessions, target)
      : null;
  const canDeleteIdentity = identity !== null && identityOrigin(identity) !== "git" && references?.length === 0;
  // Why identity cleanup is not offered: a reason, or what it still waits for, as the topbar names it.
  const cleanupHeld: { reason: string } | { waitingFor: string } | null =
    canDeleteIdentity || environmentDeleted
      ? null
      : !identityUid
        ? { reason: "The Environment has no verified Identity binding." }
        : identities && !identity
          ? { reason: "The bound Identity incarnation is unavailable." }
          : references?.length
            ? null
            : identity && identityOrigin(identity) === "git"
              ? { reason: "Flux manages this identity; remove it in the repository." }
              : {
                  waitingFor:
                    !identitiesCurrent || !identity
                      ? "Identities"
                      : !policy.current || !policy.resources
                        ? "Policy bindings"
                        : !sessions
                          ? "Sessions"
                          : "Environments",
                };

  const latest = useRef({ inventory, identities, identitiesCurrent, identity, policy });
  latest.current = { inventory, identities, identitiesCurrent, identity, policy };

  function blockingSessions(listed: Session[]) {
    return listed.filter((session) => {
      const environment = sessionEnvironmentUid(session);
      return environment === target.uid && session.status?.admission !== Admission.CLOSED;
    });
  }
  const blockers = sessions && blockingSessions(sessions);
  const canDeleteEnvironment = blockers?.length === 0 && (!selected || canDeleteIdentity);

  function checkIdentity(expected: Identity, excludingTarget: boolean, listed: Session[]): void {
    const state = latest.current;
    if (
      !state.identitiesCurrent ||
      !state.policy.current ||
      !state.identities ||
      !state.policy.resources ||
      !state.identity ||
      state.identity.identity?.uid !== expected.identity?.uid ||
      identityOrigin(state.identity) === "git" ||
      !environmentInventoryFresh(state.inventory)
    ) {
      throw new Error("Identity references are unavailable; cleanup was not attempted");
    }
    const selectedEnvironment = state.inventory.snapshot?.find(
      (item) => item.name === target.name && item.uid === target.uid
    );
    if (excludingTarget && selectedEnvironment?.identityUid !== identityUid) {
      throw new Error("The selected Environment or its identity changed; cleanup was not attempted");
    }
    if (!excludingTarget && selectedEnvironment) {
      throw new Error(
        "Environment deletion has not completed in inventory; retry identity cleanup after it disappears"
      );
    }
    const blockers = remainingIdentityReferences(
      expected,
      state.policy.resources.bindings,
      state.inventory.snapshot ?? [],
      listed,
      excludingTarget ? target : null
    );
    if (blockers.length) throw new Error("An Environment, Session or policy binding still refers to this Identity");
  }

  async function finishIdentityDelete(expected: Identity): Promise<DeleteOutcome> {
    try {
      // The selected Environment's claim can block the dry run until teardown finishes.
      checkIdentity(expected, false, await listIdentitySessions());
      const check = await checkIdentityDelete(expected);
      if (check.case !== "allowed") return check;
      // Refresh the local guards after the RPC; PolicyService also checks again when deleting.
      checkIdentity(expected, false, await listIdentitySessions());
      return await deleteIdentity(expected);
    } catch (reason: unknown) {
      return { case: "failed", error: displayableError(reason) };
    }
  }

  useEffect(() => {
    let active = true;
    void listIdentitySessions().then(
      (listed) => {
        if (active) setSessions(listed);
      },
      (reason: unknown) => {
        if (active) setSessionError(displayableError(reason));
      }
    );
    return () => {
      active = false;
    };
  }, []);

  async function confirm(): Promise<void> {
    if (!canDeleteEnvironment) return;
    setFailure(null);
    try {
      const listed = await listIdentitySessions();
      setSessions(listed);
      if (blockingSessions(listed).length) return;
      if (selected && identity) checkIdentity(identity, true, listed);
      await deleteEnvironment(target);
      setEnvironmentDeleted(true);
      if (selected && identity) {
        setDeletingIdentity(identity);
        const result = await finishIdentityDelete(identity);
        if (result.case !== "deleted") {
          setOutcome(result);
          return;
        }
      }
      onDeleted();
    } catch (reason: unknown) {
      setFailure(displayableError(reason));
    }
  }

  async function retryIdentityDelete(): Promise<void> {
    if (!deletingIdentity) return;
    const result = await finishIdentityDelete(deletingIdentity);
    if (result.case === "deleted") onDeleted();
    else setOutcome(result);
  }

  function close(): void {
    if (pending) return;
    if (environmentDeleted) onDeleted();
    else onCancel();
  }
  return (
    <Modal
      opened
      onClose={close}
      title={
        <>
          Delete <EnvironmentLink uid={target.uid} recordedName={target.name} />?
        </>
      }
    >
      <Stack>
        <Text size="sm">
          Deleting this Environment deletes its own storage. Retained Volumes are kept. You can still read Session
          history, but you cannot resume Sessions hosted here.
        </Text>
        <ReleasedVolumes uid={target.uid} />
        {sessionError ? (
          <Alert color="red" role="alert">
            Could not check Sessions: {sessionError}. Reopen this dialog to retry.
          </Alert>
        ) : (
          blockers &&
          blockers.length > 0 && (
            <Alert color="yellow" title="Close these Sessions before deleting this Environment">
              <List size="sm">
                {blockers.map(({ sessionId }) => (
                  <List.Item key={sessionId}>
                    <SessionLink id={sessionId} />
                  </List.Item>
                ))}
              </List>
            </Alert>
          )
        )}
        {identityUid && (
          <Stack gap="xs" component="section" aria-label="Identity cleanup">
            <Checkbox
              // The label holds what cleanup waits for, which is not part of the checkbox's name.
              label={
                <Group component="span" gap={6} display="inline-flex">
                  <span>
                    Also delete bound Identity <IdentityLink uid={identityUid} />
                  </span>
                  {cleanupHeld && "waitingFor" in cleanupHeld && (
                    <SuspensePlaceholder waitingFor={cleanupHeld.waitingFor} shape="dot" />
                  )}
                </Group>
              }
              description="Its policy bindings have a separate lifetime from this Environment."
              checked={selected}
              disabled={environmentDeleted || pending || (!selected && !canDeleteIdentity)}
              onChange={(event) => setSelected(event.currentTarget.checked)}
            />
            {!!references?.length && (
              <>
                <Text size="sm" c="dimmed">
                  Identity cleanup is blocked by:
                </Text>
                <List size="sm">
                  {references.map((reference, index) => (
                    <List.Item key={index}>
                      <CleanupReference reference={reference} />
                    </List.Item>
                  ))}
                </List>
              </>
            )}
            {cleanupHeld && "reason" in cleanupHeld && (
              <Text size="sm" c="dimmed">
                {cleanupHeld.reason}
              </Text>
            )}
          </Stack>
        )}
        {failure && (
          <Alert color="red" role="alert">
            {failure}
          </Alert>
        )}
        {outcome?.case === "failed" && (
          <Alert color="red" role="alert">
            Identity not deleted: {outcome.error}
          </Alert>
        )}
        {outcome?.case === "referenced" && (
          <Alert color="red" role="alert" title="The Policy Controller refused identity deletion">
            <List size="sm">
              {outcome.references.map((reference) => (
                <List.Item key={`${reference.kind}/${reference.name}`}>
                  {reference.kind} {reference.name}
                </List.Item>
              ))}
            </List>
          </Alert>
        )}
        {environmentDeleted && outcome && (
          <Text size="sm">
            Environment deletion was requested. The identity remains; retry after the Environment disappears and its
            references are gone.
          </Text>
        )}
        <Group justify="flex-end">
          {/* Delete waits for the open Sessions to be listed. */}
          {!blockers && !sessionError && <SuspensePlaceholder waitingFor="Sessions" shape="dot" />}
          <Button variant="default" onClick={close} disabled={pending}>
            {environmentDeleted ? "Done" : "Cancel"}
          </Button>
          <Button
            ref={shownBy}
            color="red"
            onClick={() => {
              if (!pending) (environmentDeleted ? retry : removal).mutate();
            }}
            loading={pending}
            disabled={environmentDeleted ? !deletingIdentity : !canDeleteEnvironment}
          >
            {environmentDeleted ? "Retry identity deletion" : "Delete"}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
