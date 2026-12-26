"""Register the Node tests of the `debundle` command."""

load("@aspect_rules_js//js:defs.bzl", "js_test")

def cli_test(src, name = None, fixtures = [], data = [], env = {}, **kwargs):
    """Run a test file with the command, the shared helpers and its fixtures.

    A test gets the fixture directory that shares its name. `corpus_<group>_test`
    gets every `<group>_*` fixture.

    Args:
        src: The test file. It names the target unless `name` does.
        name: The target name, for a file that several targets run.
        fixtures: Other directories under `fixtures/` that the test reads.
        data: Other runtime files.
        env: Other environment variables.
        **kwargs: Passed to `js_test`.
    """
    stem = src.split("/")[-1].removesuffix(".mjs")
    case = stem.removesuffix("_test")
    if case.startswith("corpus_"):
        case = case.removeprefix("corpus_") + "*"
    js_test(
        name = name or stem,
        data = data + [
            ":test_support",
            "//devinfra/js/debundle",
            "//devinfra/js/debundle/native_js",
        ] + native.glob(
            ["fixtures/{}/**".format(case), "fixtures/cli/{}/**".format(case)],
            allow_empty = True,
        ) + (native.glob(["fixtures/{}/**".format(fixture) for fixture in fixtures], allow_empty = False) if fixtures else []),
        entry_point = src,
        env = {
            "DEBUNDLE": "$(rootpath //devinfra/js/debundle:debundle)",
            "NATIVE_JS": "$(rootpath //devinfra/js/debundle/native_js:native_js)",
        } | env,
        **kwargs
    )
