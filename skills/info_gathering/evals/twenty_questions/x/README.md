# Twenty Questions Framework Comparison

Compare how agent frameworks implement the [Twenty Questions eval](../twenty_questions.py).

## The game

The guesser asks yes/no questions and makes guesses. The simulator knows the secret and uses tools to answer, accept a guess, or report invalid input.

[variants.json](../variants.json) defines the domains, secrets and turn limits. For `wide`, the Python framework comparisons use `python_comparison_turn_limit` (40 turns since [#1016](https://github.com/agentydragon/ducktape/pull/1016)). The main runner, Rig and Genkit use `turn_limit` (25 turns). Compare timeout rates only for runs with the same budget.

The runners share the [simulator prompt](../sim.txt), [opening message](../first_user_message.txt) and [scratch note](../scratch_system_note.txt). Python uses the information-gathering skill in its guesser instructions. Rig and Genkit use inline instructions.

## Frameworks

| Framework         | Language | Directory          | Status                                                                                               |
| ----------------- | -------- | ------------------ | ---------------------------------------------------------------------------------------------------- |
| PydanticAI        | Python   | `pydantic_ai/`     | Structured tool calls with optional MCP scratch execution                                            |
| LangGraph         | Python   | <langgraph.md>     | Removed: `langchain-mcp-adapters` has no mcp-sdk >=2.0-compatible release (#5786); doc summarizes it |
| Agent Framework   | Python   | `agent_framework/` | Implemented                                                                                          |
| CrewAI            | Python   | <crewai.md>        | Removed: `crewai` has no mcp-sdk >=2.0-compatible release (#5786); doc summarizes it                 |
| OpenAI Agents SDK | Python   | `openai_agents/`   | Implemented                                                                                          |
| Rig               | Rust     | `rig/`             | Implemented                                                                                          |
| Genkit            | Go       | `genkit/`          | Implemented                                                                                          |

## Usage

```bash
# Run a specific implementation
bazel run //skills/info_gathering/evals/twenty_questions/x/pydantic_ai:twenty_questions_bin -- \
  --variant states --model gpt-4o-mini --api openai

# Compare results
bazel run //skills/info_gathering/evals/twenty_questions/x:compare_results_bin -- \
  --results-dir /tmp/twenty_questions_results
```

## Shared Python code

- [prompts.py](../prompts.py) loads the catalog and renders the prompts.
- [result_types.py](../result_types.py) defines the result and log formats.
- [shared/cli.py](shared/cli.py) stages the skill, starts the scratch server and saves results for PydanticAI and the OpenAI Agents SDK.
- [shared/game_record.py](shared/game_record.py) tracks turns and writes comparison transcripts.
- [docker_exec.py](../../../../eval_infra/docker_exec.py) provides the scratch container.
