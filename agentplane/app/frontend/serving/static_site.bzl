"""The served frontend tree with Brotli and gzip copies, and the nginx map of its content ETags."""

def _static_site_impl(ctx):
    out_dir = ctx.actions.declare_directory("dist")
    args = ctx.actions.args()
    args.add("--out-dir", out_dir.path)
    args.add("--etags", ctx.outputs.etags.path)
    args.add("--build-id-page", ctx.attr.build_id_page)

    # Directories pass as their root, so their layout (chunks/) survives.
    args.add_all(ctx.files.srcs, expand_directories = False)
    ctx.actions.run(
        executable = ctx.executable._tool,
        arguments = [args],
        inputs = ctx.files.srcs,
        outputs = [out_dir, ctx.outputs.etags],
        mnemonic = "StaticSite",
        progress_message = "Assembling served files %{label}",
    )
    return [DefaultInfo(files = depset([out_dir]))]

static_site = rule(
    implementation = _static_site_impl,
    doc = "Merges `srcs` into one `dist` directory: each file, its `.br` and `.gz` copies where smaller, and `etags`.",
    attrs = {
        "srcs": attr.label_list(
            allow_files = True,
            mandatory = True,
            doc = "Files and directories; a directory's contents land at the root, a file under its basename.",
        ),
        "build_id_page": attr.string(
            mandatory = True,
            doc = "Served path of the HTML page that gets the build ID meta tag, such as `/index.html`.",
        ),
        "etags": attr.output(
            mandatory = True,
            doc = "nginx include defining `$asset_etag` and `$asset_not_modified` from `$uri`.",
        ),
        "_tool": attr.label(
            default = "//agentplane/app/frontend/serving:static_site_bin",
            executable = True,
            cfg = "exec",
        ),
    },
)
