"""Visual suites for the Spend frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite")
load(":vitest.bzl", "spend_vitest_test")

def spend_visual_suite(suite, title, deps, **kwargs):
    ts_visual_suite(
        suite = suite,
        title = "Spend: " + title,
        test_rule = spend_vitest_test,
        tsconfig = "//dashboard/frontend/spend:tsconfig",
        # The pages fetch their data and read the query string.
        page_url = "https://spend.test/",
        deps = deps,
        **kwargs
    )
