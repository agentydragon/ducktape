"""Agentplane browser harnesses for Playwright visual tests."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite")
load(":vitest.bzl", "agentplane_vitest_test")

def agentplane_ts_visual_test(suite, title, deps):
    """Pair a Vitest spec with a browser fixture and the common HTML shell."""
    ts_visual_suite(
        suite = suite,
        title = "Agentplane: " + title,
        test_rule = agentplane_vitest_test,
        tsconfig = "//agentplane/frontend:tsconfig",
        deps = deps,
    )
