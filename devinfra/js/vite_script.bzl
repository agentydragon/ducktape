"""Macro for bundling one classic browser script with Vite, using <vite_script.config.mjs>.

For pages and workers that cannot load ES modules or further files, such as a visual-test harness
opened from `file://`. An app that a server serves uses <vite_bundle.bzl>.
"""

load("@npm_ducktape//:vite/package_json.bzl", vite_bin = "bin")

def vite_script(name, srcs, entry_point, out, out_css = None, development = False, testonly = False, visibility = None):
    """Bundle an entry module and everything it imports into one IIFE script.

    Args:
        name: Target name.
        srcs: The library with the entry module.
        entry_point: Compiled entry module, such as `harness/harness.js`.
        out: Script to write.
        out_css: Stylesheet to write, beside `out`. Required when the entry imports CSS.
        development: Leave the script unminified and use the development build of React, which test
            helpers such as `act` need.
        testonly: Whether only tests may use the outputs.
        visibility: Visibility of the outputs.
    """
    out_dir, _, script = out.rpartition("/")
    env = {
        "NODE_ENV": "development" if development else "production",
        "VITE_SCRIPT_ENTRY": entry_point,
        "VITE_SCRIPT_JS": script,
    }
    if out_css:
        css_dir, _, stylesheet = out_css.rpartition("/")
        if css_dir != out_dir:
            fail("vite_script writes out_css beside out, got %s and %s" % (out_css, out))
        env["VITE_SCRIPT_CSS"] = stylesheet
    vite_bin.vite(
        name = name,
        testonly = testonly,
        srcs = srcs + [Label("//devinfra/js:vite_script_config")],
        outs = [out] + ([out_css] if out_css else []),
        args = [
            "build",
            "--config",
            "../" * len(native.package_name().split("/")) + "devinfra/js/vite_script.config.mjs",
            # The default bundles the config and writes the result beside it.
            "--configLoader",
            "native",
            "--outDir",
            out_dir or ".",
        ],
        chdir = native.package_name(),
        env = env,
        visibility = visibility,
    )
