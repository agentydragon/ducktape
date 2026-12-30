"""Visual suites for the Props frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite_for")
load(":vitest.bzl", "props_vitest_test")

props_visual_suite = ts_visual_suite_for(
    test_rule = props_vitest_test,
    title_prefix = "Props",
    tsconfig = "//props/frontend:tsconfig",
)
