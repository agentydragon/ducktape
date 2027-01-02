# Message another Session

A Sampler Session uses the direct Dispatcher tools in Code Mode. An Environment-hosted Session can use
`agentplane rpc sessions AppendMailboxMessage` and `agentplane message` from its shell.

## Send

Call `sessions__AppendMailboxMessage` without an execution profile so it runs as your Session's Identity.
Pass `session_id` and
`message: {body, idempotency_key, from_session}`. Omit sender fields. The Dispatcher verifies the
Identity without attributing an Environment. Keep `entry.message.message_id` for
`sessions__GetMailboxMessage` with `message_id`. Acknowledgement does not prove completion.

You may send to any Session that runs as your own Identity, and otherwise only to Sessions of the
Identities a Session grant bound to your Identity allows `send_inbox_message` to. Without one the send fails
`PERMISSION_DENIED`; ask whoever grants your access.

Write `message.json` with your own fresh `message.idempotencyKey` and save it before sending:

```json
{
  "sessionId": "THEIR_SESSION_ID",
  "message": {
    "body": "The change is ready for review.",
    "idempotencyKey": "FRESH_MESSAGE_KEY",
    "fromSession": "YOUR_SESSION_ID"
  }
}
```

```bash
agentplane rpc sessions AppendMailboxMessage @message.json
```

Use the direct tool or the CLI, as appropriate to your runtime, in both directions when coordinating existing workers: send
the next assignment or a correction to the worker, and return results to the
parent. It needs no Action approval. A notice can start a new turn after the
worker finishes its previous one. Check [delivery](#follow-a-message) and ask
for a reply when you need to know the worker picked up the task.

It appends an
inbox entry under the sender's inbox grant. `rpc sessions SubmitInput`
and `sessions__SubmitInput` queue a Session command and require access
to the target Session as your Identity. A cross-Identity inbox grant does
not authorize those commands.

Set `fromSession` explicitly if you want to give the recipient a reply address. Use the Session ID you were given; nothing lists other agents' Sessions. The Dispatcher resolves the
Session's current Environment and pins its UID in the response.
For `central_sampler_v1` this is its fixed `executor_environment_uid`; Central sampler V1 still requires
that Environment-backed target. The body is plain text, 32 KiB at most unless the
platform says otherwise. `fromSession` lets the recipient answer you; it is optional and nothing
verifies it.

Retry a failed or uncertain send with the identical body and key: a send already accepted answers
with the same message. The key reused for another body fails `ALREADY_EXISTS`. Recover with the original `message.json`, including the same saved key. Keep the returned
`.entry.message.messageId`.

`NOT_FOUND` means no Dispatcher Session, a replaced Environment, or no matching History record for the
exact Environment incarnation. The logical Session record can exist before its placement owner or History
records it. `UNAVAILABLE` is temporary:
retry later with the same key. `RESOURCE_EXHAUSTED` means too many of your messages in that inbox (128
by default) await acknowledgement: wait for the recipient to catch up rather than sending more.

## Worker handoffs

Give a worker the parent **Session ID** and verify that the worker Identity can send to the parent.
The orchestrator's launch grants provide access to the worker; a reply to the parent has its own
authorization check.

If a worker gets `NOT_FOUND: dispatch not found` from `AppendMailboxMessage`,
the send did not return a receipt. The error alone does not identify which
lookup failed. Check the recipient Session ID, its Dispatcher record, and the
matching Environment incarnation in History. If the send outcome is uncertain,
retry the same body with the original key so an accepted send cannot be
duplicated.

A completed worker should put its artifact commit or branch and check results
in its final reply whether or not it could send the message. If the reply
could not be delivered through the inbox, the orchestrator can recover it by
reading the worker's retained turn, for example with `history/ListSessionTurns` and
[`history/ReadSessionEvents`](https://github.com/agentydragon/ducktape/blob/devel/agentplane/action_service/docs/agents/session_delegation.md)
with read access to the worker's Session. Check the artifact itself
before integrating it. This works independently of whether an inbox message
woke the parent.

## Follow a message

Use `sessions__GetMailboxMessage` with `message_id` in Code Mode, or
`agentplane rpc sessions GetMailboxMessage '{"messageId":"ID"}'` from an Environment shell.
It answers for your own messages, with independent facts:

- `covered`: a notice named the message to the recipient Session. It says nothing of whether the agent
  read it.
- `acknowledged`: the recipient acknowledged its inbox through the message, which acknowledges every
  earlier entry too. It never means the recipient did what you asked.
  The Dispatcher can prepare a notice while the Environment is suspended, so `covered` can
  become true before the Session resumes. Automatic wake requires wake on send and cannot
  override a manual stop. To check whether the Environment is running, read its status if
  authorized. Permission to send a message does not grant this access.

`NOT_FOUND` means no record: an unknown ID, or a message another Identity sent. It is not evidence that a
message was not delivered. A reply arrives in your own inbox like any entry, only if the recipient may
send to you.

## Receive

A message is an inbox entry; handle it as `/notifications/inbox_handling.md`.
