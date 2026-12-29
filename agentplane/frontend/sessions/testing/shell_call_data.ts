export interface ShellCallFixture {
  tool: string;
  arguments: string;
  output?: string;
  failed?: boolean;
  complete?: boolean;
}

export type ShellCallFixtureName = "containerList" | "holdings" | "failedScript" | "streaming";

export type ShellCallFixtures = Record<ShellCallFixtureName, ShellCallFixture>;

/** Recorded Bash and Codex shell payloads shared by session and isolated-row visuals. */
export function shellCallFixtureData(): ShellCallFixtures {
  const codexShellCommand = (script: string) => `/bin/bash -lc "${script.replace(/["\\$`]/g, "\\$&")}"`;
  const longQueryScript = [
    `curl -sS -u 'test-user:test-credential' --data-urlencode "query=WITH latest AS (SELECT DISTINCT ON (account_id, security_id) account_id, security_id, institution_value, captured_at FROM holding_snapshots ORDER BY account_id, security_id, captured_at DESC, id DESC)`,
    `SELECT l.institution_name, a.name AS account, s.name AS security, round(sum(h.institution_value)::numeric, 2) AS market_value FROM latest h JOIN accounts a ON a.account_id = h.account_id JOIN links l ON l.item_id = a.item_id LEFT JOIN securities s ON s.security_id = h.security_id GROUP BY 1, 2, 3 ORDER BY market_value DESC" http://test-pgweb.example/api/query`,
  ].join(" ");
  const longScript = [
    "set -euo pipefail",
    ...Array.from({ length: 16 }, (_, index) => `echo "step ${index + 1}: $(date -Is)" >> /tmp/test-progress.log`),
    "tail -n 3 /tmp/test-progress.log",
  ].join("\n");

  return {
    containerList: {
      tool: "Bash",
      arguments: JSON.stringify({
        command: "docker ps --all --format 'table {{.Names}}\\t{{.Status}}'",
        description: "List every container and its status",
      }),
      output: "NAMES\tSTATUS\ntest-web\tUp 3 hours\ntest-db\tUp 3 hours (healthy)",
    } satisfies ShellCallFixture,
    holdings: {
      tool: "commandExecution",
      arguments: JSON.stringify({ command: codexShellCommand(longQueryScript), cwd: "/test-workspace" }),
      output: JSON.stringify(
        Array.from({ length: 24 }, (_, index) => ({
          institution_name: "Test Bank",
          account: `Test Account ${index + 1}`,
          market_value: (1000 - index * 17.5).toFixed(2),
        })),
        null,
        2
      ),
    } satisfies ShellCallFixture,
    failedScript: {
      tool: "Bash",
      arguments: JSON.stringify({ command: longScript, timeout: 120000 }),
      output: "step 14\nstep 15\nstep 16",
      failed: true,
    } satisfies ShellCallFixture,
    streaming: {
      tool: "Bash",
      arguments: '{"command": "bazel test //agentplane/...", "descri',
      complete: false,
    } satisfies ShellCallFixture,
  };
}
