# Haiku canary acceptance

Staging offers Haiku through the central Sampler and LLM ingress as
`anthropic-api/ant-messages/claude-haiku-5-5`. The separate Haiku route grant
limits new ingress access to the `public-coder` Identity. Direct Sampler access
remains disabled. See the [rollout plan](../../plans/anthropic_messages_via_litellm.md).

## Before offering the route

- Verify that the running Sampler image accepts the new settings and the running
  LiteLLM config has the single-attempt policy. Check the rendered image pins as
  well as the running Deployments.
- Verify that the canary PolicySet and binding are effective in PolicyService,
  ingress is enforcing route grants, and the staging ingress key admits Haiku.
- Complete the provider check below only after Rai separately approves it. A
  successful render and loopback proxy tests do not establish Anthropic acceptance.

## Bounded provider check (approval required)

Use one disposable staging Environment acting as `public-coder`. Send at most four
streaming `POST /v1/messages` requests through its existing authenticated LLM ingress
route. Use the Haiku route above, `anthropic-version: 2023-06-01`,
`max_tokens: 512`, no client retries, and no tools.
Use adaptive thinking with `block_binding.prefix_mismatch_behavior: error`, top-level
effort `high`, and top-level ephemeral cache control with TTL `5m`. Keep these
settings and the beta bundle fixed from the first call:

```text
compact-2026-09-04,message-threads-2026-08-12,mid-conversation-output-config-2026-07-01,per-turn-control-2026-07-01,thinking-binding-controls-2026-08-01
```

1. **Create.** Use `thread: {type: create}`, a null diagnostics previous message ID,
   and a synthetic system prefix (224 repeats of
   `alder birch cedar dogwood elm fir ginkgo hemlock.` followed by a newline).
   Ask: “Remember the code alder-271. Compute 117^9 modulo 997 and answer briefly.”
   Require a completed stream with signed thinking and positive cache creation.
2. **Continue.** Send only “What code did I ask you to remember?” as the new user
   message. Omit system and tools and set both continuation and diagnostics to
   the message ID from call 1. Require recall and positive cache-read usage.
3. **Change effort and continue.** As in call 2, using its returned ID. Send an
   empty system control message with `output_config.effort: low` before the new
   user message, “Repeat the stored code once.” Require completion and a cache read.
4. **Replay.** Send the full conversation, appending “Return the code only,” with
   the original system prefix and the assistant content blocks exactly as received,
   including their thinking signatures. Omit `thread`; use call 3's ID for diagnostics.
   Require a complete response and correct recall.

Stop on the first error, missing acceptance signal, or request body above 16 KiB.
Do not repeat a failed call. Using 16,000 input tokens and 512 output tokens for
each call, with all input charged at the pinned 5-minute cache-write rate of
$0.125/M and output at $0.50/M, the estimate is $0.009024 total (round up to $0.01).
The request and output limits bound the proposed run; this is a price estimate,
not a provider-enforced spend cap.

This check observes real provider behavior through staging ingress. It does not
exercise Sampler delegation because the caller is an Environment. After enabling
the route, verify Session, step and attempt attribution on the first independently
authorized Sampler turn. A denied caller should produce no paid generation.
