"""Vitest tests for shared frontend utilities."""

load("//devinfra/js:vitest.bzl", "vitest_test_for")

util_vitest_test = vitest_test_for(
    config = "//util/frontend:vitest_config",
    tsconfig = "//util/frontend:tsconfig",
)
