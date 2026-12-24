"""Check which local artifacts invalidate an ordinary module importer."""

load("@bazel_skylib//lib:unittest.bzl", "analysistest", "asserts")

def _module_inputs_test_impl(ctx):
    env = analysistest.begin(ctx)
    [compile] = [a for a in analysistest.target_actions(env) if a.mnemonic == "LeanCompile"]
    local = [f.basename for f in compile.inputs.to_list() if ".lean/" in f.short_path]
    asserts.true(env, "Evaluate.olean" in local)
    additional = sorted([name for name in local if not (name.endswith(".olean") or name.endswith(".setup.json"))])

    # Evaluate's public meta import re-exports Bundle IR. Edits to the private
    # meta dependency Plan or its runtime dependency ModuleOrder need only leave
    # their public interfaces unchanged for this action to stay cached.
    asserts.equals(env, ["Bundle.ir", "Bundle.ir.sig"], additional)
    return analysistest.end(env)

module_inputs_test = analysistest.make(_module_inputs_test_impl)

def _module_excludes_inputs_test_impl(ctx):
    env = analysistest.begin(ctx)
    [compile] = [a for a in analysistest.target_actions(env) if a.mnemonic == "LeanCompile"]
    local = [f.basename for f in compile.inputs.to_list() if ".lean/" in f.short_path]

    present = [name for name in ctx.attr.excluded if name in local]
    asserts.equals(env, [], present)
    missing = [name for name in ctx.attr.included if name not in local]
    asserts.equals(env, [], missing)
    return analysistest.end(env)

module_excludes_inputs_test = analysistest.make(
    _module_excludes_inputs_test_impl,
    attrs = {"excluded": attr.string_list(), "included": attr.string_list()},
)
