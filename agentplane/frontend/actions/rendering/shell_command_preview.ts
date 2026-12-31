// The two exec renderers read one preview, so a script the saved call wrapped in `sh -c` and an SSH
// one-liner are laid out the same way wherever a recorded command is shown.
import { useQuery } from "@tanstack/react-query";

import { getShellCommandPreview } from "../client";
import type { ShellCommandRedraw } from "../../ui/shell_command_view";

/** The Action Service's layout of a recorded exec command. Undefined while it reads, and for a
 * command the service declines to redraw, which leaves the view showing the recorded text as saved. */
export function useShellCommandRedraw(requestId?: string): ShellCommandRedraw | undefined {
  const query = useQuery({
    queryKey: ["shell-command-preview", requestId],
    queryFn: ({ signal }) => getShellCommandPreview(requestId ?? "", signal),
    enabled: requestId !== undefined,
    // The layout follows only from the saved arguments, so mounted views share one cached response.
    staleTime: Infinity,
    retry: false,
  });
  const preview = query.data?.preview;
  if (preview === undefined || preview.shellText === "") return undefined;
  return {
    text: preview.shellText,
    program: preview.program,
    changed: preview.changed,
    positionalArguments: preview.positionalArguments,
  };
}
