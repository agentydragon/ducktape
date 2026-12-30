"""Visual suites for the Spend frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite_for")
load(":vitest.bzl", "spend_vitest_test")

spend_visual_suite = ts_visual_suite_for(
    # The pages fetch their data and read the query string.
    page_url = "https://spend.test/",
    test_rule = spend_vitest_test,
    title_prefix = "Spend",
    tsconfig = "//dashboard/frontend/spend:tsconfig",
)
