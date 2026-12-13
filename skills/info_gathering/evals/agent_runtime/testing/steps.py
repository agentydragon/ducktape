"""Test helpers for driving agent steps until the model produces text."""

from skills.info_gathering.evals.agent_runtime.agent import Agent


async def run_until_text(agent: Agent) -> str:
    for _ in range(20):
        if messages := await agent.step():
            return "\n".join(messages)
    raise AssertionError("Agent did not produce text within 20 steps")
