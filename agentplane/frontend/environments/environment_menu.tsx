import { CopyButton, Menu, Text } from "@mantine/core";
import { useMutation } from "@tanstack/react-query";
import { type HTMLAttributes, type JSX, type ReactNode, useState } from "react";
import { useHref } from "react-router";

import type { EnvironmentDescriptor } from "../../controlplane/environments/api/environment_service_pb";
import { environmentPath } from "../references/paths";
import { itemMutation, useMutationProgress } from "../transport/query";
import { ChangeFailure } from "../ui/change_failure";
import { HeaderMenuTrigger } from "../ui/header_menu/trigger";
import { IconPlayerPause, IconPlayerPlay, IconTrash } from "../ui/icons";
import { RowContextMenu, useRowContextMenu } from "../ui/row_context_menu";
import { type EnvironmentRef, resumeEnvironment, suspendEnvironment } from "./client";
import { environmentOperatingMode } from "./environment_status";
import { ConfirmDelete, DELETE_NEEDS_SUSPENDED, deletable, deleting } from "./lifecycle";
import { environmentInventoryFresh, useOptionalEnvironmentsLive } from "./live";

function EnvironmentMenuItems({
  environment,
  fresh,
  onDelete,
}: {
  environment: EnvironmentDescriptor;
  fresh: boolean;
  onDelete: () => void;
}): JSX.Element {
  const mode = environmentOperatingMode(environment);
  const resume = mode === "Suspended";
  const operation = resume ? "Resume" : "Suspend";
  const change = itemMutation("environment", environment.uid, "lifecycle", `${operation} ${environment.name}`);
  const mutation = useMutation({
    ...change,
    mutationFn: () => (resume ? resumeEnvironment(environment) : suspendEnvironment(environment)),
  });
  const progress = useMutationProgress(change.mutationKey);
  const href = useHref(environmentPath(environment.name));
  return (
    <>
      <Menu.Item
        ref={progress.shownBy}
        leftSection={resume ? <IconPlayerPlay /> : <IconPlayerPause />}
        disabled={!fresh || mode === null || deleting(environment) || progress.pending}
        closeMenuOnClick={false}
        onClick={() => mutation.mutate()}
      >
        {operation}
      </Menu.Item>
      <ChangeFailure error={progress.error} size="xs" px="xs" />
      <CopyButton value={new URL(href, window.location.href).href}>
        {({ copy, copied }) => (
          <Menu.Item closeMenuOnClick={false} onClick={copy}>
            {copied ? "Copied link" : "Copy link"}
          </Menu.Item>
        )}
      </CopyButton>
      <Menu.Item
        color="red"
        leftSection={<IconTrash />}
        disabled={!fresh || !deletable(environment)}
        onClick={onDelete}
      >
        Delete
        {fresh && !deletable(environment) && (
          <Text size="xs" c="dimmed">
            {DELETE_NEEDS_SUSPENDED}
          </Text>
        )}
      </Menu.Item>
    </>
  );
}

export type EnvironmentDeletion = EnvironmentRef & { identityUid?: string };

/** One menu definition and deletion dialog, whether opened from a row or a page header. */
export function EnvironmentActions<T extends HTMLElement>({
  environment,
  fresh,
  label,
  headerItems,
  onDeleted,
  onDelete,
  children,
}: {
  environment: EnvironmentDescriptor;
  fresh: boolean;
  label?: string;
  headerItems?: ReactNode;
  onDeleted?: () => void;
  onDelete?: (target: EnvironmentDeletion) => void;
  children?: (row: HTMLAttributes<T>, overflow: ReactNode) => ReactNode;
}): JSX.Element {
  const menu = useRowContextMenu<T>();
  const [target, setTarget] = useState<EnvironmentDeletion | null>(null);
  const items = (
    <EnvironmentMenuItems
      environment={environment}
      fresh={fresh}
      onDelete={() => {
        const { uid, name, identityUid } = environment;
        (onDelete ?? setTarget)({ uid, name, identityUid });
      }}
    />
  );
  const overflow = label && (
    <Menu position="bottom-end">
      <HeaderMenuTrigger label={label} />
      <Menu.Dropdown>
        {headerItems}
        {items}
      </Menu.Dropdown>
    </Menu>
  );
  return (
    <>
      {children ? children(menu.row, overflow) : overflow}
      {children && (
        <RowContextMenu point={menu.point} close={menu.close}>
          {items}
        </RowContextMenu>
      )}
      {target && (
        <ConfirmDelete
          target={{ uid: target.uid, name: target.name }}
          identityUid={target.identityUid}
          onCancel={() => setTarget(null)}
          onDeleted={() => {
            setTarget(null);
            onDeleted?.();
          }}
        />
      )}
    </>
  );
}

/** Action results may be historical; only the matching current incarnation enables mutations. */
export function EnvironmentResultActions<T extends HTMLElement>({
  environment,
  children,
}: {
  environment: EnvironmentDescriptor;
  children: NonNullable<Parameters<typeof EnvironmentActions<T>>[0]["children"]>;
}): JSX.Element {
  const live = useOptionalEnvironmentsLive();
  const current = live?.snapshot?.find(({ uid }) => uid === environment.uid);
  return (
    <EnvironmentActions<T>
      environment={current ?? environment}
      fresh={!!current && !!live && environmentInventoryFresh(live)}
    >
      {children}
    </EnvironmentActions>
  );
}
