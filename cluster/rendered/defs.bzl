"""The tree Flux reads, as a Bazel output (README.md)."""

def flux_source_files(include = ["**"]):
    """Declare this package's hand-written files under the Flux source roots.

    Every package holding such files calls this once, and `//cluster/rendered:tree` lists the
    result: a glob stops at package boundaries. The generator owns `*.k8s.yaml`. `BUILD.bazel`
    files stay out: nothing Flux reads uses them (keep in step with `publish.py`'s
    `changed_committed_files`).

    Args:
      include: glob patterns, for a package that also holds files outside the roots.
    """
    native.filegroup(
        name = "flux_source_files",
        srcs = native.glob(include, exclude = ["**/*.k8s.yaml", "**/BUILD.bazel"]),
        visibility = ["//cluster/rendered:__pkg__"],
    )

def _rendered_tree_impl(ctx):
    output = ctx.actions.declare_file(ctx.label.name + ".tar")
    args = ctx.actions.args()
    args.add("--output", output)
    args.add_all("--synthesized", [ctx.file.synthesized], expand_directories = False)
    hand_written = ctx.actions.args()
    hand_written.set_param_file_format("multiline")
    hand_written.use_param_file("--hand-written=%s", use_always = True)
    hand_written.add_all(ctx.files.hand_written, map_each = _tar_entry)
    ctx.actions.run(
        executable = ctx.executable._assemble,
        arguments = [args, hand_written],
        inputs = ctx.files.hand_written + [ctx.file.synthesized],
        outputs = [output],
        mnemonic = "AssembleRenderedTree",
    )
    return [DefaultInfo(files = depset([output]))]

def _tar_entry(file):
    # A main-repository source file's short_path is its repository-relative path.
    return file.short_path + "=" + file.path

rendered_tree = rule(
    implementation = _rendered_tree_impl,
    doc = "A tar of the hand-written files overlaid with the generator's output tree.",
    attrs = {
        "hand_written": attr.label_list(allow_files = True, mandatory = True),
        "synthesized": attr.label(allow_single_file = True, mandatory = True),
        "_assemble": attr.label(default = "//cluster/rendered:assemble_bin", executable = True, cfg = "exec"),
    },
)
