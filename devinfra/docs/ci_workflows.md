# GitHub Workflows

## Copilot Setup Steps

[copilot_coding_agent.md](copilot_coding_agent.md) covers `copilot-setup-steps.yml`.

## CodeQL

[codeql.yml](../../.github/workflows/codeql.yml) runs nightly and on manual dispatch.
It has no PR/push trigger because default setup's per-update language fan-out
competed with required CI for runners. Scheduled findings arrive after merge;
dispatch a selected branch when earlier feedback is useful.

For a missing scan, check the scheduled or manual workflow run and its analyses
under **Security → Code scanning**. The
`gh api repos/agentydragon/ducktape/code-scanning/default-setup` readback should
report `state: not-configured`. If the generated `dynamic/github-code-scanning/codeql`
workflow starts on PR updates, check the default-setup setting. While enabled, it
blocks the checked-in workflow's analysis uploads. See
[GitHub's advanced-setup instructions](https://docs.github.com/en/code-security/how-tos/find-and-fix-code-vulnerabilities/configure-code-scanning/configuring-advanced-setup-for-code-scanning).
