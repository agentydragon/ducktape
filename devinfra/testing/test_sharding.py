import pytest
import pytest_bazel

# gazelle:include_dep //devinfra/testing:sharding

pytest_plugins = ["pytester"]


@pytest.mark.parametrize("bazel_filter", [False, True])
def test_a_filter_matching_nothing_fails(
    pytester: pytest.Pytester, monkeypatch: pytest.MonkeyPatch, bazel_filter: bool
) -> None:
    pytester.makepyfile("def test_example(): pass")
    if bazel_filter:
        monkeypatch.setenv("TESTBRIDGE_TEST_ONLY", "no_such_test")
        filter_args = ("-m", "no_such_marker")
    else:
        filter_args = ("-k", "no_such_test")

    result = pytester.inline_run("-p", "devinfra.testing.sharding", *filter_args)

    assert result.ret == pytest.ExitCode.USAGE_ERROR


def test_passes_a_shard_that_was_assigned_no_cases(pytester: pytest.Pytester) -> None:
    pytester.makepyfile("def test_example(): pass")
    pytester.makeconftest(
        """
        import pytest

        def pytest_sessionfinish(session):
            # pytest-bazel has already assigned the matching case to another shard.
            if session.exitstatus == pytest.ExitCode.NO_TESTS_COLLECTED:
                session.exitstatus = pytest.ExitCode.OK
        """
    )

    result = pytester.inline_run("-p", "devinfra.testing.sharding", "-k", "test_case_on_another_shard")

    assert result.ret == pytest.ExitCode.OK


if __name__ == "__main__":
    pytest_bazel.main()
