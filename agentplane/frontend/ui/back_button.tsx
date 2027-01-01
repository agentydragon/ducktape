import { ActionIcon } from "@mantine/core";
import type { JSX } from "react";
import { IconArrowLeft } from "./icons";

export function BackButton({ label, onClick }: { label: string; onClick: () => void }): JSX.Element {
  return (
    <ActionIcon type="button" variant="subtle" color="gray" aria-label={label} onClick={onClick}>
      <IconArrowLeft aria-hidden="true" />
    </ActionIcon>
  );
}
