"""Vitest tests for the Plaid Spend frontend."""

load("//devinfra/js:vitest.bzl", "vitest_test_for")

spend_vitest_test = vitest_test_for(
    config = "//dashboard/frontend/spend:vitest_config",
    tsconfig = "//dashboard/frontend/spend:tsconfig",
)
