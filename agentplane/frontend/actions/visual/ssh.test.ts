import { expect } from "playwright/test";
import { type Example, presentations } from "./presentation_cases";

const pendingTargetInventory: Example = {
  name: "list_targets",
  arguments: {},
  result: [
    { user: "backup", host: "archive.example.com", available: true },
    {
      user: "build",
      host: "builder.example.com",
      available: false,
      error: { message: "Configured SSH identity is unavailable." },
    },
  ],
  resultText: "backup@archive.example.com",
  compactCardExpands: false,
  approval: "compact",
  checkCompact: async (sidebar) => {
    await expect(sidebar.getByRole("button", { name: /^Deny / })).toBeVisible();
  },
};

presentations("ssh", [
  pendingTargetInventory,
  {
    name: "exec",
    arguments: {
      host: "archive.example.com",
      user: "backup",
      command: "bash -lc 'cd /srv/backups; ls -lh | tail -5; df -h /srv | tail -1'",
      timeout_seconds: 30,
    },
    result: {
      host: "archive.example.com",
      user: "backup",
      exit_code: 0,
      stdout: "-rw-r--r-- 1 backup backup 1.5M Oct 12 03:00 daily.tar.zst\n",
      stderr: "",
      stdout_truncated: false,
      stderr_truncated: false,
    },
    resultText: "daily.tar.zst",
    livePreview: [
      "shell-command-preview",
      { program: "bash -lc", shellText: "cd /srv/backups\nls -lh | tail -5\ndf -h /srv | tail -1\n", changed: true },
      "ls -lh | tail -5",
    ],
  },
]);
