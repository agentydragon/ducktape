"""Visual suites for the session archive."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite")
load(":vitest.bzl", "archive_vitest_test")

def archive_visual_suite(suite, title, deps, **kwargs):
    ts_visual_suite(
        suite = suite,
        title = "Session archive: " + title,
        test_rule = archive_vitest_test,
        tsconfig = "//ai_session_archive/frontend:tsconfig",
        deps = deps,
        **kwargs
    )
