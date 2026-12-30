"""Visual suites for the session archive."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite_for")
load(":vitest.bzl", "archive_vitest_test")

archive_visual_suite = ts_visual_suite_for(
    test_rule = archive_vitest_test,
    title_prefix = "Session archive",
    tsconfig = "//ai_session_archive/frontend:tsconfig",
)
