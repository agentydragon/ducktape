"""Agentplane browser harnesses for Python and TypeScript visual tests."""

load("@bazel_skylib//rules:copy_file.bzl", "copy_file")
load("//devinfra/js:ts_library.bzl", "ts_library")
load("//devinfra/js:vite_script.bzl", "vite_script")
load("//testing/frontend_visual:py_visual_test.bzl", "py_visual_test")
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
    """Pair a Vitest spec with its own browser entry and the common HTML shell."""
    ts_library(
        name = suite + "_entry",
        srcs = srcs,
        tsconfig = "//agentplane/frontend:tsconfig",
        deps = deps,
    )
    agentplane_visual_bundle(
        name = suite + "_bundle",
        entry_point = suite + "_entry.js",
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

def agentplane_visual_test(
        name,
        src,
        title,
        shard_count = 1,
        test_deps = [],
        tags = [],
        bundle = "//agentplane/frontend/testing:visual_bundle",
        index = "//agentplane/frontend/testing:visual_index_html"):
    """Run one test file against the app's callable fixture harness."""
    py_visual_test(
        name = name,
        # Browser shards can exceed small's 60 seconds, including startup on loaded RBE workers.
        size = "medium",
        assets = [
            index,
            bundle + "_css",
        ],
        # Retain the published phone images' fractional device-pixel geometry.
        devtools_viewport = True,
        harness = bundle + "_js",
        shard_count = shard_count,
        tags = tags,
        args = ["-p", "agentplane.frontend.testing.visual_fixtures"],
        test_deps = test_deps + [
            "//agentplane/frontend/testing:app",
            "//agentplane/frontend/testing:visual_fixtures",
            "//agentplane/frontend/testing:visual_assertions",
            "//testing/frontend_visual:page_capture",
            "//testing/frontend_visual:viewports",
            "//testing/frontend_visual:capture",
            "@pypi//playwright",
            "@pypi//pytest",
            "@pypi//pytest_asyncio",
            "@pypi//pytest_bazel",
        ],
        test_module = native.package_name().replace("/", ".") + "." + src.removesuffix(".py"),
        test_srcs = [src],
        title = title,
    )
