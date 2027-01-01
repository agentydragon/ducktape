import { ActionIcon, Menu } from "@mantine/core";
import type { JSX, Ref } from "react";
import { IconDotsVertical } from "../icons";

/** The overflow trigger in the shell header. The page owns the menu and its items. */
export function HeaderMenuTrigger({
  label,
  iconSize,
  disabled,
  loading,
  buttonRef,
}: {
  label: string;
  iconSize?: number;
  disabled?: boolean;
  loading?: boolean;
  buttonRef?: Ref<HTMLButtonElement>;
}): JSX.Element {
  return (
    <Menu.Target>
      <ActionIcon
        ref={buttonRef}
        size="sm"
        variant="subtle"
        color="gray"
        aria-label={label}
        disabled={disabled}
        loading={loading}
      >
        <IconDotsVertical size={iconSize} aria-hidden="true" />
      </ActionIcon>
    </Menu.Target>
  );
}
