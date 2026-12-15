import subprocess
from unittest.mock import patch

import pytest
import pytest_bazel

from devinfra.ci.release_lookup import main

TAG = "release/pkg/sha256-0123456789ab"
COMMAND = ["gh", "api", "--include", "--silent", "repos/owner/repo/releases/tags/release%2Fpkg%2Fsha256-0123456789ab"]


@pytest.mark.parametrize(
    ("status_line", "exit_code", "should_release"),
    [("HTTP/2.0 200 OK", 0, "false"), ("HTTP/2.0 404 Not Found", 1, "true")],
)
def test_confirmation_sets_publication_decision(
    status_line: str, exit_code: int, should_release: str, capsys: pytest.CaptureFixture[str]
) -> None:
    with patch("devinfra.ci.release_lookup.subprocess.run") as run:
        run.return_value = subprocess.CompletedProcess(COMMAND, exit_code, status_line + "\n", "")
        main(["--repository", "owner/repo", TAG])

    run.assert_called_once_with(COMMAND, capture_output=True, text=True, check=False, timeout=30)
    assert capsys.readouterr().out == should_release + "\n"


@pytest.mark.parametrize(
    ("status_line", "diagnostic"),
    [
        ("HTTP/2.0 403 Forbidden", "HTTP 403"),
        ("HTTP/2.0 429 Too Many Requests", "HTTP 429"),
        ("HTTP/2.0 503 Service Unavailable", "HTTP 503"),
        ("", "connection refused"),
        ("", "proxy error: HTTP 404"),
    ],
)
def test_lookup_failure_does_not_permit_publication(
    status_line: str, diagnostic: str, capsys: pytest.CaptureFixture[str]
) -> None:
    with patch("devinfra.ci.release_lookup.subprocess.run") as run:
        run.return_value = subprocess.CompletedProcess(COMMAND, 1, status_line, diagnostic)
        with pytest.raises(SystemExit, match="1"):
            main(["--repository", "owner/repo", TAG])

    output = capsys.readouterr()
    assert not output.out
    assert diagnostic in output.err


if __name__ == "__main__":
    pytest_bazel.main()
