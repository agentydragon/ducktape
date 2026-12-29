"""Agentplane browser harnesses for Playwright visual tests."""

load("@bazel_skylib//rules:copy_file.bzl", "copy_file")
load("//devinfra/js:ts_library.bzl", "ts_library")
load("//devinfra/js:vite_script.bzl", "vite_script")
load("//testing/frontend_visual:ts_visual_test.bzl", "ts_visual_test")
load(":vitest.bzl", "agentplane_vitest_test")

def agentplane_visual_bundle(name, entry_point, output_dir, deps):
    """Build the classic script and stylesheet loaded by the file:// harness page."""
    script = output_dir + "/bundle.js"
    stylesheet = output_dir + "/bundle.css"
    vite_script(
        name = name,
        testonly = True,
        srcs = deps,
        development = True,
        entry_point = entry_point,
        out = script,
        out_css = stylesheet,
    )

    # Single-file views for runfiles path expansion.
    native.filegroup(name = name + "_js", testonly = True, srcs = [script])
    native.filegroup(name = name + "_css", testonly = True, srcs = [stylesheet])

def agentplane_ts_visual_test(suite, title, srcs, deps):
    """Pair a Vitest spec with a browser fixture and the common HTML shell."""
    ts_library(
        name = suite + "_entry",
        srcs = srcs,
        tsconfig = "//agentplane/frontend:tsconfig",
        deps = deps,
    )
    entry = suite + ".fixture.js" if ".fixture." in srcs[0] else suite + "_entry.js"
    agentplane_visual_bundle(
        name = suite + "_bundle",
        entry_point = entry,
        output_dir = suite,
        deps = [":" + suite + "_entry"],
    )
    copy_file(
        name = suite + "_index",
        src = "//agentplane/frontend/testing:visual_index_html",
        out = suite + "/index.html",
    )
    ts_visual_test(
        name = "visual_" + suite + "_test",
        srcs = [suite + ".test.ts"],
        assets = [":" + suite + "_bundle_css", ":" + suite + "_bundle_js"],
        harness = ":" + suite + "_index",
        test_rule = agentplane_vitest_test,
        title = "Agentplane: " + title,
        deps = [":" + suite + "_entry"],
    )
