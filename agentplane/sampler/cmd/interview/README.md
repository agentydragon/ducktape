# Interview a sampler attempt

Ask one question at the input boundary of one historical Responses or Responses Lite sampling attempt.
The selected attempt's **output is absent**. To ask about a particular decision, select a later input
that already contains the decision. An answer is a retrospective explanation to compare with the
record, not evidence of the original model's internal state.

The sampler saves a full request recipe before transport can replace a prefix with a continuation.
The command renders that recipe from a read-only database snapshot, including instructions, tool
definitions, opaque items and ordered inputs, then appends one user message introducing the interview
and the question. It sends one full HTTPS request to the original LLM ingress route, including for
routes that can optimize subsequent calls over a WebSocket. It rejects missing content, external
continuations, unsupported headers and route mismatches. It never runs tools or writes to the Session.

## Investigate an unexpected action

1. **Trace the whole Session first.** Identify the specific choice to explain. For shell tools,
   count each resolved executor `process/start` once. Keep filters and line ranges. A wrapper,
   a later process read and another copy of the output in History can all describe one command.
2. **Compare what was available at each step.** Match the dispatch call ID to the result in the
   retained provider inputs. Order these by `sampler_provider_attempt.request_position`, not
   intent UUID. For a repeated lookup, compare the first input with the result to the inputs
   immediately before and after the repeat. Include the recipe's prefix, the full context
   chain in order and the suffix. Check the item count, then look for the original content ID,
   call ID and the relevant text independently: the same text can return under a new ID.
   Account for truncation and missing items. Treat opaque compaction items as unknown.
3. **Pick the boundary that answers the question.** To ask why a command was issued, select
   the first attempt containing the command and its result. Verify the final call ID, model,
   input count and relevant instructions. A later attempt may include corrections or outcomes
   that bias the answer. If the original input can't be restored, report that limitation.
4. **Ask once, without suggesting a cause.** Put just the question in the question file. For
   example: “Earlier you searched this guide for ‘action’. You then requested lines 11–24.
   Why did you make the second request? Did any instruction influence that choice? If so,
   which one?” The command supplies the interview introduction. Use the [isolated run](#run-once)
   below only with authorization to read the source and send the request to that model.
5. **Test the answer against the record.** Check any cited instruction and compare the relevant
   outputs directly. Record observations, the agent's explanation, competing explanations and
   what remains unknown. Keep raw inputs and identifiers in restricted investigation notes.

See [two apparent guide rereads](../../../x/feedback/guide_interviews.md) for an example of why
the immediate tool sequence and the longer Session history can support different conclusions.

## Run once

Build `//agentplane/sampler/cmd/interview:image` and run the reviewed digest as a single Job
(`restartPolicy: Never`, `backoffLimit: 0`). The Job needs its own authorized workload SVID,
a read-only sampler database connection, read-only question and certificate mounts, and a restricted
writable volume for the answer. The selector flags check consistency; they do not grant access.
Confirm the model route still maps to the intended upstream before running. The stored route name
cannot pin a provider's model revision.

```sh
sampler-interview \
  --session-id "$SESSION_ID" --owner-key "$OWNER_KEY" --attempt-id "$ATTEMPT_ID" \
  --model "$PROVIDER_MODEL" --ingress "$INGRESS_ORIGIN" --timeout 10m \
  --database-url-file /input/database-url --question-file /input/question.txt \
  --ca-file /tls/ca.crt --cert-file /tls/tls.crt --key-file /tls/tls.key \
  --answer-file /result/answer.txt
```

Use the provider attempt's intent UUID, the Session's account UID or service SPIFFE ID, and the
HTTPS ingress origin without a trailing slash. The command authenticates as the interview workload.
The original request's provider storage and cache settings still apply. Protect the answer like
the source context. Read it only after exit zero; the file must not already exist. A failed run
may have reached inference. For another question, start again from the original attempt with a new
answer path.
