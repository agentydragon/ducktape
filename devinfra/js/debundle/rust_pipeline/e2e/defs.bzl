load("@rules_rust//rust:defs.bzl", "rust_test")

_RUNNER = "//devinfra/js/debundle/rust_pipeline:debundle-run"
_ANALYZER = "//devinfra/js/debundle/rust_pipeline:debundle_analyze"
_PROJECTOR = "//devinfra/js/debundle/rust_pipeline:debundle_project_analysis"

def debundle_e2e_test(name, source = None, deps = [], data = [], env = {}, saved_analysis_tools = False, srcs = [], **kwargs):
    """A `rust_test` over its source with the shared harness and runtime tools.

    `DEBUNDLE_TV_ORACLE` makes every gate evaluation in the test panic when
    translation validation disagrees with the realizability gate.

    Args:
      name: Test name and source stem.
      source: Rust source path, defaulting to `<name>.rs`.
      srcs: Additional Rust sources for modules in the test crate.
      deps: Extra crate dependencies beside the shared harness.
      data: Extra runtime files.
      env: Extra environment variables.
      saved_analysis_tools: Also stage the standalone analyzer and projector
        binaries that `debundle_e2e_support::{analyzer_path,projector_path}` read.
      **kwargs: Passed through to `rust_test`.
    """
    if saved_analysis_tools:
        data = data + [_ANALYZER, _PROJECTOR]
        env = dict({
            "DEBUNDLE_TEST_ANALYZER": "$(rlocationpath {})".format(_ANALYZER),
            "DEBUNDLE_TEST_PROJECTOR": "$(rlocationpath {})".format(_PROJECTOR),
        }, **env)
    source = source or name + ".rs"
    rust_test(
        name = name,
        srcs = [source] + srcs,
        crate_root = source,
        edition = "2024",
        data = ["//devinfra/js/debundle/rust_pipeline:debundle_e2e", _RUNNER] + data,
        deps = ["//devinfra/js/debundle/rust_pipeline/e2e:support"] + deps,
        env = dict({
            "DEBUNDLE_TEST_DEBUNDLER": "$(rlocationpath //devinfra/js/debundle/rust_pipeline:debundle_e2e)",
            "DEBUNDLE_TEST_RUNNER": "$(rlocationpath {})".format(_RUNNER),
            "DEBUNDLE_TV_ORACLE": "1",
        }, **env),
        **kwargs
    )

def debundle_graph_e2e_test(name, deps = [], **kwargs):
    """`debundle_e2e_test` plus `:graph_support` for tests that read typed graph reports.

    Tests naming `graph::` types also list `//devinfra/js/debundle/rust_pipeline/graph` in `deps`.
    """
    debundle_e2e_test(
        name = name,
        deps = ["//devinfra/js/debundle/rust_pipeline/e2e:graph_support"] + deps,
        **kwargs
    )
