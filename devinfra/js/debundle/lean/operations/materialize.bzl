"""Materialize a Lean Operations module tree from an authored selector spec."""

load("@bazel_skylib//lib:paths.bzl", "paths")

def _entry_path(ctx):
    if ctx.file.entry:
        if ctx.attr.source_tree or ctx.attr.entry_path:
            fail("entry cannot be combined with source_tree or entry_path")
        return ctx.file.entry.path
    if not ctx.attr.source_tree or not ctx.attr.entry_path:
        fail("pass entry, or both source_tree and entry_path")
    trees = [file for file in ctx.files.source_tree if file.is_directory]
    if len(trees) != 1:
        fail("source_tree must supply one directory artifact")
    return paths.join(trees[0].path, _relative_path(ctx.attr.entry_path))

def _relative_path(path):
    if paths.is_absolute(path) or ".." in path.split("/"):
        fail("expected a relative path within the input tree, got {!r}".format(path))
    return path

def _lean_debundle_impl(ctx):
    entry = _entry_path(ctx)
    if ctx.file.modules_tree:
        if ctx.attr.modules or ctx.attr.modules_root:
            fail("modules_tree cannot be combined with modules or modules_root")
        if not ctx.file.modules_tree.is_directory:
            fail("modules_tree must supply a directory artifact")
        modules = ctx.file.modules_tree.path
    else:
        if not ctx.attr.modules_root:
            fail("pass modules_tree, or modules and modules_root")
        modules = paths.join(ctx.label.workspace_root, ctx.label.package, _relative_path(ctx.attr.modules_root))
    tree = ctx.actions.declare_directory(ctx.label.name)
    operations = ctx.attr._operations[DefaultInfo].files_to_run
    args = ctx.actions.args()
    args.add("--operations", operations.executable)
    args.add("--entry", entry)
    args.add("--config", ctx.file.spec_config)
    args.add("--modules-root", modules)
    args.add("--out", tree.path)
    args.add("--report", ctx.outputs.report)
    args.add("--renames", "on" if ctx.attr.rename_members else "off")
    if ctx.file.deployment:
        args.add("--deployment", ctx.file.deployment)
    if ctx.attr.frame_map:
        args.add("--frame-map")
    if ctx.attr.placement_only:
        args.add("--placement-only")
    if ctx.attr.keep_going:
        args.add("--keep-going")
    if ctx.file.source_aliases:
        args.add("--source-aliases", ctx.file.source_aliases)
    for chunk, path in sorted(ctx.attr.chunk_modules.items()):
        args.add_all(["--chunk", chunk, _relative_path(path)])
    args.add_all(ctx.attr.host_promises, before_each = "--host-promise")
    ctx.actions.run(
        executable = ctx.attr._driver[DefaultInfo].files_to_run,
        arguments = [args],
        # Match the CLI launcher and avoid stalls in transparent huge page compaction.
        env = {"MIMALLOC_ALLOW_THP": "0"},
        inputs = depset(ctx.files.deployment + ctx.files.srcs + ctx.files.source_tree + ctx.files.entry + ctx.files.source_aliases + ctx.files.modules + ctx.files.modules_tree + [ctx.file.spec_config]),
        tools = [operations],
        outputs = [tree, ctx.outputs.report],
        mnemonic = "LeanDebundle",
        progress_message = "Checking and materializing %{label}",
    )
    return [
        DefaultInfo(files = depset([tree]), runfiles = ctx.runfiles(files = [tree])),
        OutputGroupInfo(report = depset([ctx.outputs.report])),
    ]

lean_debundle = rule(
    implementation = _lean_debundle_impl,
    doc = """Run Operations on an authored spec and expose the checked JavaScript tree.

For ordinary sources, set `entry` and include its source graph in `srcs`.
For a generated bundle, set `source_tree` and an `entry_path` within it.
Pass module files and their package-relative modules_root, or a generated modules_tree directory.
The `report` output group contains the verdict JSON. By default, publication
requires exact CoreJS equivalence and normal startup in the model. Use
`placement_only = True` for materializing a layout under investigation.
""",
    attrs = {
        "chunk_modules": attr.string_dict(mandatory = True, doc = "Authored chunk IDs mapped to paths relative to the entry's directory."),
        "deployment": attr.label(allow_single_file = [".json"], doc = "Optional captured startup deployment accepted by the Operations CLI."),
        "entry": attr.label(allow_single_file = True, doc = "Entry file for a graph declared in srcs."),
        "entry_path": attr.string(doc = "Entry path relative to source_tree."),
        "frame_map": attr.bool(doc = "Include checked constructor locations and artifact digests in the verdict."),
        "host_promises": attr.string_list(doc = "Deployment host promises accepted by Operations."),
        "keep_going": attr.bool(doc = "Publish the accepted moves when Operations reports partial success."),
        "modules": attr.label_list(allow_files = [".yaml", ".yml"], doc = "Authored module YAML files."),
        "modules_root": attr.string(doc = "Directory containing modules, relative to this BUILD package."),
        "modules_tree": attr.label(allow_single_file = True, doc = "Generated directory containing the authored module files."),
        "placement_only": attr.bool(doc = "Materialize a placement experiment without requiring the startup certificate."),
        "rename_members": attr.bool(doc = "Apply authored member renames."),
        "report": attr.output(mandatory = True, doc = "Operations verdict JSON from the same run that emitted the tree."),
        "source_aliases": attr.label(allow_single_file = True, doc = "Optional source roster of alias<TAB>physical path rows, or unchanged paths."),
        "source_tree": attr.label(doc = "Bundle target containing one directory artifact."),
        "spec_config": attr.label(allow_single_file = [".yaml", ".yml"], mandatory = True),
        "srcs": attr.label_list(allow_files = True, doc = "Source graph files alongside an ordinary entry."),
        "_driver": attr.label(default = ":materialize_bin", executable = True, cfg = "exec"),
        "_operations": attr.label(default = "//devinfra/js/debundle/lean:operations_core", executable = True, cfg = "exec"),
    },
)
