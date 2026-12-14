"""ssh Action presentation examples."""

import pytest
import pytest_bazel

from agentplane.app.frontend.actions.testing.action_presentation_cases import ActionExample, ActionPresentationCases

pytestmark = pytest.mark.asyncio(loop_scope="session")


class TestActionPresentations(ActionPresentationCases):
    examples = (
        ActionExample(
            "ssh",
            "list_targets",
            {},
            [
                {"user": "backup", "host": "archive.example.com", "available": True},
                {
                    "user": "build",
                    "host": "builder.example.com",
                    "available": False,
                    "error": {"message": "Configured SSH identity is unavailable."},
                },
            ],
            "backup@archive.example.com",
            compact_card_expands=False,
        ),
        ActionExample(
            "ssh",
            "exec",
            {
                "host": "archive.example.com",
                "user": "backup",
                "command": "bash -lc 'cd /srv/backups; ls -lh | tail -5; df -h /srv | tail -1'",
                "timeout_seconds": 30,
            },
            {
                "host": "archive.example.com",
                "user": "backup",
                "exit_code": 0,
                "stdout": "-rw-r--r-- 1 backup backup 1.5M Oct 12 03:00 daily.tar.zst\n",
                "stderr": "",
                "stdout_truncated": False,
                "stderr_truncated": False,
            },
            "daily.tar.zst",
            live_preview=(
                "shell-command-preview",
                {
                    "program": "bash -lc",
                    "shellText": "cd /srv/backups\nls -lh | tail -5\ndf -h /srv | tail -1\n",
                    "changed": True,
                },
                "ls -lh | tail -5",
            ),
        ),
    )


if __name__ == "__main__":
    pytest_bazel.main()
