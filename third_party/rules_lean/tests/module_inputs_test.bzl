"""Check which local artifacts invalidate an ordinary Lean module importer."""

load("@bazel_skylib//lib:unittest.bzl", "analysistest", "asserts")

def _module_inputs_test_impl(ctx):
    env = analysistest.begin(ctx)
    [compile] = [a for a in analysistest.target_actions(env) if a.mnemonic == "LeanCompile"]
    local = [f.basename for f in compile.inputs.to_list() if ".lean/" in f.short_path]

    present = [name for name in ctx.attr.excluded if name in local]
    asserts.equals(env, [], present)
    missing = [name for name in ctx.attr.included if name not in local]
    asserts.equals(env, [], missing)
    if ctx.attr.expected_extra_inputs:
        extra = [name for name in local if not (name.endswith(".olean") or name.endswith(".setup.json"))]
        asserts.equals(env, sorted(ctx.attr.expected_extra_inputs), sorted(extra))
    return analysistest.end(env)

module_inputs_test = analysistest.make(
    _module_inputs_test_impl,
    attrs = {
        "excluded": attr.string_list(),
        "expected_extra_inputs": attr.string_list(),
        "included": attr.string_list(),
    },
)
