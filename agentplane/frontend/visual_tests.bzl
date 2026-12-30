"""Visual suites for the Agentplane frontend."""

load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_suite_for")
load(":vitest.bzl", "agentplane_vitest_test")

agentplane_ts_visual_test = ts_visual_suite_for(
    test_rule = agentplane_vitest_test,
    title_prefix = "Agentplane",
    tsconfig = "//agentplane/frontend:tsconfig",
)
