"""Materialize a Lean Debundle module tree from an authored selector spec."""

load("@bazel_skylib//lib:paths.bzl", "paths")

def _entry_path(ctx):
    """The entry's path, and the graph root's if the entry's directory is not the root."""
    if ctx.file.entry:
        if ctx.attr.source_tree or ctx.attr.entry_path or ctx.attr.graph_root:
            fail("entry cannot be combined with source_tree, entry_path or graph_root")
        return ctx.file.entry.path, None
    if not ctx.attr.source_tree or not ctx.attr.entry_path:
        fail("pass entry, or both source_tree and entry_path")
    trees = [file for file in ctx.files.source_tree if file.is_directory]
    if len(trees) != 1:
        fail("source_tree must supply one directory artifact")
    root = paths.normalize(paths.join(trees[0].path, _relative_path(ctx.attr.graph_root))) if ctx.attr.graph_root else None
    return paths.join(trees[0].path, _relative_path(ctx.attr.entry_path)), root

def _relative_path(path):
    if paths.is_absolute(path) or ".." in path.split("/"):
        fail("expected a relative path within the input tree, got {!r}".format(path))
    return path

def _lean_debundle_impl(ctx):
    entry, graph_root = _entry_path(ctx)
    modules = paths.normalize(paths.join(ctx.label.workspace_root, ctx.label.package, _relative_path(ctx.attr.modules_root)))
    manifest = ctx.actions.declare_file(ctx.label.name + ".modules.json")
    ctx.actions.write(manifest, json.encode(sorted([file.path for file in ctx.files.modules])))
    tree = ctx.actions.declare_directory(ctx.label.name)
    debundle = ctx.attr._debundle[DefaultInfo].files_to_run
    args = ctx.actions.args()
    args.add("--debundle", debundle.executable)
    args.add("--entry", entry)
    args.add("--config", ctx.file.spec_config)
    args.add("--modules-root", modules)
    args.add("--modules-manifest", manifest)
    args.add("--out", tree.path)
    args.add("--report", ctx.outputs.report)
    args.add("--renames", "on" if ctx.attr.rename_members else "off")
    if ctx.attr.frame_map:
        args.add("--frame-map")
    if ctx.attr.static_import_meta_resolve:
        args.add("--static-import-meta-resolve")
    if ctx.attr.equivalence_only:
        if ctx.attr.placement_only or ctx.file.deployment:
            fail("equivalence_only conflicts with placement_only and deployment")
        args.add("--equivalence-only")
    elif ctx.attr.placement_only:
        args.add("--placement-only")
    if ctx.file.deployment:
        args.add("--deployment", ctx.file.deployment)
    if ctx.file.source_aliases:
        args.add("--source-aliases", ctx.file.source_aliases)
    for chunk, path in sorted(ctx.attr.chunk_modules.items()):
        args.add_all(["--chunk", chunk, _relative_path(path)])
    args.add_all(ctx.attr.host_promises, before_each = "--host-promise")
    args.add_all(ctx.attr.host_modules, before_each = "--host-module")
    if ctx.attr.base_url:
        args.add("--base-url", ctx.attr.base_url)
    if graph_root:
        args.add("--graph-root", graph_root)
    ctx.actions.run(
        executable = ctx.attr._driver[DefaultInfo].files_to_run,
        arguments = [args],
        # Match the CLI launcher and avoid stalls in transparent huge page compaction.
        env = {"MIMALLOC_ALLOW_THP": "0"},
        inputs = depset(ctx.files.srcs + ctx.files.source_tree + ctx.files.entry + ctx.files.deployment + ctx.files.source_aliases + ctx.files.modules + [ctx.file.spec_config, manifest]),
        tools = [debundle],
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
    doc = """Run Debundle on an authored spec and expose the checked JavaScript tree.

For ordinary sources, set `entry` and include its source graph in `srcs`.
For a generated bundle, set `source_tree` and an `entry_path` within it.
The module root is relative to the calling BUILD package. Only declared
`.yaml` modules are loaded. Each must belong to a configured chunk root.
Set `deployment` to a versioned JSON file for the startup witness.
The `report` output group contains the verdict JSON. By default, publication
requires exact CoreJS equivalence and normal startup in the model.
Use `equivalence_only = True` for real bundles without a startup witness and
`placement_only = True` for materializing a layout under investigation.
""",
    attrs = {
        "chunk_modules": attr.string_dict(mandatory = True, doc = "Authored chunk IDs mapped to paths relative to the graph root."),
        "base_url": attr.string(doc = "Absolute URL path, such as `/app/`, that the graph root is served at."),
        "deployment": attr.label(allow_single_file = [".json"], doc = "Versioned deployment JSON for the Debundle startup witness."),
        "entry": attr.label(allow_single_file = True, doc = "Entry file for a graph declared in srcs."),
        "entry_path": attr.string(doc = "Entry path relative to source_tree."),
        "equivalence_only": attr.bool(doc = "Require no observable difference, assuming only `host_promises` and `host_modules`, without reference startup."),
        "frame_map": attr.bool(doc = "Include checked constructor locations and artifact digests in the verdict."),
        "graph_root": attr.string(doc = "Directory in source_tree (`.` for all of it) that holds every file of the graph. Defaults to the entry's directory."),
        "host_modules": attr.string_list(doc = "Bare or `node:` import specifiers that the host supplies without running a file of the graph."),
        "host_promises": attr.string_list(doc = "Deployment host promises accepted by Debundle."),
        "modules": attr.label_list(allow_files = [".yaml"], mandatory = True, doc = "Authored module YAML files."),
        "modules_root": attr.string(mandatory = True, doc = "Directory containing modules, relative to this BUILD package."),
        "placement_only": attr.bool(doc = "Materialize a placement experiment without requiring the startup certificate."),
        "rename_members": attr.bool(doc = "Apply authored member renames."),
        "report": attr.output(mandatory = True, doc = "Debundle verdict JSON from the same run that emitted the tree."),
        "source_aliases": attr.label(allow_single_file = True, doc = "Optional source roster of alias<TAB>physical path rows, or unchanged paths."),
        "source_tree": attr.label(doc = "Bundle target containing one directory artifact."),
        "spec_config": attr.label(allow_single_file = [".yaml", ".yml"], mandatory = True),
        "srcs": attr.label_list(allow_files = True, doc = "Source graph files alongside an ordinary entry."),
        "static_import_meta_resolve": attr.bool(
            default = False,
            doc = """Allow relocation of direct import.meta.url reads via native import.meta.resolve.
Requires synchronous, total, effect-free resolution and the same canonical static module URLs before and after
without redirects, import maps, custom loaders, queries or fragments.""",
        ),
        "_driver": attr.label(default = ":materialize_bin", executable = True, cfg = "exec"),
        "_debundle": attr.label(default = "//devinfra/js/debundle:debundle_core", executable = True, cfg = "exec"),
    },
)
