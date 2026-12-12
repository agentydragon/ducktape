"""Vitest tests for the session archive."""

load("//devinfra/js:vitest.bzl", "vitest_test_for")

archive_vitest_test = vitest_test_for(
    config = "//ai_session_archive/frontend:vitest_config",
    tsconfig = "//ai_session_archive/frontend:tsconfig",
)
