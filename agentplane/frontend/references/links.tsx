/**
 * How the app names an Environment, an Identity or a Session wherever it refers to one: its icon, then its current
 * name as a link to its page. Each takes the object's UID, never its name: a name can pass to a same-name successor,
 * a UID cannot. The name comes from the shared watches in `directory.tsx`. A volume has no name or page, so
 * `VolumeLabel` describes it instead.
 */
import { Anchor, type MantineSize, Text } from "@mantine/core";
import type { ComponentProps, CSSProperties, JSX, SVGProps } from "react";
import { Link } from "react-router";

import type { Volume } from "../../controlplane/environments/api/environment_service_pb";
import { volumeNoun } from "../environments/volume_purpose";
import { formatBytes } from "../ui/format_bytes";
import { EnvironmentIcon, IdentityIcon, SessionIcon, VolumeIcon } from "../ui/icons";
import { Placeholder } from "../ui/placeholder";
import {
  type Resolution,
  useEnvironmentResolution,
  useIdentityResolution,
  useSessionResolution,
  useVolumeResolution,
} from "./directory";
import { environmentPath, identityPath, sessionPath } from "./paths";

// Inline rather than flex, so the name keeps the line's baseline.
const ICON_STYLE: CSSProperties = { marginInlineEnd: "0.25em" };
// A line may break after an icon, which would leave it at the end of one line and the name on the next.
const NOWRAP: CSSProperties = { whiteSpace: "nowrap" };
// About as wide as a short name, so the line moves little when the name arrives.
const WAITING_WIDTH = "6em";

interface ReferenceProps {
  /** The text size; without one the reference takes the size of the text around it. */
  size?: MantineSize;
}

type LinkOptions = Pick<
  ComponentProps<typeof Link>,
  "className" | "style" | "onClick" | "state" | "aria-current" | "aria-label"
>;

interface RecordedProps extends ReferenceProps, LinkOptions {
  inactive?: boolean;
  uid: string;
  /** The name a record carries beside the UID (an Action request's target), shown only when the UID does not resolve
   * to a current object. */
  recordedName?: string;
}

type KindIcon = (props: SVGProps<SVGSVGElement>) => JSX.Element;

function textProps(size: MantineSize | undefined): { size?: MantineSize; inherit: boolean; style: CSSProperties } {
  return { size, inherit: size === undefined, style: NOWRAP };
}

function Reference({
  icon: KindIcon,
  kind,
  uid,
  recordedName,
  resolution,
  path,
  size,
  iconOnly,
  inactive,
  ...link
}: RecordedProps & {
  iconOnly?: boolean;
  icon: KindIcon;
  kind: string;
  resolution: Resolution;
  /** The route to the object's page, given its resolved name. */
  path: (name: string) => string;
}): JSX.Element {
  // The icon names the kind, so a nameless reference is its short UID. Proto JSON leaves an unset name empty.
  const fallback = recordedName || uid.slice(0, 8);
  if (inactive && resolution.kind === "waiting" && recordedName)
    return (
      <Unnamed
        icon={KindIcon}
        kind={kind}
        uid={uid}
        fallback={fallback}
        resolution={{ kind: "unresolved" }}
        size={size}
      />
    );
  if (resolution.kind !== "found")
    return <Unnamed icon={KindIcon} kind={kind} uid={uid} fallback={fallback} resolution={resolution} size={size} />;
  const label = resolution.name ?? fallback;
  if (inactive)
    return (
      <Unnamed icon={KindIcon} kind={kind} uid={uid} fallback={label} resolution={{ kind: "unresolved" }} size={size} />
    );
  return (
    <Anchor
      component={Link}
      to={path(label)}
      {...textProps(size)}
      {...link}
      style={{ ...NOWRAP, ...link.style }}
      title={iconOnly ? `${kind}: ${label}` : resolution.name ? undefined : `${kind} ${uid}`}
      aria-label={link["aria-label"] ?? (iconOnly ? `${kind}: ${label}` : undefined)}
    >
      <KindIcon aria-hidden="true" style={iconOnly ? undefined : ICON_STYLE} />
      {!iconOnly && label}
    </Anchor>
  );
}

/** A reference whose UID names no current object: waiting for its watch, gone from it, or with nothing to look it up
 * in. */
function Unnamed({
  icon: KindIcon,
  kind,
  uid,
  fallback,
  resolution,
  size,
}: ReferenceProps & {
  icon: KindIcon;
  kind: string;
  uid: string;
  fallback: string;
  resolution: Exclude<Resolution, { kind: "found" }>;
}): JSX.Element {
  const icon = <KindIcon aria-hidden="true" style={ICON_STYLE} />;
  const text = textProps(size);
  switch (resolution.kind) {
    case "waiting":
      return (
        <Text span {...text}>
          {icon}
          <Placeholder
            waitingFor={resolution.stream?.name ?? kind}
            since={resolution.stream?.connection.since ?? null}
            shape="word"
            width={WAITING_WIDTH}
          />
        </Text>
      );
    case "gone":
      return (
        <Text span {...text} c="dimmed" td="line-through" title={`${kind} ${uid} no longer exists`}>
          {icon}
          {fallback}
        </Text>
      );
    case "unresolved":
      return (
        <Text span {...text} title={`${kind} ${uid}`}>
          {icon}
          {fallback}
        </Text>
      );
  }
}

export function EnvironmentLink(props: RecordedProps): JSX.Element {
  return (
    <Reference
      {...props}
      icon={EnvironmentIcon}
      kind="Environment"
      resolution={useEnvironmentResolution(props.uid)}
      path={environmentPath}
    />
  );
}

export function IdentityLink(props: RecordedProps & { iconOnly?: boolean }): JSX.Element {
  return (
    <Reference
      {...props}
      icon={IdentityIcon}
      kind="Identity"
      resolution={useIdentityResolution(props.uid)}
      path={identityPath}
    />
  );
}

/** Opens the retained-volume inventory filtered to this exact Volume incarnation. */
export function VolumeLink({ uid, purpose }: Pick<Volume, "uid" | "purpose">): JSX.Element {
  return (
    <Anchor
      component={Link}
      to={`/volumes?volume=${encodeURIComponent(uid)}`}
      inherit
      title={`Volume ${uid}`}
      style={NOWRAP}
    >
      <VolumeIcon aria-hidden="true" style={ICON_STYLE} />
      {volumeNoun(purpose)} · {uid.slice(0, 8)}
    </Anchor>
  );
}

/** A volume by UID, as a phrase inside a sentence: what it holds and the Environment it is attached to ("the workspace
 * volume of review-box"), or its size while it is unattached ("an unattached 1.0 GiB harness store volume"). It does not
 * link: a volume has no page of its own. */
export function VolumeLabel({ uid, size }: ReferenceProps & { uid: string }): JSX.Element {
  const resolution = useVolumeResolution(uid);
  if (resolution.kind !== "found")
    return (
      <Unnamed
        icon={VolumeIcon}
        kind="Volume"
        uid={uid}
        fallback={uid.slice(0, 8)}
        resolution={resolution}
        size={size}
      />
    );
  const { purpose, environmentUid, capacityBytes } = resolution.volume;
  return (
    <Text span size={size} inherit={size === undefined} title={`Volume ${uid}`}>
      <VolumeIcon aria-hidden="true" style={ICON_STYLE} />
      {environmentUid ? (
        <>
          the {volumeNoun(purpose)} of <EnvironmentLink uid={environmentUid} />
        </>
      ) : (
        `an unattached ${formatBytes(capacityBytes)} ${volumeNoun(purpose)}`
      )}
    </Text>
  );
}

/** A Session by ID, named by its title, or its short ID while it has none. Its route is its ID, so it links even
 * where no directory can name it. */
export function SessionLink({ id, ...props }: Omit<RecordedProps, "uid"> & { id: string }): JSX.Element {
  const resolution = useSessionResolution(id);
  return (
    <Reference
      icon={SessionIcon}
      kind="Session"
      uid={id}
      resolution={resolution.kind === "unresolved" ? { kind: "found", name: undefined } : resolution}
      path={() => sessionPath(id)}
      {...props}
    />
  );
}
