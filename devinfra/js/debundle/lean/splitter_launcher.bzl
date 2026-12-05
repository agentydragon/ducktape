"""Build a launcher with fixed runfile keys for the Lean and Node executables."""

load("@rules_shell//shell:sh_binary.bzl", "sh_binary")

def _splitter_launcher_impl(ctx):
    def runfile(executable):
        path = executable.short_path
        if path.startswith("../"):
            return path.removeprefix("../")
        return ctx.workspace_name + "/" + path

    ctx.actions.expand_template(
        template = ctx.file.template,
        output = ctx.outputs.out,
        substitutions = {
            "{CORE}": runfile(ctx.executable.core),
            "{MODULE_IO}": runfile(ctx.executable.module_io) if ctx.executable.module_io else "",
        },
        is_executable = True,
    )

_splitter_launcher = rule(
    implementation = _splitter_launcher_impl,
    attrs = {
        "core": attr.label(cfg = "target", executable = True, mandatory = True),
        "module_io": attr.label(cfg = "target", executable = True),
        "out": attr.output(mandatory = True),
        "template": attr.label(allow_single_file = [".sh"], mandatory = True),
    },
)

def splitter_binary(name, core, with_node = True):
    """Run a Lean entry point with optional Node helper runfiles."""
    module_io = "//devinfra/js/debundle/lean/translation:module_io" if with_node else None
    _splitter_launcher(
        name = name + "_launcher",
        out = name + "_launcher.sh",
        core = core,
        module_io = module_io,
        template = Label("//devinfra/js/debundle/lean:lowersplit.sh"),
    )
    sh_binary(
        name = name,
        srcs = [":" + name + "_launcher"],
        data = [core] + ([module_io] if module_io else []),
        use_bash_launcher = True,
        visibility = ["//devinfra/js/debundle/lean:__subpackages__"],
    )
