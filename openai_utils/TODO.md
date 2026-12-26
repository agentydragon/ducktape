# openai_utils TODO

Verify nullable Responses input items against the exact `llama.cpp` revision used by local callers before changing the types in [`model.py`](model.py). The [current upstream adapter](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/server-chat.cpp) is a source lead, not a version pin; no failing local request has been captured.

- `FunctionCallItem.arguments=None` serializes as `null`; the current adapter only recognizes a `function_call` item with string `arguments`.
- `AssistantMessage.content=None` is converted to an empty content array by the current adapter; the caller-visible effect is unverified.
- `ReasoningItem.content` defaults to an empty list, which the current adapter rejects for reasoning items. Check whether a supported caller can send that default.
- Input models preserve extra fields with `extra="allow"`. Check the exact consumer before assuming unknown fields are rejected or harmless.
