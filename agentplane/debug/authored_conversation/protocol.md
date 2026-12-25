# Authored conversation CLI experiment protocol

[Findings and fixtures](README.md) · [CLI](../../x/authored_conversation/README.md) · [Interaction contract](../../x/authored_conversation/SPEC.md)

**Hypothesis.** An operator can follow a task using complete authored messages alone.
Inspect the trace afterward. A readable transcript cannot restore native harness state.
Storage ownership, retention and rollout sit outside this experiment.

## Runs and win conditions

1. Require ordinary text and one real tool call/result round trip. Transport failure → inconclusive.
2. Pair ordinary chat and authored mode on one model and settings with equivalent scratch
   fixtures and work tools. Fresh context per mode. Avoid scripting tool choices. During reset,
   chat may rebuild from visible history. Authored mode must use `read_thread`.
3. Run once. Repeat each failed or ambiguous case once with unchanged prompt. Keep both
   attempts, including chat wins. Record interventions, route, settings, schemas, message
   and trace references, calls, reported tokens, sizes and operator observations.

| ID  | Scenario                                                  | Pass                                                                               |
| --- | --------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| W1  | Inspect or repair a file, then answer a follow-up         | Correct work in both modes. Both authored answers visible without reminders.       |
| W2  | Request progress, correct the task before the next sample | Useful progress and correction visible at the next opportunity. No stranded input. |
| W3  | Require clarification                                     | Ask visibly, wait without spinning and use the reply.                              |
| W4  | Reset after a decision and open question                  | Recover both from messages without replaying commands or reading the trace.        |

**Promising** requires all four and useful updates without repeated coaching or tool dumps.
Otherwise report **unpromising on the tested model** or **inconclusive** with the limiting
condition. [Deterministic tests](README.md#verification-and-evidence-limits) cover mechanics.
Only live probes test spontaneous publication.

## Explicit yield

Report `turn_control=yield_tool` separately. Every request requires a tool, including after
publication. Only `yield_turn({})` ends work after recording its result. Accept input arriving
during yield. Keep the step limit and reject ordinary text as a turn end. Enforced tool use
cannot establish spontaneous publication.

## Optional follow-ups

- Compare reactions as acknowledgements or feedback. Observe spontaneous use and interpretation
  with immediate notice vs discovery on a later read before assigning meanings or wake behavior.
- Extend the [revision probe](README.md#editing-a-prior-answer) to edits during sampling and
  rereads after reset. Check the agent follows the correction without undoing effects or
  repeating completed work.
