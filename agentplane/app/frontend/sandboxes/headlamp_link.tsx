import { ActionIcon } from "@mantine/core";
import type { JSX } from "react";

import { IconLamp } from "../ui/icons";

/** A small icon that opens one Kubernetes object in Headlamp. */
export function HeadlampLink({ url, object }: { url: string; object: string }): JSX.Element {
  const label = `Open ${object} in Headlamp`;
  return (
    <ActionIcon
      component="a"
      href={url}
      target="_blank"
      rel="noreferrer"
      size="xs"
      variant="subtle"
      color="gray"
      aria-label={label}
      title={label}
    >
      <IconLamp size={14} />
    </ActionIcon>
  );
}
