import "@mantine/core/styles.css";
import { mount } from "./mount";
import { ReasoningVisual } from "./disclosure_visual";

import { registerRoutes } from "./fetch_mock";
import { historyArchive } from "./history_archive";

registerRoutes(...historyArchive().routes);

function mountToolRun() {
  // Match the routed page after the desktop sidebar, before the row gutters.
  const width = window.innerWidth - (window.innerWidth <= 560 ? 0 : 240);
  mount(
    <ReasoningVisual
      width={width}
      steps={[
        {
          tool: "Bash",
          arguments: { command: "git status --short", description: "Check local changes" },
          output: " M README.md",
        },
        "The changes are ready to review.",
        { tool: "Bash", arguments: { command: "git diff --stat" }, complete: false },
      ]}
    />
  );
}

Object.assign(window, { mountToolRun });
