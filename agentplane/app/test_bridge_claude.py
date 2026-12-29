"""Run the App bridge cases for the Claude harness."""

from __future__ import annotations

import pytest_bazel

from agentplane.app.bridge_test_cases import *  # noqa: F403

if __name__ == "__main__":
    pytest_bazel.main()
