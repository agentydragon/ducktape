"""Run package-owned Vitest suites with the shared Chromium visual harness."""

load("@bazel_skylib//rules:copy_file.bzl", "copy_file")
load("//devinfra/js:ts_library.bzl", "ts_library")
load("//devinfra/js:vite_script.bzl", "vite_script")

def ts_visual_test(name, test_rule, srcs, harness, title, assets = [], deps = [], page_url = None, shard_count = 1, tags = [], publishes_screenshots = True, **kwargs):
    """Supply an HTML entry point and its bundles to a configured vitest_test_for rule.

    `page_url` serves the entry point and the files beside it from that address, for a page that
    needs a web origin. The spec answers every other request with `page.route`. Without it the page
    opens from `file://`.

    Set `publishes_screenshots = False` for a suite that captures nothing for review. The determinism
    sweep fails on a `visual` target without screenshots.
    """
    env = {
        "CHROME": "$(rlocationpath @chrome_headless_shell//:executable)",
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
        ],
        env = env,
        tags = (["visual"] if publishes_screenshots else []) + tags,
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
    fixture = suite + "_fixture"
    ts_library(
        name = fixture,
        testonly = True,
        srcs = native.glob([suite + ".fixture.ts*"], allow_empty = False),
        tsconfig = tsconfig,
        deps = deps,
    )
    visual_suite(
        suite = suite,
        title = title,
        test_rule = test_rule,
        entry_point = suite + ".fixture.js",
        fixture_deps = [":" + fixture],
        spec_deps = [":" + fixture],
        **kwargs
    )

def ts_visual_suite_for(title_prefix, test_rule, tsconfig, **defaults):
    """Return a ts_visual_suite macro bound to a frontend's title prefix, test rule and tsconfig label.

    `defaults` are `ts_visual_suite` arguments that a suite can override.
    """

    def configured_suite(suite, title, deps, **kwargs):
        ts_visual_suite(
            suite = suite,
            title = title_prefix + ": " + title,
            test_rule = test_rule,
            tsconfig = tsconfig,
            deps = deps,
            **(defaults | kwargs)
        )

    return configured_suite

def visual_suite(suite, title, test_rule, entry_point, fixture_deps, spec_deps = [], **kwargs):
    """Pair the spec `<suite>.test.ts` with a browser fixture that `ts_visual_suite` can't compile, such as `.jsx` or generated code.

    `entry_point` is the fixture's JavaScript, which `fixture_deps` provide with its imports. `spec_deps` are the
    spec's own imports; `kwargs` go to `ts_visual_test`.
    """
    visual_bundle(
        name = suite + "_bundle",
        entry_point = entry_point,
        output_dir = suite,
        deps = fixture_deps,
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
        deps = spec_deps,
        **kwargs
    )
