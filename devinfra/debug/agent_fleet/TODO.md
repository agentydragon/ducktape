# Agent fleet TODOs

## Codex workers driven from Claude Code

The `claude_codex_workers` skill (`skills/claude_codex_workers/`) covers launching, monitoring, prompting,
resuming and debriefing local Codex workers. Remaining gaps:

- [ ] Decide model and effort per task, and how many Codex workers may run at once. `AGENTS.md` names
      GPT-6 Luna/Sol/Astra tiers, but the owner's Codex config defaults to `gpt-6.1-terra` `xhigh`, which
      both pilots used.
- [ ] Teach `bbr` to track invocation IDs for `bbr mod`. It runs `bbr mod graph` but reports no
      BuildBuddy link, so a worker couldn't cite its module-resolution check.
- [ ] gaffer-private: give the Tana Operations stage (`stage.py`) a supported way to report the Lean
      CLI's wall time. The gaffer #1556 worker had to patch in a temporary timer to measure it.
