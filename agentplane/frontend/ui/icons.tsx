// Import individual subpaths here; the package barrel makes every build load all the icons.
import IconAlertTriangle from "@tabler/icons-react/dist/esm/icons/IconAlertTriangle.mjs";
import IconArchive from "@tabler/icons-react/dist/esm/icons/IconArchive.mjs";
import IconArchiveOff from "@tabler/icons-react/dist/esm/icons/IconArchiveOff.mjs";
import IconArrowLeft from "@tabler/icons-react/dist/esm/icons/IconArrowLeft.mjs";
import IconArrowRight from "@tabler/icons-react/dist/esm/icons/IconArrowRight.mjs";
import IconBox from "@tabler/icons-react/dist/esm/icons/IconBox.mjs";
import IconCheck from "@tabler/icons-react/dist/esm/icons/IconCheck.mjs";
import IconChevronDown from "@tabler/icons-react/dist/esm/icons/IconChevronDown.mjs";
import IconChevronRight from "@tabler/icons-react/dist/esm/icons/IconChevronRight.mjs";
import IconCircleCheck from "@tabler/icons-react/dist/esm/icons/IconCircleCheck.mjs";
import IconCircleX from "@tabler/icons-react/dist/esm/icons/IconCircleX.mjs";
import IconClock from "@tabler/icons-react/dist/esm/icons/IconClock.mjs";
import IconDatabase from "@tabler/icons-react/dist/esm/icons/IconDatabase.mjs";
import IconDotsVertical from "@tabler/icons-react/dist/esm/icons/IconDotsVertical.mjs";
import IconHeartbeat from "@tabler/icons-react/dist/esm/icons/IconHeartbeat.mjs";
import IconHistory from "@tabler/icons-react/dist/esm/icons/IconHistory.mjs";
import IconServer2 from "@tabler/icons-react/dist/esm/icons/IconServer2.mjs";
import IconShieldCheck from "@tabler/icons-react/dist/esm/icons/IconShieldCheck.mjs";
import IconInfoCircle from "@tabler/icons-react/dist/esm/icons/IconInfoCircle.mjs";
import IconFingerprint from "@tabler/icons-react/dist/esm/icons/IconFingerprint.mjs";
import IconKey from "@tabler/icons-react/dist/esm/icons/IconKey.mjs";
import IconLink from "@tabler/icons-react/dist/esm/icons/IconLink.mjs";
import IconListCheck from "@tabler/icons-react/dist/esm/icons/IconListCheck.mjs";
import IconLogs from "@tabler/icons-react/dist/esm/icons/IconLogs.mjs";
import IconMemory from "@tabler/icons-react/dist/esm/icons/IconMemory.mjs";
import IconMenu2 from "@tabler/icons-react/dist/esm/icons/IconMenu2.mjs";
import IconMessageCircle from "@tabler/icons-react/dist/esm/icons/IconMessageCircle.mjs";
import IconMessages from "@tabler/icons-react/dist/esm/icons/IconMessages.mjs";
import IconPencil from "@tabler/icons-react/dist/esm/icons/IconPencil.mjs";
import IconPlayerPause from "@tabler/icons-react/dist/esm/icons/IconPlayerPause.mjs";
import IconPlayerPlay from "@tabler/icons-react/dist/esm/icons/IconPlayerPlay.mjs";
import IconPlayerStop from "@tabler/icons-react/dist/esm/icons/IconPlayerStop.mjs";
import IconPlus from "@tabler/icons-react/dist/esm/icons/IconPlus.mjs";
import IconPower from "@tabler/icons-react/dist/esm/icons/IconPower.mjs";
import IconQuestionMark from "@tabler/icons-react/dist/esm/icons/IconQuestionMark.mjs";
import IconSearch from "@tabler/icons-react/dist/esm/icons/IconSearch.mjs";
import IconSend from "@tabler/icons-react/dist/esm/icons/IconSend.mjs";
import IconSettings from "@tabler/icons-react/dist/esm/icons/IconSettings.mjs";
import IconTrash from "@tabler/icons-react/dist/esm/icons/IconTrash.mjs";
import IconX from "@tabler/icons-react/dist/esm/icons/IconX.mjs";
import type { JSX, SVGProps } from "react";
import "./icon_size.css";

// The marks for an Environment, an Identity, a Session and a volume, wherever the app names one: the sidebar's links to
// their pages, and every reference to one of them (`references/links.tsx`).
export function EnvironmentIcon(props: SVGProps<SVGSVGElement>): JSX.Element {
  return <IconBox {...props} />;
}

export function IdentityIcon(props: SVGProps<SVGSVGElement>): JSX.Element {
  return <IconFingerprint {...props} />;
}

export function SessionIcon(props: SVGProps<SVGSVGElement>): JSX.Element {
  return <IconLogs {...props} />;
}

export function StoragePoolIcon(props: SVGProps<SVGSVGElement>): JSX.Element {
  return <IconServer2 {...props} />;
}

export function PolicySetIcon(props: SVGProps<SVGSVGElement>): JSX.Element {
  return <IconShieldCheck {...props} />;
}

export function VolumeIcon(props: SVGProps<SVGSVGElement>): JSX.Element {
  return <IconDatabase {...props} />;
}

export function BoldQuestionMark(): JSX.Element {
  return <IconQuestionMark stroke={3.5} aria-hidden="true" />;
}

// Matching closed and open boxes for Session admission, distinct from the archive tray.
export function SessionBox({ open = false, ...props }: SVGProps<SVGSVGElement> & { open?: boolean }): JSX.Element {
  return (
    <svg
      className="agentplane-icon"
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      {...props}
    >
      {open ? (
        <>
          <path d="M4 10v8l8 4 8-4v-8M4 10l8 4 8-4M12 14v8" />
          <path d="M4 10 1 7l7-4 4 3 4-3 7 4-3 3M12 6v8" />
        </>
      ) : (
        <>
          <path d="M4 7 12 3l8 4v10l-8 4-8-4zM4 7l8 4 8-4M12 11v10" />
        </>
      )}
    </svg>
  );
}

// A drive enclosure with a front panel and activity lights.
export function IconHardDrive(props: SVGProps<SVGSVGElement>): JSX.Element {
  return (
    <svg
      className="agentplane-icon"
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      {...props}
    >
      <path d="M3 14l3-8h12l3 8" />
      <rect x={3} y={14} width={18} height={6} rx={2} />
      <path d="M7 17h.01M11 17h.01" />
    </svg>
  );
}

export {
  IconAlertTriangle,
  IconArchive,
  IconArchiveOff,
  IconArrowLeft,
  IconArrowRight,
  IconCheck,
  IconChevronDown,
  IconChevronRight,
  IconCircleCheck,
  IconCircleX,
  IconClock,
  IconDotsVertical,
  IconHeartbeat,
  IconHistory,
  IconInfoCircle,
  IconKey,
  IconLink,
  IconListCheck,
  IconMemory,
  IconMenu2,
  IconMessageCircle,
  IconMessages,
  IconPencil,
  IconPlayerPause,
  IconPlayerPlay,
  IconPlayerStop,
  IconPlus,
  IconPower,
  IconSearch,
  IconSend,
  IconSettings,
  IconTrash,
  IconX,
};
