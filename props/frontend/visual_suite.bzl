"""Visual suites for the Props frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite")
load(":vitest.bzl", "props_vitest_test")

def props_visual_suite(suite, title, deps, **kwargs):
    ts_visual_suite(
        suite = suite,
        title = "Props: " + title,
        test_rule = props_vitest_test,
        tsconfig = "//props/frontend:tsconfig",
        deps = deps,
        **kwargs
    )
