"""Drive a containerized critic through the LLM proxy with scripted model responses."""

from __future__ import annotations

import pytest
import pytest_bazel
from hamcrest import all_of, assert_that
from sqlalchemy.orm import Session

from mcp_infra.testing.matchers import exited_successfully, stdout_contains
from openai_utils.testing.responses import PlayGen
from props.agents.critic.testing.mocks import CriticMock
from props.db.models import AgentRun, AgentRunStatus
from props.testing.models import DEFAULT_TEST_MODEL

# gazelle:include_dep //props/agents/testing:e2e_pytest_plugins
pytest_plugins = ("props.agents.testing.e2e_pytest_plugins",)


@pytest.fixture
def run_critic(e2e_stack, test_snapshot, all_files_scope, critic_image, synced_test_session: Session):
    async def run(mock: CriticMock) -> AgentRun:
        async with e2e_stack({DEFAULT_TEST_MODEL: mock}, images=[critic_image]) as stack:
            run_id = await stack.registry.run_critic(
                image=stack.resolved_images["critic"],
                example=all_files_scope,
                model=stack.model,
                wait_for_exit=True,
                timeout_seconds=120,
                parent_run_id=None,
                budget_usd=5.0,
            )
        critic = synced_test_session.get(AgentRun, run_id)
        assert critic is not None
        assert critic.critic_config().example.snapshot_slug == test_snapshot
        assert critic.status == AgentRunStatus.EXITED
        return critic

    return run


async def test_critic_zero_issues(run_critic):
    @CriticMock.mock()
    def mock(m: CriticMock) -> PlayGen:
        yield None
        yield m.submit(issues_count=0, summary="Reviewed code, no issues found")

    run = await run_critic(mock)
    assert len(run.reported_issues) == 0


async def test_critic_submit_with_issues(run_critic):
    @CriticMock.mock()
    def mock(m: CriticMock) -> PlayGen:
        yield None
        yield m.insert_issue("dead-import", "Unused import detected in subtract.py")
        yield m.insert_occurrence("dead-import", "subtract.py", start_line=1, end_line=1)
        yield m.submit(issues_count=1, summary="Found 1 dead code issue")

    run = await run_critic(mock)
    (issue,) = run.reported_issues
    assert issue.issue_id == "dead-import"
    assert "Unused import" in issue.rationale
    (occurrence,) = issue.occurrences
    (location,) = occurrence.locations
    assert location.file == "subtract.py"


async def test_python3_can_import_and_inspect_props(run_critic):
    """Agents must be able to read bundled source with Python introspection."""

    @CriticMock.mock()
    def mock(m: CriticMock) -> PlayGen:
        yield None

        result = yield from m.exec_roundtrip(
            ["python3", "-c", "import props; print('props_imported')"], timeout_ms=15000
        )
        assert_that(result, all_of(exited_successfully(), stdout_contains("props_imported")))

        result = yield from m.exec_roundtrip(
            [
                "python3",
                "-c",
                "import inspect, props.agents.runtime; print(bool(inspect.getsource(props.agents.runtime).strip()))",
            ],
            timeout_ms=15000,
        )
        assert_that(result, all_of(exited_successfully(), stdout_contains("True")))

        yield m.submit(issues_count=0, summary="Source inspection test complete")

    await run_critic(mock)


if __name__ == "__main__":
    pytest_bazel.main()
