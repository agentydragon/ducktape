"""Selector-resolved placement export, before any analysis.

Also holds the spec-input plumbing that `//devinfra/js/debundle/rust_pipeline:pipeline.bzl`
reuses for its analysis and apply stages.
"""

load("@bazel_skylib//lib:paths.bzl", "paths")
load("@bazel_skylib//lib:shell.bzl", "shell")
load(":directory_artifact.bzl", "named_package_roots", "single_directory")

def _resolve_placement_impl(ctx):
    return _resolve_placement_action(ctx, [ctx.attr.chunk])

def _resolve_placements_impl(ctx):
    return _resolve_placement_action(ctx, ctx.attr.chunks, batch = True)

def _resolve_placement_action(ctx, chunks, batch = False):
    out = ctx.actions.declare_file(ctx.label.name + ".json")
    plan = spec_plan(ctx, {})
    subset = ctx.file.ownership_subset
    canonical = ctx.outputs.canonical_out
    if batch:
        if not chunks:
            fail("chunks must contain at least one materialized chunk ID")
        if len(chunks) != len(depset(chunks).to_list()):
            fail("chunks must not contain duplicate IDs")
    if canonical and not subset:
        fail("canonical_out requires ownership_subset")

    fragment_files = []
    extra_args = []
    for target, owner in ctx.attr.proposal_fragments.items():
        files = target[DefaultInfo].files.to_list()
        if len(files) != 1:
            fail("proposal fragment {} must supply exactly one file".format(target.label))
        fragment_files.append(files[0])

        # _run_debundler starts in the bin tree, not the execroot.
        extra_args += ["--proposal-fragment", shell.quote(owner + "=") + shell_execroot_path(files[0].path)]
    if canonical:
        extra_args += ["--canonical-out", shell.quote(canonical.short_path)]
    gaps = ctx.outputs.spec_gaps_out
    if gaps:
        extra_args += ["--spec-gaps-out", shell.quote(gaps.short_path)]
    outcomes = ctx.outputs.outcomes_out
    if outcomes:
        extra_args += ["--outcomes-out", shell.quote(outcomes.short_path)]

    args = (["batch"] if batch else []) + plan.spec_args
    for chunk in chunks:
        args += ["--chunk", shell.quote(chunk)]
    args += ["--out", shell.quote(out.short_path)]
    if subset:
        args += ["--ownership-subset", shell_execroot_path(subset.path)]
    if ctx.attr.no_elimination:
        args.append("--no-elimination")
    run_debundler(
        ctx,
        inputs = depset(ctx.files.ownership_subset + fragment_files, transitive = [plan.inputs]),
        outputs = [out] + [f for f in [canonical, gaps, outcomes] if f],
        tool = ctx.executable.resolver,
        args = args + extra_args,
        mnemonic = "DebundleResolvePlacements" if batch else "DebundleResolvePlacement",
        progress = "Resolving authored source-unit owners for %{label}",
    )
    return [DefaultInfo(files = depset([out]))]

def run_debundler(ctx, inputs, outputs, args, mnemonic, progress, tool, env = {}, command_suffix = ""):
    """Run `tool` from bazel-bin; `command_suffix` is appended to the shell command verbatim."""
    command = shell_execroot_path(tool.path) + " " + " ".join(args) + command_suffix
    action_env = dict(env, BAZEL_BINDIR = ctx.bin_dir.path)
    ctx.actions.run_shell(
        inputs = inputs,
        tools = [tool],
        outputs = outputs,
        command = "cd \"${{BAZEL_BINDIR}}\" && {command}".format(command = command),
        env = action_env,
        use_default_shell_env = True,
        # Local sandbox symlinks can put valid vendor files outside their
        # canonical package root. Reproducer and criteria for restoring sandboxing:
        # debug/2026_11_05_bazel_sandbox_package_roots.md.
        execution_requirements = {"no-sandbox": "1"},
        progress_message = progress,
        mnemonic = mnemonic,
    )

def spec_plan(ctx, package_roots):
    bin_dir = ctx.bin_dir.path

    has_flat = bool(ctx.file.spec)
    tree_attrs = [ctx.attr.tree_config, ctx.attr.tree_modules, ctx.attr.tree_vendor_marks]
    tree_set = len([s for s in tree_attrs if s])

    if has_flat and tree_set:
        fail("pass either spec or tree_config/tree_modules/tree_vendor_marks, not both")
    if not has_flat and tree_set == 0:
        fail("one of spec or tree_config/tree_modules/tree_vendor_marks is required")
    if tree_set != 0 and tree_set != 3:
        fail("tree_config, tree_modules, and tree_vendor_marks must all be set together")

    if has_flat:
        spec_args = ["--spec", shell_execroot_path(ctx.file.spec.path)]

        # A flat spec's source paths resolve against the working directory.
        source_root = "\"${PWD}\""
    else:
        pkg = ctx.label.package
        source_root = _tree_source_root_arg(ctx)
        spec_args = [
            "--tree-config",
            shell_execroot_path(ctx.file.tree_config.path),
            "--tree-modules",
            shell_execroot_path(paths.normalize(paths.join(pkg, ctx.attr.tree_modules))),
            "--tree-vendor-marks",
            shell_execroot_path(ctx.file.tree_vendor_marks.path),
            # Source-relative paths embedded in the tree config YAML
            # (e.g. `inputs.js_list_path`) resolve against this root.
            "--tree-source-root",
            source_root,
        ]

    package_args = []
    for pkg_name, pkg_label in named_package_roots(package_roots).items():
        pkg_dir = paths.relativize(single_directory(pkg_label).path, bin_dir)
        package_args += [
            shell.quote("--package-root"),
            shell.quote("{}={}".format(pkg_name, pkg_dir)),
        ]

    # What analysis reads besides its projection: never the spec tree.
    source_inputs = depset(
        transitive = [dep[DefaultInfo].files for dep in ctx.attr.input_data] +
                     [pkg[DefaultInfo].files for pkg in package_roots.keys()] +
                     [ctx.attr.tree_source_root[DefaultInfo].files],
    )
    spec_inputs = depset(
        direct = [ctx.file.spec] if ctx.file.spec else [ctx.file.tree_config, ctx.file.tree_vendor_marks],
        transitive = [dep[DefaultInfo].files for dep in ctx.attr.spec_tree_inputs],
    )
    inputs = depset(
        transitive = [spec_inputs, source_inputs],
    )

    return struct(
        spec_args = spec_args,
        package_args = package_args,
        source_root = source_root,
        source_inputs = source_inputs,
        spec_inputs = spec_inputs,
        spec_identity = (
            tuple(spec_args),
            tuple(sorted([file.path for file in spec_inputs.to_list()])),
        ),
        inputs = inputs,
    )

def _tree_source_root_arg(ctx):
    """`--tree-source-root`: the root the tree config's source-relative
    paths (`inputs.root`, `inputs.js_list_path`) resolve against.

    Always a target — the one holding the chunk the spec reads. The root
    comes from that target's own files via `File.root.path`: empty for
    source files, so a committed chunk resolves against the execroot, and
    `bazel-out/<cfg>/bin` for generated ones, so a chunk *extracted from a
    pinned upstream artifact by a build action* resolves against bazel-bin.
    One form covers both, which is why this is not derived from
    `input_data`: that attr legitimately mixes roots (a source chunk
    alongside generated vendor bundles), and the chunk root has to be
    named unambiguously.
    """
    dep = ctx.attr.tree_source_root
    files = dep[DefaultInfo].files.to_list()
    if not files:
        fail("tree_source_root target {} produced no files".format(dep.label))

    roots = {f.root.path: None for f in files}
    if len(roots) != 1:
        fail("tree_source_root target {} spans multiple roots: {}".format(
            dep.label,
            sorted(roots),
        ))

    # Source files have an empty root path: their root is the execroot itself.
    return shell_execroot_path(files[0].root.path or ".")

def shell_execroot_path(path):
    """Quote a path for the action shell after its cd from the execroot to bazel-bin."""
    if path.startswith("/"):
        return shell.quote(path)
    return '"${OLDPWD}"/' + shell.quote(path)

SPEC_ATTRS = {
    "spec": attr.label(
        allow_single_file = True,
        doc = "Optional flat transform spec YAML. Mutually exclusive with the tree_* attrs.",
    ),
    "tree_config": attr.label(
        allow_single_file = True,
        doc = "Source or generated tree-shaped authoring config YAML.",
    ),
    "tree_modules": attr.string(
        doc = "Package-relative path to the directory containing per-module YAML files; `..` may reach a sibling corpus package.",
    ),
    "tree_vendor_marks": attr.label(
        allow_single_file = True,
        doc = "Source or generated tree-shaped vendor marks YAML.",
    ),
    "spec_tree_inputs": attr.label_list(
        allow_files = True,
        doc = "Source-tree inputs the tree-shaped spec compiler reads (typically a filegroup globbing the spec YAMLs).",
    ),
    "input_data": attr.label_list(
        allow_files = True,
        doc = "Inputs the spec references (extracted/, snapshots/, vendor bundles). Source-tree files, generated outputs, or a mix.",
    ),
    "tree_source_root": attr.label(
        mandatory = True,
        doc = (
            "Target holding the chunk the spec reads. Its files' own root " +
            "becomes the root that the tree config's source-relative paths " +
            "(`inputs.root`, `inputs.js_list_path`) resolve against: the " +
            "execroot for a committed chunk, bazel-bin for one produced by " +
            "a build action. One form covers both, so a corpus never has to " +
            "vendor its chunk into git to be buildable."
        ),
    ),
}

_PLACEMENT_ATTRS = dict(SPEC_ATTRS, **{
    "canonical_out": attr.output(doc = "Optional unfiltered JSON from the same solve as ownership_subset."),
    "outcomes_out": attr.output(doc = "Optional JSON of every selector's outcome, `resolved_by` included (`--outcomes-out`)."),
    "spec_gaps_out": attr.output(doc = "Optional spec-gap report for the selected view (`--spec-gaps-out`): owners reading bindings that stay in the chunk or belong to a later owner."),
    "proposal_fragments": attr.label_keyed_string_dict(
        allow_files = [".yaml"],
        doc = "Selector-only YAML files mapped to OWNER for one chunk or CHUNK::OWNER for a batch. New owners follow the shared priority within their chunk.",
    ),
    # `cfg = "target"`: see the Deviation note in `//devinfra/js/debundle/rust_pipeline:pipeline.bzl`.
    "resolver": attr.label(
        executable = True,
        cfg = "target",
        default = Label("//devinfra/js/debundle/resolver:debundle_resolve_placement"),
    ),
    "no_elimination": attr.bool(doc = "Refuse a selector that is unique only because other selectors took its other candidates (`--no-elimination`; docs/selector_resolution.md § Strict resolution)."),
    "ownership_subset": attr.label(allow_single_file = [".json"]),
})

debundle_resolve_placement = rule(
    implementation = _resolve_placement_impl,
    attrs = dict(_PLACEMENT_ATTRS, chunk = attr.string(mandatory = True)),
    doc = "Export selector-resolved unit ownership for one chunk, before analysis, scheduling, gates or emission.",
)

debundle_resolve_placements = rule(
    implementation = _resolve_placements_impl,
    attrs = dict(_PLACEMENT_ATTRS, chunks = attr.string_list(mandatory = True, doc = "Materialized chunk IDs to include, in output order.")),
    doc = "Export selector-resolved unit ownership for several chunks using one shared source preparation and selector solve.",
)
