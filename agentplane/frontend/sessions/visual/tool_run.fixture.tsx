import "@mantine/core/styles.css";
import { mount } from "../../testing/mount";
import { ReasoningVisual } from "./disclosure_visual";

import { registerRoutes } from "../../testing/fetch_mock";
import { historyArchive } from "../testing/history_archive";

registerRoutes(...historyArchive().routes);

function mountToolRun() {
  mount(
    <ReasoningVisual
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

declare global {
  interface Window {
    mountToolRun(): void;
  }
}
window.mountToolRun = mountToolRun;
