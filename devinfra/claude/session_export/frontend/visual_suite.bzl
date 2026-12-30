"""Visual suites for the Session Export frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite")
load(":vitest.bzl", "session_export_vitest_test")

def session_export_visual_suite(suite, title, deps):
    ts_visual_suite(
        suite = suite,
        title = "Claude session sync: " + title,
        test_rule = session_export_vitest_test,
        tsconfig = "//devinfra/claude/session_export/frontend:tsconfig",
        deps = deps,
    )
