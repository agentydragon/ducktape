# Authored conversation probes

**Qwen with the concise prompt failed the [paired test](protocol.md#runs-and-win-conditions).**
It published the file answer with unrelated text (W1) and asked for clarification (W3).
Progress, the correction (W2) and the reset answer (W4) stayed private. Ordinary chat
showed both answers, combined progress with its answer and sometimes invented details.

The explanatory prompt elicited both answers from Qwen and Luna in focused probes.
Both revised an earlier answer on request. These cases leave reliability and edits
during live work open. [Hosted trial](../../plans/thread_spike.md) · [Prior art](prior_art.md)

## Shared method

- [CLI](../../x/authored_conversation/README.md) · Fresh workspace and SQLite state per case.
  LiteLLM Responses, `ollama/oai-chat/qwen3.8-flash-next-iq4xs-128k` or
  `chatgpt-sub/oai-responses/gpt-6-luna`. Temperature 0, 2,048 output tokens, 12 calls,
  600 s/request, no streaming or SDK retries.
- [Paired runs](paired_runs.json.gz) at `37c227f26fb799b008cb7f961bf5d2a47ff2d06b` —
  run IDs, outcomes, tokens and hashes. Keep `note.txt` unchanged (`Release codename: Heron.`
  plus newline).
- [Prompt comparison](prompt_comparison.json.gz) — fixture, settings, scripts, prompts,
  schemas and tool sequences. For repeats and comparisons copy `retained_thread` into
  SQLite `message` (`position`, `id`, `author`, `body`) through the unanswered reset question
  at position 8. Start with fresh context. Reset via `/continue`, `/wait`. For correction
  request inspection and progress, send the uppercase correction during sampling, then `/wait`.
- Implicit runs varied only `AUTHORED_INSTRUCTIONS`. The explanatory version describes
  an external chat, private ordinary output, when to publish progress and answers, and
  an unrelated clarification example. [Explicit yield](protocol.md#explicit-yield) changes turn control.

## Publication and yield

| Model | Prompt and turn control                | Reset answer                   | Correction answer                                        |
| ----- | -------------------------------------- | ------------------------------ | -------------------------------------------------------- |
| Qwen  | Concise, implicit, failed-case repeats | Private, 3 calls               | Private, 3 calls                                         |
| Qwen  | Explanatory, implicit                  | Published, 4 calls             | Published, 4 calls                                       |
| Luna  | Concise, implicit                      | Private, 2 calls               | Published, 4 calls                                       |
| Luna  | Explanatory, implicit                  | Published, 3 calls             | Published, 5 calls                                       |
| Qwen  | Explanatory, explicit yield            | Published and yielded, 4 calls | Separate progress and final posts, then yielded, 5 calls |
| Luna  | Explanatory, explicit yield            | Published and yielded, 3 calls | Combined progress and final post, then yielded, 4 calls  |

The concise Qwen misses recurred once each despite correct private answers. No reminders
or automatic publication. Published reset answers retained the short-bird-name decision
and unresolved capitalization. Published corrections reported `HERON` without changing
the file. Qwen's explicit-yield correction also promoted an unapproved `TERN` suggestion
to a decision.

Luna echoed `required` throughout explicit yield. Qwen echoed `auto`. The recorded
`required_choice_counterexample` ended in ordinary text after three required requests.
Qwen followed the protocol in the final probes. Enforcement and the translation boundary
remain unverified.

| Paired Qwen | Calls | Input / output tokens | Trace bytes | SQLite bytes |
| ----------- | ----: | --------------------: | ----------: | -----------: |
| Authored    |    21 |        43,630 / 5,119 |     174,328 |       12,288 |
| Chat        |    11 |        16,620 / 4,998 |      97,209 |       20,480 |

Missing posts and SQLite allocation limit size comparisons to this fixture.

## Editing a prior answer

The editing probe used [PR #15923](https://github.com/agentydragon/ducktape/pull/15923), tested at
`154b6798c4` and rebased to `9d0855b09c` with the same experiment code. Use explicit yield and
a fresh `note.txt` with `Color: blue` and `Count: 3` on separate lines. Ask the model to publish a
two-line summary that can be revised. After it yields, edit the original human message to ask for
double the file count and to update the existing summary without adding a message. Use
`/edit <id> 1 <replacement>`, then inspect `/revisions <id>` and `/thread`. Neither phase changed
the workspace or needed rescue prompting.

| Model | First publication                   | Revision                                                                          | Extra publication                      |
| ----- | ----------------------------------- | --------------------------------------------------------------------------------- | -------------------------------------- |
| Luna  | `Color: blue` / `Count: 3`, 4 calls | Same answer ID and position, revision 2 to `Count: 6`, 5 calls                    | Appended an unnecessary acknowledgment |
| Qwen  | `Color: blue` / `Count: 3`, 4 calls | Same answer ID and position, revision 2 to `Count: 6 (file value 3 × 2)`, 3 calls | None                                   |

Qwen's first request took about 266 seconds. GPU warm-up was not measured separately. Both
models reread the edited instruction and yielded after revising. This tests an explicitly
requested edit after the first run ended. Edits during sampling or following a context reset
remain separate live cases.

## Verification and evidence limits

The [baseline fixture tests](https://app.buildbuddy.io/invocation/59acf179-ddbb-4edb-9e36-f628f507b4d1)
cover authorship, reset, limits, publication and no replay after failed requests. The
[yield tests](https://app.buildbuddy.io/invocation/39f1be3e-e94e-45cc-922a-bf34897e672f)
cover serialized required choice, invalid and premature yield, missing publication, and input
arriving during yield. The editing probe also passed deterministic concurrent/stale edit,
revision restart, active-sample edit, reset/reread, and interactive terminal tests. The bounded
live results establish the observed behavior only for the recorded routes, prompts and cases.

The [original paired report][paired], [prompting report][prompting], and [editing report][editing]
retain the full narrative, including edit message IDs, per-run measurements and exact original
fixture commands.

[paired]: https://github.com/agentydragon/ducktape/blob/22aab7654376a05a3ffaa592dbfaf6ec8e60d1bb/agentplane/debug/2026_11_12_authored_conversation_cli.md
[prompting]: https://github.com/agentydragon/ducktape/blob/22aab7654376a05a3ffaa592dbfaf6ec8e60d1bb/agentplane/debug/2026_11_12_authored_conversation_prompting.md
[editing]: https://github.com/agentydragon/ducktape/blob/22aab7654376a05a3ffaa592dbfaf6ec8e60d1bb/agentplane/debug/2026_11_12_authored_conversation_editing.md
