# claude_codex_workers TODOs

The skill covers launching, monitoring, prompting, resuming and debriefing local Codex workers.
Remaining gaps:

- [ ] Decide model and effort per task, and how many Codex workers may run at once. `AGENTS.md` names
      GPT-6 Luna/Sol/Astra tiers, but the owner's Codex config defaults to `gpt-6.1-terra` `xhigh`, which
      both pilots used.
- [ ] gaffer-private: give the Tana Operations stage (`stage.py`) a supported way to report the Lean
      CLI's wall time. The gaffer #1556 worker had to patch in a temporary timer to measure it.
