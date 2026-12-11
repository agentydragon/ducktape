# Codex subagent message encryption

Codex CLI manages the subagent threads in its `multi_agent_v2` path. It decides
where a message goes and when the recipient runs. OpenAI Responses encrypts and
decrypts the model-generated message body. [Codex source, v0.174.0][dispatch]

1. Codex advertises `spawn_agent`, `send_message`, and `followup_task` as tools
   with `encrypted: true` on their `message` parameter. Responses returns
   ciphertext in that argument. The target stays readable for routing.
   [Tool definitions][tools] · [Spawn tool][spawn] · [OpenAI's implementation write-up][encryption-pr]
2. Codex forwards the ciphertext to the recipient's model request as an
   `agent_message` containing an `encrypted_content` part. Responses decrypts
   it for the recipient model. OpenAI's beta OpenAPI schema calls this
   “trusted model execution.” [Recipient input][recipient-input] · [OpenAPI schema][schema]
3. Codex emits a `subAgentActivity` event carrying the target thread and path.
   The terminal renders it as “Interacted with `/root/…`”. The encrypted body
   can travel through Codex's history as ciphertext. [Dispatch][dispatch] · [Terminal renderer][renderer] ·
   [History write][history]

## What changes with plaintext

A client-owned harness can keep the same worker threads and scheduling. It can
declare an ordinary string tool argument, read it locally, and put that text
into the recipient's context. The harness chooses the message role and preserves
sender metadata and any other context the recipient needs. Codex itself has
plaintext delivery paths, including Code Mode and collaboration function calls
that Responses explicitly marks with an empty `encrypted_function_args` list.
[Codex message handling][plaintext-handling] · [Plaintext marker][plaintext-marker]

HTTPS protects against passive network observers. Message encryption also
keeps the body opaque after TLS termination, including in the CLI's tool
arguments and any traces that record the encrypted exchange. A user who
trusts OpenAI with the content and wants to keep it out of proxy logs or
shared local traces gets a narrower set of readers. OpenAI still processes
the plaintext, and the recipient model can disclose it in its response.

For an operator who controls the CLI and wants to audit delegation, losing
access to the exact text is a cost. Plaintext lets the operator inspect,
transform, or route the message to a recipient that lacks OpenAI's encrypted
input support. The encrypted path leaves decryption under OpenAI's control.
The public implementation write-up describes how Codex avoids recording
plaintext task text and gives no product rationale for limiting operator
visibility.
[OpenAI's implementation write-up][encryption-pr] · [Plaintext support change][plaintext-pr]

The public sources establish which component encrypts and which component
decrypts. They leave the cipher, key management, and authenticated bindings
unspecified. In particular, the public schema exposes `author` and
`recipient` as caller-supplied fields. Successful decryption alone leaves
open whether Responses binds the ciphertext to a particular model, agent,
thread, or recipient, or checks freshness. The ciphertext gives the local
harness no documented proof of model authorship. [OpenAPI schema][schema] ·
[Codex documentation request][documentation-request]

The documented input is an encrypted tool-argument string. The implementation
write-up describes decryption into the receiving model's input. The public
sources give no evidence of activation-vector transfer or lower model token
usage. [OpenAI's implementation write-up][encryption-pr]

## Live comparison

On 2026-12-08, three streaming Responses calls through LiteLLM → CLIProxyAPI used
`gpt-6-luna` with `store: false`. The sending call declared a
`collaboration.send_message` tool with an encrypted `message` parameter and
asked the model to send a synthetic 26-character marker. Its returned
`arguments.message` was 164 characters and did not contain the marker.

Two fresh recipient requests used the same sender, recipient, and instructions
to copy the payload verbatim. One relayed the returned value in an
`encrypted_content` part. The other supplied the original marker in an
`input_text` part. Both returned the exact marker. Both reported 89 input
tokens and 16 output tokens. This single round trip measured delivery and
reported token usage for one short message. Provenance and replay checks
remain unverified.

### What the sending model saw

Two follow-up pairs on the same route used a custom
`comparison.send_message` function. Within each pair, the only request
change was adding `encrypted: true` to its `message` schema. The prompt
asked GPT-6 Luna to report the schema keywords it could see and how it
would write the argument, then send the supplied two-line text.

In all four calls, Luna reported seeing a string field with no other
visible keywords. It described passing the text as a normal JSON string.
In one encrypted call it said, “I see no other keywords or values for
that field.” Both plaintext calls returned their 40-character payloads
verbatim. Both encrypted calls returned opaque 184-character values.
A separate recipient request recovered one custom-tool payload verbatim,
including the newline and accents.

Two encrypted calls using Codex's `collaboration.send_message` tool drew
the same self-report, and a recipient recovered one of their payloads
verbatim. Responses rejected the plaintext version of that reserved
tool for this model. The exact comparison therefore used the custom
tool. These runs measure what one model reported seeing and what the API
returned. They leave the exact schema presented to the model unverified.

[dispatch]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/handlers/multi_agents_v2/message_tool.rs#L58-L102
[tools]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L210-L269
[spawn]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L677-L687
[encryption-pr]: https://github.com/openai/codex/pull/26210
[recipient-input]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/protocol/src/protocol.rs#L1076-L1103
[schema]: https://github.com/openai/openai-openapi/blob/c34b7dcf47150d32f412d14fd73a2ac9cb6b9419/openapi.yaml#L118081-L118147
[renderer]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tui/src/multi_agents.rs#L343-L367
[history]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/session/mod.rs#L5009-L5080
[plaintext-handling]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/handlers/multi_agents_v2.rs#L55-L68
[plaintext-marker]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/router.rs#L71-L88
[plaintext-pr]: https://github.com/openai/codex/pull/35845
[documentation-request]: https://github.com/openai/codex/issues/43893
