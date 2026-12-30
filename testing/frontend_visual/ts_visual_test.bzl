"""Run package-owned Vitest suites with the shared Chromium visual harness."""

load("@bazel_skylib//rules:copy_file.bzl", "copy_file")
load("//devinfra/js:ts_library.bzl", "ts_library")
load("//devinfra/js:vite_script.bzl", "vite_script")

def ts_visual_test(name, test_rule, srcs, harness, title, assets = [], deps = [], page_url = None, shard_count = 1, tags = [], **kwargs):
    """Supply an HTML entry point and its bundles to a configured vitest_test_for rule.

    `page_url` serves the entry point and the files beside it from that address, for a page that
    needs a web origin. The spec answers every other request with `page.route`. Without it the page
    opens from `file://`.
    """
    env = {
        "CHROME": "$(rlocationpath @chrome_headless_shell//:executable)",
        "DEJAVU": "$(rlocationpath @visual_fallback_fonts//:ttf/DejaVuSans.ttf)",
        "HARNESS_PATH": "$(rlocationpath %s)" % harness,
        "VISUAL_TITLE": title,
    }
    if page_url != None:
        env["PAGE_URL"] = page_url
    test_rule(
        name = name,
        srcs = srcs,
        copy_data_to_bin = False,
        data = [harness] + assets + [
            "//testing/frontend_visual:browser_assets",
            "@chrome_headless_shell//:executable",
            "@visual_fallback_fonts//:ttf/DejaVuSans.ttf",
        ],
        env = env,
        tags = ["visual"] + tags,
        shard_count = shard_count if shard_count > 1 else None,
        deps = deps + [
            "//testing/frontend_visual:visual_page",
            "//:node_modules/playwright",
            "//:node_modules/vitest",
        ],
        **kwargs
    )

def visual_bundle(name, entry_point, output_dir, deps):
    """Build the classic script and stylesheet that visual_index.html loads."""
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

def ts_visual_suite(suite, title, test_rule, tsconfig, deps, **kwargs):
    """Pair the spec `<suite>.test.ts` with its browser fixture `<suite>.fixture.ts[x]`.

    The fixture runs in Chromium and imports the stylesheets and components it mounts in `#app`.
    `deps` are the imports of both files; `kwargs` go to `ts_visual_test`.
    """
    ts_library(
        name = suite + "_fixture",
        testonly = True,
        srcs = native.glob([suite + ".fixture.ts*"], allow_empty = False),
        tsconfig = tsconfig,
        deps = deps,
    )
    visual_bundle(
        name = suite + "_bundle",
        entry_point = suite + ".fixture.js",
        output_dir = suite,
        deps = [":" + suite + "_fixture"],
    )
    copy_file(
        name = suite + "_index",
        testonly = True,
        src = "//testing/frontend_visual:visual_index_html",
        out = suite + "/index.html",
    )
    ts_visual_test(
        name = "visual_" + suite + "_test",
        srcs = [suite + ".test.ts"],
        assets = [":" + suite + "_bundle_css", ":" + suite + "_bundle_js"],
        harness = ":" + suite + "_index",
        test_rule = test_rule,
        title = title,
        deps = [":" + suite + "_fixture"],
        **kwargs
    )
