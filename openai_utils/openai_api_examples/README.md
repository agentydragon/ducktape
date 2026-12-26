# Stateless Responses API example

Run the combined text-continuation and function-call example from the repository root with `OPENAI_API_KEY` set:

```sh
python openai_utils/openai_api_examples/stateless_two_step_demo.py
```

The [script](stateless_two_step_demo.py) replays SDK-returned reasoning and function-call items with the next user input; it does not depend on `previous_response_id` or mutate those items. Forward reasoning items unchanged because the Responses API treats them as integrity-protected. See the [Responses API reference](https://platform.openai.com/docs/api-reference/responses).
