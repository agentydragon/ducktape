"""Register the Node tests of the `debundle` command."""

load("@aspect_rules_js//js:defs.bzl", "js_test")

def cli_test(name, src, fixtures = [], data = [], env = {}, **kwargs):
    """Run a test file with the command and the shared helpers.

    Args:
        name: The target name.
        src: The test file.
        fixtures: The directories under `fixtures/` that the test reads.
        data: Other runtime files.
        env: Other environment variables.
        **kwargs: Passed to `js_test`.
    """
    js_test(
        name = name,
        data = data + [
            ":test_support",
            "//devinfra/js/debundle",
            "//devinfra/js/debundle/native_js",
        ] + [
            file
            for fixture in fixtures
            for file in native.glob(["fixtures/{}/**".format(fixture)], allow_empty = False)
        ],
        entry_point = src,
        env = {
            "DEBUNDLE": "$(rootpath //devinfra/js/debundle:debundle)",
            "NATIVE_JS": "$(rootpath //devinfra/js/debundle/native_js:native_js)",
        } | env,
        **kwargs
    )
