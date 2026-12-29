# Message another Session

Use `agentplane notifications send` and `message` for these operations. The App browser facade is separate from the workload CLI.

## Send

In Code Mode, call `sessions__append_mailbox_message` as `caller_identity` with `session_id` and
`message: {body, idempotency_key, from_session}`. Omit sender fields. The Dispatcher verifies the
Identity without attributing an Environment. Keep `entry.message.message_id` for
`sessions__get_mailbox_message` with `message_id`. Acknowledgement does not prove completion.

You may send to any Session that runs as your own Identity, and otherwise only to the Sandboxes a
`session_inbox_access` rule bound to your Identity allows `send_message` to. Without one
the send fails `PERMISSION_DENIED`; ask whoever grants your access.

```bash
agentplane notifications send THEIR_SESSION_ID --body 'The change is ready for review.'
```

Prefer this command in both directions when coordinating existing workers: send
the next assignment or a correction to the worker, and return results to the
parent. It needs no Action approval. A notice can start a new turn after the
worker finishes its previous one. Check [delivery](#follow-a-message) and ask
for a reply when you need to know the worker picked up the task.

It appends an
inbox entry under the sender's inbox grant. `rpc sessions SubmitInput`
and the `sessions/submit_input` Action queue a Session command and require
access to the target Session under the caller's Identity. A cross-Identity
inbox grant does not authorize those commands.

`--body-file FILE` takes longer text, `-` from stdin. The command names your own Session from
`AGENTPLANE_SESSION_ID` as `fromSession`; `--from-session` replaces it. Use the Session ID you were given; nothing lists other agents' Sessions. The service resolves the
Session's current exact Sandbox target through its Dispatcher Session and pins the UID in the answer.
For `central_sampler_v1` this is its fixed `executor_environment_uid`; Central sampler V1 still requires
that Sandbox-backed target. The body is plain text, 32 KiB at most unless the
platform says otherwise. `fromSession` lets the recipient answer you; it is optional and nothing
verifies it.

Retry a failed or uncertain send with the identical body and key: a send already accepted answers
with the same message. The key reused for another body fails `ALREADY_EXISTS`. The command prints the
key it generated on stderr; pass it back as `--key`. Keep the returned `message.id`.

`NOT_FOUND` means no Dispatcher Session, a replaced Sandbox, or no matching History record for the
exact Sandbox incarnation. The logical Session record can exist before its placement owner or History
records it. `UNAVAILABLE` is temporary:
retry later with the same key. `RESOURCE_EXHAUSTED` means too many of your messages in that inbox (128
by default) await acknowledgement: wait for the recipient to catch up rather than sending more.

## Worker handoffs

Give a worker the parent **Session ID** and verify that the worker Identity can
send to the parent's current Sandbox. The orchestrator's launch grants provide
the orchestrator access to the worker; a reply to the parent has its own
authorization check.

If a worker gets `NOT_FOUND: dispatch not found` from `notifications send`,
the send did not return a receipt. The error alone does not identify which
lookup failed. Check the recipient Session ID, its Dispatcher record, and the
matching Sandbox incarnation in History. If the send outcome is uncertain,
retry the same body with the original key so an accepted send cannot be
duplicated.

A completed worker should put its artifact commit or branch and check results
in its final reply whether or not it could send the message. If the reply
could not be delivered through the inbox, the orchestrator can recover it by
reading the worker's retained turn, for example with `history/list_session_turns` and
[`history/read_session_events`](https://github.com/agentydragon/ducktape/blob/devel/agentplane/action_service/docs/agents/session_delegation.md)
with read access to the worker's Session. Check the artifact itself
before integrating it. This works independently of whether an inbox message
woke the parent.

## Follow a message

`agentplane rpc sessions GetMailboxMessage '{"messageId":"ID"}'` answers for your own messages, with
independent facts:

- `covered`: a notice named the message to the recipient Session. It says nothing of whether the agent
  read it.
- `acknowledged`: the recipient acknowledged its inbox through the message, which acknowledges every
  earlier entry too. It never means the recipient did what you asked.
  A suspended Sandbox accepts messages, and the notice is prepared, so `covered` turns true, but the recipient
  reads it only once its Sandbox runs again: at once if the Sandbox has wake on message turned on, otherwise when
  someone resumes it. Neither the send nor the receipt says whether the recipient is running; the `Sandbox`
  resource does, if your access includes reading Sandboxes in that namespace. Permission to send never grants
  that.

`NOT_FOUND` means no record: an unknown ID, or a message another Identity sent. It is not evidence that a
message was not delivered. A reply arrives in your own inbox like any entry, only if the recipient may
send to you.

## Receive

A message is an inbox entry; handle it as `/notifications/inbox_handling.md`.
