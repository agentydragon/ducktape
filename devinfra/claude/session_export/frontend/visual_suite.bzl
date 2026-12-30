"""Visual suites for the Session Export frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite_for")
load(":vitest.bzl", "session_export_vitest_test")

session_export_visual_suite = ts_visual_suite_for(
    test_rule = session_export_vitest_test,
    title_prefix = "Claude session sync",
    tsconfig = "//devinfra/claude/session_export/frontend:tsconfig",
)
